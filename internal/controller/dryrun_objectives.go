package controller

import (
	"context"
	"fmt"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
)

// planFolder resolves a spec's folder as resolveFolderID does, without creating it; id is "" for a folder Enforce would create.
func planFolder(ctx context.Context, env dryRunEnv, p *dryRunPlan, folderType, name, id string) (string, string, error) {
	switch {
	case name != "" && name != "default":
		f, err := env.ro.GetFolderByName(ctx, env.org, folderType, name)
		if err != nil {
			return "", "", err
		}
		if f == nil {
			p.extra = append(p.extra, folderToCreate(folderType, name))
			return "", name, nil
		}
		return f.FolderID, f.Name, nil
	case id != "":
		return id, folderNameOf(ctx, env.ro, env.org, folderType, id), nil
	}
	return "default", "default", nil
}

// refOrNote resolves a reference, noting one that is not synced yet instead of failing the plan.
func refOrNote(p *dryRunPlan, id string, err error, what string) (string, error) {
	if isRefNotReady(err) {
		p.note("%s: %v", what, err)
		return "", nil
	}
	return id, err
}

func (r *CompositeAlertReconciler) dryRunKind(ca *o2operator.OpenObserveCompositeAlert) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: ca.Spec.ConfigRef, specOrg: ca.Spec.Org,
			left: leftIf(ca.Status.AlertID != "", "composite alert %s in organization %s", ca.Status.AlertID, ca.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, ca) }}
	}
}

// plan compares the composite's own fields and lists its children as references; the server check of the expression runs only in Enforce.
func (r *CompositeAlertReconciler) plan(ctx context.Context, env dryRunEnv, ca *o2operator.OpenObserveCompositeAlert) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	var refs []string
	for _, child := range ca.Spec.Children {
		if child.AlertRef == "" {
			refs = append(refs, fmt.Sprintf("%s=alert %s", child.Key(), child.AlertID))
			continue
		}
		id, err := alertRefID(ctx, r.Client, ca.Namespace, child.AlertRef, env.org)
		if isRefNotReady(err) {
			refs = append(refs, fmt.Sprintf("%s=Alert %s (not synced yet, so the expression is compared without it)", child.Key(), child.AlertRef))
			continue
		}
		if err != nil {
			return nil, err
		}
		refs = append(refs, fmt.Sprintf("%s=Alert %s (%s)", child.Key(), child.AlertRef, id))
	}
	p.note("children: %s", strings.Join(refs, ", "))
	if err := noteMissingDestinations(ctx, env, p, ca.Spec.Destinations); err != nil {
		return nil, err
	}
	t, err := r.target(ctx, ca, env.ro, env.org)
	if isRefNotReady(err) {
		p.unknown = true
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	folderID, wantFolder, err := planFolder(ctx, env, p, "alerts", ca.Spec.FolderName, ca.Spec.FolderID)
	if err != nil {
		return nil, err
	}
	id := ca.Status.AlertID
	if id == "" && folderID != "" {
		existing, err := env.ro.FindAlertByNameInFolder(env.org, folderID, ca.Spec.Name)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			id = existing.AlertID
			if !ca.Spec.Adopt {
				adoptBlocked(p, o2operator.ReasonCompositeAlertExists, fmt.Sprintf("an alert named %q", ca.Spec.Name))
			}
		}
	}
	if id == "" {
		return p, nil
	}
	current, err := env.ro.GetCompositeAlert(ctx, env.org, id)
	if err != nil || current == nil {
		return p, err
	}
	p.exists = true
	p.diffs, err = plan.CompositeAlert(t.body, wantFolder, current, folderNameOf(ctx, env.ro, env.org, "alerts", current.FolderID))
	return p, err
}

func (r *SLOReconciler) dryRunKind(slo *o2operator.OpenObserveSLO) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: slo.Spec.ConfigRef, specOrg: slo.Spec.Org,
			left: leftIf(slo.Status.SloID != "", "SLO %s in organization %s", slo.Status.SloID, slo.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, slo) }}
	}
}

