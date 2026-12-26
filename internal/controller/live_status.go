package controller

import (
	"context"
	"math"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// bytesPerMiB converts the stream list's sizes, which the server reports in MiB as floats.
const bytesPerMiB = 1024 * 1024

// alertLiveFields are the alert status fields a read-back sets.
type alertLiveFields struct {
	State                            string
	LastTriggeredAt, LastSatisfiedAt *int64
	LastTriggered, LastSatisfied     *metav1.Time
}

// sloLiveFields are the SLO status fields a read-back sets.
type sloLiveFields struct {
	Attainment, Budget, BurnRate string
	MeasuredAt                   *metav1.Time
}

// streamLiveFields are the stream status fields a read-back sets.
type streamLiveFields struct {
	Docs, Size, Compressed *int64
	LastIngested           *metav1.Time
}

// alertLive reads the alert's state from one list of the organization's alerts per pass.
func alertLive(rb *Readback, a *o2operator.OpenObserveAlert, org string) liveKind {
	st := &a.Status
	return liveKind{
		fields: func() any {
			return alertLiveFields{st.State, copyInt(st.LastTriggeredAt), copyInt(st.LastSatisfiedAt), st.LastTriggeredTime.DeepCopy(), st.LastSatisfiedTime.DeepCopy()}
		},
		clear: func() {
			st.State, st.LastTriggeredAt, st.LastSatisfiedAt, st.LastTriggeredTime, st.LastSatisfiedTime = "", nil, nil, nil, nil
		},
		copyTo: func(dst liveObject) {
			d := &dst.(*o2operator.OpenObserveAlert).Status
			d.State, d.LastTriggeredAt, d.LastSatisfiedAt = st.State, copyInt(st.LastTriggeredAt), copyInt(st.LastSatisfiedAt)
			d.LastTriggeredTime, d.LastSatisfiedTime = st.LastTriggeredTime.DeepCopy(), st.LastSatisfiedTime.DeepCopy()
		},
		target: func() string { return st.Endpoint + "|" + orDefault(st.Organization, org) + "|" + st.OpenObserveID },
		read: func(ctx context.Context, ro *openobserve.Client) (bool, error) {
			// The organization the alert was synced into, which a changed Config may no longer name.
			org := orDefault(st.Organization, org)
			list, err := cachedList(rb, rb.listKey(ro, org, "alerts"), listNotBefore(st.LastSyncTime), func() (*openobserve.AlertLiveList, error) {
				return ro.ListAlertLiveStates(ctx, org)
			})
			if err != nil {
				return false, err
			}
			return applyAlertLive(a, list), nil
		},
	}
}

// applyAlertLive sets the alert's live fields and Healthy from the list, false when the list has no state for it; a
// firing alert is Healthy=False.
func applyAlertLive(a *o2operator.OpenObserveAlert, list *openobserve.AlertLiveList) bool {
	st, gen := &a.Status, a.Generation
	var item *openobserve.AlertLiveState
	for i := range list.List {
		if list.List[i].AlertID == st.OpenObserveID {
			item = &list.List[i]
			break
		}
	}
	switch {
	case item == nil:
		// Values from another or a previous alert must not stand for this one.
		st.State, st.LastTriggeredAt, st.LastSatisfiedAt, st.LastTriggeredTime, st.LastSatisfiedTime = "", nil, nil, nil, nil
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve's alert list does not include the alert")
		return false
	case list.StatusUnavailable:
		// The server's live read failed, so its blank fields are not news; the last values are kept.
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve could not read the alert's run state")
		return false
	}
	st.LastTriggeredAt, st.LastTriggeredTime = microsTime(item.LastTriggeredAt)
	st.LastSatisfiedAt, st.LastSatisfiedTime = microsTime(item.LastSatisfiedAt)
	switch {
	case item.Enabled != nil && !*item.Enabled:
		st.State = o2operator.AlertStateDisabled
		setHealthy(&st.Conditions, gen, metav1.ConditionTrue, o2operator.ReasonDisabled, "The alert is disabled in OpenObserve")
	case item.Muted():
		st.State = o2operator.AlertStateSilenced
		setHealthy(&st.Conditions, gen, metav1.ConditionTrue, o2operator.ReasonSilenced, "A downtime mutes the alert")
	case item.LastOutcome == "firing":
		st.State = o2operator.AlertStateFiring
		setHealthy(&st.Conditions, gen, metav1.ConditionFalse, o2operator.ReasonFiring, "The alert's last evaluation fired")
	case item.LastOutcome == "error" || item.LastOutcome == "notify_failed":
		st.State = o2operator.AlertStateError
		setHealthy(&st.Conditions, gen, metav1.ConditionFalse, o2operator.ReasonEvaluationFailed, "The alert's last run ended with "+item.LastOutcome)
	case item.LastOutcome == "normal" || item.LastOutcome == "succeeded":
		st.State = o2operator.AlertStateOK
		setHealthy(&st.Conditions, gen, metav1.ConditionTrue, o2operator.ReasonNotFiring, "The alert's last evaluation did not fire")
	case item.LastOutcome == "" && (st.LastTriggeredAt != nil || st.LastSatisfiedAt != nil):
		// The alert has run, so the server is one that does not report outcomes (before v0.92.0).
		st.State = ""
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve does not report the alert's run outcome; it needs v0.92.0 or later")
	case item.LastOutcome == "":
		st.State = ""
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonNotEvaluated, "The alert has not run yet")
	default:
		st.State = ""
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve reported an outcome the operator does not know: "+item.LastOutcome)
	}
	return true
}

