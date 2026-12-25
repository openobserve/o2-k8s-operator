package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
	"sigs.k8s.io/controller-runtime/pkg/client"
	k8syaml "sigs.k8s.io/yaml"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
)

func (r *OncallTeamReconciler) dryRunKind(t *o2operator.OpenObserveOncallTeam) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: t.Spec.ConfigRef, specOrg: t.Spec.Org,
			left: leftIf(t.Status.TeamID != "", "on-call team %s in organization %s", t.Status.TeamID, t.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, t) }}
	}
}

// plan compares the team, its members, schedule, policy and channel as an export reads them; member emails never leave the comparison.
func (r *OncallTeamReconciler) plan(ctx context.Context, env dryRunEnv, t *o2operator.OpenObserveOncallTeam) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	people := &personResolver{ctx: ctx, r: r.Client, ns: t.Namespace, cache: map[string]string{}}
	email := func(field string, person o2operator.OncallPerson) (string, error) {
		out, err := people.emails(field, []o2operator.OncallPerson{person})
		if err != nil {
			return "", err
		}
		return out[0], nil
	}
	want, err := openobserve.OncallTeamSpecCanonical(&t.Spec, email)
	if err != nil {
		return nil, err
	}
	if b := unresolvedOutbound(want, people.sources); b != nil {
		return unresolvedPlan(b), nil
	}
	var current *openobserve.OncallTeam
	if t.Status.TeamID != "" {
		current, err = env.ro.GetOncallTeam(ctx, env.org, t.Status.TeamID)
	} else if current, err = env.ro.FindOncallTeam(ctx, env.org, t.Spec.Name); err == nil && current != nil && !t.Spec.Adopt {
		adoptBlocked(p, o2operator.ReasonOncallTeamExists, fmt.Sprintf("an on-call team named %q", t.Spec.Name))
	}
	if err != nil || current == nil {
		return p, err
	}
	members, err := env.ro.ListOncallMembers(ctx, env.org, current.ID)
	if err != nil {
		return nil, err
	}
	sched, err := env.ro.GetOncallSchedule(ctx, env.org, current.ID)
	if err != nil {
		return nil, err
	}
	policy, err := env.ro.GetOncallPolicy(ctx, env.org, current.ID)
	if err != nil {
		return nil, err
	}
	channel, err := env.ro.GetOncallChannel(ctx, env.org, current.ID)
	if err != nil {
		return nil, err
	}
	stored, _ := openobserve.OncallTeamSpecFromServer(*current, members, sched, policy, channel)
	p.exists = true
	if p.diffs, err = plan.OncallTeam(want, stored); err != nil {
		return nil, err
	}
	withholdFields(p.diffs, oncallSecretFields(&t.Spec))
	return p, nil
}

// oncallSecretFields names the spec fields withheld from a plan: a person whose email is read from a Secret also appears, as the
// server returns it, under the other people fields, so one emailFrom anywhere withholds all three.
func oncallSecretFields(s *o2operator.OpenObserveOncallTeamSpec) map[string]bool {
	people := append([]o2operator.OncallPerson(nil), s.Members...)
	if sch := s.Schedule; sch != nil {
		for _, rot := range sch.Rotations {
			for _, sr := range rot.ShiftRules {
				people = append(people, sr.Members...)
			}
		}
	}
	if pol := s.EscalationPolicy; pol != nil {
		for _, rung := range pol.Rungs {
			for _, st := range rung.Steps {
				people = append(people, st.Users...)
			}
		}
	}
	for _, p := range people {
		if p.EmailFrom != nil {
			return map[string]bool{"members": true, "schedule": true, "escalationPolicy": true}
		}
	}
	return nil
}

