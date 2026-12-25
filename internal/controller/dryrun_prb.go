package controller

import (
	"context"
	"fmt"
	"sort"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/promrule"
)

// planFolder looks the binding's folder up by name without creating it.
func (s *bindingSync) planFolder(ctx context.Context, folder string) error {
	if folder == "default" {
		s.folderID = "default"
		return nil
	}
	f, err := s.o2.GetFolderByName(ctx, s.org, "alerts", folder)
	if err != nil {
		return fmt.Errorf("resolve folder %q: %w", folder, err)
	}
	if f == nil {
		s.folderMissing = folder
		return nil
	}
	s.folderID = f.FolderID
	return nil
}

func (r *PrometheusRuleBindingReconciler) dryRunKind(binding *o2operator.PrometheusRuleBinding) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: binding.Spec.ConfigRef, specOrg: binding.Spec.Org,
			left: leftIf(binding.Status.ManagedAlerts > 0, "the alerts of PrometheusRuleBinding %s/%s", binding.Namespace, binding.Name),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return r.plan(ctx, env, binding) }}
	}
}

// plan lists each generated alert Enforce would create, update or move, and each stale one it would delete.
func (r *PrometheusRuleBindingReconciler) plan(ctx context.Context, env dryRunEnv, binding *o2operator.PrometheusRuleBinding) (*dryRunPlan, error) {
	served, err := PrometheusRulesServed(r.Discovery)
	if err != nil {
		return nil, err
	}
	if !served {
		return unknownPlan("the PrometheusRule CRD is not installed, so Enforce changes nothing"), nil
	}
	opts, err := promrule.OptionsFromBinding(&binding.Spec)
	if err != nil {
		return nil, err
	}
	s := &bindingSync{binding: binding, o2: env.ro, org: env.org, desired: map[string]*promrule.DesiredAlert{}, live: map[string]bool{},
		pruneSafe: true, planOnly: true}
	if err := r.collectDesired(ctx, s, opts); err != nil {
		return nil, err
	}
	p := &dryRunPlan{}
	if s.folderMissing != "" {
		p.extra = append(p.extra, folderToCreate("alerts", s.folderMissing))
	}
	for _, f := range s.failures {
		p.note("%s", f.String())
	}
	if old := binding.Status.Organization; old != "" && old != env.org {
		if !s.pruneSafe || len(s.failures) > 0 {
			return unknownPlan("the organization changed from %s to %s, but a selected rule failed to translate or none is selected, so Enforce "+
				"waits with %s and changes nothing in either organization", old, env.org, o2operator.ReasonOrgChangeWaiting), nil
		}
		if err := r.planOrgMove(ctx, env, binding, old, p); err != nil {
			return nil, err
		}
	}
	owned, err := r.ownedAlerts(ctx, env.ro, env.org, binding)
	if err != nil {
		return nil, err
	}
	p.exists = len(owned) > 0 || len(s.desired) == 0
	byKey := map[string][]openobserve.TaggedAlert{}
	for _, a := range owned {
		key := promrule.TagValue(a.Tags, promrule.TagRulePrefix)
		byKey[key] = append(byKey[key], a)
	}
	keys := make([]string, 0, len(s.desired))
	for k := range s.desired {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var entries []o2operator.PlannedChange
	for _, key := range keys {
		d := s.desired[key]
		copies := byKey[key]
		delete(byKey, key)
		name := d.Payload.Name
		switch {
		case len(copies) > 1:
			p.note("alert %q has %d copies, which Enforce leaves untouched", name, len(copies))
		case len(copies) == 0:
			entries = append(entries, rawChange("alerts."+name, "(absent)", "create from "+d.Source.String()))
		default:
			cur := copies[0]
			if s.folderMissing != "" || cur.FolderID != s.folderID {
				entries = append(entries, rawChange("alerts."+name+".folder", cur.FolderID, plan.FolderOrDefault(binding.Spec.Folder)))
			}
			if hash := promrule.TagValue(cur.Tags, promrule.TagHashPrefix); hash != d.Hash() {
				entries = append(entries, rawChange("alerts."+name, "rule hash "+hash, "update from "+d.Source.String()))
			}
		}
	}
	for key, alerts := range byKey {
		if !s.pruneSafe || s.live[key] || len(alerts) > 1 {
			continue
		}
		entries = append(entries, rawChange("alerts."+alerts[0].Name, "exists", "delete, its rule was removed"))
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	p.extra = append(p.extra, entries...)
	return p, nil
}

// planOrgMove lists the alerts Enforce deletes in the organization the binding last synced into, before it syncs the new one.
func (r *PrometheusRuleBindingReconciler) planOrgMove(ctx context.Context, env dryRunEnv, binding *o2operator.PrometheusRuleBinding, old string, p *dryRunPlan) error {
	owned, err := r.ownedAlerts(ctx, env.ro, old, binding)
	if err != nil {
		return err
	}
	for _, a := range owned {
		p.extra = append(p.extra, rawChange("organizations."+old+".alerts."+a.Name, "exists", "deleted by Enforce, as the binding moved to "+env.org))
	}
	p.note("the organization changed from %s to %s; Enforce deletes the binding's %d alerts in %s first", old, env.org, len(owned), old)
	return nil
}
