package promrule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// maxKeepFiringFor is the server's ceiling for keep_firing_for.
const maxKeepFiringFor = 24 * time.Hour

var (
	// unsafeNameRe matches every character the server rejects in an alert name.
	unsafeNameRe = regexp.MustCompile(`[/:#?'"%&\s\v\x{85}\p{Z}]`)
	// unsafeTagRe matches every character outside the server's tag grammar.
	unsafeTagRe = regexp.MustCompile(`[^\p{L}\p{N}_./:-]`)
)

// DefaultSeverityPriority maps common Prometheus severity values to OpenObserve priorities (1 = most urgent).
var DefaultSeverityPriority = map[string]int{
	"critical": 1,
	"error":    2,
	"high":     2,
	"warning":  3,
	"warn":     3,
	"info":     4,
	"low":      5,
	"none":     5,
}

// Options carries everything a stock rule does not state.
type Options struct {
	Destinations     []string
	Template         string
	Tags             []string
	Enabled          bool
	PerSeries        bool
	NotifyOnRecovery bool
	Period           time.Duration
	Frequency        time.Duration
	Silence          time.Duration
	SeverityLabel    string
	SeverityPriority map[string]int
	// TagLabels are rule labels turned into <label>:<value> tags; nil means alert_group.
	TagLabels []string
	// IgnoreRuleSettings drops settings annotations instead of applying them.
	IgnoreRuleSettings bool
	Overrides          []Override
}

// Override tunes the alerts produced from rules with a given alert name.
type Override struct {
	Alert            string
	Silence          *time.Duration
	Period           *time.Duration
	Frequency        *time.Duration
	PerSeries        *bool
	NotifyOnRecovery *bool
	Template         *string
	Destinations     []string
	Priority         *int
	Enabled          *bool
	DedupFields      []string
}

// DesiredAlert is one alerting rule translated into an alert payload.
type DesiredAlert struct {
	Key              string
	Source           Source
	Group            string
	Alert            string
	Payload          AlertPayload
	MetricCandidates []string
	// EnabledOverride is set only when an override states enabled explicitly.
	EnabledOverride *bool
}

// Issue is a translation warning or failure attributed to one rule or group.
type Issue struct {
	Source Source
	Group  string
	Alert  string
	// Key is the rule key when the issue belongs to one alerting rule.
	Key     string
	Message string
}

// Result is the translation of one PrometheusRule object.
type Result struct {
	Alerts   []DesiredAlert
	Failures []Issue
	Warnings []Issue
	// RuleKeys holds the key of every alerting rule found, translated or not.
	RuleKeys       []string
	RecordingRules int
}

// String renders an issue for events and status.
func (i Issue) String() string {
	where := i.Source.String()
	if i.Group != "" {
		where += " group " + i.Group
	}
	if i.Alert != "" {
		where += " alert " + i.Alert
	}
	return where + ": " + i.Message
}

// Translate converts every alerting rule in groups into a desired alert.
func Translate(src Source, groups []RuleGroup, opts Options) Result {
	var res Result
	// Ordinals span the whole object, so two groups sharing a name never share a key.
	ordinals := map[[2]string]int{}
	for _, g := range groups {
		translateGroup(src, g, opts, ordinals, &res)
	}
	return res
}