func (r *SLOReconciler) plan(ctx context.Context, env dryRunEnv, slo *o2operator.OpenObserveSLO) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	source := ""
	if a := slo.Spec.SLI.Alert; a != nil {
		source = a.AlertID
		if a.AlertRef != "" {
			id, err := alertRefID(ctx, r.Client, slo.Namespace, a.AlertRef, env.org)
			if source, err = refOrNote(p, id, err, "sli.alert.alertRef "+a.AlertRef); err != nil {
				return nil, err
			}
		}
	}
	folderID, wantFolder, err := planFolder(ctx, env, p, "alerts", slo.Spec.FolderName, slo.Spec.FolderID)
	if err != nil {
		return nil, err
	}
	id, known := slo.Status.SloID, slo.Status.FolderID
	if id == "" && folderID != "" {
		existing, err := env.ro.FindSLO(ctx, env.org, folderID, slo.Spec.Name)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			id, known = existing.ID, existing.FolderID
			if !slo.Spec.Adopt {
				adoptBlocked(p, o2operator.ReasonSLOExists, fmt.Sprintf("an SLO named %q", slo.Spec.Name))
			}
		}
	}
	if id == "" {
		return p, r.planSLOAccess(ctx, env, folderID, p)
	}
	current, err := env.ro.GetSLO(ctx, env.org, id, known)
	if err != nil {
		return nil, err
	}
	if current == nil {
		// Enforce forgets a recorded SLO the server no longer has and runs the access check before creating it again.
		return p, r.planSLOAccess(ctx, env, folderID, p)
	}
	p.exists = true
	p.diffs, err = plan.SLO(slo.Spec, wantFolder, source, current, folderNameOf(ctx, env.ro, env.org, "alerts", current.FolderID))
	return p, err
}

// planSLOAccess runs the read-only check Enforce makes before it creates an SLO in an existing folder.
func (r *SLOReconciler) planSLOAccess(ctx context.Context, env dryRunEnv, folderID string, p *dryRunPlan) error {
	if folderID == "" {
		return nil
	}
	ok, err := env.ro.CanManageSLOs(ctx, env.org, folderID)
	if err != nil {
		return err
	}
	if !ok {
		p.unknown = true
		p.note("the Config's account may create SLOs but not read, update or delete one, so Enforce stops with %s", o2operator.ReasonSLOAccessDenied)
	}
	return nil
}

func (r *SyntheticReconciler) dryRunKind(syn *o2operator.OpenObserveSynthetic) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: syn.Spec.ConfigRef, specOrg: syn.Spec.Org,
			left: leftIf(syn.Status.SyntheticID != "", "synthetic %s in organization %s", syn.Status.SyntheticID, syn.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, syn) }}
	}
}

// plan compares the check with its Secret values resolved; a credential that differs is listed as secret, never shown.
func (r *SyntheticReconciler) plan(ctx context.Context, env dryRunEnv, syn *o2operator.OpenObserveSynthetic) (*dryRunPlan, error) {
	if b := unresolvedCredentials(openobserve.PlaceholderPaths(syn.Spec)); b != nil {
		return unresolvedPlan(b), nil
	}
	body, sources, err := r.check(ctx, syn)
	if err != nil {
		return nil, err
	}
	if b := unresolvedOutbound(body, sources); b != nil {
		return unresolvedPlan(b), nil
	}
	p, err := r.planBody(ctx, env, syn, body)
	if err != nil {
		values := make([]string, 0, len(sources))
		for _, s := range sources {
			values = append(values, s.value)
		}
		if msg := err.Error(); openobserve.RedactValues(msg, values) != msg {
			return nil, &redactedError{msg: openobserve.RedactValues(msg, values), cause: err}
		}
	}
	return p, err
}

func (r *SyntheticReconciler) planBody(ctx context.Context, env dryRunEnv, syn *o2operator.OpenObserveSynthetic, body *openobserve.Synthetic) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	_, wantFolder, err := planFolder(ctx, env, p, "synthetics", syn.Spec.FolderName, syn.Spec.FolderID)
	if err != nil {
		return nil, err
	}
	id := syn.Status.SyntheticID
	if id == "" {
		existing, err := env.ro.FindSynthetics(ctx, env.org, body.Name)
		if err != nil {
			return nil, err
		}
		switch {
		case len(existing) > 1:
			return nil, fmt.Errorf("%d synthetics are named %q; adopt needs exactly one", len(existing), body.Name)
		case len(existing) == 1:
			id = existing[0].ID
			if !syn.Spec.Adopt {
				adoptBlocked(p, o2operator.ReasonSyntheticExists, fmt.Sprintf("a synthetic named %q", body.Name))
			}
		}
	}
	if id == "" {
		return p, nil
	}
	current, err := env.ro.GetSynthetic(ctx, env.org, id)
	if err != nil || current == nil {
		return p, err
	}
	want, err := openobserve.SyntheticBody(body)
	if err != nil {
		return nil, err
	}
	stored, err := openobserve.SyntheticBody(current)
	if err != nil {
		return nil, err
	}
	p.exists = true
	p.diffs, err = plan.Synthetic(syn.Spec, wantFolder, want, current, stored, folderNameOf(ctx, env.ro, env.org, "synthetics", current.FolderID))
	return p, err
}

