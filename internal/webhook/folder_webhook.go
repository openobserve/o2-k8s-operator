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

// FolderValidator validates OpenObserveFolder resources
type FolderValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates a Folder on create and spec update; deletion is guarded by the controller's finalizer.
func (v *FolderValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	folder := &o2operator.OpenObserveFolder{}
	if err := v.decoder.Decode(req, folder); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !folder.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	if req.Operation == "UPDATE" {
		old := &o2operator.OpenObserveFolder{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil && equality.Semantic.DeepEqual(old.Spec, folder.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := folderSpecErrors(folder); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, folder.Spec.ConfigRef, folder.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	return admission.Allowed("")
}

// folderSpecErrors returns what OpenObserve or the operator refuses in a folder spec.
func folderSpecErrors(folder *o2operator.OpenObserveFolder) []string {
	var errs []string
	s := folder.Spec
	switch {
	case strings.TrimSpace(s.Name) == "":
		errs = append(errs, "spec.name: a folder needs a name")
	case s.Name != strings.TrimSpace(s.Name):
		errs = append(errs, fmt.Sprintf("spec.name: %q has leading or trailing whitespace", s.Name))
	case strings.EqualFold(s.Name, "default"):
		// The built-in default folder holds every unfiled object, so the operator must never own or delete it.
		errs = append(errs, "spec.name: default is the built-in folder and cannot be managed by a Folder resource")
	}
	if s.Icon != nil && *s.Icon != strings.TrimSpace(*s.Icon) {
		errs = append(errs, fmt.Sprintf("spec.icon: %q has leading or trailing whitespace; use \"\" to remove the icon", *s.Icon))
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *FolderValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
