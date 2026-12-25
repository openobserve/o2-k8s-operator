package controller

import (
	"context"
	"fmt"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/plan"
)

// leftIf is the description of what a delete leaves in OpenObserve, or "" when wrote is false.
func leftIf(wrote bool, format string, args ...interface{}) string {
	if !wrote {
		return ""
	}
	return fmt.Sprintf(format, args...)
}

// findNamed returns the first item of a raw list whose name is name, ignoring case when fold is set.
func findNamed(list []map[string]interface{}, name string, fold bool) map[string]interface{} {
	for _, item := range list {
		n, _ := item["name"].(string)
		if n == name || (fold && strings.EqualFold(n, name)) {
			return item
		}
	}
	return nil
}

// adoptBlocked is the plan of an object Enforce would refuse to take over because spec.adopt is not set.
func adoptBlocked(p *dryRunPlan, reason, what string) *dryRunPlan {
	p.unknown = true
	p.note("%s already exists and spec.adopt is not set, so Enforce stops with %s and writes nothing", what, reason)
	return p
}

func (r *AlertReconciler) dryRunKind(alert *o2operator.OpenObserveAlert) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: alert.Spec.ConfigRef, specOrg: alert.Spec.Org,
			left: leftIf(alert.Status.OpenObserveID != "", "alert %s in organization %s", alert.Status.OpenObserveID, alert.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				return planAlert(ctx, r.Client, env, alert)
			}}
	}
}

// planAlert finds the alert as Enforce does, by its recorded ID or by name in the spec's folder, and compares it.
func planAlert(ctx context.Context, c client.Client, env dryRunEnv, alert *o2operator.OpenObserveAlert) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	spec := *alert.Spec.DeepCopy()
	var moved bool
	env.org, moved = syncOrg(alert.Status.Organization, alert.Status.AppliedOrg, configuredOrg(spec.Org, env.config), env.org)
	// Enforce forgets an ID recorded on another server before it looks at the organization, so nothing is deleted there.
	if moved && alert.Status.OpenObserveID != "" && sameServer(alert.Status.Endpoint, serverOf(env.config)) {
		p.extra = append(p.extra, orgMoveChange(alert.Status.Organization, "alerts", alert.Status.OpenObserveID, env.org))
	}
	if sc := spec.QueryCondition.SloCondition; sc != nil && sc.SloRef != "" {
		id, err := sloRefID(ctx, c, alert.Namespace, sc.SloRef, env.org)
		switch {
		case isRefNotReady(err):
			p.note("sloRef %s: %v", sc.SloRef, err)
		case err != nil:
			return nil, err
		default:
			sc.SloID = id
		}
	}
	if err := noteMissingDestinations(ctx, env, p, spec.Destinations); err != nil {
		return nil, err
	}
	wantFolder, folderID := "default", "default"
	switch {
	case spec.FolderName != "" && spec.FolderName != "default":
		f, err := env.ro.GetFolderByName(ctx, env.org, "alerts", spec.FolderName)
		if err != nil {
			return nil, err
		}
		wantFolder, folderID = spec.FolderName, ""
		if f == nil {
			p.extra = append(p.extra, folderToCreate("alerts", spec.FolderName))
		} else {
			folderID = f.FolderID
		}
	case spec.FolderID != "":
		folderID = spec.FolderID
		wantFolder = folderNameOf(ctx, env.ro, env.org, "alerts", folderID)
	}
	id, storedFolder := "", folderID
	if alert.Status.OpenObserveID != "" && sameServer(alert.Status.Endpoint, serverOf(env.config)) && !moved {
		id, storedFolder = alert.Status.OpenObserveID, orDefault(alert.Status.FolderID, folderID)
		// The recorded folder is only a hint: Enforce finds where the alert is now and moves it from there.
		if live, err := env.ro.FindAlertFolder(ctx, env.org, id, storedFolder); err == nil && live != "" {
			storedFolder = live
		}
	} else if folderID != "" {
		existing, err := env.ro.FindAlertByNameInFolder(env.org, folderID, spec.Name)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			id = existing.AlertID
		}
	}
	if id == "" {
		return p, nil
	}
	stored, err := env.ro.GetAlertRaw(ctx, env.org, id)
	if openobserve.IsNotFoundError(err) || (err == nil && stored == nil) {
		p.note("alert %s is gone from OpenObserve, so Enforce creates it again", id)
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	p.exists = true
	diffs, err := plan.Alert(spec, stored, folderNameOf(ctx, env.ro, env.org, "alerts", storedFolder), wantFolder)
	p.diffs = diffs
	return p, err
}

