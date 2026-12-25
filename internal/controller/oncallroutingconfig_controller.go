package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const oncallRoutingConfigFinalizer = "openobserve.ai/oncallroutingconfig-finalizer"

// oncallRoutingHandler nominates the default team; delete clears it, so the team can be deleted afterwards.
type oncallRoutingHandler struct{}

// NewOncallRoutingConfigReconciler returns the OncallRoutingConfig controller.
func NewOncallRoutingConfigReconciler(c client.Client, scheme *runtime.Scheme, resync time.Duration, observeOnly bool) *OrgSingletonReconciler {
	return &OrgSingletonReconciler{Client: c, Scheme: scheme, ResyncInterval: resync, ObserveOnly: observeOnly, handler: oncallRoutingHandler{}}
}

func (oncallRoutingHandler) kind() string      { return "OncallRoutingConfig" }
func (oncallRoutingHandler) finalizer() string { return oncallRoutingConfigFinalizer }
func (oncallRoutingHandler) newObject() orgSingleton {
	return &o2operator.OpenObserveOncallRoutingConfig{}
}
func (oncallRoutingHandler) newList() client.ObjectList {
	return &o2operator.OpenObserveOncallRoutingConfigList{}
}

func (oncallRoutingHandler) read(ctx context.Context, c client.Client, o2 *openobserve.Client, org string, obj orgSingleton) (map[string]interface{}, map[string]interface{}, error) {
	rc := obj.(*o2operator.OpenObserveOncallRoutingConfig)
	team, err := oncallRoutingTeam(ctx, c, o2, org, rc)
	if err != nil {
		return nil, nil, err
	}
	got, err := o2.GetOncallRoutingConfig(ctx, org)
	if err != nil {
		return nil, nil, err
	}
	have := map[string]interface{}{"defaultTeamId": derefString(got.DefaultTeamID), "defaultTeamName": derefString(got.DefaultTeamName)}
	return map[string]interface{}{"defaultTeamId": team}, have, nil
}

func (oncallRoutingHandler) write(ctx context.Context, c client.Client, o2 *openobserve.Client, org string, obj orgSingleton) error {
	team, err := oncallRoutingTeam(ctx, c, o2, org, obj.(*o2operator.OpenObserveOncallRoutingConfig))
	if err != nil {
		return err
	}
	return o2.SetOncallRoutingConfig(ctx, org, &team)
}

func (oncallRoutingHandler) release(ctx context.Context, o2 *openobserve.Client, org string, _ orgSingleton) error {
	return o2.SetOncallRoutingConfig(ctx, org, nil)
}

// oncallRoutingTeam resolves the spec's team to its ID: an OncallTeam's status, the ID itself, or a name from the team list.
func oncallRoutingTeam(ctx context.Context, c client.Client, o2 *openobserve.Client, org string, rc *o2operator.OpenObserveOncallRoutingConfig) (string, error) {
	s := rc.Spec
	switch {
	case s.DefaultTeamRef != "":
		team := &o2operator.OpenObserveOncallTeam{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: rc.Namespace, Name: s.DefaultTeamRef}, team); err != nil {
			if errors.IsNotFound(err) {
				return "", &refNotReady{fmt.Sprintf("OncallTeam %s does not exist in namespace %s", s.DefaultTeamRef, rc.Namespace)}
			}
			return "", err
		}
		if err := referenceBlocked("OncallTeam "+s.DefaultTeamRef, team.Status.Conditions); err != nil {
			return "", err
		}
		if team.Status.TeamID == "" || !team.DeletionTimestamp.IsZero() {
			return "", &refNotReady{fmt.Sprintf("OncallTeam %s is not synced to OpenObserve yet", s.DefaultTeamRef)}
		}
		if team.Status.Organization != "" && team.Status.Organization != org {
			return "", &blocked{o2operator.ReasonReferenceInOtherOrg, fmt.Sprintf("OncallTeam %s is in organization %s, not %s", s.DefaultTeamRef, team.Status.Organization, org)}
		}
		return team.Status.TeamID, nil
	case s.DefaultTeamID != "":
		return s.DefaultTeamID, nil
	case s.DefaultTeamName != "":
		team, err := o2.FindOncallTeam(ctx, org, s.DefaultTeamName)
		if err != nil {
			return "", err
		}
		if team == nil {
			return "", &blocked{o2operator.ReasonTeamNotFound, fmt.Sprintf("organization %s has no on-call team named %q", org, s.DefaultTeamName)}
		}
		return team.ID, nil
	}
	return "", &blocked{o2operator.ReasonInvalidSpec, "set exactly one of spec.defaultTeamRef, spec.defaultTeamId and spec.defaultTeamName"}
}
