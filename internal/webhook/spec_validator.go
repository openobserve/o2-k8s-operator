package webhook

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// SpecValidator validates a kind whose checks need only its spec and its Config: the Enterprise kinds.
type SpecValidator struct {
	Client  client.Client
	decoder admission.Decoder
	// newObject returns an empty object of the kind.
	newObject func() client.Object
	// parts returns the object's spec, for the unchanged-spec shortcut, and its Config reference.
	parts func(client.Object) (interface{}, o2operator.ConfigReference)
	// specErrors returns what OpenObserve or the operator refuses in the spec.
	specErrors func(client.Object) []string
	// changeErrors, when set, returns the changes from old the server cannot apply.
	changeErrors func(old, obj client.Object) []string
}

// Handle validates an object on create and spec update; deletion is handled by the controller's finalizer.
func (v *SpecValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	obj := v.newObject()
	if err := v.decoder.Decode(req, obj); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		return admission.Allowed("")
	}
	spec, ref := v.parts(obj)
	errs := v.specErrors(obj)
	if req.Operation == "UPDATE" {
		old := v.newObject()
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil {
			if oldSpec, _ := v.parts(old); equality.Semantic.DeepEqual(oldSpec, spec) {
				return admission.Allowed("")
			}
			if v.changeErrors != nil {
				errs = append(errs, v.changeErrors(old, obj)...)
			}
		}
	}
	if len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, ref, obj.GetNamespace())
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	return admission.Allowed("")
}

// InjectDecoder injects the decoder
func (v *SpecValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}

// NewAnomalyAlertValidator validates OpenObserveAnomalyAlert resources.
func NewAnomalyAlertValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveAnomalyAlert{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			a := o.(*o2operator.OpenObserveAnomalyAlert)
			return a.Spec, a.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return anomalyAlertSpecErrors(&o.(*o2operator.OpenObserveAnomalyAlert).Spec)
		},
	}
}

// NewDowntimeValidator validates OpenObserveDowntime resources.
func NewDowntimeValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveDowntime{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			d := o.(*o2operator.OpenObserveDowntime)
			return d.Spec, d.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string { return downtimeSpecErrors(&o.(*o2operator.OpenObserveDowntime).Spec) },
	}
}

// NewRegexPatternValidator validates OpenObserveRegexPattern resources.
func NewRegexPatternValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveRegexPattern{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			p := o.(*o2operator.OpenObserveRegexPattern)
			return p.Spec, p.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return regexPatternSpecErrors(&o.(*o2operator.OpenObserveRegexPattern).Spec)
		},
		changeErrors: func(old, o client.Object) []string {
			if old.(*o2operator.OpenObserveRegexPattern).Spec.Description != o.(*o2operator.OpenObserveRegexPattern).Spec.Description {
				return []string{"spec.description: OpenObserve cannot change a pattern's description; create a new RegexPattern"}
			}
			return nil
		},
	}
}

// NewStreamPatternAssociationValidator validates OpenObserveStreamPatternAssociation resources.
func NewStreamPatternAssociationValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveStreamPatternAssociation{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			a := o.(*o2operator.OpenObserveStreamPatternAssociation)
			return a.Spec, a.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return patternAssociationSpecErrors(&o.(*o2operator.OpenObserveStreamPatternAssociation).Spec)
		},
	}
}

// NewOncallTeamValidator validates OpenObserveOncallTeam resources.
func NewOncallTeamValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveOncallTeam{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			t := o.(*o2operator.OpenObserveOncallTeam)
			return t.Spec, t.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return oncallTeamSpecErrors(&o.(*o2operator.OpenObserveOncallTeam).Spec)
		},
	}
}

// NewOncallOwnershipRuleValidator validates OpenObserveOncallOwnershipRule resources.
func NewOncallOwnershipRuleValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveOncallOwnershipRule{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			r := o.(*o2operator.OpenObserveOncallOwnershipRule)
			return r.Spec, r.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return ownershipRuleSpecErrors(&o.(*o2operator.OpenObserveOncallOwnershipRule).Spec)
		},
	}
}

// NewIncidentIntegrationValidator validates OpenObserveIncidentIntegration resources.
func NewIncidentIntegrationValidator(c client.Client) *SpecValidator {
	return &SpecValidator{Client: c,
		newObject: func() client.Object { return &o2operator.OpenObserveIncidentIntegration{} },
		parts: func(o client.Object) (interface{}, o2operator.ConfigReference) {
			i := o.(*o2operator.OpenObserveIncidentIntegration)
			return i.Spec, i.Spec.ConfigRef
		},
		specErrors: func(o client.Object) []string {
			return incidentIntegrationSpecErrors(&o.(*o2operator.OpenObserveIncidentIntegration).Spec)
		},
		changeErrors: func(old, o client.Object) []string {
			if !equality.Semantic.DeepEqual(old.(*o2operator.OpenObserveIncidentIntegration).Spec.Config, o.(*o2operator.OpenObserveIncidentIntegration).Spec.Config) {
				return []string{"spec.config: OpenObserve cannot change an integration's config; create a new IncidentIntegration"}
			}
			return nil
		},
	}
}