func (r *OncallOwnershipRuleReconciler) dryRunKind(rule *o2operator.OpenObserveOncallOwnershipRule) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: rule.Spec.ConfigRef, specOrg: rule.Spec.Org,
			left: leftIf(rule.Status.RuleID != "", "on-call ownership rule %s in organization %s", rule.Status.RuleID, rule.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				teamID, err := r.teamID(ctx, rule, env.org)
				if teamID, err = refOrNote(p, teamID, err, "teamRef "+rule.Spec.TeamRef); err != nil {
					return nil, err
				}
				list, err := env.ro.ListOncallOwnershipRules(ctx, env.org)
				if err != nil {
					return nil, err
				}
				for i := range list {
					switch {
					case rule.Status.RuleID != "" && list[i].ID == rule.Status.RuleID:
					case rule.Status.RuleID == "" && reflect.DeepEqual(list[i].Dimensions, rule.Spec.Dimensions):
						if !rule.Spec.Adopt {
							adoptBlocked(p, o2operator.ReasonOwnershipRuleExists, fmt.Sprintf("rule %s for these dimensions", list[i].ID))
						}
					default:
						continue
					}
					p.exists = true
					if teamID != "" {
						p.diffs = plan.OncallOwnershipRule(teamID, list[i])
					}
					if !reflect.DeepEqual(list[i].Dimensions, rule.Spec.Dimensions) {
						p.diffs = append(p.diffs, plan.Diff{Path: []string{"dimensions"}, Server: list[i].Dimensions, File: rule.Spec.Dimensions})
					}
					return p, nil
				}
				return p, nil
			}}
	}
}

func (r *IncidentIntegrationReconciler) dryRunKind(ii *o2operator.OpenObserveIncidentIntegration) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: ii.Spec.ConfigRef, specOrg: ii.Spec.Org,
			left: leftIf(ii.Status.IntegrationID != "", "incident integration %s in organization %s", ii.Status.IntegrationID, ii.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if ref := ii.Spec.TokenSecretRef; ref != nil {
					if p, err := tokenSecretPlan(ctx, r.Client, ii, ref.Name); p != nil || err != nil {
						return p, err
					}
				}
				if ii.Status.IntegrationID == "" && ii.Spec.Adopt {
					return unknownPlan("finding an integration to adopt needs the integration list, which creates the organization's default integration, so it is not read"), nil
				}
				if ii.Status.IntegrationID == "" {
					return &dryRunPlan{}, nil
				}
				exists, err := env.ro.IncidentIntegrationExists(ctx, env.org, ii.Status.IntegrationID)
				if err != nil {
					return nil, err
				}
				p := &dryRunPlan{exists: exists}
				if exists {
					p.unknown = true
					p.note("Enforce updates integration %s; its fields are read only through the integration list, which creates the organization's default integration, so they are not compared", ii.Status.IntegrationID)
				}
				return p, nil
			}}
	}
}

func (r *IngestionTokenReconciler) dryRunKind(it *o2operator.OpenObserveIngestionToken) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: it.Spec.ConfigRef, specOrg: it.Spec.Org,
			left:    leftIf(it.Status.Organization != "", "ingestion token %s in organization %s", it.Spec.Name, it.Status.Organization),
			connect: identityConnectReadOnly(r.Client, it.Spec.ConfigRef, it.Namespace, it.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if ref := it.Spec.TokenSecretRef; ref != nil {
					if p, err := tokenSecretPlan(ctx, r.Client, it, ref.Name); p != nil || err != nil {
						return p, err
					}
				}
				current, err := env.ro.GetIngestionToken(ctx, env.org, it.Spec.Name)
				if err != nil || current == nil {
					return &dryRunPlan{}, err
				}
				p := &dryRunPlan{exists: true}
				// As in Enforce, a token is this resource's in the recorded organization, or when its own Secret holds the token's value.
				owned := it.Status.Organization == env.org || (current.Token != "" && r.secretToken(ctx, it) == current.Token)
				switch {
				case !owned && current.IsDefault && !it.Spec.Adopt:
					adoptBlocked(p, o2operator.ReasonDefaultToken, fmt.Sprintf("%q, the organization's default ingestion token,", it.Spec.Name))
				case !owned && !it.Spec.Adopt:
					adoptBlocked(p, o2operator.ReasonIngestionTokenExists, fmt.Sprintf("an ingestion token named %q", it.Spec.Name))
				}
				diffs, err := plan.IngestionToken(it.Spec, *current)
				for _, d := range diffs {
					// OpenObserve fixes a token's description at creation, so Enforce never sends it.
					if len(d.Path) > 0 && d.Path[0] == "description" {
						p.note("spec.description differs from the token's but is fixed at creation, so Enforce leaves it")
						continue
					}
					p.diffs = append(p.diffs, d)
				}
				return p, err
			}}
	}
}

