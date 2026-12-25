package plan

import (
	"encoding/json"
	"sort"
	"strings"

	o2types "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// AlertKeepUnset are the Alert spec fields an update leaves as stored when the file does not set them
var AlertKeepUnset = map[string]bool{
	"template": true, "pendingPeriodSec": true, "notifyOnRecovery": true, "recoveryDestinations": true,
	"keepFiringFor": true, "suppressRepeats": true, "warningDestinations": true, "runbookUrl": true, "priority": true,
	"tags": true, "createsIncident": true, "workflows": true, "oncallTeam": true,
	"queryCondition.promqlWarningValue": true, "queryCondition.promqlRuleMode": true,
	"queryCondition.promqlMultiAlert": true, "queryCondition.sloCondition": true,
	"queryCondition.aggregation.warningValue": true, "queryCondition.aggregation.multiAlert": true,
	"triggerCondition.warningThreshold": true, "triggerCondition.notifyOnWarning": true,
}

// SingletonIgnore are the spec fields that say how a singleton is managed, not what it holds
var SingletonIgnore = map[string]bool{"configRef": true, "org": true, "managementPolicy": true, "resetOnDelete": true}

// FolderOrDefault is name, or "default" for none
func FolderOrDefault(name string) string {
	if name == "" {
		return "default"
	}
	return name
}

// SameFolderID compares folder IDs, "" being the default folder
func SameFolderID(a, b string) bool {
	return orDefaultFolder(a) == orDefaultFolder(b)
}

func orDefaultFolder(id string) string {
	if id == "" {
		return "default"
	}
	return id
}

// Template compares an AlertTemplate spec with the template the server lists
func Template(want o2types.OpenObserveAlertTemplateSpec, found map[string]interface{}) ([]Diff, error) {
	// Only email templates have a title; the server stores none for the others.
	if want.Type != "email" {
		want.Title = ""
	}
	return CompareSpecs(want, openobserve.TemplateSpecFromServer(found), Rules{KeepUnset: map[string]bool{"kind": true}})
}

// Destination compares a Destination spec, its headersFrom already resolved into resolved, with the stored destination body;
// secrets are the credential strings of both sides, for removal from error messages
func Destination(want o2types.OpenObserveDestinationSpec, body map[string]interface{}, pipeline bool, resolved map[string]string) ([]Diff, []string, error) {
	server, serverNotes, err := openobserve.DestinationSpecFromServer(body, pipeline)
	if err != nil {
		return nil, nil, err
	}
	if want.Type == "" || want.Type == "http" {
		want.Method = strings.ToLower(want.Method)
		if want.Method == "" {
			want.Method = "post"
		}
	}
	secrets := secretPaths(serverNotes)
	if _, fileNotes, err := openobserve.DestinationSpecFromServer(destinationAsStored(want), pipeline); err == nil {
		for k := range secretPaths(fileNotes) {
			secrets[k] = true
		}
	}
	secret := func(path []string) bool {
		return secrets[strings.Join(path, ".")] || (len(path) > 0 && path[0] == "headers")
	}
	// A resolved header is compared byte for byte and never shown, since the newline trim and reference display are for files.
	exact := func(path []string) bool {
		if len(path) != 2 || path[0] != "headers" {
			return false
		}
		_, ok := resolved[path[1]]
		return ok
	}
	diffs, err := CompareSpecs(want, server, Rules{KeepUnset: map[string]bool{"outputFormat": true, "metadata": true}, Secret: secret, Exact: exact})
	withholdResolved(diffs, resolved)
	return diffs, SpecSecrets(secret, want, server), err
}

// destinationAsStored puts the secret-bearing fields of a spec in the server's form, to find which are secret
func destinationAsStored(spec o2types.OpenObserveDestinationSpec) map[string]interface{} {
	headers := map[string]interface{}{}
	for k, v := range spec.Headers {
		headers[k] = v
	}
	meta := map[string]interface{}{}
	for k, v := range spec.Metadata {
		meta[k] = v
	}
	return map[string]interface{}{"name": spec.Name, "type": spec.Type, "url": spec.URL, "headers": headers, "metadata": meta}
}

func secretPaths(notes []openobserve.ExportNote) map[string]bool {
	out := map[string]bool{}
	for _, n := range notes {
		if n.Secret {
			out[strings.Join(n.Path, ".")] = true
		}
	}
	return out
}

// withholdResolved hides both sides of every header difference whose name, in any letter case, headersFrom resolved
func withholdResolved(diffs []Diff, resolved map[string]string) {
	for i, d := range diffs {
		if len(d.Path) < 2 || d.Path[0] != "headers" {
			continue
		}
		for name := range resolved {
			if strings.EqualFold(name, d.Path[1]) {
				diffs[i] = Diff{Path: d.Path, Secret: true}
			}
		}
	}
}

// Function compares a Function spec with the function the server lists
func Function(want o2types.OpenObserveFunctionSpec, found map[string]interface{}) ([]Diff, error) {
	return CompareSpecs(want, openobserve.FunctionSpecFromServer(found), Rules{})
}

// Folder compares a Folder spec with the folder of its type and name
func Folder(want o2types.OpenObserveFolderSpec, found openobserve.FolderResponse) ([]Diff, error) {
	return CompareSpecs(want, openobserve.FolderSpecFromServer(found, want.Type), Rules{KeepUnset: map[string]bool{"icon": true}})
}

// Alert compares an Alert spec with the stored alert; serverFolder and wantFolder are folder names, "default" for none
func Alert(spec o2types.OpenObserveAlertSpec, stored map[string]interface{}, serverFolder, wantFolder string) ([]Diff, error) {
	server, _, err := openobserve.AlertSpecFromServer(stored, serverFolder)
	if err != nil {
		return nil, err
	}
	want, err := openobserve.CanonicalAlertSpec(spec)
	if err != nil {
		return nil, err
	}
	want.FolderName = wantFolder
	server.FolderName = FolderOrDefault(server.FolderName)
	keep := map[string]bool{}
	for k := range AlertKeepUnset {
		keep[k] = true
	}
	// The server derives a SQL alert's aggregation from the query and an update keeps it.
	keep["queryCondition.aggregation"] = want.QueryCondition.Type == "sql"
	return CompareSpecs(want, server, Rules{KeepUnset: keep})
}

// Pipeline compares a Pipeline spec with the pipeline the server lists
func Pipeline(spec o2types.OpenObservePipelineSpec, found map[string]interface{}) ([]Diff, error) {
	if spec.Source.StreamType == "" {
		spec.Source.StreamType = "logs"
	}
	if spec.Source.SourceType == "" {
		spec.Source.SourceType = "realtime"
	}
	server, _, err := openobserve.PipelineSpecFromServer(found)
	if err != nil {
		return nil, err
	}
	want, err := openobserve.PipelineComparable(spec)
	if err != nil {
		return nil, err
	}
	have, err := openobserve.PipelineComparable(server)
	if err != nil {
		return nil, err
	}
	return Compare(want, have, Rules{Partial: func(path []string) bool {
		return (len(path) >= 3 && path[0] == "nodes") || (len(path) >= 2 && path[0] == "query")
	}}), nil
}

// Dashboard compares a Dashboard spec with the stored dashboard in the folder named folderName
func Dashboard(spec o2types.OpenObserveDashboardSpec, dash map[string]interface{}, folderName string) ([]Diff, error) {
	server, err := openobserve.DashboardSpecFromServer(dash, folderName)
	if err != nil {
		return nil, err
	}
	spec.FolderName = folderName
	server.FolderName = folderName
	return CompareSpecs(DashboardComparable(spec), DashboardComparable(server), Rules{
		Partial: func(path []string) bool { return len(path) >= 2 && path[0] == "dashboard" }, NullSet: true,
	})
}

// DashboardComparable is a dashboard spec with its dashboard JSON as an object, without the fields the server keeps
func DashboardComparable(spec o2types.OpenObserveDashboardSpec) map[string]interface{} {
	body := map[string]interface{}{}
	_ = json.Unmarshal(spec.Dashboard.Raw, &body)
	description := spec.Description
	// The operator sends the dashboard JSON's own description when the spec has none.
	if d, ok := body["description"].(string); ok && description == "" {
		description = d
	}
	for _, k := range openobserve.DashboardServerKeys() {
		delete(body, k)
	}
	return map[string]interface{}{"title": spec.Title, "description": description, "folderName": spec.FolderName, "dashboard": body}
}

// Stream lists the settings an update of the stream would change, as the operator's delta decides them
func Stream(spec o2types.OpenObserveStreamSpec, current openobserve.StreamDetails) ([]Diff, error) {
	if spec.StreamType == "" {
		spec.StreamType = "logs"
	}
	_, changed := openobserve.StreamSettingsDelta(&spec, &current.Settings)
	file, err := ToGeneric(spec)
	if err != nil {
		return nil, err
	}
	server, err := ToGeneric(openobserve.StreamSpecFromServer(current))
	if err != nil {
		return nil, err
	}
	var out []Diff
	for _, field := range changed {
		have := server[field]
		if have == nil {
			have = zeroLike(file[field])
		}
		out = append(out, Diff{Path: []string{field}, Server: have, File: file[field]})
	}
	return out, nil
}

// zeroLike is the empty value of v's JSON type, shown for a setting the server leaves at zero
func zeroLike(v interface{}) interface{} {
	switch v.(type) {
	case []interface{}:
		return []interface{}{}
	case float64:
		return 0
	case bool:
		return false
	}
	return nil
}

// SavedView compares a SavedView spec with the stored view
func SavedView(spec o2types.OpenObserveSavedViewSpec, stored openobserve.SavedView) ([]Diff, error) {
	if spec.ViewType == "" {
		spec.ViewType = "logs"
	}
	server, err := openobserve.SavedViewSpecFromServer(stored)
	if err != nil {
		return nil, err
	}
	return CompareSpecs(savedViewComparable(spec), savedViewComparable(server), Rules{})
}

// savedViewComparable is a view's name, type and data as plain JSON
func savedViewComparable(spec o2types.OpenObserveSavedViewSpec) map[string]interface{} {
	var data interface{}
	_ = json.Unmarshal(spec.Data.Raw, &data)
	return map[string]interface{}{"name": spec.Name, "viewType": strings.ToLower(spec.ViewType), "data": data}
}

// CompositeAlert compares the body a CompositeAlert spec sends, for the folder named wantFolder, with the stored composite in haveFolder
func CompositeAlert(body openobserve.CompositeAlertWrite, wantFolder string, current *openobserve.CompositeAlert, haveFolder string) ([]Diff, error) {
	return CompareSpecs(compositeComparable(body, wantFolder), compositeComparable(compositeStoredWrite(current), haveFolder), Rules{})
}

// compositeComparable is a composite body as plain fields, with the expression in the server's canonical form
func compositeComparable(w openobserve.CompositeAlertWrite, folder string) map[string]interface{} {
	expr := w.CompositeCondition.Expression
	if canonical, err := openobserve.CanonicalCompositeExpression(expr); err == nil {
		expr = canonical
	}
	return map[string]interface{}{
		"name": w.Name, "description": w.Description, "enabled": w.Enabled, "destinations": w.Destinations, "template": w.Template,
		"contextAttributes": w.ContextAttributes, "silence": w.TriggerCondition.Silence, "pendingPeriodSec": w.PendingPeriodSec,
		"priority": w.Priority, "tags": w.Tags, "expression": expr, "warningCountsAsFiring": w.CompositeCondition.WarningCountsAsFiring,
		"staleChildPolicy": w.CompositeCondition.StaleChildPolicy, "folderName": FolderOrDefault(folder),
	}
}

// compositeStoredWrite is the write body that would reproduce a stored composite
func compositeStoredWrite(ca *openobserve.CompositeAlert) openobserve.CompositeAlertWrite {
	w := openobserve.CompositeAlertWrite{
		Name: ca.Name, Enabled: ca.Enabled, Destinations: ca.Destinations, ContextAttributes: ca.ContextAttributes,
		PendingPeriodSec: ca.PendingPeriodSec, Priority: ca.Priority, Tags: ca.Tags, CompositeCondition: ca.CompositeCondition,
	}
	if ca.Description != nil {
		w.Description = *ca.Description
	}
	if ca.Template != nil {
		w.Template = *ca.Template
	}
	w.TriggerCondition.Silence = ca.TriggerCondition.Silence
	return w
}

// SLO compares an SLO spec, its alert indicator resolved to alertID and its folder named wantFolder, with the stored SLO in haveFolder
func SLO(spec o2types.OpenObserveSLOSpec, wantFolder, alertID string, current *openobserve.SLO, haveFolder string) ([]Diff, error) {
	server, err := openobserve.SLOSpecFromServer(current, haveFolder)
	if err != nil {
		return nil, err
	}
	spec.FolderName = wantFolder
	server.FolderName = FolderOrDefault(server.FolderName)
	if spec.SliceIntervalSecs == 300 {
		spec.SliceIntervalSecs = 0
	}
	if spec.SLI.Alert != nil {
		spec.SLI.Alert = &o2types.SLOAlertIndicator{AlertID: alertID}
	}
	return CompareSpecs(spec, server, Rules{})
}

// Synthetic compares a Synthetic spec, for the folder named wantFolder, with the stored check in haveFolder; want and stored are
// the check bodies with credentials, of which only those that differ are listed, never shown
func Synthetic(spec o2types.OpenObserveSyntheticSpec, wantFolder string, want map[string]interface{}, current *openobserve.Synthetic,
	stored map[string]interface{}, haveFolder string) ([]Diff, error) {
	server, _, err := openobserve.SyntheticSpecFromServer(current, haveFolder)
	if err != nil {
		return nil, err
	}
	server.FolderName = FolderOrDefault(server.FolderName)
	normalized, err := comparableSyntheticSpec(spec)
	if err != nil {
		return nil, err
	}
	normalized.FolderName = wantFolder
	diffs, err := CompareSpecs(normalized, server, Rules{Partial: func(path []string) bool { return len(path) > 0 && path[0] == "config" },
		Secret: syntheticSpecSecretPath})
	if err != nil {
		return nil, err
	}
	return append(diffs, credentialDiffs(want, stored)...), nil
}

// comparableSyntheticSpec is a spec in the form an export gives, so credentials, which the server may not return, are not compared
func comparableSyntheticSpec(spec o2types.OpenObserveSyntheticSpec) (o2types.OpenObserveSyntheticSpec, error) {
	body := openobserve.SyntheticFromSpec(&spec, func(string, string) (string, bool) { return "", false })
	out, _, err := openobserve.SyntheticSpecFromServer(body, spec.FolderName)
	if err != nil {
		return out, err
	}
	out.FolderName = spec.FolderName
	return out, nil
}

// credentialDiffs lists the credentials the file and the server both have and that differ, never showing them
func credentialDiffs(want, stored map[string]interface{}) []Diff {
	have := map[string]string{}
	for _, c := range openobserve.SyntheticCredentials(stored) {
		have[c.Path] = c.Value
	}
	var out []Diff
	for _, c := range openobserve.SyntheticCredentials(want) {
		server := have[c.Path]
		if openobserve.IsSecretPlaceholder(c.Value) || server == "" || openobserve.IsSecretPlaceholder(server) || server == c.Value {
			continue
		}
		out = append(out, Diff{Path: strings.Split(c.Path, "."), Server: "", File: "", Secret: true})
	}
	SortDiffs(out)
	return out
}

// SyntheticSecrets lists the credential strings of raw check bodies, for removal from error messages
func SyntheticSecrets(bodies ...map[string]interface{}) []string {
	var out []string
	for _, body := range bodies {
		redacted, err := ToGeneric(body)
		if err != nil {
			continue
		}
		openobserve.RedactSyntheticCredentials(redacted)
		out = append(out, SecretStrings(body, redacted, syntheticSecretPath)...)
	}
	return out
}

// syntheticSpecSecretPath is true for credentials in a Synthetic spec's config; its auth, cookies and variables only name Secrets
func syntheticSpecSecretPath(path []string) bool {
	return len(path) > 0 && path[0] == "config" && syntheticSecretPath(path)
}

// syntheticSecretPath is true for raw check fields that hold or may hold credentials
func syntheticSecretPath(path []string) bool {
	if len(path) == 0 {
		return false
	}
	switch path[0] {
	case "auth", "cookies", "variables":
		return true
	case "config":
		for _, p := range path {
			if p == "headers" || p == "secrets" || p == "auth" {
				return true
			}
		}
	}
	return false
}

// AnomalyAlert compares an AnomalyAlert spec with the stored anomaly alert, folders aside; FolderDiff compares those
func AnomalyAlert(spec o2types.OpenObserveAnomalyAlertSpec, current map[string]interface{}) ([]Diff, error) {
	stored, _, err := openobserve.AnomalyAlertSpecFromServer(current, "")
	if err != nil {
		return nil, err
	}
	want, err := openobserve.AnomalyAlertSpecCanonical(&spec)
	if err != nil {
		return nil, err
	}
	want.FolderName, want.FolderID = "", ""
	return CompareSpecs(want, stored, Rules{})
}

// Downtime compares a Downtime spec, its targets resolved, with the stored downtime, folders aside; FolderDiff compares those
func Downtime(spec o2types.OpenObserveDowntimeSpec, targets []openobserve.DowntimeTarget, current *openobserve.Downtime) ([]Diff, error) {
	stored, _, err := openobserve.DowntimeSpecFromServer(current, "")
	if err != nil {
		return nil, err
	}
	want, err := openobserve.DowntimeSpecCanonical(&spec, targets)
	if err != nil {
		return nil, err
	}
	want.FolderName, want.FolderID = "", ""
	return CompareSpecs(want, stored, Rules{})
}

// FolderDiff compares the folder a file names (name or ID, "" for default), which resolves to resolvedID or "" when it does not
// exist, with the stored folder ID
func FolderDiff(ref, resolvedID, storedID string) []Diff {
	if resolvedID != "" && SameFolderID(resolvedID, storedID) {
		return nil
	}
	return []Diff{{Path: []string{"folder"}, Server: orDefaultFolder(storedID), File: orDefaultFolder(ref)}}
}

// IncidentIntegration compares an IncidentIntegration spec with the stored integration; its token never takes part
func IncidentIntegration(spec o2types.OpenObserveIncidentIntegrationSpec, current openobserve.IncidentIntegration) ([]Diff, error) {
	stored, _ := openobserve.IncidentIntegrationSpecFromServer(current)
	enabled := spec.Enabled == nil || *spec.Enabled
	if spec.SourceType == "" {
		spec.SourceType = "auto"
	}
	spec.Enabled = &enabled
	spec.TokenSecretRef, spec.RotateToken = nil, 0
	return CompareSpecs(spec, stored, Rules{})
}

// RegexPattern compares a RegexPattern spec with the stored pattern; the server keeps a pattern's description, so it is not compared
func RegexPattern(spec o2types.OpenObserveRegexPatternSpec, current openobserve.RegexPattern) ([]Diff, error) {
	return CompareSpecs(spec, openobserve.RegexPatternSpecFromServer(current), Rules{Ignore: map[string]bool{"description": true}})
}

// StreamPatternAssociation compares the policy and apply point of an association with the existing one
func StreamPatternAssociation(want, existing openobserve.PatternAssociation) []Diff {
	file := map[string]interface{}{"policy": want.Policy, "applyAt": orDefaultString(want.ApplyAt, "AtIngestion")}
	server := map[string]interface{}{"policy": existing.Policy, "applyAt": orDefaultString(existing.ApplyAt, "AtIngestion")}
	return Compare(file, server, Rules{})
}

func orDefaultString(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// IngestionToken compares an IngestionToken spec's name, description and enabled switch with the stored token
func IngestionToken(spec o2types.OpenObserveIngestionTokenSpec, current openobserve.IngestionToken) ([]Diff, error) {
	stored, _ := openobserve.IngestionTokenSpecFromServer(current)
	enabled := spec.Enabled == nil || *spec.Enabled
	want := o2types.OpenObserveIngestionTokenSpec{Name: spec.Name, Description: spec.Description, Enabled: &enabled}
	return CompareSpecs(want, stored, Rules{KeepUnset: map[string]bool{"description": true}})
}

// ServiceAccount compares a ServiceAccount spec with the stored account and its custom roles, read only when the spec sets some
func ServiceAccount(spec o2types.OpenObserveServiceAccountSpec, current openobserve.ServiceAccount, storedRoles []string) ([]Diff, error) {
	have, _ := openobserve.ServiceAccountSpecFromServer(current, storedRoles)
	want := o2types.OpenObserveServiceAccountSpec{Email: strings.ToLower(spec.Email), FirstName: spec.FirstName, LastName: spec.LastName,
		CustomRoles: SortedCopy(spec.CustomRoles)}
	return CompareSpecs(want, have, Rules{})
}

// Role compares a Role's desired permissions and users with the role's current ones; users is read only when the spec lists users
func Role(spec o2types.OpenObserveRoleSpec, org string, desired, current []openobserve.FGAPermission, users []string) ([]Diff, error) {
	have := openobserve.RoleSpecFromServer(spec.Name, org, current, users)
	want := openobserve.RoleSpecFromServer(spec.Name, org, desired, nil)
	want.Users, have.Users = LowerSorted(spec.Users), LowerSorted(have.Users)
	if spec.Users == nil {
		have.Users = nil
	}
	return CompareSpecs(want, have, Rules{})
}

// Group compares a Group's roles, resolved and sorted, and users with the stored group
func Group(spec o2types.OpenObserveGroupSpec, roles []string, current openobserve.FGAGroup) ([]Diff, error) {
	have := openobserve.GroupSpecFromServer(current)
	want := o2types.OpenObserveGroupSpec{Name: spec.Name, Roles: roles, Users: LowerSorted(spec.Users)}
	if spec.Users == nil {
		have.Users = nil
	}
	return CompareSpecs(want, have, Rules{})
}

// LowerSorted is a member list in the lowercase form OpenObserve keeps, sorted; nil stays nil
func LowerSorted(in *[]string) *[]string {
	if in == nil {
		return nil
	}
	out := make([]string, len(*in))
	for i, s := range *in {
		out[i] = strings.ToLower(strings.TrimSpace(s))
	}
	sort.Strings(out)
	return &out
}

// SortedCopy is a sorted copy of in; nil and empty stay nil
func SortedCopy(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// OncallTeam compares a canonical OncallTeam spec with the team as an export reads it; parts the spec leaves out are kept
func OncallTeam(want, stored o2types.OpenObserveOncallTeamSpec) ([]Diff, error) {
	return CompareSpecs(want, stored, Rules{KeepUnset: map[string]bool{"schedule": true, "escalationPolicy": true, "channel": true}})
}

// OncallOwnershipRule compares the team a rule routes to with the stored rule's
func OncallOwnershipRule(teamID string, current openobserve.OncallOwnershipRule) []Diff {
	if current.TeamID == teamID {
		return nil
	}
	return []Diff{{Path: []string{"team"}, Server: current.TeamID, File: teamID}}
}

// OrgSettings compares the settings an OrgSettings spec sets with the organization's
func OrgSettings(spec o2types.OpenObserveOrgSettingsSpec, got openobserve.OrgSettings) ([]Diff, error) {
	server, _ := openobserve.OrgSettingsSpecFromServer(got)
	// Settings the file leaves out are kept by the server, so only the ones it sets are compared.
	return CompareSpecs(spec, server, Rules{Ignore: SingletonIgnore, Partial: func(path []string) bool { return len(path) == 1 }})
}

// AlertCalibration compares an AlertCalibrationConfig spec with the organization's config
func AlertCalibration(spec o2types.OpenObserveAlertCalibrationConfigSpec, got openobserve.AlertCalibrationConfig) ([]Diff, error) {
	return CompareSpecs(openobserve.AlertCalibrationFromSpec(&spec), got, Rules{})
}

// OncallRouting compares the resolved default team with the organization's
func OncallRouting(teamID string, got openobserve.OncallRoutingConfig) []Diff {
	have := ""
	if got.DefaultTeamID != nil {
		have = *got.DefaultTeamID
	}
	return Compare(map[string]interface{}{"defaultTeamId": teamID}, map[string]interface{}{"defaultTeamId": have}, Rules{})
}

// FleetSettings compares a FleetSettings spec with the organization's, the built-in defaults filled in on both sides
func FleetSettings(spec o2types.OpenObserveFleetSettingsSpec, got openobserve.FleetOrgSettings) ([]Diff, error) {
	want, have := openobserve.FleetOrgSettingsFromSpec(&spec), got
	// Null is the built-in default, which the server stores, so both sides are compared with the defaults filled in.
	want.FleetDefaults, have.FleetDefaults = openobserve.FleetSettingsWithDefaults(want.FleetDefaults), openobserve.FleetSettingsWithDefaults(have.FleetDefaults)
	sort.Strings(want.RestrictedComponents)
	have.RestrictedComponents = append([]string{}, have.RestrictedComponents...)
	sort.Strings(have.RestrictedComponents)
	return CompareSpecs(want, have, Rules{})
}

// CollectorYAML compares collector YAML by content, hiding credential values; YAML that does not parse is compared, hidden, as
// text. parse turns YAML into JSON values, a stream of several documents into the list of them.
func CollectorYAML(file, server string, parse func(string) (interface{}, error)) []Diff {
	f, ferr := parse(file)
	s, serr := parse(server)
	if ferr != nil || serr != nil {
		return Compare(map[string]interface{}{"yaml": file}, map[string]interface{}{"yaml": server},
			Rules{Secret: func([]string) bool { return true }})
	}
	rf, fok := redactedYAML(file, parse)
	rs, sok := redactedYAML(server, parse)
	rules := Rules{Secret: openobserve.FleetConfigSecretPath}
	if !fok || !sok {
		rules.Secret = func([]string) bool { return true }
	}
	rules.Redacted = &RedactedPair{File: map[string]interface{}{"yaml": rf}, Server: map[string]interface{}{"yaml": rs}}
	return Compare(map[string]interface{}{"yaml": f}, map[string]interface{}{"yaml": s}, rules)
}

// CollectorYAMLSecrets lists the credentials of collector YAML, for removal from error messages
func CollectorYAMLSecrets(text string, parse func(string) (interface{}, error)) []string {
	v, err := parse(text)
	if err != nil {
		return nil
	}
	redacted, _ := redactedYAML(text, parse)
	return SecretStrings(v, redacted, openobserve.FleetConfigSecretPath)
}

// redactedYAML is collector YAML parsed after the export's redaction; ok is false when the redaction cannot read it
func redactedYAML(text string, parse func(string) (interface{}, error)) (interface{}, bool) {
	if strings.TrimSpace(text) == "" {
		return nil, true
	}
	out, _, err := openobserve.FleetConfigYAMLRedact(text)
	if err != nil {
		return nil, false
	}
	v, err := parse(out)
	return v, err == nil
}

// PendingFleetVersion is the desired version shown for a configuration not published yet
func PendingFleetVersion(configID string) map[string]interface{} {
	return map[string]interface{}{"config": configID, "version": "latest, once published"}
}

// Fleet compares a fleet's settings and, when desired is not nil, the version it should run with the stored fleet
func Fleet(settings openobserve.FleetSettings, current *openobserve.Fleet, desired interface{}) ([]Diff, error) {
	file := map[string]interface{}{"settings": settings}
	server := map[string]interface{}{"settings": current.Settings}
	if desired != nil {
		server["desired"] = current.Desired()
		file["desired"] = desired
	}
	fg, err := ToGeneric(file)
	if err != nil {
		return nil, err
	}
	sg, err := ToGeneric(server)
	if err != nil {
		return nil, err
	}
	return Compare(fg, sg, Rules{}), nil
}
