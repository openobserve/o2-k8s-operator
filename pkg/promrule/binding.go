package promrule

import (
	"fmt"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// OptionsFromBinding converts a PrometheusRuleBinding spec into translation options.
func OptionsFromBinding(spec *o2operator.PrometheusRuleBindingSpec) (Options, error) {
	d := spec.Defaults
	opts := Options{
		Destinations:     spec.Destinations,
		Template:         spec.Template,
		Tags:             spec.Tags,
		Enabled:          d.Enabled == nil || *d.Enabled,
		PerSeries:        d.PerSeries == nil || *d.PerSeries,
		NotifyOnRecovery: d.NotifyOnRecovery != nil && *d.NotifyOnRecovery,
		SeverityLabel:    d.SeverityLabel,
		SeverityPriority: d.SeverityPriority,
		TagLabels:        d.TagLabels,
	}
	switch spec.RuleAnnotations {
	case "", "Use":
	case "Ignore":
		opts.IgnoreRuleSettings = true
	default:
		return opts, fmt.Errorf("ruleAnnotations: %q is not Use or Ignore", spec.RuleAnnotations)
	}
	var err error
	if opts.Period, err = ParseDuration(d.Period); err != nil {
		return opts, fmt.Errorf("defaults.period: %w", err)
	}
	if opts.Frequency, err = ParseDuration(d.Frequency); err != nil {
		return opts, fmt.Errorf("defaults.frequency: %w", err)
	}
	if opts.Silence, err = ParseDuration(d.Silence); err != nil {
		return opts, fmt.Errorf("defaults.silence: %w", err)
	}
	for _, o := range spec.Overrides {
		ov, err := overrideOptions(o)
		if err != nil {
			return opts, fmt.Errorf("overrides[%s]: %w", o.Alert, err)
		}
		opts.Overrides = append(opts.Overrides, ov)
	}
	return opts, nil
}

func overrideOptions(o o2operator.PrometheusRuleOverride) (Override, error) {
	ov := Override{
		Alert:            o.Alert,
		Template:         o.Template,
		Destinations:     o.Destinations,
		Priority:         o.Priority,
		Enabled:          o.Enabled,
		DedupFields:      o.DedupFields,
		PerSeries:        o.PerSeries,
		NotifyOnRecovery: o.NotifyOnRecovery,
	}
	if o.Silence != "" {
		v, err := ParseDuration(o.Silence)
		if err != nil {
			return ov, fmt.Errorf("silence: %w", err)
		}
		ov.Silence = &v
	}
	if o.Period != "" {
		v, err := ParseDuration(o.Period)
		if err != nil {
			return ov, fmt.Errorf("period: %w", err)
		}
		ov.Period = &v
	}
	if o.Frequency != "" {
		v, err := ParseDuration(o.Frequency)
		if err != nil {
			return ov, fmt.Errorf("frequency: %w", err)
		}
		// Zero means unset, as for defaults.frequency.
		if v > 0 {
			ov.Frequency = &v
		}
	}
	return ov, nil
}