func (r *ServiceAccountReconciler) dryRunKind(sa *o2operator.OpenObserveServiceAccount) func() dryRunKind {
	return func() dryRunKind {
		connect := identityConnectReadOnly(r.Client, sa.Spec.ConfigRef, sa.Namespace, sa.Spec.Org)
		return dryRunKind{ref: sa.Spec.ConfigRef, specOrg: sa.Spec.Org,
			left: leftIf(sa.Status.Organization != "", "service account %s in organization %s", strings.ToLower(sa.Spec.Email), sa.Status.Organization),
			connect: func(ctx context.Context) (dryRunEnv, error) {
				env, err := connect(ctx)
				if err == nil {
					err = r.checkSelf(ctx, sa, env.config)
				}
				return env, err
			},
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if ref := sa.Spec.TokenSecretRef; ref != nil {
					if p, err := tokenSecretPlan(ctx, r.Client, sa, ref.Name); p != nil || err != nil {
						return p, err
					}
				}
				email := strings.ToLower(strings.TrimSpace(sa.Spec.Email))
				current, err := env.ro.GetServiceAccount(ctx, env.org, email)
				if err != nil || current == nil {
					return &dryRunPlan{}, err
				}
				p := &dryRunPlan{exists: true}
				switch {
				case current.IsSystem:
					return unknownPlan("%s is a system service account, so Enforce stops with %s", email, o2operator.ReasonSystemAccount), nil
				case sa.Status.Organization == "" && !sa.Spec.Adopt:
					adoptBlocked(p, o2operator.ReasonServiceAccountExists, "a service account "+email)
				}
				var roles []string
				if len(sa.Spec.CustomRoles) > 0 {
					if roles, err = env.ro.ServiceAccountCustomRoles(ctx, env.org, email); err != nil {
						return nil, err
					}
				}
				p.diffs, err = plan.ServiceAccount(sa.Spec, *current, roles)
				if sa.Spec.RotateToken > sa.Status.TokenRotation {
					p.diffs = append(p.diffs, plan.Diff{Path: []string{"token"}, Secret: true})
				}
				return p, err
			}}
	}
}

func (r *RoleReconciler) dryRunKind(role *o2operator.OpenObserveRole) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: role.Spec.ConfigRef, specOrg: role.Spec.Org,
			left:    leftIf(role.Status.Organization != "", "role %s in organization %s", role.Spec.Name, role.Status.Organization),
			connect: identityConnectReadOnly(r.Client, role.Spec.ConfigRef, role.Namespace, role.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				s := role.Spec
				exists, err := env.ro.FGARoleExists(ctx, env.org, s.Name)
				if err != nil || !exists {
					return &dryRunPlan{}, err
				}
				p := &dryRunPlan{exists: true}
				if role.Status.Organization == "" && !s.Adopt {
					adoptBlocked(p, o2operator.ReasonRoleExists, fmt.Sprintf("a role named %q", s.Name))
				}
				desired := make([]openobserve.FGAPermission, 0, len(s.Permissions))
				for _, perm := range s.Permissions {
					desired = append(desired, openobserve.FGAPermission{Object: openobserve.FGAPermissionObject(perm.Object, env.org), Permission: perm.Permission})
				}
				current, err := env.ro.FGARolePermissions(ctx, env.org, s.Name)
				if err != nil {
					return nil, err
				}
				var users []string
				if s.Users != nil {
					if users, err = env.ro.FGARoleUsers(ctx, env.org, s.Name); err != nil {
						return nil, err
					}
				}
				p.diffs, err = plan.Role(s, env.org, desired, current, users)
				return p, err
			}}
	}
}

