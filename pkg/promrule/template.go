package promrule

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	actionRe       = regexp.MustCompile(`\{\{-?\s*(.*?)\s*-?\}\}`)
	labelDotRe     = regexp.MustCompile(`^(?:\$labels|\.Labels)\.([A-Za-z_][A-Za-z0-9_]*)$`)
	labelIndexRe   = regexp.MustCompile(`^index\s+(?:\$labels|\.Labels)\s+"([^"]+)"$`)
	externalDotRe  = regexp.MustCompile(`^(?:\$externalLabels|\.ExternalLabels)\.([A-Za-z_][A-Za-z0-9_]*)$`)
	valueRe        = regexp.MustCompile(`^(?:\$value|\.Value)$`)
	templateVarsRe = regexp.MustCompile(`^\$\w+\s*:=`)
)

// RewriteTemplate converts Prometheus Go-template annotations into
// OpenObserve {placeholder} syntax. Constructs that cannot be expressed are
// left as literal text and reported as warnings.
func RewriteTemplate(field, s string) (string, []string) {
	var warnings []string
	out := actionRe.ReplaceAllStringFunc(s, func(action string) string {
		inner := actionRe.FindStringSubmatch(action)[1]
		head, pipes := splitPipes(inner)
		placeholder, ok := placeholderFor(head)
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: template action %q has no OpenObserve equivalent and is sent as literal text", field, action))
			return action
		}
		if len(pipes) > 0 {
			warnings = append(warnings, fmt.Sprintf("%s: template pipe %q in %q is not supported by OpenObserve; the value is sent unformatted", field, strings.Join(pipes, " | "), action))
		}
		return placeholder
	})
	return out, warnings
}

func splitPipes(inner string) (string, []string) {
	parts := strings.Split(inner, "|")
	head := strings.TrimSpace(parts[0])
	var pipes []string
	for _, p := range parts[1:] {
		if t := strings.TrimSpace(p); t != "" {
			pipes = append(pipes, t)
		}
	}
	return head, pipes
}

func placeholderFor(head string) (string, bool) {
	if templateVarsRe.MatchString(head) {
		return "", false
	}
	if m := labelDotRe.FindStringSubmatch(head); m != nil {
		return labelPlaceholder(m[1]), true
	}
	if m := labelIndexRe.FindStringSubmatch(head); m != nil {
		return labelPlaceholder(m[1]), true
	}
	if m := externalDotRe.FindStringSubmatch(head); m != nil {
		return "{" + m[1] + "}", true
	}
	if valueRe.MatchString(head) {
		return "{value}", true
	}
	return "", false
}

func labelPlaceholder(name string) string {
	// Prometheus adds alertname to every alert; OpenObserve exposes it as its own variable.
	if name == "alertname" {
		return "{alert_name}"
	}
	return "{" + name + "}"
}