// sloLive reads the SLO's measurement from one list of the organization's SLOs per pass.
func sloLive(rb *Readback, s *o2operator.OpenObserveSLO, org string) liveKind {
	st := &s.Status
	return liveKind{
		fields: func() any {
			return sloLiveFields{st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, st.MeasuredAt.DeepCopy()}
		},
		clear: func() {
			st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, st.MeasuredAt = "", "", "", nil
		},
		copyTo: func(dst liveObject) {
			d := &dst.(*o2operator.OpenObserveSLO).Status
			d.Attainment, d.ErrorBudgetRemaining, d.BurnRate, d.MeasuredAt = st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, st.MeasuredAt.DeepCopy()
		},
		// The definition generation is part of the target: the server restarts measurement on each one.
		target: func() string {
			return orDefault(st.Organization, org) + "|" + st.SloID + "|" + strconv.FormatInt(st.DefinitionGeneration, 10)
		},
		read: func(ctx context.Context, ro *openobserve.Client) (bool, error) {
			// The organization the SLO was synced into, which a changed Config may no longer name.
			org := orDefault(st.Organization, org)
			list, err := cachedList(rb, rb.listKey(ro, org, "slos"), listNotBefore(st.LastSyncTime), func() ([]openobserve.SLOLiveState, error) {
				return ro.ListSLOLiveStates(ctx, org)
			})
			if err != nil {
				return false, err
			}
			return applySLOLive(s, list), nil
		},
	}
}

// applySLOLive sets the SLO's figures and Healthy, false when the list does not include it; an error budget at or
// below 0 is Healthy=False.
func applySLOLive(s *o2operator.OpenObserveSLO, list []openobserve.SLOLiveState) bool {
	st, gen := &s.Status, s.Generation
	var item *openobserve.SLOLiveState
	for i := range list {
		if list[i].ID == st.SloID {
			item = &list[i]
			break
		}
	}
	if item == nil {
		st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, st.MeasuredAt = "", "", "", nil
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve's SLO list does not include the SLO")
		return false
	}
	m := item.Status
	if m == nil {
		st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, st.MeasuredAt = "", "", "", nil
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonNotMeasured, "OpenObserve has not measured the SLO yet")
		return true
	}
	st.MeasuredAt = nil
	if m.ComputedAt != nil && *m.ComputedAt > 0 {
		st.MeasuredAt = &metav1.Time{Time: time.Unix(*m.ComputedAt, 0)}
	}
	st.Attainment, st.ErrorBudgetRemaining, st.BurnRate = decimal(m.SLI), decimal(m.ErrorBudgetRemaining), decimal(m.BurnRate)
	switch {
	case m.NoData || m.SLI == nil || m.ErrorBudgetRemaining == nil:
		// The server's figures then describe a fraction of the window, so none is shown.
		st.Attainment, st.ErrorBudgetRemaining, st.BurnRate = "", "", ""
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonNotMeasured, "OpenObserve measured too little of the SLO's window to report it")
	case *m.ErrorBudgetRemaining <= 0:
		setHealthy(&st.Conditions, gen, metav1.ConditionFalse, o2operator.ReasonBudgetExhausted, "The SLO has spent its error budget")
	default:
		setHealthy(&st.Conditions, gen, metav1.ConditionTrue, o2operator.ReasonWithinBudget, "The SLO has error budget left")
	}
	return true
}

