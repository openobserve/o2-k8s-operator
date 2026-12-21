package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// CompositeAlertValidator validates OpenObserveCompositeAlert resources
type CompositeAlertValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates a CompositeAlert on create and spec update; deletion is handled by the controller's finalizer.
func (v *CompositeAlertValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	ca := &o2operator.OpenObserveCompositeAlert{}
	if err := v.decoder.Decode(req, ca); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !ca.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	if req.Operation == "UPDATE" {
		old := &o2operator.OpenObserveCompositeAlert{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil && equality.Semantic.DeepEqual(old.Spec, ca.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := compositeAlertSpecErrors(ca); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, ca.Spec.ConfigRef, ca.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if msg, warning := v.serverCheck(ctx, ca, config); msg != "" {
		return admission.Denied(msg)
	} else if warning != "" {
		return admission.Allowed("").WithWarnings(warning)
	}
	return admission.Allowed("")
}

// serverCheck returns the server's refusal of the expression as msg, or why it could not be checked as warning.
func (v *CompositeAlertValidator) serverCheck(ctx context.Context, ca *o2operator.OpenObserveCompositeAlert, config *o2operator.OpenObserveConfig) (string, string) {
	ids := map[string]string{}
	for _, child := range ca.Spec.Children {
		id := child.AlertID
		if child.AlertRef != "" {
			alert := &o2operator.OpenObserveAlert{}
			if err := v.Client.Get(ctx, types.NamespacedName{Namespace: ca.Namespace, Name: child.AlertRef}, alert); err != nil || alert.Status.OpenObserveID == "" {
				return "", fmt.Sprintf("Alert %s is not synced yet; the expression is checked by OpenObserve when the controller syncs", child.AlertRef)
			}
			id = alert.Status.OpenObserveID
		}
		ids[child.Key()] = id
	}
	expr, err := openobserve.ResolveCompositeExpression(ca.Spec.Expression, ids)
	if err != nil {
		return "spec.expression: " + err.Error(), ""
	}
	o2, err := configref.NewClient(ctx, v.Client, config)
	if err != nil {
		return "", "the expression was not checked by OpenObserve: " + err.Error()
	}
	org := ca.Spec.Org
	if org == "" {
		org = config.Spec.Organization
	}
	if org, err = o2.ResolveOrgIdentifier(ctx, org); err != nil {
		return "", "the expression was not checked by OpenObserve: " + err.Error()
	}
	warning, policy := true, ca.Spec.StaleChildPolicy
	if ca.Spec.WarningCountsAsFiring != nil {
		warning = *ca.Spec.WarningCountsAsFiring
	}
	if policy == "" {
		policy = "use_last_state"
	}
	cond, _ := json.Marshal(openobserve.CompositeCondition{Expression: expr, WarningCountsAsFiring: warning, StaleChildPolicy: policy})
	res, err := o2.ValidateCompositeCondition(ctx, org, cond, ca.Status.AlertID)
	switch {
	case err != nil && refusedByServer(err):
		msg := "OpenObserve refused the composite expression: " + err.Error()
		if hint := openobserve.CompositeErrorHint(err); hint != "" {
			msg += " (" + hint + ")"
		}
		return msg, ""
	case err != nil:
		return "", "the expression was not checked by OpenObserve: " + err.Error()
	case !res.Valid:
		var codes []string
		for _, w := range res.Warnings {
			codes = append(codes, w.Code+" ("+w.AlertID+")")
		}
		return "OpenObserve refused the composite expression: " + strings.Join(codes, ", "), ""
	}
	return "", ""
}

// refusedByServer reports an answer that is about the request itself rather than the server's availability.
func refusedByServer(err error) bool {
	msg := err.Error()
	for _, code := range []string{"(status 400)", "(status 403)", "(status 409)", "(status 422)"} {
		if strings.Contains(msg, code) {
			return true
		}
	}
	return false
}

// compositeAlertSpecErrors returns what OpenObserve or the operator refuses in a composite alert spec.
func compositeAlertSpecErrors(ca *o2operator.OpenObserveCompositeAlert) []string {
	var errs []string
	s := ca.Spec
	if strings.TrimSpace(s.Name) == "" {
		errs = append(errs, "spec.name: a composite alert needs a name")
	}
	keys := map[string]bool{}
	for i, child := range s.Children {
		if (child.AlertRef == "") == (child.AlertID == "") {
			errs = append(errs, fmt.Sprintf("spec.children[%d]: set exactly one of alertRef (an Alert resource in this namespace) and alertId", i))
			continue
		}
		if keys[child.Key()] {
			errs = append(errs, fmt.Sprintf("spec.children[%d]: the key %q is used by another child; give one of them a name", i, child.Key()))
		}
		keys[child.Key()] = true
	}
	if len(s.Children) < openobserve.CompositeMinChildren || len(s.Children) > openobserve.CompositeMaxChildren {
		errs = append(errs, fmt.Sprintf("spec.children: a composite needs %d to %d children", openobserve.CompositeMinChildren, openobserve.CompositeMaxChildren))
	}
	ops, err := openobserve.CompositeOperands(s.Expression)
	if err != nil {
		return append(errs, "spec.expression: "+err.Error())
	}
	used := map[string]bool{}
	for _, op := range ops {
		used[op] = true
		if !keys[op] {
			errs = append(errs, fmt.Sprintf("spec.expression: {%s} is not a child; children are keyed by name, else alertRef, else alertId", op))
		}
	}
	for _, child := range s.Children {
		if k := child.Key(); k != "" && !used[k] {
			errs = append(errs, fmt.Sprintf("spec.children: %q is not used in the expression", k))
		}
	}
	if s.Priority != nil && (*s.Priority < 1 || *s.Priority > 5) {
		errs = append(errs, "spec.priority: must be between 1 and 5")
	}
	if s.Silence < 0 || s.PendingPeriodSec < 0 {
		errs = append(errs, "spec.silence and spec.pendingPeriodSec: must not be negative")
	}
	for _, d := range s.Destinations {
		if strings.TrimSpace(d) == "" {
			errs = append(errs, "spec.destinations: an empty destination name is not allowed")
		}
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *CompositeAlertValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
