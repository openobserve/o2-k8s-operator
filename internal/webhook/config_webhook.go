package webhook

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
)

// ConfigValidator validates OpenObserveConfig resources
type ConfigValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// SetupWebhookWithManager sets up the webhook with the controller manager
func (v *ConfigValidator) SetupWebhookWithManager(mgr ctrl.Manager) error {
	v.decoder = admission.NewDecoder(mgr.GetScheme())
	return ctrl.NewWebhookManagedBy(mgr, &v1.OpenObserveConfig{}).
		WithValidator(v).
		Complete()
}

// ValidateCreate validates an OpenObserveConfig on creation
func (v *ConfigValidator) ValidateCreate(ctx context.Context, config *v1.OpenObserveConfig) (warnings admission.Warnings, err error) {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	ctrl.Log.WithName("webhook").WithName("config").Info("Validating create", "name", config.Name)

	errs := v.performValidation(ctx, config)
	if len(errs) > 0 {
		return nil, fmt.Errorf("validation failed: %s", strings.Join(errs, "; "))
	}
	return nil, nil
}

// ValidateUpdate validates an OpenObserveConfig on update
func (v *ConfigValidator) ValidateUpdate(ctx context.Context, _, config *v1.OpenObserveConfig) (warnings admission.Warnings, err error) {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	ctrl.Log.WithName("webhook").WithName("config").Info("Validating update", "name", config.Name)

	errs := v.performValidation(ctx, config)
	if len(errs) > 0 {
		return nil, fmt.Errorf("validation failed: %s", strings.Join(errs, "; "))
	}
	return nil, nil
}

// ValidateDelete validates an OpenObserveConfig on deletion
func (v *ConfigValidator) ValidateDelete(ctx context.Context, config *v1.OpenObserveConfig) (warnings admission.Warnings, err error) {
	ctx, cancel := context.WithTimeout(ctx, admissionBudget)
	defer cancel()
	if config == nil {
		return nil, nil
	}
	ctrl.Log.WithName("webhook").WithName("config").Info("Validating delete", "name", config.Name)

	// Check if any alerts or pipelines reference this config
	errs := v.checkDependencies(ctx, config)
	if len(errs) > 0 {
		return nil, fmt.Errorf("deletion blocked: %s", strings.Join(errs, "; "))
	}
	return nil, nil
}

// performValidation checks a Config without contacting its endpoint; the controller tests the connection
func (v *ConfigValidator) performValidation(ctx context.Context, config *v1.OpenObserveConfig) []string {
	var errs []string

	if config.Spec.Endpoint == "" {
		errs = append(errs, "endpoint cannot be empty")
	} else if err := configref.PolicyFromEnv().Check(config.Spec.Endpoint, configref.TLSVerify(config)); err != nil {
		errs = append(errs, err.Error())
	}

	if config.Spec.Organization == "" {
		errs = append(errs, "organization cannot be empty")
	}

	if key := config.Spec.CredentialsSecretRef.Key; key != "" && key != "token" && key != "username" && key != "password" {
		errs = append(errs, fmt.Sprintf("credentialsSecretRef.key must be one of: token, username, password (got: %s)", key))
	}

	for _, ns := range config.Spec.AllowedNamespaces {
		if ns != "*" && len(validation.IsDNS1123Label(ns)) > 0 {
			errs = append(errs, fmt.Sprintf("allowedNamespaces entry %q is not a namespace name or \"*\"", ns))
		}
	}

	// The Secrets are read only to check they exist and hold the keys; nothing is sent anywhere.
	if config.Spec.CredentialsSecretRef.Name == "" {
		errs = append(errs, "credentialsSecretRef.name cannot be empty")
	} else if _, err := configref.ReadCredentials(ctx, v.Client, config); err != nil {
		errs = append(errs, err.Error())
	}

	return errs
}

// checkDependencies checks if any resources depend on this config
func (v *ConfigValidator) checkDependencies(ctx context.Context, config *v1.OpenObserveConfig) []string {
	var errs []string

	// references reports whether a resource in namespace ns with this configRef points at config.
	// An empty configRef namespace means the resource's own namespace.
	references := func(ref v1.ConfigReference, ns string, deleting bool) bool {
		if deleting {
			return false // already being deleted, e.g. kubectl delete -f dir/ or namespace teardown
		}
		if ref.Namespace != "" {
			ns = ref.Namespace
		}
		return ref.Name == config.Name && ns == config.Namespace
	}

	// Check for alerts referencing this config
	alertList := &v1.OpenObserveAlertList{}
	if err := v.Client.List(ctx, alertList); err == nil {
		for _, alert := range alertList.Items {
			if references(alert.Spec.ConfigRef, alert.Namespace, alert.DeletionTimestamp != nil) {
				errs = append(errs, fmt.Sprintf("config is referenced by alert %s/%s", alert.Namespace, alert.Name))
			}
		}
	}

	// Check for pipelines referencing this config
	pipelineList := &v1.OpenObservePipelineList{}
	if err := v.Client.List(ctx, pipelineList); err == nil {
		for _, pipeline := range pipelineList.Items {
			if references(pipeline.Spec.ConfigRef, pipeline.Namespace, pipeline.DeletionTimestamp != nil) {
				errs = append(errs, fmt.Sprintf("config is referenced by pipeline %s/%s", pipeline.Namespace, pipeline.Name))
			}
		}
	}

	return errs
}

var _ admission.Validator[*v1.OpenObserveConfig] = &ConfigValidator{}