func (r *AnomalyAlertReconciler) dryRunKind(a *o2operator.OpenObserveAnomalyAlert) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: a.Spec.ConfigRef, specOrg: a.Spec.Org,
			left: leftIf(a.Status.AnomalyID != "", "anomaly alert %s in organization %s", a.Status.AnomalyID, a.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				folderID, _, err := planFolder(ctx, env, p, "alerts", a.Spec.FolderName, a.Spec.FolderID)
				if err != nil {
					return nil, err
				}
				id := a.Status.AnomalyID
				if id == "" {
					existing, err := env.ro.FindAnomalies(ctx, env.org, a.Spec.Name)
					if err != nil {
						return nil, err
					}
					switch {
					case len(existing) > 1:
						return nil, fmt.Errorf("%d anomaly alerts are named %q; adopt needs exactly one", len(existing), a.Spec.Name)
					case len(existing) == 1:
						id = existing[0].AnomalyID
						if !a.Spec.Adopt {
							adoptBlocked(p, o2operator.ReasonAnomalyAlertExists, fmt.Sprintf("an anomaly alert named %q", a.Spec.Name))
						}
					}
				}
				if id == "" {
					return p, nil
				}
				current, err := env.ro.GetAnomalyRaw(ctx, env.org, id)
				if err != nil || current == nil {
					return p, err
				}
				if stream, _ := current["stream_name"].(string); stream != a.Spec.StreamName {
					p.unknown = true
					p.note("anomaly alert %s reads stream %q, not %q, so Enforce stops with %s", id, stream, a.Spec.StreamName, o2operator.ReasonStreamMismatch)
				}
				p.exists = true
				if p.diffs, err = plan.AnomalyAlert(a.Spec, current); err != nil {
					return nil, err
				}
				stored, _ := current["folder_id"].(string)
				p.diffs = append(p.diffs, plan.FolderDiff(plan.FolderOrDefault(firstNonEmpty(a.Spec.FolderName, a.Spec.FolderID)), folderID, stored)...)
				return p, nil
			}}
	}
}

func (r *DowntimeReconciler) dryRunKind(d *o2operator.OpenObserveDowntime) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: d.Spec.ConfigRef, specOrg: d.Spec.Org,
			left: leftIf(d.Status.DowntimeID != "", "downtime %s in organization %s", d.Status.DowntimeID, d.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, d) }}
	}
}

func (r *DowntimeReconciler) plan(ctx context.Context, env dryRunEnv, d *o2operator.OpenObserveDowntime) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	targets, err := r.targets(ctx, d, env.ro, env.org)
	if isRefNotReady(err) {
		p.note("targets: %v", err)
		p.unknown = true
	} else if err != nil {
		return nil, err
	}
	folderID, _, err := planFolder(ctx, env, p, "downtimes", d.Spec.FolderName, d.Spec.FolderID)
	if err != nil {
		return nil, err
	}
	id := d.Status.DowntimeID
	if id == "" && folderID != "" {
		existing, err := env.ro.FindDowntimes(ctx, env.org, folderID, d.Spec.Name)
		if err != nil {
			return nil, err
		}
		switch {
		case len(existing) > 1:
			return nil, fmt.Errorf("%d downtimes are named %q in the folder; adopt needs exactly one", len(existing), d.Spec.Name)
		case len(existing) == 1:
			id = existing[0].ID
			if !d.Spec.Adopt {
				adoptBlocked(p, o2operator.ReasonDowntimeExists, fmt.Sprintf("a downtime named %q", d.Spec.Name))
			}
		}
	}
	if id == "" {
		return p, nil
	}
	current, err := env.ro.GetDowntime(ctx, env.org, id)
	if err != nil {
		return nil, err
	}
	// The server drops ended downtimes after its retention, and Enforce never brings a finished window back.
	if current == nil && id == d.Status.DowntimeID && openobserve.DowntimeFinished(d.Status.State) {
		p.exists = true
		p.note("downtime %s has %s and is gone from the server, so Enforce leaves it", id, d.Status.State)
		return p, nil
	}
	if current == nil {
		return p, nil
	}
	p.exists = true
	if openobserve.DowntimeFinished(current.Status) {
		p.note("downtime %s has %s, so Enforce leaves it as it is", id, current.Status)
		return p, nil
	}
	if p.diffs, err = plan.Downtime(d.Spec, targets, current); err != nil {
		return nil, err
	}
	p.diffs = append(p.diffs, plan.FolderDiff(plan.FolderOrDefault(firstNonEmpty(d.Spec.FolderName, d.Spec.FolderID)), folderID, current.FolderID)...)
	return p, nil
}