// RuleKey is the stable identity of one alerting rule, independent of its content.
func RuleKey(src Source, group, alert string, ordinal int) string {
	b, _ := json.Marshal([]interface{}{src.Namespace, src.Name, group, alert, ordinal})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// Finalize sets the stream, computes the content hash and attaches the ownership tags.
func (d *DesiredAlert) Finalize(streamName, bindingID string) {
	d.Payload.StreamName = streamName
	hash := d.Payload.ContentHash(d.EnabledOverride)
	d.Payload.Tags = append(stripOwnershipTags(d.Payload.Tags), OwnershipTags(bindingID, d.Key, hash, d.Payload.Name)...)
}

// ResolveStream picks the stream an alert is anchored on: the first candidate
// that exists, else the smallest existing name so the choice is stable, else "".
func ResolveStream(candidates, streams []string) string {
	if len(streams) == 0 {
		return ""
	}
	exists := make(map[string]bool, len(streams))
	smallest := streams[0]
	for _, s := range streams {
		exists[s] = true
		if s < smallest {
			smallest = s
		}
	}
	for _, c := range candidates {
		if exists[c] {
			return c
		}
	}
	return smallest
}

// Hash returns the content hash recorded in the payload's tags.
func (d *DesiredAlert) Hash() string {
	return TagValue(d.Payload.Tags, TagHashPrefix)
}

func translateGroup(src Source, g RuleGroup, opts Options, ordinals map[[2]string]int, res *Result) {
	groupIssue := func(msg string) {
		res.Warnings = append(res.Warnings, Issue{Source: src, Group: g.Name, Message: msg})
	}
	if g.Limit != nil && *g.Limit > 0 {
		groupIssue("group limit is not supported by OpenObserve and is ignored")
	}
	if g.QueryOffset != "" {
		groupIssue("group query_offset is not supported by OpenObserve and is ignored")
	}
	if g.PartialResponseStrategy != "" {
		groupIssue("group partial_response_strategy is not supported by OpenObserve and is ignored")
	}
	interval, err := ParseDuration(g.Interval)
	if err != nil {
		groupIssue(fmt.Sprintf("group interval: %v; using 1m", err))
		interval = 0
	}
	for _, r := range g.Rules {
		if r.Alert == "" {
			if r.Record != "" {
				res.RecordingRules++
				continue
			}
			res.Failures = append(res.Failures, Issue{Source: src, Group: g.Name, Message: "rule has neither alert nor record"})
			continue
		}
		ordinal := ordinals[[2]string{g.Name, r.Alert}]
		ordinals[[2]string{g.Name, r.Alert}]++
		key := RuleKey(src, g.Name, r.Alert, ordinal)
		res.RuleKeys = append(res.RuleKeys, key)
		d, warnings, err := translateRule(src, g.Name, interval, r, key, opts)
		for _, w := range warnings {
			res.Warnings = append(res.Warnings, Issue{Source: src, Group: g.Name, Alert: r.Alert, Key: key, Message: w})
		}
		if err != nil {
			res.Failures = append(res.Failures, Issue{Source: src, Group: g.Name, Alert: r.Alert, Key: key, Message: err.Error()})
			continue
		}
		res.Alerts = append(res.Alerts, d)
	}
}

func translateRule(src Source, group string, interval time.Duration, r Rule, key string, opts Options) (DesiredAlert, []string, error) {
	expr := strings.TrimSpace(r.Expr.String())
	if expr == "" {
		return DesiredAlert{}, nil, fmt.Errorf("expr is empty")
	}
	pending, err := ParseDuration(r.For)
	if err != nil {
		return DesiredAlert{}, nil, fmt.Errorf("for: %w", err)
	}
	keepFiring, err := ParseDuration(r.KeepFiringFor)
	if err != nil {
		return DesiredAlert{}, nil, fmt.Errorf("keep_firing_for: %w", err)
	}
	ov := findOverride(opts.Overrides, r.Alert)
	settings, warnings := ruleSettings(r.Annotations, opts.IgnoreRuleSettings)
	// Rule annotations sit above the binding defaults and below overrides[].
	layers := []*Override{settings, ov}
	if keepFiring > maxKeepFiringFor {
		warnings = append(warnings, fmt.Sprintf("keep_firing_for %s exceeds the server maximum of 24h and is clamped", r.KeepFiringFor))
		keepFiring = maxKeepFiringFor
	}
	name := unsafeNameRe.ReplaceAllString(r.Alert, "_")
	if name != r.Alert {
		warnings = append(warnings, fmt.Sprintf("alert name %q contains characters OpenObserve rejects; the alert is named %q", r.Alert, name))
	}

	p := AlertPayload{
		Name:       name,
		StreamType: "metrics",
		Enabled:    opts.Enabled,
		QueryCondition: QueryCondition{
			Type:            "promql",
			PromQL:          expr,
			PromQLCondition: &Condition{Column: "value", Operator: ">=", Value: FireForEverySeries},
			MultiAlert:      opts.PerSeries,
		},
		TriggerCondition: triggerCondition(interval, opts, layers),
		Destinations:     opts.Destinations,
		Template:         opts.Template,
		PendingPeriodSec: wholeSecondsUp(pending),
		NotifyOnRecovery: opts.NotifyOnRecovery,
		KeepFiringFor:    wholeSecondsUp(keepFiring),
		Tags:             userTags(opts.Tags, &warnings),
	}
	warnings = append(warnings, applyAnnotations(&p, r)...)
	if !setsPriority(layers) {
		warnings = append(warnings, applyPriority(&p, r, opts)...)
	}
	tags, tagWarnings := labelTags(r, opts.TagLabels, len(p.Tags))
	p.Tags = append(p.Tags, tags...)
	warnings = append(warnings, tagWarnings...)
	p.ContextAttributes["prometheus_rule"] = src.String()
	p.ContextAttributes["prometheus_group"] = group

	d := DesiredAlert{
		Key:              key,
		Source:           src,
		Group:            group,
		Alert:            r.Alert,
		MetricCandidates: MetricCandidates(expr),
	}
	for _, l := range layers {
		if l != nil {
			applyOverride(&p, l)
		}
	}
	if ov != nil {
		d.EnabledOverride = ov.Enabled
	}
	d.Payload = p
	return d, warnings, nil
}

func triggerCondition(interval time.Duration, opts Options, layers []*Override) TriggerCondition {
	frequency := interval
	if opts.Frequency > 0 {
		frequency = opts.Frequency
	}
	period := opts.Period
	silence := opts.Silence
	for _, l := range layers {
		if l == nil {
			continue
		}
		if l.Frequency != nil {
			frequency = *l.Frequency
		}
		if l.Period != nil {
			period = *l.Period
		}
		if l.Silence != nil {
			silence = *l.Silence
		}
	}
	return TriggerCondition{
		Period:        wholeMinutesUp(period, 1),
		Operator:      ">=",
		Threshold:     1,
		Frequency:     wholeMinutesUp(frequency, 1),
		FrequencyType: "minutes",
		Silence:       wholeMinutesUp(silence, 0),
	}
}

func applyAnnotations(p *AlertPayload, r Rule) []string {
	var warnings []string
	summary, w := RewriteTemplate("summary", r.Annotations["summary"])
	warnings = append(warnings, w...)
	description, w := RewriteTemplate("description", r.Annotations["description"])
	warnings = append(warnings, w...)
	if description == "" {
		description = summary
	}
	if summary == "" {
		summary = description
	}
	p.Description = description
	p.RowTemplate = summary

	attrs := map[string]string{}
	for _, k := range sortedKeys(r.Annotations) {
		if k == "summary" || k == "description" || IsSettingsAnnotation(k) {
			continue
		}
		if _, isLabel := r.Labels[k]; isLabel {
			warnings = append(warnings, fmt.Sprintf("annotation %q has the same name as a label; the label value is used", k))
			continue
		}
		attrs[k] = r.Annotations[k]
	}
	for k, v := range r.Labels {
		attrs[k] = v
	}
	p.ContextAttributes = attrs

	if url, ok := r.Annotations["runbook_url"]; ok {
		if err := validRunbookURL(url); err != nil {
			warnings = append(warnings, fmt.Sprintf("runbook_url %v; kept as a context attribute only", err))
		} else {
			p.RunbookURL = strings.TrimSpace(url)
		}
	}
	return warnings
}

func applyPriority(p *AlertPayload, r Rule, opts Options) []string {
	label := opts.SeverityLabel
	if label == "" {
		label = "severity"
	}
	sev, ok := r.Labels[label]
	if !ok || sev == "" {
		return nil
	}
	prio, ok := lookupPriority(opts.SeverityPriority, sev)
	if !ok {
		return []string{fmt.Sprintf("%s %q has no priority mapping; the alert has no priority", label, sev)}
	}
	p.Priority = &prio
	return nil
}

func setsPriority(layers []*Override) bool {
	for _, l := range layers {
		if l != nil && l.Priority != nil {
			return true
		}
	}
	return false
}

func lookupPriority(custom map[string]int, sev string) (int, bool) {
	key := strings.ToLower(strings.TrimSpace(sev))
	for k, v := range custom {
		if strings.ToLower(k) == key {
			return v, true
		}
	}
	v, ok := DefaultSeverityPriority[key]
	return v, ok
}

func applyOverride(p *AlertPayload, ov *Override) {
	if ov.Template != nil {
		p.Template = *ov.Template
	}
	if len(ov.Destinations) > 0 {
		p.Destinations = ov.Destinations
	}
	if ov.Priority != nil {
		prio := *ov.Priority
		p.Priority = &prio
	}
	if len(ov.DedupFields) > 0 {
		p.Deduplication = &Deduplication{Enabled: true, FingerprintFields: ov.DedupFields}
	}
	if ov.Enabled != nil {
		p.Enabled = *ov.Enabled
	}
	if ov.PerSeries != nil {
		p.QueryCondition.MultiAlert = *ov.PerSeries
	}
	if ov.NotifyOnRecovery != nil {
		p.NotifyOnRecovery = *ov.NotifyOnRecovery
	}
}

// userTags copies the binding's tags, keeping room for the ownership tags under the server's cap.
func userTags(tags []string, warnings *[]string) []string {
	room := MaxTags - len(OwnershipTags("", "", "", ""))
	if len(tags) > room {
		*warnings = append(*warnings, fmt.Sprintf("%d tags leave no room for the ownership tags; only the first %d are kept", len(tags), room))
		tags = tags[:room]
	}
	return append([]string(nil), tags...)
}

// labelTags turns the selected rule labels into <label>:<value> tags, dropping any
// the server would reject so one bad label cannot fail the whole alert.
func labelTags(r Rule, tagLabels []string, existing int) ([]string, []string) {
	if tagLabels == nil {
		tagLabels = []string{"alert_group"}
	}
	room := MaxTags - len(OwnershipTags("", "", "", "")) - existing
	var tags, warnings []string
	for _, l := range tagLabels {
		v := strings.TrimSpace(r.Labels[l])
		if v == "" {
			continue
		}
		tag := NormalizeTag(l + ":" + v)
		switch {
		case !ValidTag(tag):
			warnings = append(warnings, fmt.Sprintf("label %s does not make a valid tag (%q); no tag added", l, tag))
		case len(tags) >= room:
			warnings = append(warnings, fmt.Sprintf("label %s: the alert already has the maximum of %d tags; no tag added", l, MaxTags))
		default:
			tags = append(tags, tag)
		}
	}
	return tags, warnings
}

func findOverride(overrides []Override, alert string) *Override {
	for i := range overrides {
		if overrides[i].Alert == alert {
			return &overrides[i]
		}
	}
	return nil
}

// validRunbookURL mirrors the server's normalize_runbook_url, plus a template check.
func validRunbookURL(raw string) error {
	u := strings.TrimSpace(raw)
	switch {
	case u == "":
		return fmt.Errorf("is empty")
	case strings.Contains(u, "{"):
		return fmt.Errorf("contains a template")
	case len([]rune(u)) > 2048:
		return fmt.Errorf("is longer than 2048 characters")
	case strings.ContainsAny(u, " \t\n\r"):
		return fmt.Errorf("contains whitespace")
	}
	scheme, rest, ok := strings.Cut(u, "://")
	if !ok || (!strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https")) {
		return fmt.Errorf("must start with http:// or https://")
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("has no host")
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
