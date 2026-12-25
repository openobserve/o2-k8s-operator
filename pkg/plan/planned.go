package plan

import (
	"strings"

	o2types "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// Action is Create when the object does not exist, Update when it differs, and NoChange otherwise
func Action(exists bool, diffs []Diff) string {
	switch {
	case !exists:
		return o2types.PlanActionCreate
	case len(diffs) > 0:
		return o2types.PlanActionUpdate
	}
	return o2types.PlanActionNoChange
}

// Changes renders diffs as status.plannedChanges entries with the redaction FormatDiff applies; truncated is true when
// entries or values were cut to the limits of api/v1
func Changes(prefix string, diffs []Diff) ([]o2types.PlannedChange, bool) {
	truncated := len(diffs) > o2types.PlannedChangesLimit
	if truncated {
		diffs = diffs[:o2types.PlannedChangesLimit]
	}
	var out []o2types.PlannedChange
	for _, d := range diffs {
		// The "..." a cut value ends with counts within the limit.
		path, server, file, secret, cut := shownValues(prefix, d, o2types.PlannedValueLimit-3)
		if secret {
			out = append(out, o2types.PlannedChange{Path: path, Secret: true})
			continue
		}
		truncated = truncated || cut
		out = append(out, o2types.PlannedChange{Path: path, Server: strings.ToValidUTF8(server, ""), Desired: strings.ToValidUTF8(file, "")})
	}
	return out, truncated
}
