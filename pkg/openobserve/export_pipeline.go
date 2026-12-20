package openobserve

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// pipelineSourceAlias names the source node in PipelineComparable, whatever ID the server or the builder gave it.
const pipelineSourceAlias = "@source"

// PipelineSpecFromServer maps a stored pipeline (an item of GET /api/{org}/pipelines) to a Pipeline spec.
// A scheduled pipeline's query becomes its first node, which the operator turns back into the query source.
func PipelineSpecFromServer(p map[string]interface{}) (o2operator.OpenObservePipelineSpec, []ExportNote, error) {
	spec := o2operator.OpenObservePipelineSpec{
		Name:        jsonString(p, "name"),
		Description: jsonString(p, "description"),
		Enabled:     jsonBool(p, "enabled"),
		Nodes:       []o2operator.PipelineNode{},
	}
	source := jsonObject(p, "source")
	nodes, _ := p["nodes"].([]interface{})
	input, inputIdx := pipelineInputNode(nodes)
	inputData := jsonObject(input, "data")
	spec.Source.SourceType = jsonString(source, "source_type")
	if spec.Source.SourceType == "" {
		spec.Source.SourceType = "realtime"
	}
	spec.Source.StreamType = firstNonEmpty(jsonString(inputData, "stream_type"), jsonString(source, "stream_type"), "logs")
	inputID := jsonString(input, "id")
	sourceID := inputID
	if spec.Source.SourceType == "scheduled" {
		node, err := pipelineQueryNode(input)
		if err != nil {
			return spec, nil, fmt.Errorf("pipeline %q: %w", spec.Name, err)
		}
		spec.Nodes = append(spec.Nodes, node)
	} else {
		spec.Source.StreamName = firstNonEmpty(jsonString(inputData, "stream_name"), jsonString(source, "stream_name"))
		// The operator names a real-time source node after its stream, so edges from the stored source move to it.
		sourceID = "source-" + spec.Source.StreamName
	}
	for i, item := range nodes {
		n, _ := item.(map[string]interface{})
		if i == inputIdx || n == nil {
			continue
		}
		node, err := pipelineNodeFromServer(n)
		if err != nil {
			return spec, nil, fmt.Errorf("pipeline %q: %w", spec.Name, err)
		}
		spec.Nodes = append(spec.Nodes, node)
	}
	var notes []ExportNote
	edges, _ := p["edges"].([]interface{})
	for _, item := range edges {
		e, _ := item.(map[string]interface{})
		edge := o2operator.PipelineEdge{ID: jsonString(e, "id"), Source: jsonString(e, "source"), Target: jsonString(e, "target")}
		if edge.Source == inputID {
			edge.Source = sourceID
		}
		if jsonString(e, "source_handle") != "" {
			notes = append(notes, ExportNote{Path: []string{"edges"}, Comment: fmt.Sprintf("edge %s leaves output %q of its node, which the CRD cannot say", edge.ID, jsonString(e, "source_handle"))})
		}
		spec.Edges = append(spec.Edges, edge)
	}
	return spec, notes, nil
}

// pipelineInputNode returns the stored source node, the one with io_type input, and its index; else the first node.
func pipelineInputNode(nodes []interface{}) (map[string]interface{}, int) {
	for i, item := range nodes {
		if n, ok := item.(map[string]interface{}); ok && jsonString(n, "io_type") == "input" {
			return n, i
		}
	}
	if len(nodes) > 0 {
		n, _ := nodes[0].(map[string]interface{})
		return n, 0
	}
	return nil, -1
}

// pipelineQueryNode turns a scheduled pipeline's stored source into the query node the operator reads its query from.
func pipelineQueryNode(input map[string]interface{}) (o2operator.PipelineNode, error) {
	data := jsonObject(input, "data")
	cfg := map[string]interface{}{}
	for _, k := range []string{"stream_type", "query_condition", "trigger_condition", "tz_offset", "delay"} {
		if v, ok := data[k]; ok && v != nil {
			cfg[k] = withoutNulls(v)
		}
	}
	raw, err := rawExtension(cfg)
	if err != nil {
		return o2operator.PipelineNode{}, err
	}
	id := jsonString(input, "id")
	if id == "" {
		id = "query-source"
	}
	return o2operator.PipelineNode{ID: id, Type: "query", Name: jsonString(jsonObject(input, "meta"), "name"), Config: raw}, nil
}

// pipelineNodeFromServer maps a stored processing or output node; the org and type tags the operator adds are left out.
func pipelineNodeFromServer(n map[string]interface{}) (o2operator.PipelineNode, error) {
	data := jsonObject(n, "data")
	node := o2operator.PipelineNode{
		ID:     jsonString(n, "id"),
		Type:   jsonString(data, "node_type"),
		IOType: jsonString(n, "io_type"),
	}
	cfg, err := rawExtension(stripNodeData(node.Type, data))
	if err != nil {
		return node, err
	}
	node.Config = cfg
	if meta := jsonObject(n, "meta"); len(meta) > 0 {
		node.Name = jsonString(meta, "name")
		for _, k := range sortedKeys(meta) {
			if k == "name" {
				continue
			}
			if node.Meta == nil {
				node.Meta = map[string]string{}
			}
			node.Meta[k] = jsonString(meta, k)
		}
	}
	if pos := jsonObject(n, "position"); pos != nil {
		x, _ := jsonFloat(pos, "x")
		y, _ := jsonFloat(pos, "y")
		node.Position = &o2operator.NodePosition{X: x, Y: y}
	}
	if node.Style, err = rawExtension(n["style"]); err != nil {
		return node, err
	}
	return node, nil
}

