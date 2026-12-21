package promrule

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SettingsPrefix marks rule annotations that configure the alert rather than describe it.
const SettingsPrefix = "openobserve.io/"

// LegacySettingsPrefix spells the same settings as names legacy Prometheus validation accepts: [a-zA-Z_][a-zA-Z0-9_]*.
const LegacySettingsPrefix = "openobserve_"

// Rule annotations a rule may use to state its own alert behaviour.
const (
	AnnotationSilence          = SettingsPrefix + "silence"
	AnnotationPeriod           = SettingsPrefix + "period"
	AnnotationFrequency        = SettingsPrefix + "frequency"
	AnnotationPerSeries        = SettingsPrefix + "per-series-multi-alert"
	AnnotationDedupFields      = SettingsPrefix + "dedup-fields"
	AnnotationNotifyOnRecovery = SettingsPrefix + "notify-on-recovery"
	AnnotationPriority         = SettingsPrefix + "priority"
)

var priorityRe = regexp.MustCompile(`^[1-5]$`)

var settingNames = map[string]bool{
	"silence":                true,
	"period":                 true,
	"frequency":              true,
	"per-series-multi-alert": true,
	"dedup-fields":           true,
	"notify-on-recovery":     true,
	"priority":               true,
}

// IsSettingsAnnotation reports whether an annotation key is an OpenObserve setting.
func IsSettingsAnnotation(key string) bool {
	_, ok := settingName(key)
	return ok
}

// settingName maps an annotation key to its setting name, ignoring case. Every
// openobserve.io/ key is reserved, so a typo is reported; an openobserve_ key
// counts only when it names a known setting, so unrelated annotations pass through.
func settingName(key string) (string, bool) {
	lower := strings.ToLower(key)
	if name, ok := strings.CutPrefix(lower, SettingsPrefix); ok {
		return name, true
	}
	if rest, ok := strings.CutPrefix(lower, LegacySettingsPrefix); ok && !strings.Contains(rest, "-") {
		name := strings.ReplaceAll(rest, "_", "-")
		return name, settingNames[name]
	}
	return "", false
}

// ruleSettings reads a rule's settings annotations into an override layered
// between the binding defaults and overrides[]. An invalid value is reported and
// skipped, so the lower layer's value applies.
func ruleSettings(annotations map[string]string, ignore bool) (*Override, []string) {
	if ignore {
		return nil, nil
	}
	var ov *Override
	var warnings []string
	seen := map[string]string{}
	for _, k := range settingsKeys(annotations) {
		name, _ := settingName(k)
		if prev, dup := seen[name]; dup {
			warnings = append(warnings, fmt.Sprintf("annotation %s sets the same setting as %s and is ignored", k, prev))
			continue
		}
		seen[name] = k
		if ov == nil {
			ov = &Override{}
		}
		if err := applySetting(ov, name, strings.TrimSpace(annotations[k])); err != nil {
			warnings = append(warnings, fmt.Sprintf("annotation %s: %v; ignored", k, err))
		}
	}
	return ov, warnings
}

func applySetting(ov *Override, name, value string) error {
	switch name {
	case "silence":
		return setDuration(&ov.Silence, value, true)
	case "period":
		return setDuration(&ov.Period, value, false)
	case "frequency":
		return setDuration(&ov.Frequency, value, false)
	case "per-series-multi-alert":
		return setBool(&ov.PerSeries, value)
	case "notify-on-recovery":
		return setBool(&ov.NotifyOnRecovery, value)
	case "priority":
		if !priorityRe.MatchString(value) {
			return fmt.Errorf("%q is not a priority from 1 to 5", value)
		}
		n, _ := strconv.Atoi(value)
		ov.Priority = &n
		return nil
	case "dedup-fields":
		fields := splitList(value)
		if len(fields) == 0 {
			return fmt.Errorf("lists no fields")
		}
		ov.DedupFields = fields
		return nil
	}
	return fmt.Errorf("is not a known setting")
}

func setDuration(dst **time.Duration, value string, allowZero bool) error {
	if value == "" {
		return fmt.Errorf("is empty")
	}
	d, err := ParseDuration(value)
	if err != nil {
		return err
	}
	if d == 0 && !allowZero {
		return fmt.Errorf("must be greater than zero")
	}
	*dst = &d
	return nil
}

func setBool(dst **bool, value string) error {
	var b bool
	switch {
	case strings.EqualFold(value, "true"):
		b = true
	case strings.EqualFold(value, "false"):
	default:
		return fmt.Errorf("%q is not true or false", value)
	}
	*dst = &b
	return nil
}

func splitList(value string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Split(value, ",") {
		if f = strings.TrimSpace(f); f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// settingsKeys lists the settings annotations with openobserve.io/ keys first, so they win over a legacy repeat.
func settingsKeys(annotations map[string]string) []string {
	var keys []string
	for k := range annotations {
		if IsSettingsAnnotation(k) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		di := strings.HasPrefix(strings.ToLower(keys[i]), SettingsPrefix)
		dj := strings.HasPrefix(strings.ToLower(keys[j]), SettingsPrefix)
		if di != dj {
			return di
		}
		return keys[i] < keys[j]
	})
	return keys
}
