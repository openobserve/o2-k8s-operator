package controller

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/internal/configref"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// errConfigNotReady marks a Config whose current generation is not validated yet.
var errConfigNotReady = errors.New("is not ready")

// checkConfigReady returns an error unless the Config's current generation has been validated (Ready=True)
func checkConfigReady(config *o2operator.OpenObserveConfig) error {
	ready := meta.FindStatusCondition(config.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue {
		return fmt.Errorf("OpenObserveConfig '%s' %w", config.Name, errConfigNotReady)
	}
	if ready.ObservedGeneration != config.Generation {
		return fmt.Errorf("OpenObserveConfig '%s' %w: generation %d is not validated yet", config.Name, errConfigNotReady, config.Generation)
	}
	return nil
}

// syncOrg picks the org to sync into; moved is true only when the configured org name itself changed
func syncOrg(statusOrg, appliedOrg, orgName, resolved string) (org string, moved bool) {
	if statusOrg == "" || statusOrg == resolved {
		return resolved, false
	}
	if appliedOrg != "" && appliedOrg != orgName {
		return resolved, true
	}
	// Same configured name resolving elsewhere (e.g. a resolver change) must not move or delete anything.
	return statusOrg, false
}

// newClientFromConfig builds an OpenObserve client from a Config, after the operator's endpoint policy check
func newClientFromConfig(ctx context.Context, c client.Reader, config *o2operator.OpenObserveConfig) (*openobserve.Client, error) {
	return configref.NewClient(ctx, c, config)
}

// resolveReadyConfig loads the Config a resource in namespace ns refers to; it must grant ns and be Ready
func resolveReadyConfig(ctx context.Context, c client.Reader, ref o2operator.ConfigReference, ns string) (*o2operator.OpenObserveConfig, error) {
	config, err := configref.Get(ctx, c, ref, ns)
	if err != nil {
		return nil, err
	}
	if err := checkConfigReady(config); err != nil {
		// The Config goes not ready once its credentials Secret is deleted; saying so lets a finalizer go instead of waiting.
		if _, credErr := configref.ReadCredentials(ctx, c, config); configref.IsSecretNotFound(credErr) {
			return nil, fmt.Errorf("%w: %w", err, credErr)
		}
		return nil, err
	}
	return config, nil
}

// configErrorReason is the Ready condition reason for a failed config resolution
func configErrorReason(err error) string {
	if configref.IsNotPermitted(err) {
		return o2operator.ReasonConfigNotPermitted
	}
	return o2operator.ReasonConfigError
}
