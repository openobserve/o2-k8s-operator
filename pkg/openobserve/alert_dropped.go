package openobserve

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// AlertDroppedFields reads a synced alert back and returns the spec paths of optional settings the server did not keep.
func (c *Client) AlertDroppedFields(ctx context.Context, org, alertID, folderID string, alert *o2operator.OpenObserveAlert) ([]string, error) {
	payload, err := alertPayloadIn(org, folderID, alert)
	if err != nil {
		return nil, err
	}
	desired, err := toJSONMap(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal alert: %w", err)
	}
	if realTime, _ := desired["is_real_time"].(bool); realTime {
		// Recovery settings are stripped from a real-time alert on purpose, so their absence is not a drop.
		for _, k := range append([]string{"notify_on_recovery"}, alertRecoveryKeys...) {
			delete(desired, k)
		}
	}
	stored, err := c.GetAlertRaw(ctx, org, alertID)
	if err != nil {
		return nil, err
	}
	return DroppedAlertFields(desired, stored), nil
}

// DroppedAlertFields lists, as spec paths, the optional alert settings desired sets that stored lacks or holds differently.
func DroppedAlertFields(desired, stored map[string]interface{}) []string {
	var dropped []string
	check := func(prefix string, want, have map[string]interface{}, keys []string) {
		for _, k := range keys {
			v, set := want[k]
			if !set || v == nil {
				continue
			}
			if !storedAs(v, have[k]) {
				dropped = append(dropped, specPath(prefix+k))
			}
		}
	}
	check("", desired, stored, alertOptionalKeys)
	wantQC, _ := desired["query_condition"].(map[string]interface{})
	haveQC, _ := stored["query_condition"].(map[string]interface{})
	check("query_condition.", wantQC, haveQC, alertQueryOptionalKeys)
	wantAgg, _ := wantQC["aggregation"].(map[string]interface{})
	haveAgg, _ := haveQC["aggregation"].(map[string]interface{})
	check("query_condition.aggregation.", wantAgg, haveAgg, alertAggregationOptionalKeys)
	wantTC, _ := desired["trigger_condition"].(map[string]interface{})
	haveTC, _ := stored["trigger_condition"].(map[string]interface{})
	check("trigger_condition.", wantTC, haveTC, alertTriggerOptionalKeys)
	sort.Strings(dropped)
	return dropped
}

// storedAs reports whether the server kept want: equal values, lists of scalars in any order, objects as a superset.
func storedAs(want, have interface{}) bool {
	if have == nil {
		return isZeroJSON(want)
	}
	switch w := want.(type) {
	case map[string]interface{}:
		h, ok := have.(map[string]interface{})
		if !ok {
			return false
		}
		for k, v := range w {
			if v != nil && !storedAs(v, h[k]) {
				return false
			}
		}
		return true
	case []interface{}:
		h, ok := have.([]interface{})
		if !ok || len(h) != len(w) {
			return false
		}
		return reflect.DeepEqual(sortedJSON(w), sortedJSON(h))
	}
	return reflect.DeepEqual(want, have)
}

// isZeroJSON reports a value a server may store as absent: "", false, 0, an empty list or object.
func isZeroJSON(v interface{}) bool {
	switch t := v.(type) {
	case string:
		return t == ""
	case bool:
		return !t
	case float64:
		return t == 0
	case []interface{}:
		return len(t) == 0
	case map[string]interface{}:
		return len(t) == 0
	}
	return v == nil
}

func sortedJSON(list []interface{}) []string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = fmt.Sprint(v)
	}
	sort.Strings(out)
	return out
}

// specPath turns a server key path such as trigger_condition.warning_threshold into spec.triggerCondition.warningThreshold.
func specPath(serverPath string) string {
	parts := strings.Split(serverPath, ".")
	for i, p := range parts {
		words := strings.Split(p, "_")
		for j := 1; j < len(words); j++ {
			if words[j] != "" {
				words[j] = strings.ToUpper(words[j][:1]) + words[j][1:]
			}
		}
		parts[i] = strings.Join(words, "")
	}
	return "spec." + strings.Join(parts, ".")
}
