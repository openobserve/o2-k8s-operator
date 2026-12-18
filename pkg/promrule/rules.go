// Package promrule translates Prometheus alerting rules into OpenObserve alert
// payloads. It is shared by the PrometheusRuleBinding controller and the CLI so
// a dry run and the controller can never disagree.
package promrule

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// RuleGroup is one entry of a PrometheusRule's spec.groups.
type RuleGroup struct {
	Name                    string `json:"name" yaml:"name"`
	Interval                string `json:"interval,omitempty" yaml:"interval,omitempty"`
	QueryOffset             string `json:"query_offset,omitempty" yaml:"query_offset,omitempty"`
	Limit                   *int   `json:"limit,omitempty" yaml:"limit,omitempty"`
	PartialResponseStrategy string `json:"partial_response_strategy,omitempty" yaml:"partial_response_strategy,omitempty"`
	Rules                   []Rule `json:"rules" yaml:"rules"`
}

// Rule is one alerting or recording rule.
type Rule struct {
	Alert         string            `json:"alert,omitempty" yaml:"alert,omitempty"`
	Record        string            `json:"record,omitempty" yaml:"record,omitempty"`
	Expr          Expr              `json:"expr" yaml:"expr"`
	For           string            `json:"for,omitempty" yaml:"for,omitempty"`
	KeepFiringFor string            `json:"keep_firing_for,omitempty" yaml:"keep_firing_for,omitempty"`
	Labels        map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty" yaml:"annotations,omitempty"`
}

// Expr is a PromQL expression; prometheus-operator types it as int-or-string.
type Expr string

// Source identifies the object a set of groups came from.
type Source struct {
	Namespace string
	Name      string
}

// String renders the source as namespace/name.
func (s Source) String() string {
	if s.Namespace == "" {
		return s.Name
	}
	return s.Namespace + "/" + s.Name
}

// UnmarshalJSON accepts both a JSON string and a JSON number.
func (e *Expr) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*e = Expr(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("expr must be a string or a number: %w", err)
	}
	*e = Expr(n.String())
	return nil
}

// UnmarshalYAML accepts any scalar.
func (e *Expr) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("expr must be a scalar at line %d", node.Line)
	}
	*e = Expr(node.Value)
	return nil
}

// String returns the expression text.
func (e Expr) String() string {
	return string(e)
}

// GroupsFromUnstructured reads spec.groups from a PrometheusRule object.
func GroupsFromUnstructured(obj *unstructured.Unstructured) ([]RuleGroup, error) {
	raw, found, err := unstructured.NestedSlice(obj.Object, "spec", "groups")
	if err != nil {
		return nil, fmt.Errorf("spec.groups: %w", err)
	}
	if !found {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("spec.groups: %w", err)
	}
	var groups []RuleGroup
	if err := json.Unmarshal(b, &groups); err != nil {
		return nil, fmt.Errorf("spec.groups: %w", err)
	}
	return groups, nil
}

// ParseRuleDocuments reads PrometheusRule objects or plain Prometheus rule files
// from a multi-document YAML stream. Plain files get the given fallback source.
func ParseRuleDocuments(data []byte, fallback Source) (map[Source][]RuleGroup, []Source, error) {
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	out := map[Source][]RuleGroup{}
	var order []Source
	for i := 0; ; i++ {
		var doc struct {
			Kind     string `yaml:"kind"`
			Metadata struct {
				Name      string `yaml:"name"`
				Namespace string `yaml:"namespace"`
			} `yaml:"metadata"`
			Spec struct {
				Groups []RuleGroup `yaml:"groups"`
			} `yaml:"spec"`
			Groups []RuleGroup `yaml:"groups"`
		}
		err := dec.Decode(&doc)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, nil, fmt.Errorf("document %d: %w", i+1, err)
		}
		src := fallback
		groups := doc.Groups
		if doc.Kind == "PrometheusRule" {
			src = Source{Namespace: doc.Metadata.Namespace, Name: doc.Metadata.Name}
			groups = doc.Spec.Groups
		}
		if len(groups) == 0 {
			continue
		}
		if _, seen := out[src]; !seen {
			order = append(order, src)
		}
		out[src] = append(out[src], groups...)
	}
	return out, order, nil
}
