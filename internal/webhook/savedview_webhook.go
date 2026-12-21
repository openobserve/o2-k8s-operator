package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// SavedViewValidator validates OpenObserveSavedView resources
type SavedViewValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates a SavedView on create and spec update; deletion is handled by the controller's finalizer.
func (v *SavedViewValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	view := &o2operator.OpenObserveSavedView{}
	if err := v.decoder.Decode(req, view); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !view.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	if req.Operation == "UPDATE" {
		old := &o2operator.OpenObserveSavedView{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil && equality.Semantic.DeepEqual(old.Spec, view.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := savedViewSpecErrors(view); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, view.Spec.ConfigRef, view.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	return admission.Allowed("")
}

// savedViewSpecErrors returns what OpenObserve or the operator refuses in a saved view spec.
func savedViewSpecErrors(view *o2operator.OpenObserveSavedView) []string {
	var errs []string
	s := view.Spec
	if strings.TrimSpace(s.Name) == "" {
		errs = append(errs, "spec.name: a saved view needs a name")
	}
	var data interface{}
	if len(s.Data.Raw) == 0 || json.Unmarshal(s.Data.Raw, &data) != nil {
		errs = append(errs, "spec.data: the view's content must be a JSON document; copy it from a view saved in the UI")
	} else if _, ok := data.(map[string]interface{}); !ok {
		errs = append(errs, "spec.data: the view's content must be a JSON object")
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *SavedViewValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
