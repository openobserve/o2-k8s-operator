package controller

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// headersFromRecheck is how soon after a successful reconcile a Destination with headersFrom rereads its Secrets.
const headersFromRecheck = 5 * time.Minute

// headersFromRetry is how long a Destination waits for a headersFrom Secret that cannot be used.
const headersFromRetry = 30 * time.Second

// requiredHeaders are the header each pipeline service requires and the prefix the webhook requires of its value.
var requiredHeaders = map[string]struct{ name, prefix string }{
	"splunk": {"Authorization", "Splunk "}, "dynatrace": {"Authorization", "Api-Token "}, "openobserve": {"Authorization", "Basic "},
	"datadog": {"DD-API-KEY", ""}, "newrelic": {"Api-Key", ""},
}

// resolvedHeaders are a Destination's headers with its headersFrom values read from their Secrets.
type resolvedHeaders struct {
	headers map[string]string
	sources secretSources
	// readAt is when the Secrets were read; the next read is due headersFromRecheck after it, not after the reconcile ends.
	readAt time.Time
}

// scrub is an OpenObserve error safe to store and log: its reply text is dropped, and, as a second layer, every resolved
// value is redacted from what is left; type checks still see the cause.
func (h *resolvedHeaders) scrub(err error) error {
	if h == nil || err == nil {
		return err
	}
	err = openobserve.DropReply(err)
	values := make([]string, 0, len(h.sources))
	for _, s := range h.sources {
		values = append(values, s.value)
	}
	if msg := err.Error(); openobserve.RedactValues(msg, values) != msg {
		return &redactedError{msg: openobserve.RedactValues(msg, values), cause: err}
	}
	return err
}

// quietFor drops the reply text of an OpenObserve error for a destination with headersFrom, on paths that run before or
// without its Secrets, such as delete; other destinations keep it, as on main.
func quietFor(destination *o2operator.OpenObserveDestination, err error) error {
	if len(destination.Spec.HeadersFrom) == 0 {
		return err
	}
	return openobserve.DropReply(err)
}

// outbound is destination with its resolved headers, the copy the client sends; destination itself, and its status, are untouched.
func (h *resolvedHeaders) outbound(destination *o2operator.OpenObserveDestination) *o2operator.OpenObserveDestination {
	if h == nil {
		return destination
	}
	out := destination.DeepCopy()
	out.Spec.Headers, out.Spec.HeadersFrom = h.headers, nil
	return out
}

// drifted reports whether the server's headers differ from the resolved ones; the server stores and returns them as sent.
func (h *resolvedHeaders) drifted(current *openobserve.Destination) bool {
	return current == nil || !maps.Equal(current.Headers, h.headers)
}

// resolveHeadersFrom reads each headersFrom value, uncached and by name, from a Secret labelled DestinationHeadersLabel in the
// destination's namespace; a refusal names the Secret, key and label, never a value.
func (r *DestinationReconciler) resolveHeadersFrom(ctx context.Context, destination *o2operator.OpenObserveDestination) (*resolvedHeaders, error) {
	if len(destination.Spec.HeadersFrom) == 0 {
		return nil, nil
	}
	out := &resolvedHeaders{headers: maps.Clone(destination.Spec.Headers), readAt: time.Now()}
	if out.headers == nil {
		out.headers = map[string]string{}
	}
	secrets := map[string]*corev1.Secret{}
	for i, h := range destination.Spec.HeadersFrom {
		field := fmt.Sprintf("spec.headersFrom[%d] (header %s)", i, h.Name)
		name, key := h.ValueFrom.Name, h.ValueFrom.Key
		sec, ok := secrets[name]
		if !ok {
			sec = &corev1.Secret{}
			if err := r.Get(ctx, types.NamespacedName{Namespace: destination.Namespace, Name: name}, sec); apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%s: Secret %s, key %q, does not exist; create it in namespace %s, labelled %s=true",
					field, name, key, destination.Namespace, o2operator.DestinationHeadersLabel)
			} else if err != nil {
				return nil, fmt.Errorf("%s: Secret %s, key %q, could not be read (%v); retried in %s", field, name, key, err, headersFromRetry)
			}
			secrets[name] = sec
		}
		if sec.Labels[o2operator.DestinationHeadersLabel] != "true" {
			return nil, fmt.Errorf("%s: Secret %s is not labelled %s=true; only a Secret labelled for destination headers is sent, so key %q is not",
				field, name, o2operator.DestinationHeadersLabel, key)
		}
		v, ok := sec.Data[key]
		if !ok {
			return nil, fmt.Errorf("%s: Secret %s has no key %q", field, name, key)
		}
		text, err := secretText(field, name, key, v)
		if err != nil {
			return nil, err
		}
		if problem := openobserve.HeaderValueProblem(v); problem != "" {
			return nil, fmt.Errorf("%s: key %q of Secret %s %s, so it is not sent", field, key, name, problem)
		}
		// A placeholder is left for unresolvedOutbound, which names it as one.
		req, ok := requiredHeaders[destination.Spec.DestinationTypeName]
		if ok && strings.EqualFold(h.Name, req.name) && !openobserve.IsSecretPlaceholder(text) {
			typeName := destination.Spec.DestinationTypeName
			switch {
			case !strings.HasPrefix(text, req.prefix):
				return nil, fmt.Errorf("%s: key %q of Secret %s must start with %q for a %s destination, so it is not sent", field, key, name, req.prefix, typeName)
			case strings.TrimSpace(text[len(req.prefix):]) == "" && req.prefix != "":
				return nil, fmt.Errorf("%s: key %q of Secret %s must hold a credential after %q for a %s destination, so it is not sent",
					field, key, name, req.prefix, typeName)
			case strings.TrimSpace(text) == "":
				return nil, fmt.Errorf("%s: key %q of Secret %s must hold a credential, not only spaces, for a %s destination, so it is not sent",
					field, key, name, typeName)
			}
		}
		out.headers[h.Name] = text
		out.sources.add(field, name, key, text)
	}
	return out, nil
}

// headersFromResult requeues a Destination with headersFrom within headersFromRecheck of its Secret read, and no later
// than its next drift resync, each spread by up to a tenth so destinations do not all recheck at once.
func headersFromResult(h *resolvedHeaders, interval time.Duration, lastSync *metav1.Time) ctrl.Result {
	res := resyncResult(interval)
	if h == nil {
		return res
	}
	next := headersFromRecheck - spread(headersFromRecheck) - time.Since(h.readAt)
	switch {
	case interval > 0 && lastSync != nil:
		next = min(next, time.Until(lastSync.Add(interval))+spread(interval))
	case interval > 0:
		next = min(next, res.RequeueAfter)
	}
	return ctrl.Result{RequeueAfter: max(next, time.Second)}
}

// spread is a random delay of up to a tenth of d.
func spread(d time.Duration) time.Duration {
	return time.Duration(rand.Int64N(int64(d)/10 + 1))
}