// streamLive reads the stream's size and freshness from one list of the organization's streams of its type per pass.
func streamLive(rb *Readback, s *o2operator.OpenObserveStream, org string) liveKind {
	st := &s.Status
	return liveKind{
		fields: func() any {
			return streamLiveFields{copyInt(st.DocCount), copyInt(st.StorageSizeBytes), copyInt(st.CompressedSizeBytes), st.LastIngestedTime.DeepCopy()}
		},
		clear: func() {
			st.DocCount, st.StorageSizeBytes, st.CompressedSizeBytes, st.LastIngestedTime = nil, nil, nil, nil
		},
		copyTo: func(dst liveObject) {
			d := &dst.(*o2operator.OpenObserveStream).Status
			d.DocCount, d.StorageSizeBytes, d.CompressedSizeBytes = copyInt(st.DocCount), copyInt(st.StorageSizeBytes), copyInt(st.CompressedSizeBytes)
			d.LastIngestedTime = st.LastIngestedTime.DeepCopy()
		},
		target: func() string { return st.Endpoint + "|" + orDefault(st.Organization, org) + "|" + st.EffectiveName },
		read: func(ctx context.Context, ro *openobserve.Client) (bool, error) {
			// The organization the stream was synced into, which a changed Config may no longer name.
			org := orDefault(st.Organization, org)
			list, err := cachedList(rb, rb.listKey(ro, org, "streams/"+s.Spec.StreamType), listNotBefore(st.LastSyncTime), func() ([]openobserve.StreamListItem, error) {
				return ro.ListStreamDetails(ctx, org, s.Spec.StreamType)
			})
			if err != nil {
				return false, err
			}
			return applyStreamLive(s, list, time.Now()), nil
		},
	}
}

// streamCreated clears the live figures of a stream the operator has just created, again when it was deleted in
// OpenObserve, since the new stream holds none of the old one's data; the sync's status write stores the result.
func (rb *Readback) streamCreated(s *o2operator.OpenObserveStream) {
	st := &s.Status
	if st.DocCount == nil && st.StorageSizeBytes == nil && st.CompressedSizeBytes == nil && st.LastIngestedTime == nil &&
		meta.FindStatusCondition(st.Conditions, o2operator.ConditionHealthy) == nil {
		return
	}
	k := streamLive(rb, s, st.Organization)
	rb.forget(liveKey(s, k))
	k.clear()
	setHealthy(&st.Conditions, s.Generation, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable,
		"The stream was created again in OpenObserve; its live status is read in the next pass")
}

// applyStreamLive sets the stream's figures and Healthy, false when the list does not include it: True when its newest
// persisted data is within StreamFreshWindow.
func applyStreamLive(s *o2operator.OpenObserveStream, list []openobserve.StreamListItem, now time.Time) bool {
	st, gen := &s.Status, s.Generation
	name := orDefault(st.EffectiveName, s.Spec.Name)
	var item *openobserve.StreamListItem
	for i := range list {
		if list[i].Name == name && (list[i].StreamType == "" || list[i].StreamType == s.Spec.StreamType) {
			item = &list[i]
			break
		}
	}
	if item == nil {
		st.DocCount, st.StorageSizeBytes, st.CompressedSizeBytes, st.LastIngestedTime = nil, nil, nil, nil
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve's stream list does not include the stream")
		return false
	}
	stats := item.Stats
	if !stats.Reported {
		// No statistics is not zero records, so nothing is shown rather than measured-looking zeros.
		st.DocCount, st.StorageSizeBytes, st.CompressedSizeBytes, st.LastIngestedTime = nil, nil, nil, nil
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "OpenObserve listed the stream without its statistics")
		return false
	}
	docs, size, compressed := stats.DocNum, mibToBytes(stats.StorageSize), mibToBytes(stats.CompressedSize)
	st.DocCount, st.StorageSizeBytes, st.CompressedSizeBytes = &docs, &size, &compressed
	_, st.LastIngestedTime = microsTime(&stats.DocTimeMax)
	// Measured from the server's microseconds; the status time is cut to the second.
	age := now.Sub(time.UnixMicro(stats.DocTimeMax))
	switch {
	case st.LastIngestedTime == nil || docs <= 0:
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonNoData, "OpenObserve reports no persisted data in the stream yet")
	case age < 0:
		setHealthy(&st.Conditions, gen, metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable, "The stream's newest record time is in the future, so its freshness cannot be told")
	case age <= o2operator.StreamFreshWindow:
		setHealthy(&st.Conditions, gen, metav1.ConditionTrue, o2operator.ReasonDataRecent, "The stream holds data from the last 24 hours")
	default:
		setHealthy(&st.Conditions, gen, metav1.ConditionFalse, o2operator.ReasonNoRecentData, "The stream's newest persisted data is older than 24 hours")
	}
	return true
}

// microsTime is a server time in Unix microseconds and the same time cut to the second a status time keeps; 0 is none.
func microsTime(us *int64) (*int64, *metav1.Time) {
	if us == nil || *us <= 0 {
		return nil, nil
	}
	v := *us
	return &v, &metav1.Time{Time: time.Unix(v/1_000_000, 0)}
}

// mibToBytes converts a size in MiB to bytes, rounded to a byte.
func mibToBytes(mib float64) int64 {
	if math.IsNaN(mib) || mib <= 0 {
		return 0
	}
	return int64(math.Round(mib * bytesPerMiB))
}

// decimal formats a figure rounded to three decimals, so a reading that moves less than that writes nothing.
func decimal(v *float64) string {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return ""
	}
	out := strconv.FormatFloat(math.Round(*v*1000)/1000, 'f', -1, 64)
	if out == "-0" {
		return "0"
	}
	return out
}

func copyInt(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