// noteMissingDestinations notes each named alert destination the server does not have, such as one that is itself in DryRun.
func noteMissingDestinations(ctx context.Context, env dryRunEnv, p *dryRunPlan, names []string) error {
	if len(names) == 0 {
		return nil
	}
	list, err := env.ro.ListDestinationsRaw(ctx, env.org, "alert")
	if err != nil {
		return err
	}
	for _, name := range names {
		if findNamed(list, name, false) == nil {
			p.note("destination %s does not exist in OpenObserve (it may be in DryRun too), so Enforce's write would be refused until it does", name)
		}
	}
	return nil
}

// configuredOrg is the organization name a resource asks for, as the reconcilers resolve it.
func configuredOrg(specOrg string, config *o2operator.OpenObserveConfig) string {
	return firstNonEmpty(specOrg, config.Spec.Organization, "default")
}

// orgMoveChange is the delete Enforce makes in the organization an object was last written to, when its organization changed.
func orgMoveChange(old, kind, id, org string) o2operator.PlannedChange {
	return rawChange("organizations."+old+"."+kind+"."+id, "exists", "deleted by Enforce, which writes it to "+org+" instead")
}

// sameRecordedOrg reports whether a recorded organization is the resolved one; none recorded counts as the same.
func sameRecordedOrg(recorded, org string) bool {
	return recorded == "" || strings.EqualFold(recorded, org)
}

func (r *AlertTemplateReconciler) dryRunKind(t *o2operator.OpenObserveAlertTemplate) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: t.Spec.ConfigRef, specOrg: t.Spec.Org,
			left: leftIf(t.Status.ObservedGeneration > 0, "alert template %s in organization %s", t.Spec.Name, t.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				list, err := env.ro.ListTemplatesRaw(ctx, env.org)
				if err != nil {
					return nil, err
				}
				found := findNamed(list, t.Spec.Name, false)
				if found == nil {
					return &dryRunPlan{}, nil
				}
				diffs, err := plan.Template(t.Spec, found)
				return &dryRunPlan{exists: true, diffs: diffs}, err
			}}
	}
}

func (r *DestinationReconciler) dryRunKind(d *o2operator.OpenObserveDestination) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: d.Spec.ConfigRef, specOrg: d.Spec.Org,
			left: leftIf(d.Status.ObservedGeneration > 0, "destination %s in organization %s", d.Spec.Name, d.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				if b := unresolvedCredentials(openobserve.PlaceholderPaths(d.Spec)); b != nil {
					return unresolvedPlan(b), nil
				}
				if err := r.validateDestination(d); err != nil {
					return unknownPlan("Enforce stops with %s: %v", o2operator.ReasonValidationError, err), nil
				}
				headers, err := r.resolveHeadersFrom(ctx, d)
				if err != nil {
					return nil, err
				}
				if headers != nil {
					if b := unresolvedOutbound(nil, headers.sources); b != nil {
						return unresolvedPlan(b), nil
					}
				}
				p, err := planDestination(ctx, env, d, headers)
				return p, headers.scrub(err)
			}}
	}
}

// planDestination compares a destination, its headersFrom resolved, with the one of its name; resolved values are never shown.
func planDestination(ctx context.Context, env dryRunEnv, d *o2operator.OpenObserveDestination, headers *resolvedHeaders) (*dryRunPlan, error) {
	list, err := classifiedDestinations(ctx, env.ro, env.org)
	if err != nil {
		return nil, err
	}
	resolved := map[string]string{}
	if headers != nil {
		for _, h := range d.Spec.HeadersFrom {
			resolved[h.Name] = headers.headers[h.Name]
		}
	}
	want := headers.outbound(d).Spec
	p := &dryRunPlan{}
	if old := d.Status.Organization; d.Status.ObservedGeneration > 0 && sameServer(d.Status.Endpoint, serverOf(env.config)) && old != "" && old != env.org {
		p.extra = append(p.extra, rawChange("organizations."+old+".destinations."+d.Spec.Name, "exists",
			"deleted by Enforce once it is written to "+env.org))
	}
	for _, e := range list {
		if n, _ := e.body["name"].(string); n == d.Spec.Name {
			p.exists = true
			p.diffs, _, err = plan.Destination(want, e.body, e.pipeline, resolved)
			return p, err
		}
	}
	return p, nil
}

// destinationEntry is a listed destination and whether it is a pipeline destination.
type destinationEntry struct {
	body     map[string]interface{}
	pipeline bool
}