func (r *GroupReconciler) dryRunKind(g *o2operator.OpenObserveGroup) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: g.Spec.ConfigRef, specOrg: g.Spec.Org,
			left:    leftIf(g.Status.Organization != "", "group %s in organization %s", g.Spec.Name, g.Status.Organization),
			connect: identityConnectReadOnly(r.Client, g.Spec.ConfigRef, g.Namespace, g.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				roles, err := r.resolveRoles(ctx, g, env.org)
				if isRefNotReady(err) {
					p.unknown = true
					p.note("roleRefs: %v", err)
					roles = g.Spec.Roles
				} else if err != nil {
					return nil, err
				}
				current, err := env.ro.GetFGAGroup(ctx, env.org, g.Spec.Name)
				if err != nil || current == nil {
					return p, err
				}
				p.exists = true
				if g.Status.Organization == "" && !g.Spec.Adopt {
					adoptBlocked(p, o2operator.ReasonGroupExists, fmt.Sprintf("a group named %q", g.Spec.Name))
				}
				p.diffs, err = plan.Group(g.Spec, roles, *current)
				return p, err
			}}
	}
}

// identityConnectReadOnly connects read-only once the Config's owner consented to identity kinds, as Enforce requires.
func identityConnectReadOnly(c client.Client, ref o2operator.ConfigReference, ns, specOrg string) func(ctx context.Context) (dryRunEnv, error) {
	return func(ctx context.Context) (dryRunEnv, error) {
		if _, _, err := identityConsent(ctx, c, ref, ns); err != nil {
			return dryRunEnv{}, err
		}
		return connectReadOnly(ctx, c, ref, ns, specOrg)
	}
}

// orgConnectReadOnly connects read-only once the Config consents to org-wide kinds, as Enforce requires.
func orgConnectReadOnly(c client.Client, ref o2operator.ConfigReference, ns, specOrg string) func(ctx context.Context) (dryRunEnv, error) {
	return func(ctx context.Context) (dryRunEnv, error) {
		config, _, err := orgConfig(ctx, c, ref, ns)
		if err != nil {
			return dryRunEnv{}, err
		}
		if err := checkConfigReady(config); err != nil {
			return dryRunEnv{}, err
		}
		return connectConfigReadOnly(ctx, c, config, specOrg)
	}
}

func (r *FleetConfigReconciler) dryRunKind(fc *o2operator.OpenObserveFleetConfig) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: fc.Spec.ConfigRef, specOrg: fc.Spec.Org,
			left:    leftIf(fc.Status.ConfigID != "", "fleet configuration %s in organization %s", fc.Status.ConfigID, fc.Status.Organization),
			connect: orgConnectReadOnly(r.Client, fc.Spec.ConfigRef, fc.Namespace, fc.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if b := unresolvedCredentials(openobserve.FleetConfigPlaceholderPaths(fc.Spec)); b != nil {
					return unresolvedPlan(b), nil
				}
				id := fc.EffectiveConfigID()
				existing, err := env.ro.GetFleetConfig(ctx, env.org, id)
				if err != nil || existing == nil {
					return &dryRunPlan{}, err
				}
				p := &dryRunPlan{exists: true}
				if fc.Status.ConfigID == "" && !fc.Spec.Adopt {
					adoptBlocked(p, o2operator.ReasonFleetConfigExists, fmt.Sprintf("a fleet configuration %q", id))
				}
				text := ""
				if existing.LatestVersion > 0 {
					if text, err = env.ro.FleetConfigVersionYAML(ctx, env.org, id, existing.LatestVersion); err != nil {
						return nil, err
					}
				}
				want, err := openobserve.FleetConfigYAMLRestore(fc.Spec.YAML, text)
				if err != nil {
					return nil, err
				}
				p.diffs = plan.CollectorYAML(want, text, collectorYAMLValue)
				if fleetConfigPublishes(fc, existing, text) {
					p.extra = append(p.extra, rawChange("version", fmt.Sprintf("%d", existing.LatestVersion),
						fmt.Sprintf("%d, published by Enforce", existing.LatestVersion+1)))
				}
				return p, nil
			}}
	}
}