// stripNodeData drops the node fields the operator sets itself (node type, org, stream type tag).
func stripNodeData(nodeType string, data map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(data))
	for k, v := range data {
		out[k] = v
	}
	delete(out, "node_type")
	delete(out, "org_id")
	if nodeType == "stream" {
		delete(out, "type")
	}
	return withoutNulls(out).(map[string]interface{})
}

// withoutNulls drops null object fields, which the server writes for every unset option, at any depth
func withoutNulls(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x))
		for k, item := range x {
			if item != nil {
				out[k] = withoutNulls(item)
			}
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, item := range x {
			out[i] = withoutNulls(item)
		}
		return out
	}
	return v
}

// PipelineComparable reduces a pipeline spec to what a stored pipeline is compared on: names, the source, each node's
// settings by ID, and the edges with the source node under one alias, so a spec and an export compare equal.
func PipelineComparable(spec o2operator.OpenObservePipelineSpec) (map[string]interface{}, error) {
	sourceType := firstNonEmpty(spec.Source.SourceType, "realtime")
	out := map[string]interface{}{
		"name":        strings.ToLower(spec.Name),
		"description": spec.Description,
		"enabled":     spec.Enabled,
		"source":      map[string]interface{}{"streamType": firstNonEmpty(spec.Source.StreamType, "logs"), "sourceType": sourceType},
	}
	aliases := map[string]bool{}
	start := 0
	if sourceType == "scheduled" {
		query, alias, skip, err := pipelineComparableQuery(spec)
		if err != nil {
			return nil, err
		}
		out["query"], aliases[alias], start = query, true, skip
	} else {
		out["source"].(map[string]interface{})["streamName"] = spec.Source.StreamName
		aliases["source-"+spec.Source.StreamName] = true
	}
	nodes := map[string]interface{}{}
	incoming := map[string]bool{}
	for _, e := range spec.Edges {
		incoming[e.Target] = true
	}
	var edges []string
	for _, n := range spec.Nodes[start:] {
		data, err := nodeConfig(n)
		if err != nil {
			return nil, err
		}
		entry := map[string]interface{}{"type": n.Type, "name": n.Name, "data": normalizeNodeData(n.Type, data)}
		if n.IOType != "" {
			entry["ioType"] = n.IOType
		}
		if n.Position != nil {
			entry["position"] = map[string]interface{}{"x": n.Position.X, "y": n.Position.Y}
		}
		nodes[n.ID] = entry
		if !incoming[n.ID] {
			edges = append(edges, pipelineSourceAlias+"->"+n.ID)
		}
	}
	for _, e := range spec.Edges {
		src := e.Source
		if aliases[src] {
			src = pipelineSourceAlias
		}
		edges = append(edges, src+"->"+e.Target)
	}
	sort.Strings(edges)
	edgeList := make([]interface{}, 0, len(edges))
	for _, e := range edges {
		edgeList = append(edgeList, e)
	}
	out["nodes"], out["edges"] = nodes, edgeList
	return out, nil
}

// pipelineComparableQuery returns a scheduled pipeline's query settings in the server's form, the ID its source node
// gets, and how many leading nodes the query used.
func pipelineComparableQuery(spec o2operator.OpenObservePipelineSpec) (map[string]interface{}, string, int, error) {
	if spec.Source.QueryCondition != nil {
		payload := (&Client{}).buildPipelinePayload("default", &o2operator.OpenObservePipeline{Spec: *spec.DeepCopy()})
		return map[string]interface{}{
			"query_condition":   payload.Source.QueryCondition,
			"trigger_condition": payload.Source.TriggerCondition,
			"tz_offset":         payload.Source.TzOffset,
			"delay":             payload.Source.Delay,
		}, "query-source", 0, nil
	}
	if len(spec.Nodes) == 0 || spec.Nodes[0].Type != "query" {
		return map[string]interface{}{}, "query-source", 0, nil
	}
	cfg, err := nodeConfig(spec.Nodes[0])
	if err != nil {
		return nil, "", 0, err
	}
	query := map[string]interface{}{}
	for _, k := range []string{"query_condition", "trigger_condition", "tz_offset", "delay"} {
		if v, ok := cfg[k]; ok {
			query[k] = v
		}
	}
	if tc, ok := query["trigger_condition"].(map[string]interface{}); ok {
		normalizeTriggerFrequency(tc)
	}
	return query, spec.Nodes[0].ID, 1, nil
}

// nodeConfig decodes a node's config, or its data when it has no config, as the operator does.
func nodeConfig(n o2operator.PipelineNode) (map[string]interface{}, error) {
	var raw *runtime.RawExtension
	switch {
	case n.Config != nil && len(n.Config.Raw) > 0:
		raw = n.Config
	case n.Data != nil && len(n.Data.Raw) > 0:
		raw = n.Data
	default:
		return map[string]interface{}{}, nil
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(raw.Raw, &out); err != nil {
		return nil, fmt.Errorf("node %q: invalid config: %w", n.ID, err)
	}
	return out, nil
}

// normalizeNodeData applies the operator's node rewrites without the generated condition IDs.
func normalizeNodeData(nodeType string, data map[string]interface{}) map[string]interface{} {
	out := stripNodeData(nodeType, data)
	switch nodeType {
	case "condition":
		if v, ok := out["condition"]; ok {
			out["conditions"] = v
			delete(out, "condition")
		}
		if list, ok := out["conditions"].([]interface{}); ok {
			out["conditions"] = map[string]interface{}{"and": list}
		}
	case "function":
		if v, ok := out["function"]; ok {
			out["name"] = v
			delete(out, "function")
		}
	case "remote_stream":
		return map[string]interface{}{"destination_name": firstNonEmpty(jsonString(out, "destination_name"), "openobserve")}
	}
	return out
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