// classifiedDestinations lists alert and pipeline destinations, telling them apart by the module they are listed in, as o2 diff does.
func classifiedDestinations(ctx context.Context, ro *openobserve.Client, org string) ([]destinationEntry, error) {
	alerts, err := ro.ListDestinationsRaw(ctx, org, "alert")
	if err != nil {
		return nil, err
	}
	pipes, err := ro.ListDestinationsRaw(ctx, org, "pipeline")
	if err != nil {
		return nil, err
	}
	inAlerts := map[string]bool{}
	for _, d := range alerts {
		name, _ := d["name"].(string)
		inAlerts[name] = true
	}
	ignored := len(pipes) > 0
	for _, d := range pipes {
		name, _ := d["name"].(string)
		if !inAlerts[name] {
			ignored = false
		}
	}
	var out []destinationEntry
	for _, d := range alerts {
		typeName, _ := d["destination_type_name"].(string)
		template, _ := d["template"].(string)
		out = append(out, destinationEntry{body: d, pipeline: ignored && typeName != "" && template == ""})
	}
	if !ignored {
		for _, d := range pipes {
			out = append(out, destinationEntry{body: d, pipeline: true})
		}
	}
	return out, nil
}

func (r *FunctionReconciler) dryRunKind(f *o2operator.OpenObserveFunction) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: f.Spec.ConfigRef, specOrg: f.Spec.Org,
			left: leftIf(f.Status.OpenObserveFunctionID != "", "function %s in organization %s", f.Status.OpenObserveFunctionID, f.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				list, err := env.ro.ListFunctionsRaw(ctx, env.org)
				if err != nil {
					return nil, err
				}
				p := &dryRunPlan{}
				if old := f.Status.Organization; old != "" && old != env.org && f.Status.OpenObserveFunctionID != "" &&
					sameServer(f.Status.Endpoint, serverOf(env.config)) {
					p.extra = append(p.extra, orgMoveChange(old, "functions", f.Status.OpenObserveFunctionID, env.org))
				}
				found := findNamed(list, f.Spec.Name, false)
				if found == nil {
					return p, nil
				}
				p.exists = true
				p.diffs, err = plan.Function(f.Spec, found)
				return p, err
			}}
	}
}

func (r *FolderReconciler) dryRunKind(folder *o2operator.OpenObserveFolder) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: folder.Spec.ConfigRef, specOrg: folder.Spec.Org,
			left: leftIf(folder.Status.FolderID != "", "folder %s", folder.Status.FolderID),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				s := folder.Spec
				var found *openobserve.FolderResponse
				var err error
				managed := folder.Status.FolderID != ""
				if managed {
					found, err = env.ro.GetFolderByID(ctx, env.org, s.Type, folder.Status.FolderID)
					if openobserve.IsNotFoundError(err) {
						found, err = nil, nil
					}
				} else {
					found, err = env.ro.GetFolderByName(ctx, env.org, s.Type, s.Name)
				}
				if err != nil || found == nil {
					return &dryRunPlan{}, err
				}
				diffs, err := plan.Folder(s, *found)
				p := &dryRunPlan{exists: true, diffs: diffs}
				if !managed && !s.Adopt {
					adoptBlocked(p, o2operator.ReasonFolderExists, fmt.Sprintf("a %s folder named %q", s.Type, s.Name))
				}
				return p, err
			}}
	}
}

func (r *PipelineReconciler) dryRunKind(pl *o2operator.OpenObservePipeline) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: pl.Spec.ConfigRef, specOrg: pl.Spec.Org,
			left: leftIf(pl.Status.OpenObservePipelineID != "", "pipeline %s in organization %s", pl.Status.OpenObservePipelineID, pl.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				list, err := env.ro.ListPipelinesRaw(ctx, env.org)
				if err != nil {
					return nil, err
				}
				var found map[string]interface{}
				for _, item := range list {
					id, _ := item["pipeline_id"].(string)
					if id == "" {
						id, _ = item["id"].(string)
					}
					if id != "" && id == pl.Status.OpenObservePipelineID {
						found = item
					}
				}
				p := &dryRunPlan{}
				if old := pl.Status.Organization; old != "" && old != env.org {
					if pl.Status.OpenObservePipelineID != "" && sameServer(pl.Status.Endpoint, serverOf(env.config)) {
						p.extra = append(p.extra, orgMoveChange(old, "pipelines", pl.Status.OpenObservePipelineID, env.org))
					}
					found = nil
				}
				if found == nil {
					// The server stores pipeline names in lower case.
					found = findNamed(list, pl.Spec.Name, true)
				}
				if found == nil {
					return p, nil
				}
				p.exists = true
				p.diffs, err = plan.Pipeline(pl.Spec, found)
				return p, err
			}}
	}
}

func (r *DashboardReconciler) dryRunKind(d *o2operator.OpenObserveDashboard) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: d.Spec.ConfigRef, specOrg: d.Spec.Org,
			left: leftIf(d.Status.DashboardID != "", "dashboard %s in organization %s", d.Status.DashboardID, d.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) { return planDashboard(ctx, env, d) }}
	}
}