// fleetConfigPublishes reports whether Enforce publishes a new version: the spec's YAML is not the one it last published, the
// latest version is not the one it recorded, or an adopted configuration's latest YAML is not the spec's byte for byte.
func fleetConfigPublishes(fc *o2operator.OpenObserveFleetConfig, existing *openobserve.FleetConfig, latest string) bool {
	if fc.Status.ConfigID == "" {
		return existing.LatestVersion == 0 || latest != fc.Spec.YAML
	}
	return fc.Status.YAMLHash != fleetYAMLHash(fc.Spec.YAML) || fc.Status.Version == 0 || existing.LatestVersion != fc.Status.Version
}

// collectorYAMLValue is YAML as JSON values; a stream of several documents is the list of them, so no later document goes uncompared.
func collectorYAMLValue(text string) (interface{}, error) {
	dec := yaml.NewDecoder(bytes.NewBufferString(text))
	var docs []interface{}
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		doc, err := yaml.Marshal(&node)
		if err != nil {
			return nil, err
		}
		raw, err := k8syaml.YAMLToJSON(doc)
		if err != nil {
			return nil, err
		}
		var v interface{}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		docs = append(docs, v)
	}
	switch len(docs) {
	case 0:
		return nil, nil
	case 1:
		return docs[0], nil
	}
	return docs, nil
}

func (r *FleetReconciler) dryRunKind(fl *o2operator.OpenObserveFleet) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: fl.Spec.ConfigRef, specOrg: fl.Spec.Org,
			left:    leftIf(fl.Status.FleetID != "", "fleet %s in organization %s", fl.Status.FleetID, fl.Status.Organization),
			connect: orgConnectReadOnly(r.Client, fl.Spec.ConfigRef, fl.Namespace, fl.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				cfg, version, err := r.desired(ctx, fl, env.ro, env.org)
				if isRefNotReady(err) {
					p.note("fleetConfigRef: %v", err)
				} else if err != nil {
					return nil, err
				}
				var current *openobserve.Fleet
				if fl.Status.FleetID != "" {
					current, err = env.ro.GetFleet(ctx, env.org, fl.Status.FleetID)
				} else if current, err = env.ro.FindFleet(ctx, env.org, fl.Spec.Name); err == nil && current != nil && !fl.Spec.Adopt {
					adoptBlocked(p, o2operator.ReasonFleetExists, fmt.Sprintf("a fleet named %q", fl.Spec.Name))
				}
				if err != nil || current == nil {
					return p, err
				}
				p.exists = true
				var desired interface{}
				if cfg != "" {
					desired = openobserve.FleetVersion{Config: cfg, Version: version}
				}
				if p.diffs, err = plan.Fleet(fleetSettingsAPI(fl.Spec.Settings), current, desired); err != nil {
					return nil, err
				}
				if current.Name != fl.Spec.Name {
					p.diffs = append(p.diffs, plan.Diff{Path: []string{"name"}, Server: current.Name, File: fl.Spec.Name})
				}
				return p, nil
			}}
	}
}

