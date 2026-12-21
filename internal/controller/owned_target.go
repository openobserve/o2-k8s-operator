package controller

import (
	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// serverOf is the server an object's ownership is scoped to: its Config's normalized endpoint.
func serverOf(config *o2operator.OpenObserveConfig) string {
	return openobserve.CanonicalEndpoint(config.Spec.Endpoint)
}

// sameServer reports whether a target recorded on server recorded is on server; "" predates the record and counts as current.
func sameServer(recorded, server string) bool {
	return recorded == "" || openobserve.CanonicalEndpoint(recorded) == openobserve.CanonicalEndpoint(server)
}