func (r *RegexPatternReconciler) dryRunKind(rp *o2operator.OpenObserveRegexPattern) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: rp.Spec.ConfigRef, specOrg: rp.Spec.Org,
			left: leftIf(rp.Status.PatternID != "", "regex pattern %s in organization %s", rp.Status.PatternID, rp.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				var current *openobserve.RegexPattern
				var err error
				if rp.Status.PatternID != "" {
					current, err = env.ro.GetRegexPattern(ctx, env.org, rp.Status.PatternID)
				} else if current, err = env.ro.FindRegexPattern(ctx, env.org, rp.Spec.Name); err == nil && current != nil && !rp.Spec.Adopt {
					adoptBlocked(p, o2operator.ReasonRegexPatternExists, fmt.Sprintf("a regex pattern named %q", rp.Spec.Name))
				}
				if err != nil || current == nil {
					return p, err
				}
				p.exists = true
				p.diffs, err = plan.RegexPattern(rp.Spec, *current)
				return p, err
			}}
	}
}

func (r *StreamPatternAssociationReconciler) dryRunKind(a *o2operator.OpenObserveStreamPatternAssociation) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: a.Spec.ConfigRef, specOrg: a.Spec.Org,
			left: leftIf(a.Status.PatternID != "", "the association of pattern %s with %s stream %s", a.Status.PatternID, a.Status.StreamType, a.Status.StreamName),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				p := &dryRunPlan{}
				id, err := r.patternID(ctx, a, env.org)
				if isRefNotReady(err) {
					return unknownPlan("patternRef %s: %v", a.Spec.PatternRef, err), nil
				}
				if err != nil {
					return nil, err
				}
				pattern, err := env.ro.GetRegexPattern(ctx, env.org, id)
				if err != nil {
					return nil, err
				}
				if pattern == nil {
					return unknownPlan("regex pattern %s does not exist, so Enforce stops with %s", id, o2operator.ReasonPatternNotFound), nil
				}
				// Enforce first removes the association it last applied when the pattern, stream or field changed, and then owns nothing.
				st, owned := a.Status, a.Status.PatternID != ""
				if owned && (st.PatternID != id || st.StreamName != a.Spec.StreamName || st.StreamType != streamTypeOf(a) || st.Field != a.Spec.Field) {
					p.extra = append(p.extra, rawChange(fmt.Sprintf("associations.%s.%s.%s.%s", st.StreamType, st.StreamName, st.Field, st.PatternID),
						"exists", "removed by Enforce before the new association is applied"))
					owned = false
				}
				list, found, err := env.ro.GetStreamPatternAssociations(ctx, env.org, streamTypeOf(a), a.Spec.StreamName)
				if err != nil {
					return nil, err
				}
				if !found {
					p.unknown, p.exists = true, true
					p.note("%s stream %q does not exist, so Enforce waits with %s", streamTypeOf(a), a.Spec.StreamName, o2operator.ReasonStreamNotFound)
					return p, nil
				}
				existing := findAssociation(list, a.Spec.Field, id)
				if existing == nil {
					p.exists = len(p.extra) > 0
					return p, nil
				}
				switch {
				case !owned && !a.Spec.Adopt && len(p.extra) > 0:
					p.unknown = true
					p.note("Enforce removes the old association, then stops with %s: pattern %s is already applied to field %q and spec.adopt is not set",
						o2operator.ReasonAssociationExists, id, a.Spec.Field)
				case !owned && !a.Spec.Adopt:
					adoptBlocked(p, o2operator.ReasonAssociationExists, fmt.Sprintf("the association of pattern %s with field %q", id, a.Spec.Field))
				}
				p.exists = true
				want := openobserve.PatternAssociation{Field: a.Spec.Field, PatternID: id, Policy: a.Spec.Policy, ApplyAt: a.Spec.ApplyAt}
				p.diffs = plan.StreamPatternAssociation(want, *existing)
				return p, nil
			}}
	}
}