func (r *FleetTokenReconciler) dryRunKind(ft *o2operator.OpenObserveFleetToken) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: ft.Spec.ConfigRef, specOrg: ft.Spec.Org,
			left:    leftIf(ft.Status.TokenID != "", "enrollment token %s of fleet %s", ft.Status.TokenID, ft.Status.FleetID),
			connect: orgConnectReadOnly(r.Client, ft.Spec.ConfigRef, ft.Namespace, ft.Spec.Org),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if _, err := r.fleetID(ctx, ft, env.org); err != nil {
					if isRefNotReady(err) {
						return unknownPlan("fleetRef %s: %v", ft.Spec.FleetRef, err), nil
					}
					return nil, err
				}
				if p, err := tokenSecretPlan(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name); p != nil || err != nil {
					return p, err
				}
				// Enforce first reuses a token its own Secret records when the status write after the issue was lost.
				if id := r.secretTokenID(ctx, ft); id != "" && id != ft.Status.TokenID && (ft.Status.TokenID == "" || ft.Spec.RotateToken > ft.Status.TokenRotation) {
					return unknownPlan("Secret %s already holds enrollment token %s issued for this resource; Enforce reuses it while the server lists it "+
						"live under this name, and issues a new token otherwise", ft.Spec.TokenSecretRef.Name, id), nil
				}
				if ft.Status.TokenID == "" {
					p := &dryRunPlan{}
					p.note("Enforce issues an enrollment token into Secret %s", ft.Spec.TokenSecretRef.Name)
					return p, nil
				}
				tok, err := env.ro.FindFleetToken(ctx, env.org, ft.Status.TokenID)
				if err != nil {
					return nil, err
				}
				p := &dryRunPlan{exists: true}
				switch {
				case ft.Spec.RotateToken > ft.Status.TokenRotation:
					p.diffs = []plan.Diff{{Path: []string{"token"}, Secret: true}}
					p.note("Enforce revokes enrollment token %s and issues a new one", ft.Status.TokenID)
				case tok == nil || tok.Revoked:
					return unknownPlan("enrollment token %s was revoked outside Kubernetes, so Enforce stops with %s", ft.Status.TokenID, o2operator.ReasonTokenRevoked), nil
				case !orgTokenSecretHolds(ctx, r.Client, ft, ft.Spec.TokenSecretRef.Name, orDefault(ft.Spec.TokenSecretRef.TokenKey, "token"),
					fleetTokenIDAnnotation, ft.Status.TokenID):
					return unknownPlan("Secret %s no longer holds enrollment token %s, so Enforce stops with %s; raise spec.rotateToken to issue a new one",
						ft.Spec.TokenSecretRef.Name, ft.Status.TokenID, o2operator.ReasonTokenLost), nil
				}
				return p, nil
			}}
	}
}

func (r *StatusPageReconciler) dryRunKind(page *o2operator.OpenObserveStatusPage) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: page.Spec.ConfigRef, specOrg: page.Spec.Org,
			left: leftIf(page.Status.StatusPageID != "", "status page %s in organization %s", page.Status.StatusPageID, page.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if b := unresolvedCredentials(openobserve.PlaceholderPaths(page.Spec)); b != nil {
					return unresolvedPlan(b), nil
				}
				if p, err := r.planPrerequisites(ctx, env, page); p != nil || err != nil {
					return p, err
				}
				if id := page.Status.StatusPageID; id != "" {
					_, err := env.ro.GetStatusPage(ctx, env.org, id)
					if openobserve.IsNotFoundError(err) {
						p := &dryRunPlan{}
						p.note("status page %s is gone from OpenObserve, so Enforce creates it again", id)
						return p, nil
					}
					if err != nil {
						return nil, err
					}
					return statusPageWrite(), nil
				}
				pages, err := env.ro.ListStatusPages(ctx, env.org)
				if err != nil {
					return nil, err
				}
				for _, sp := range pages {
					if sp.Name != page.Spec.Name {
						continue
					}
					if !page.Spec.Adopt {
						return adoptBlocked(&dryRunPlan{exists: true}, o2operator.ReasonStatusPageExists, fmt.Sprintf("a status page named %q", page.Spec.Name)), nil
					}
					return statusPageWrite(), nil
				}
				return &dryRunPlan{}, nil
			}}
	}
}

// planPrerequisites runs, read-only, the checks Enforce makes before writing a page; a check that stops Enforce gives an Unknown
// plan naming Enforce's reason, a temporary read failure is returned as an error, and nil means no check stops it.
func (r *StatusPageReconciler) planPrerequisites(ctx context.Context, env dryRunEnv, page *o2operator.OpenObserveStatusPage) (*dryRunPlan, error) {
	server := openobserve.CanonicalEndpoint(env.ro.BaseURL)
	if b := movedPage(page, server, env.org); b != nil {
		return unknownPlan("Enforce stops with %s: %s", b.reason, b.msg), nil
	}
	_, refs, compErr := r.components(ctx, page, env.ro, env.org, server)
	_, pwErr := r.password(ctx, page)
	if compErr == nil && pwErr == nil {
		compErr = checksOnServer(ctx, env.ro, env.org, refs)
	}
	cause := compErr
	if pwErr != nil {
		cause = pwErr
	}
	if cause == nil {
		return nil, nil
	}
	if transientRead(cause) {
		return nil, cause
	}
	reason := unreadyReason(cause, pwErr)
	p := unknownPlan("Enforce stops with %s before writing the page: %v", reason, withoutReply(cause))
	if page.Status.StatusPageID != "" {
		// Enforce's unready path sets a page it already wrote to draft until the check passes.
		p.exists = true
		p.extra = append(p.extra, rawChange("visibility", "as published", "draft, until "+reason+" clears"))
		p.note("Enforce sets the existing page %s to draft until then", page.Status.StatusPageID)
	}
	return p, nil
}

