package controller

import (
	"fmt"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// secretSource is one Secret key whose value a reconcile placed into an outbound request.
type secretSource struct{ field, secret, key, value string }

// secretSources records the Secret values an outbound request carries, so a refusal can name where each came from.
type secretSources []secretSource

// add records that field took its value from key of Secret secret.
func (s *secretSources) add(field, secret, key, value string) {
	*s = append(*s, secretSource{field: field, secret: secret, key: key, value: value})
}

// unresolvedOutbound refuses a fully resolved request that still holds an export placeholder; it names fields and Secret keys, never values.
func unresolvedOutbound(body interface{}, sources secretSources) *blocked {
	var named []string
	seen := map[string]bool{}
	for _, s := range sources {
		at := fmt.Sprintf("%s (Secret %s, key %s)", s.field, s.secret, s.key)
		if openobserve.IsSecretPlaceholder(s.value) && !seen[at] {
			seen[at] = true
			named = append(named, at)
		}
	}
	if len(named) == 0 {
		for _, p := range openobserve.PlaceholderPaths(body) {
			named = append(named, "request field "+strings.TrimPrefix(strings.TrimPrefix(p, "spec"), "."))
		}
	}
	if len(named) == 0 {
		return nil
	}
	return &blocked{o2operator.ReasonUnresolvedCredentials, fmt.Sprintf("%s still holds %s from o2 export: put the real credential in the Secret; "+
		"nothing is sent to OpenObserve until then", strings.Join(named, ", "), openobserve.SecretPlaceholder)}
}

// credentialsReason is UnresolvedCredentials when a Config's credentials Secret holds an export placeholder, else fallback.
func credentialsReason(err error, fallback string) string {
	if configref.IsUnresolvedCredentials(err) {
		return o2operator.ReasonUnresolvedCredentials
	}
	return fallback
}