// planDashboard finds the dashboard by its recorded ID or by title in the spec's folder, and compares it, folder included.
func planDashboard(ctx context.Context, env dryRunEnv, d *o2operator.OpenObserveDashboard) (*dryRunPlan, error) {
	p := &dryRunPlan{}
	var moved bool
	env.org, moved = syncOrg(d.Status.Organization, d.Status.AppliedOrg, configuredOrg(d.Spec.Org, env.config), env.org)
	if moved && d.Status.DashboardID != "" {
		p.extra = append(p.extra, orgMoveChange(d.Status.Organization, "dashboards", d.Status.DashboardID, env.org))
	}
	folderName := plan.FolderOrDefault(d.Spec.FolderName)
	folderID := "default"
	if folderName != "default" {
		f, err := env.ro.GetFolderByName(ctx, env.org, "dashboards", folderName)
		if err != nil {
			return nil, err
		}
		if f == nil {
			p.extra = append(p.extra, folderToCreate("dashboards", folderName))
			folderID = ""
		} else {
			folderID = f.FolderID
		}
	}
	id, current := "", folderID
	if d.Status.DashboardID != "" && !moved {
		id = d.Status.DashboardID
		// The GET body carries no folder, so it is found as Enforce finds it, falling back to the recorded folder.
		found, err := env.ro.FindDashboardFolder(ctx, env.org, id, d.Status.FolderID)
		current = firstNonEmpty(found, d.Status.FolderID, folderID)
		if err != nil {
			current = firstNonEmpty(d.Status.FolderID, folderID)
		}
	} else if folderID != "" {
		existing, err := env.ro.GetDashboardByTitle(ctx, env.org, folderID, d.Spec.Title)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			id = existing.DashboardID
		}
	}
	if id == "" {
		return p, nil
	}
	dash, _, err := env.ro.GetDashboardRaw(ctx, env.org, id)
	if err != nil && !openobserve.IsNotFoundError(err) {
		return nil, err
	}
	if dash == nil {
		p.note("dashboard %s is gone from OpenObserve, so Enforce creates it again", id)
		return p, nil
	}
	p.exists = true
	if p.diffs, err = plan.Dashboard(d.Spec, dash, folderName); err != nil {
		return nil, err
	}
	// An empty folderID is a folder Enforce creates first, so the dashboard always moves into it.
	if folderID == "" || !plan.SameFolderID(current, folderID) {
		p.diffs = append(p.diffs, plan.Diff{Path: []string{"folderName"}, Server: folderNameOf(ctx, env.ro, env.org, "dashboards", current), File: folderName})
		plan.SortDiffs(p.diffs)
	}
	return p, nil
}

func (r *StreamReconciler) dryRunKind(stream *o2operator.OpenObserveStream) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: stream.Spec.ConfigRef, specOrg: stream.Spec.Org,
			left: leftIf(stream.Status.EffectiveName != "", "the settings of stream %s in organization %s", stream.Status.EffectiveName, stream.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				s := stream.Spec
				if s.StreamType == "" {
					s.StreamType = "logs"
				}
				current, err := env.ro.GetStreamDetails(ctx, env.org, s.StreamType, s.Name)
				if err != nil || current == nil {
					return &dryRunPlan{}, err
				}
				diffs, err := plan.Stream(s, *current)
				p := &dryRunPlan{exists: true, diffs: diffs}
				managed := stream.Status.EffectiveName == s.Name && sameRecordedOrg(stream.Status.Organization, env.org) &&
					sameServer(stream.Status.Endpoint, serverOf(env.config))
				if !managed && !s.Adopt {
					adoptBlocked(p, o2operator.ReasonStreamExists, fmt.Sprintf("a %s stream named %q", s.StreamType, s.Name))
				}
				return p, err
			}}
	}
}

func (r *SavedViewReconciler) dryRunKind(view *o2operator.OpenObserveSavedView) func() dryRunKind {
	return func() dryRunKind {
		return dryRunKind{ref: view.Spec.ConfigRef, specOrg: view.Spec.Org,
			left: leftIf(view.Status.ViewID != "", "saved view %s in organization %s", view.Status.ViewID, view.Status.Organization),
			plan: func(ctx context.Context, env dryRunEnv) (*dryRunPlan, error) {
				s := view.Spec
				viewType := savedViewType(view)
				id := view.Status.ViewID
				if id == "" {
					existing, err := env.ro.FindSavedView(ctx, env.org, viewType, s.Name)
					if err != nil || existing == nil {
						return &dryRunPlan{}, err
					}
					id = existing.ViewID
				}
				stored, err := env.ro.GetSavedView(ctx, env.org, id)
				if err != nil || stored == nil {
					return &dryRunPlan{}, err
				}
				diffs, err := plan.SavedView(s, *stored)
				p := &dryRunPlan{exists: true, diffs: diffs}
				if view.Status.ViewID == "" && !s.Adopt {
					adoptBlocked(p, o2operator.ReasonSavedViewExists, fmt.Sprintf("a %s saved view named %q", viewType, s.Name))
				}
				return p, err
			}}
	}
}
