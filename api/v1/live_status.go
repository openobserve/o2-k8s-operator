package v1

import "time"

// ConditionHealthy is the condition a status read-back sets from the object's live state on the server; it never changes Ready.
const ConditionHealthy = "Healthy"

// StatusReadbackAnnotation set to "false" turns read-back off for one object and removes Healthy and the live fields.
const StatusReadbackAnnotation = "openobserve.ai/status-readback"

// Alert states of status.state, read back from the server's alert list.
const (
	AlertStateFiring   = "firing"
	AlertStateOK       = "ok"
	AlertStateError    = "error"
	AlertStateDisabled = "disabled"
	AlertStateSilenced = "silenced"
)

// StreamFreshWindow is how recent a stream's newest persisted data must be for Healthy=True, whatever the spec says.
const StreamFreshWindow = 24 * time.Hour
