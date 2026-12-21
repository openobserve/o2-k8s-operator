package promrule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"unicode"
)

// FireForEverySeries is the condition value every finite sample satisfies, so a
// per-series PromQL alert fires for each series the expression returns, which
// is how Prometheus evaluates an alerting rule.
const FireForEverySeries = -math.MaxFloat64

// Ownership tag prefixes. Every alert the operator manages carries all five.
const (
	TagManagedBy     = "managed-by:o2-operator"
	TagBindingPrefix = "o2-binding:"
	TagRulePrefix    = "o2-rule:"
	TagHashPrefix    = "o2-hash:"
	// TagNamePrefix pins the alert's name: a UI clone copies every tag but gets a new name, so it stops matching.
	TagNamePrefix = "o2-name:"
	// MaxTags is the server's per-alert tag cap.
	MaxTags = 64
	// MaxTagLength is the server's per-tag character cap.
	MaxTagLength = 200
)

// AlertPayload is the OpenObserve v2 alert body this package produces.
type AlertPayload struct {
	Name              string            `json:"name"`
	StreamType        string            `json:"stream_type"`
	StreamName        string            `json:"stream_name"`
	IsRealTime        bool              `json:"is_real_time"`
	Enabled           bool              `json:"enabled"`
	Description       string            `json:"description"`
	RowTemplate       string            `json:"row_template,omitempty"`
	QueryCondition    QueryCondition    `json:"query_condition"`
	TriggerCondition  TriggerCondition  `json:"trigger_condition"`
	Destinations      []string          `json:"destinations"`
	Template          string            `json:"template,omitempty"`
	ContextAttributes map[string]string `json:"context_attributes,omitempty"`
	PendingPeriodSec  int64             `json:"pending_period_sec"`
	KeepFiringFor     int64             `json:"keep_firing_for,omitempty"`
	NotifyOnRecovery  bool              `json:"notify_on_recovery,omitempty"`
	RunbookURL        string            `json:"runbook_url,omitempty"`
	Priority          *int              `json:"priority,omitempty"`
	Tags              []string          `json:"tags,omitempty"`
	Deduplication     *Deduplication    `json:"deduplication,omitempty"`
}

// QueryCondition is the PromQL query part of an alert.
type QueryCondition struct {
	Type            string     `json:"type"`
	PromQL          string     `json:"promql"`
	PromQLCondition *Condition `json:"promql_condition,omitempty"`
	MultiAlert      bool       `json:"promql_multi_alert"`
}

// Condition is a single value comparison.
type Condition struct {
	Column     string  `json:"column"`
	Operator   string  `json:"operator"`
	Value      float64 `json:"value"`
	IgnoreCase bool    `json:"ignore_case"`
}

// TriggerCondition is the schedule and gate of an alert. Durations are in minutes.
type TriggerCondition struct {
	Period        int64  `json:"period"`
	Operator      string `json:"operator"`
	Threshold     int64  `json:"threshold"`
	Frequency     int64  `json:"frequency"`
	FrequencyType string `json:"frequency_type"`
	Silence       int64  `json:"silence"`
	Cron          string `json:"cron"`
	AlignTime     bool   `json:"align_time"`
}

// Deduplication is the alert's notification fingerprinting.
type Deduplication struct {
	Enabled           bool     `json:"enabled"`
	FingerprintFields []string `json:"fingerprint_fields,omitempty"`
}

// ContentHash fingerprints everything the operator controls except the default
// enabled state and the ownership tags, so an unchanged rule needs no API call.
func (p AlertPayload) ContentHash(enabledOverride *bool) string {
	p.Enabled = false
	p.Tags = stripOwnershipTags(p.Tags)
	b, _ := json.Marshal(struct {
		Payload         AlertPayload `json:"payload"`
		EnabledOverride *bool        `json:"enabled_override,omitempty"`
	}{p, enabledOverride})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// OwnershipTags returns the five tags that identify an operator-managed alert.
func OwnershipTags(bindingID, ruleKey, hash, name string) []string {
	return []string{
		TagManagedBy,
		TagBindingPrefix + bindingID,
		TagRulePrefix + ruleKey,
		TagHashPrefix + hash,
		TagNamePrefix + NameTag(name),
	}
}

// NameTag is the short fingerprint of an alert name carried in the o2-name tag.
func NameTag(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])[:12]
}

// IsManagedCopy reports whether a listed alert still has the name its tags were written for.
func IsManagedCopy(name string, tags []string) bool {
	return TagValue(tags, TagNamePrefix) == NameTag(name)
}

// ValidTag reports whether a normalised tag satisfies the server's grammar.
func ValidTag(tag string) bool {
	if tag == "" || len([]rune(tag)) > MaxTagLength {
		return false
	}
	first := []rune(tag)[0]
	return unicode.IsLetter(first) && !unsafeTagRe.MatchString(tag)
}

// NormalizeTag rewrites a tag into the form the server stores: lowercased,
// with every character outside its grammar replaced by "_".
func NormalizeTag(tag string) string {
	return unsafeTagRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(tag)), "_")
}

// TagValue returns the value of the first tag with the given prefix.
func TagValue(tags []string, prefix string) string {
	for _, t := range tags {
		if len(t) > len(prefix) && t[:len(prefix)] == prefix {
			return t[len(prefix):]
		}
	}
	return ""
}

// HasTag reports whether tags contains tag exactly.
func HasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if t == tag {
			return true
		}
	}
	return false
}

func stripOwnershipTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		if t == TagManagedBy || TagValue([]string{t}, TagBindingPrefix) != "" || TagValue([]string{t}, TagRulePrefix) != "" ||
			TagValue([]string{t}, TagHashPrefix) != "" || TagValue([]string{t}, TagNamePrefix) != "" {
			continue
		}
		out = append(out, t)
	}
	return out
}
