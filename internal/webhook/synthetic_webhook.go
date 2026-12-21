package webhook

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// syntheticVariableName is the server's rule for variable names.
var syntheticVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SyntheticValidator validates OpenObserveSynthetic resources
type SyntheticValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// Handle validates a Synthetic on create and spec update; deletion is handled by the controller's finalizer.
func (v *SyntheticValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if v.decoder == nil {
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("decoder not initialized"))
	}
	if req.Operation != "CREATE" && req.Operation != "UPDATE" {
		return admission.Allowed("")
	}
	syn := &o2operator.OpenObserveSynthetic{}
	if err := v.decoder.Decode(req, syn); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !syn.DeletionTimestamp.IsZero() {
		return admission.Allowed("")
	}
	if req.Operation == "UPDATE" {
		old := &o2operator.OpenObserveSynthetic{}
		if err := v.decoder.DecodeRaw(req.OldObject, old); err == nil && equality.Semantic.DeepEqual(old.Spec, syn.Spec) {
			return admission.Allowed("")
		}
	}
	if errs := syntheticSpecErrors(syn); len(errs) > 0 {
		return admission.Denied("Validation failed:\n" + strings.Join(errs, "\n"))
	}
	config, err := configref.Get(ctx, v.Client, syn.Spec.ConfigRef, syn.Namespace)
	if err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		return admission.Denied(fmt.Sprintf("OpenObserveConfig error: %v", err))
	}
	return admission.Allowed("")
}

// syntheticSpecErrors returns what OpenObserve refuses in a synthetic spec, plus credentials not taken from Secrets.
func syntheticSpecErrors(syn *o2operator.OpenObserveSynthetic) []string {
	s := syn.Spec
	var errs []string
	if strings.TrimSpace(s.Name) == "" || len(s.Name) > 256 {
		errs = append(errs, "spec.name: must be 1 to 256 characters")
	}
	for _, tag := range s.Tags {
		if tag == "" || len(tag) > 64 {
			errs = append(errs, "spec.tags: each tag must be 1 to 64 characters")
			break
		}
	}
	switch s.Type {
	case "http", "browser":
		if !strings.HasPrefix(s.Target, "http://") && !strings.HasPrefix(s.Target, "https://") {
			errs = append(errs, fmt.Sprintf("spec.target: a %s check targets an http:// or https:// URL", s.Type))
		}
	case "tcp", "tls", "ssh":
		if strings.Contains(s.Target, "://") {
			errs = append(errs, fmt.Sprintf("spec.target: a %s check targets host:port, not a URL", s.Type))
		}
	}
	if s.TzOffset < -720 || s.TzOffset > 840 {
		errs = append(errs, "spec.tzOffset: must be between -720 and 840 minutes")
	}
	errs = append(errs, syntheticScheduleErrors(s)...)
	errs = append(errs, syntheticCredentialErrors(s)...)
	return append(errs, placeholderErrors(openobserve.PlaceholderPaths(s))...)
}

// syntheticScheduleErrors checks the schedule, locations and retry settings.
func syntheticScheduleErrors(s o2operator.OpenObserveSyntheticSpec) []string {
	var errs []string
	f := s.Frequency
	if f.Type == "cron" {
		if strings.TrimSpace(f.Cron) == "" {
			errs = append(errs, "spec.frequency.cron: required when frequency.type is cron")
		}
	} else if s.Type == "browser" {
		secs := map[string]int64{"": 60, "seconds": 1, "minutes": 60, "hours": 3600, "days": 86400, "weeks": 604800, "months": 2592000}[f.Type]
		interval := f.Interval
		if interval == 0 {
			interval = 5
		}
		if interval*secs < 60 {
			errs = append(errs, "spec.frequency: a browser check runs at most once a minute")
		}
	}
	seen := map[string]bool{}
	for _, l := range s.Locations {
		if seen[l] {
			errs = append(errs, fmt.Sprintf("spec.locations: %q is listed twice", l))
		}
		seen[l] = true
	}
	maxRetries := int32(3)
	if s.Type == "browser" {
		// A browser run costs devices x attempts x journey; at three retries a long journey outlives the probe.
		maxRetries = 2
	}
	if s.Retries < 0 || s.Retries > maxRetries {
		errs = append(errs, fmt.Sprintf("spec.retries: must be 0 to %d for a %s check", maxRetries, s.Type))
	}
	if s.Type != "browser" && (s.SessionReplay || s.CollectRUMData) {
		errs = append(errs, "spec.sessionReplay and spec.collectRumData: only apply to browser checks")
	}
	for _, d := range s.Destinations {
		if strings.TrimSpace(d) == "" {
			errs = append(errs, "spec.destinations: an empty destination name is not allowed")
		}
	}
	return errs
}

// syntheticCredentialErrors checks auth, cookies and variables, which may carry credentials only through Secrets.
func syntheticCredentialErrors(s o2operator.OpenObserveSyntheticSpec) []string {
	var errs []string
	if a := s.Auth; a != nil {
		switch a.Type {
		case "basic", "bearer":
			if a.SecretRef == nil || a.SecretRef.Name == "" {
				errs = append(errs, fmt.Sprintf("spec.auth.secretRef: %s auth reads its credentials from a Secret in this namespace", a.Type))
			}
			if a.SecretName != "" {
				errs = append(errs, "spec.auth.secretName: only applies to auth type secret")
			}
		case "secret":
			if strings.TrimSpace(a.SecretName) == "" {
				errs = append(errs, "spec.auth.secretName: required for auth type secret")
			}
			if a.SecretRef != nil {
				errs = append(errs, "spec.auth.secretRef: does not apply to auth type secret")
			}
		}
	}
	seen := map[string]bool{}
	for i, v := range s.Variables {
		field := fmt.Sprintf("spec.variables[%d]", i)
		if !syntheticVariableName.MatchString(v.Name) {
			errs = append(errs, field+".name: must match [A-Za-z_][A-Za-z0-9_]*")
		}
		if strings.HasPrefix(strings.ToUpper(v.Name), "_AUTH_") {
			errs = append(errs, field+".name: the _AUTH_ prefix is reserved for credentials the probe injects")
		}
		if seen[v.Name] {
			errs = append(errs, field+".name: "+v.Name+" is defined twice")
		}
		seen[v.Name] = true
		if v.ValueFrom != nil && v.Value != "" {
			errs = append(errs, field+": set value or valueFrom, not both")
		}
		if v.Secure && v.ValueFrom == nil {
			errs = append(errs, field+": a secure variable takes its value from a Secret (valueFrom)")
		}
	}
	return errs
}

// InjectDecoder injects the decoder
func (v *SyntheticValidator) InjectDecoder(d admission.Decoder) error {
	v.decoder = d
	return nil
}
