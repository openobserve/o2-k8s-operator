package plan

import (
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// AlertServerKeys are raw alert fields the server maintains, or that say where the alert lives
var AlertServerKeys = map[string]bool{
	"id": true, "owner": true, "last_triggered_at": true, "last_satisfied_at": true, "updated_at": true,
	"last_edited_by": true, "folder_id": true, "org_id": true,
}

// PipelineServerKeys are raw pipeline fields the server maintains
var PipelineServerKeys = map[string]bool{"id": true, "pipeline_id": true, "version": true, "org": true, "paused_at": true, "last_error": true, "updated_at": true}

// CompositeServerKeys are raw composite fields the server maintains or that say where the composite lives
var CompositeServerKeys = map[string]bool{
	"id": true, "folderId": true, "folder_id": true, "owner": true, "children": true, "evaluation": true,
	"scheduler_job_present": true, "last_triggered_at": true, "last_satisfied_at": true, "updated_at": true, "last_edited_by": true,
}

// SLOServerKeys are raw SLO fields the server maintains or that say where the SLO lives
var SLOServerKeys = map[string]bool{
	"id": true, "org": true, "folder_id": true, "owner": true, "definition_generation": true, "groups_reserved": true, "status": true,
}

// SyntheticServerKeys are raw synthetic fields the server maintains or that say where the check lives
var SyntheticServerKeys = map[string]bool{
	"id": true, "org_id": true, "folder_id": true, "owner": true, "created_at": true, "updated_at": true, "next_run_at": true,
	"last_triggered_at": true, "last_check_status": true, "environments": true,
}

// RawDiffs compares a raw body with the stored object; only fields the file sets, null included, are compared
func RawDiffs(body, stored map[string]interface{}, ignore map[string]bool, secret func([]string) bool) []Diff {
	return Compare(body, stored, Rules{Partial: EveryField, Ignore: ignore, Secret: secret, NullSet: true})
}

// RawDestinationSecret is true for the fields of a raw destination body that may hold credentials
func RawDestinationSecret(path []string) bool {
	return len(path) > 0 && (path[0] == "headers" || path[0] == "url" || path[0] == "metadata")
}

// DashboardRawIgnore are the raw dashboard fields the server maintains, title and description aside
func DashboardRawIgnore() map[string]bool {
	ignore := map[string]bool{}
	for _, k := range openobserve.DashboardServerKeys() {
		ignore[k] = k != "title" && k != "description"
	}
	return ignore
}

// WrapConditionLists returns body with condition nodes' plain condition lists in the {"and": [...]} form the server stores
func WrapConditionLists(body map[string]interface{}) map[string]interface{} {
	nodes, _ := body["nodes"].([]interface{})
	out := make(map[string]interface{}, len(body))
	for k, v := range body {
		out[k] = v
	}
	wrapped := make([]interface{}, len(nodes))
	for i, item := range nodes {
		wrapped[i] = item
		node, _ := item.(map[string]interface{})
		data, _ := node["data"].(map[string]interface{})
		list, isList := data["conditions"].([]interface{})
		if data["node_type"] != "condition" || !isList {
			continue
		}
		nodeCopy, dataCopy := map[string]interface{}{}, map[string]interface{}{}
		for k, v := range node {
			nodeCopy[k] = v
		}
		for k, v := range data {
			dataCopy[k] = v
		}
		dataCopy["conditions"] = map[string]interface{}{"and": list}
		nodeCopy["data"] = dataCopy
		wrapped[i] = nodeCopy
	}
	if nodes != nil {
		out["nodes"] = wrapped
	}
	return out
}

// CanonicalCompositeBody puts a raw body's expression in the server's canonical form, for comparing
func CanonicalCompositeBody(body map[string]interface{}) map[string]interface{} {
	cond, ok := body["composite_condition"].(map[string]interface{})
	if !ok {
		return body
	}
	expr, _ := cond["expression"].(string)
	canonical, err := openobserve.CanonicalCompositeExpression(expr)
	if err != nil {
		return body
	}
	out := map[string]interface{}{}
	for k, v := range body {
		out[k] = v
	}
	c := map[string]interface{}{}
	for k, v := range cond {
		c[k] = v
	}
	c["expression"] = canonical
	out["composite_condition"] = c
	return out
}

// SyntheticRawDiffs compares a raw check body with the stored one, showing values only after the export's credential redaction
func SyntheticRawDiffs(body, stored map[string]interface{}) ([]Diff, error) {
	rf, err := ToGeneric(body)
	if err != nil {
		return nil, err
	}
	rs, err := ToGeneric(stored)
	if err != nil {
		return nil, err
	}
	openobserve.RedactSyntheticCredentials(rf)
	openobserve.RedactSyntheticCredentials(rs)
	return Compare(body, stored, Rules{Partial: EveryField, Ignore: SyntheticServerKeys, Secret: syntheticSecretPath,
		Redacted: &RedactedPair{File: rf, Server: rs}, NullSet: true}), nil
}