// statusPageWrite is the plan of a page that exists: Enforce rewrites it as the spec sets it, field by field comparison aside.
func statusPageWrite() *dryRunPlan {
	return unknownPlan("Enforce rewrites the existing page, its components and incidents as the spec sets them; status pages are not compared field by field")
}

func (r *StatusPageDomainReconciler) dryRunKind(d *o2operator.OpenObserveStatusPageDomain) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: d.Spec.ConfigRef, specOrg: d.Spec.Org,
			left: leftIf(d.Status.DomainID != "", "the claim %s of %s", d.Status.DomainID, d.Spec.Domain),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				server := openobserve.CanonicalEndpoint(env.ro.BaseURL)
				if st := d.Status; st.DomainID != "" && (!sameServer(st.Endpoint, server) || st.Organization != env.org) {
					return unknownPlan("claim %s is recorded on %s in organization %s, but the Config now points at %s in organization %s, so Enforce stops with %s",
						st.DomainID, openobserve.CanonicalEndpoint(st.Endpoint), st.Organization, server, env.org, o2operator.ReasonServerChanged), nil
				}
				pageID, pageSynced, err := r.pageID(ctx, d, env.org, server)
				var b *blocked
				switch {
				case err == nil:
				case transientRead(err):
					return nil, err
				case isRefNotReady(err):
					return unknownPlan("statusPageRef %s: %v, so Enforce waits with %s", d.Spec.StatusPageRef, err, o2operator.ReasonChildNotReady), nil
				case errors.As(err, &b):
					return unknownPlan("Enforce stops with %s: %s", b.reason, b.msg), nil
				default:
					return unknownPlan("Enforce stops with %s: %v", o2operator.ReasonInvalidReference, withoutReply(err)), nil
				}
				claims, err := env.ro.ListStatusPageDomains(ctx, env.org, pageID)
				if err != nil {
					return nil, err
				}
				return planDomainClaim(d, pageID, pageSynced, claims), nil
			}}
	}
}

// planDomainClaim finds the claim Enforce would keep: the recorded one while it is live, else a live claim of the hostname,
// which needs spec.adopt; a claim that is gone or no longer live is claimed again.
func planDomainClaim(d *o2operator.OpenObserveStatusPageDomain, pageID string, pageSynced bool, claims []openobserve.StatusPageDomain) *dryRunPlan {
	p := &dryRunPlan{}
	if id := d.Status.DomainID; id != "" {
		for _, c := range claims {
			if c.ID == id && c.Live() {
				p.exists = true
				if !strings.EqualFold(c.Domain, d.Spec.Domain) {
					return unknownPlan("claim %s is for %s, not %s, so Enforce refuses to reuse it", id, c.Domain, d.Spec.Domain)
				}
				return p
			}
		}
		p.note("the recorded claim %s is gone or no longer live, so Enforce claims %s again", id, d.Spec.Domain)
	}
	if !pageSynced {
		return unknownPlan("status page %s has not synced yet, so Enforce waits with %s before claiming %s", pageID, o2operator.ReasonChildNotReady, d.Spec.Domain)
	}
	for _, c := range claims {
		if !c.Live() || !strings.EqualFold(c.Domain, d.Spec.Domain) {
			continue
		}
		p.exists = true
		if !d.Spec.Adopt {
			adoptBlocked(p, o2operator.ReasonDomainExists, fmt.Sprintf("a claim of %s on status page %s", d.Spec.Domain, pageID))
		}
		return p
	}
	p.note("Enforce claims %s for status page %s and records the DNS record to publish", d.Spec.Domain, pageID)
	return p
}
