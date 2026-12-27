package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

const alertListPath = "/api/v2/default/alerts"

// liveFixture is a fake cluster whose Ready Config points at a fake OpenObserve; objs get the server's URL.
func liveFixture(t *testing.T, handlers map[string]http.HandlerFunc, objs func(url string) []client.Object) (client.Client, *driftO2) {
	t.Helper()
	if _, ok := handlers["GET /api/organizations"]; !ok {
		handlers["GET /api/organizations"] = answer(orgsBody)
	}
	o2, url := driftServer(t, handlers)
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = o2operator.AddToScheme(scheme)
	config := &o2operator.OpenObserveConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"},
		Spec:       o2operator.OpenObserveConfigSpec{Endpoint: url, Organization: "default", CredentialsSecretRef: o2operator.SecretReference{Name: "creds"}},
		Status:     o2operator.OpenObserveConfigStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Connected"}}},
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	all := append(objs(url), config, secret)
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(all...).WithStatusSubresource(all...).Build(), o2
}

// syncedLiveAlert is an alert already in sync with the fake server, so a reconcile only reads back.
func syncedLiveAlert(name, id, url string) *o2operator.OpenObserveAlert {
	a := syncedAlert("")
	a.Name, a.UID, a.Generation = name, types.UID("uid-"+name), 1
	a.Status = o2operator.OpenObserveAlertStatus{
		OpenObserveID: id, Organization: "default", AppliedOrg: "default", Endpoint: url, ObservedGeneration: 1,
		// Synced a while before the tests' first list call, as a resource between resyncs is.
		LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Minute)},
		Conditions:   []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonSynced, Message: "in sync", ObservedGeneration: 1, LastTransitionTime: metav1.NewTime(time.Unix(1700000000, 0))}},
	}
	return a
}

func reconcileLiveAlert(t *testing.T, k8s client.Client, rb *Readback, name string) (*o2operator.OpenObserveAlert, ctrl.Result) {
	t.Helper()
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme(), Readback: rb}
	key := types.NamespacedName{Name: name, Namespace: "ns"}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	if err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveAlert{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	return got, res
}

func healthyOf(conds []metav1.Condition) *metav1.Condition {
	return meta.FindStatusCondition(conds, o2operator.ConditionHealthy)
}

func TestAlertLiveStateMapsToStateAndHealthy(t *testing.T) {
	muted := []byte(`{"id":"d1","name":"maintenance","ends_at":1}`)
	cases := []struct {
		name    string
		item    openobserve.AlertLiveState
		state   string
		healthy metav1.ConditionStatus
		reason  string
	}{
		{"firing", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "firing"}, "firing", metav1.ConditionFalse, o2operator.ReasonFiring},
		{"normal", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "normal"}, "ok", metav1.ConditionTrue, o2operator.ReasonNotFiring},
		{"succeeded", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "succeeded"}, "ok", metav1.ConditionTrue, o2operator.ReasonNotFiring},
		{"error", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "error"}, "error", metav1.ConditionFalse, o2operator.ReasonEvaluationFailed},
		{"notify failed", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "notify_failed"}, "error", metav1.ConditionFalse, o2operator.ReasonEvaluationFailed},
		{"disabled wins over firing", openobserve.AlertLiveState{Enabled: &no, LastOutcome: "firing"}, "disabled", metav1.ConditionTrue, o2operator.ReasonDisabled},
		{"silenced", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "firing", ActiveDowntime: muted}, "silenced", metav1.ConditionTrue, o2operator.ReasonSilenced},
		{"null downtime is not silenced", openobserve.AlertLiveState{Enabled: &yes, LastOutcome: "normal", ActiveDowntime: []byte("null")}, "ok", metav1.ConditionTrue, o2operator.ReasonNotFiring},
		{"never ran", openobserve.AlertLiveState{Enabled: &yes}, "", metav1.ConditionUnknown, o2operator.ReasonNotEvaluated},
		{"ran on a server without outcomes", openobserve.AlertLiveState{Enabled: &yes, LastTriggeredAt: ptrInt(1750000000000000)}, "", metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := syncedLiveAlert("a1", "A1", "")
			tc.item.AlertID = "A1"
			applyAlertLive(a, &openobserve.AlertLiveList{List: []openobserve.AlertLiveState{tc.item}})
			h := healthyOf(a.Status.Conditions)
			if a.Status.State != tc.state || h == nil || h.Status != tc.healthy || h.Reason != tc.reason {
				t.Fatalf("state %q Healthy %+v, want %q %s %s", a.Status.State, h, tc.state, tc.healthy, tc.reason)
			}
		})
	}
}

func TestAlertLiveStateUnknownWhenTheServerHasNone(t *testing.T) {
	for name, tc := range map[string]struct {
		list *openobserve.AlertLiveList
		kept string
	}{
		// An alert missing from the list has no live state, so nothing from before stands for it.
		"not listed": {&openobserve.AlertLiveList{List: []openobserve.AlertLiveState{{AlertID: "OTHER", Enabled: &yes, LastOutcome: "firing"}}}, ""},
		// The server's live read failed, so its blank fields are not news and the last values are kept.
		"status unavailable": {&openobserve.AlertLiveList{List: []openobserve.AlertLiveState{{AlertID: "A1", Enabled: &yes}}, StatusUnavailable: true}, o2operator.AlertStateOK},
	} {
		a := syncedLiveAlert("a1", "A1", "")
		a.Status.State = o2operator.AlertStateOK
		if applyAlertLive(a, tc.list) {
			t.Fatalf("%s: a list without the alert's state must be read again soon", name)
		}
		if h := healthyOf(a.Status.Conditions); h == nil || h.Status != metav1.ConditionUnknown || h.Reason != o2operator.ReasonStatusUnavailable {
			t.Fatalf("%s: Healthy = %+v", name, h)
		}
		if a.Status.State != tc.kept {
			t.Fatalf("%s: state %q, want %q", name, a.Status.State, tc.kept)
		}
	}
}

func TestAlertLiveTimesAreMicroseconds(t *testing.T) {
	triggered, satisfied := int64(1750000000123456), int64(1750000100000000)
	a := syncedLiveAlert("a1", "A1", "")
	applyAlertLive(a, &openobserve.AlertLiveList{List: []openobserve.AlertLiveState{{AlertID: "A1", Enabled: &yes, LastOutcome: "normal",
		LastTriggeredAt: &triggered, LastSatisfiedAt: &satisfied}}})
	st := a.Status
	if st.LastTriggeredAt == nil || *st.LastTriggeredAt != triggered || st.LastSatisfiedAt == nil || *st.LastSatisfiedAt != satisfied {
		t.Fatalf("the server's microseconds must be kept as they are: %v %v", st.LastTriggeredAt, st.LastSatisfiedAt)
	}
	if st.LastTriggeredTime == nil || !st.LastTriggeredTime.Equal(&metav1.Time{Time: time.Unix(1750000000, 0)}) {
		t.Fatalf("lastTriggeredTime = %v, want %v", st.LastTriggeredTime, time.Unix(1750000000, 0).UTC())
	}
	if st.LastSatisfiedTime == nil || st.LastSatisfiedTime.Unix() != 1750000100 {
		t.Fatalf("lastSatisfiedTime = %v", st.LastSatisfiedTime)
	}
}

func TestAlertReadbackListsOnceForManyAlerts(t *testing.T) {
	ids := []string{"A1", "A2", "A3", "A4"}
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing","last_triggered_at":1750000000000000},` +
			`{"alert_id":"A2","enabled":true,"last_outcome":"normal"},{"alert_id":"A3","enabled":false},{"alert_id":"A4","enabled":true,"last_outcome":"error"}]}`),
	}, func(url string) []client.Object {
		var out []client.Object
		for i, id := range ids {
			out = append(out, syncedLiveAlert(fmt.Sprintf("a%d", i+1), id, url))
		}
		return out
	})
	rb := NewReadback(true, 5*time.Minute)
	want := []string{"firing", "ok", "disabled", "error"}
	for i := range ids {
		got, _ := reconcileLiveAlert(t, k8s, rb, fmt.Sprintf("a%d", i+1))
		if got.Status.State != want[i] || healthyOf(got.Status.Conditions) == nil {
			t.Fatalf("alert %d: state %q, conditions %+v", i+1, got.Status.State, got.Status.Conditions)
		}
	}
	if n := o2.count("GET", alertListPath); n != 1 {
		t.Fatalf("%d alerts made %d list calls, want 1", len(ids), n)
	}
	for _, c := range o2.calls {
		if c.Method != http.MethodGet {
			t.Fatalf("read-back sent %s %s; it must never write to OpenObserve", c.Method, c.Path)
		}
	}
}

func TestAlertReadbackWritesNothingWhenNothingChanged(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"normal"}]}`),
	}, func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
	rb := NewReadback(true, 0)
	first, _ := reconcileLiveAlert(t, k8s, rb, "a1")
	if first.Status.State != "ok" {
		t.Fatalf("state = %q", first.Status.State)
	}
	second, _ := reconcileLiveAlert(t, k8s, rb, "a1")
	if second.ResourceVersion != first.ResourceVersion {
		t.Fatalf("an unchanged read wrote status: resourceVersion %s -> %s", first.ResourceVersion, second.ResourceVersion)
	}
	if n := o2.count("GET", alertListPath); n != 1 {
		t.Fatalf("the second read within one pass must use the cached list, got %d calls", n)
	}
}

func TestAlertReadbackFailureLeavesReadyUntouched(t *testing.T) {
	k8s, _ := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		},
	}, func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
	before := syncedLiveAlert("a1", "A1", "").Status.Conditions[0]
	got, _ := reconcileLiveAlert(t, k8s, NewReadback(true, 0), "a1")
	ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if ready == nil || ready.Status != before.Status || ready.Reason != before.Reason || ready.Message != before.Message ||
		!ready.LastTransitionTime.Equal(&before.LastTransitionTime) {
		t.Fatalf("Ready changed: %+v, was %+v", ready, before)
	}
	if h := healthyOf(got.Status.Conditions); h == nil || h.Status != metav1.ConditionUnknown || h.Reason != o2operator.ReasonReadbackFailed {
		t.Fatalf("Healthy = %+v", h)
	}
}

func TestReadbackOffRemovesHealthyAndLiveFields(t *testing.T) {
	stale := func(url string) *o2operator.OpenObserveAlert {
		a := syncedLiveAlert("a1", "A1", url)
		at := int64(1750000000000000)
		a.Status.State, a.Status.LastTriggeredAt, a.Status.LastTriggeredTime = o2operator.AlertStateFiring, &at, &metav1.Time{Time: time.Unix(1750000000, 0)}
		a.Status.Conditions = append(a.Status.Conditions, metav1.Condition{Type: o2operator.ConditionHealthy, Status: metav1.ConditionFalse,
			Reason: o2operator.ReasonFiring, LastTransitionTime: metav1.Now()})
		return a
	}
	cases := map[string]struct {
		rb       *Readback
		annotate bool
	}{
		"annotation":  {NewReadback(true, 0), true},
		"switch off":  {NewReadback(false, 0), false},
		"no readback": {nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
				"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing"}]}`),
			}, func(url string) []client.Object {
				a := stale(url)
				if tc.annotate {
					a.Annotations = map[string]string{o2operator.StatusReadbackAnnotation: "false"}
				}
				return []client.Object{a}
			})
			got, _ := reconcileLiveAlert(t, k8s, tc.rb, "a1")
			st := got.Status
			if st.State != "" || st.LastTriggeredAt != nil || st.LastTriggeredTime != nil || healthyOf(st.Conditions) != nil {
				t.Fatalf("read-back off must remove the live fields and Healthy, got %+v", st)
			}
			if !meta.IsStatusConditionTrue(st.Conditions, "Ready") {
				t.Fatal("turning read-back off must not touch Ready")
			}
			if o2.count("GET", alertListPath) != 0 {
				t.Fatal("read-back off must not list alerts")
			}
		})
	}
}

func TestReadbackSkipsDryRunAndUnreadyResources(t *testing.T) {
	for name, mutate := range map[string]func(*o2operator.OpenObserveAlert){
		"dry run":   func(a *o2operator.OpenObserveAlert) { a.Spec.ManagementPolicy = o2operator.ManagementPolicyDryRun },
		"not ready": func(a *o2operator.OpenObserveAlert) { a.Status.Conditions[0].Status = metav1.ConditionFalse },
	} {
		a := syncedLiveAlert("a1", "A1", "")
		mutate(a)
		read := false
		k := liveKind{fields: func() any { return nil }, clear: func() {},
			read: func(context.Context, *openobserve.Client) (bool, error) { read = true; return true, nil }}
		res, err := NewReadback(true, 0).readBack(context.Background(), nil, a, openobserve.NewClient("http://o2.invalid", "u", "p", "", true), k, ctrl.Result{RequeueAfter: time.Hour})
		if err != nil || read || res.RequeueAfter != time.Hour {
			t.Fatalf("%s: read %v, result %+v, err %v; read-back runs only after a successful Enforce sync", name, read, res, err)
		}
	}
}

func TestReadbackReadsAtMostOncePerInterval(t *testing.T) {
	rb := NewReadback(true, 5*time.Minute)
	if !rb.due("x") {
		t.Fatal("a resource never read is due")
	}
	rb.schedule("x", rb.Interval)
	if rb.due("x") {
		t.Fatal("a resource read just now is not due again within the interval")
	}
	if res := rb.requeue(ctrl.Result{RequeueAfter: 10 * time.Minute}, "x"); res.RequeueAfter > 5*time.Minute {
		t.Fatalf("the requeue must come by the next read, got %v", res.RequeueAfter)
	}
	if res := rb.requeue(ctrl.Result{RequeueAfter: time.Minute}, "x"); res.RequeueAfter != time.Minute {
		t.Fatalf("a sooner requeue is kept, got %v", res.RequeueAfter)
	}
	if every := NewReadback(true, 0); !every.due("x") {
		t.Fatal("interval 0 reads on every successful sync")
	}
}

func TestSLOLiveFiguresAndHealthy(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	at := int64(1750000000)
	cases := []struct {
		name                     string
		status                   *openobserve.SLOMeasurement
		attainment, budget, burn string
		healthy                  metav1.ConditionStatus
		reason                   string
	}{
		{"within budget", &openobserve.SLOMeasurement{SLI: f(99.95349), ErrorBudgetRemaining: f(53.4911), BurnRate: f(0.4651), ComputedAt: &at},
			"99.953", "53.491", "0.465", metav1.ConditionTrue, o2operator.ReasonWithinBudget},
		{"overspent", &openobserve.SLOMeasurement{SLI: f(99.82), ErrorBudgetRemaining: f(-80), BurnRate: f(1.8), ComputedAt: &at},
			"99.82", "-80", "1.8", metav1.ConditionFalse, o2operator.ReasonBudgetExhausted},
		{"exactly spent", &openobserve.SLOMeasurement{SLI: f(99.9), ErrorBudgetRemaining: f(0), BurnRate: f(1), ComputedAt: &at},
			"99.9", "0", "1", metav1.ConditionFalse, o2operator.ReasonBudgetExhausted},
		{"not measured", nil, "", "", "", metav1.ConditionUnknown, o2operator.ReasonNotMeasured},
		{"too little data", &openobserve.SLOMeasurement{NoData: true, SLI: f(0), ErrorBudgetRemaining: f(100), BurnRate: f(0), ComputedAt: &at},
			"", "", "", metav1.ConditionUnknown, o2operator.ReasonNotMeasured},
		{"partial measurement", &openobserve.SLOMeasurement{SLI: f(99.9), ComputedAt: &at}, "", "", "", metav1.ConditionUnknown, o2operator.ReasonNotMeasured},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &o2operator.OpenObserveSLO{Status: o2operator.OpenObserveSLOStatus{SloID: "S1", Attainment: "1"}}
			applySLOLive(s, []openobserve.SLOLiveState{{ID: "S1", Status: tc.status}})
			st := s.Status
			h := healthyOf(st.Conditions)
			if st.Attainment != tc.attainment || st.ErrorBudgetRemaining != tc.budget || st.BurnRate != tc.burn || h == nil || h.Status != tc.healthy || h.Reason != tc.reason {
				t.Fatalf("got %q %q %q Healthy %+v", st.Attainment, st.ErrorBudgetRemaining, st.BurnRate, h)
			}
			if tc.status != nil && (st.MeasuredAt == nil || st.MeasuredAt.Unix() != at) {
				t.Fatalf("measuredAt = %v, want Unix seconds %d", st.MeasuredAt, at)
			}
		})
	}
}

func TestStreamLiveConvertsMiBAndChecksFreshness(t *testing.T) {
	now := time.Unix(1750000000, 0)
	item := func(docTimeMax int64) []openobserve.StreamListItem {
		return []openobserve.StreamListItem{{StreamDetails: openobserve.StreamDetails{Name: "app_logs", StreamType: "logs"},
			Stats: openobserve.StreamStats{DocNum: 42, DocTimeMax: docTimeMax, StorageSize: 1.5, CompressedSize: 0.000123, Reported: true}}}
	}
	cases := []struct {
		name       string
		docTimeMax int64
		healthy    metav1.ConditionStatus
		reason     string
	}{
		{"fresh", now.Add(-time.Hour).UnixMicro(), metav1.ConditionTrue, o2operator.ReasonDataRecent},
		{"stale", now.Add(-25 * time.Hour).UnixMicro(), metav1.ConditionFalse, o2operator.ReasonNoRecentData},
		{"no data yet", 0, metav1.ConditionUnknown, o2operator.ReasonNoData},
		{"just inside the window", now.Add(-24*time.Hour + time.Millisecond).UnixMicro(), metav1.ConditionTrue, o2operator.ReasonDataRecent},
		{"record time in the future", now.Add(time.Hour).UnixMicro(), metav1.ConditionUnknown, o2operator.ReasonStatusUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStream(false)
			applyStreamLive(s, item(tc.docTimeMax), now)
			st := s.Status
			if st.DocCount == nil || *st.DocCount != 42 || st.StorageSizeBytes == nil || *st.StorageSizeBytes != 1572864 ||
				st.CompressedSizeBytes == nil || *st.CompressedSizeBytes != 129 {
				t.Fatalf("sizes: docs %v storage %v compressed %v; 1.5 MiB is 1572864 bytes and 0.000123 MiB rounds to 129", st.DocCount, st.StorageSizeBytes, st.CompressedSizeBytes)
			}
			if h := healthyOf(st.Conditions); h == nil || h.Status != tc.healthy || h.Reason != tc.reason {
				t.Fatalf("Healthy = %+v", h)
			}
			if tc.docTimeMax != 0 && (st.LastIngestedTime == nil || st.LastIngestedTime.Unix() != tc.docTimeMax/1_000_000) {
				t.Fatalf("lastIngestedTime = %v", st.LastIngestedTime)
			}
		})
	}
}

func TestStreamReadbackInSyncReadsTheListOfItsType(t *testing.T) {
	recent := time.Now().Add(-time.Minute).UnixMicro()
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/streams": answer(fmt.Sprintf(`{"list":[{"name":"app_logs","stream_type":"logs","stats":{"doc_num":7,"doc_time_max":%d,"storage_size":2,"compressed_size":1}}]}`, recent)),
	}, func(url string) []client.Object {
		s := newStream(false)
		s.UID = "uid-s1"
		s.Status = o2operator.OpenObserveStreamStatus{EffectiveName: "app_logs", Organization: "default", Endpoint: url, ObservedGeneration: 1,
			LastSyncTime: &metav1.Time{Time: time.Now()}, Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonSynced, LastTransitionTime: metav1.Now()}}}
		return []client.Object{s}
	})
	r := &StreamReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute, Readback: NewReadback(true, 5*time.Minute)}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: streamKey})
	if err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveStream{}
	_ = k8s.Get(context.Background(), streamKey, got)
	if got.Status.DocCount == nil || *got.Status.DocCount != 7 || *got.Status.StorageSizeBytes != 2*bytesPerMiB {
		t.Fatalf("status = %+v", got.Status)
	}
	if h := healthyOf(got.Status.Conditions); h == nil || h.Status != metav1.ConditionTrue {
		t.Fatalf("Healthy = %+v", h)
	}
	calls := o2.find("GET", "/api/default/streams")
	if len(calls) != 1 || calls[0].Query != "fetchSchema=false&type=logs" {
		t.Fatalf("stream list calls = %+v", calls)
	}
	if res.RequeueAfter == 0 || res.RequeueAfter > 5*time.Minute {
		t.Fatalf("a 10-minute resync must requeue by the 5-minute read-back, got %v", res.RequeueAfter)
	}
}

func TestSLOReadbackInSyncReadsTheSLOList(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": answer(`{"list":[{"id":"S1","name":"api","status":{"no_data":false,"sli":99.5,"error_budget_remaining":-5,"burn_rate":1.05,"computed_at":1750000000}}]}`),
	}, func(url string) []client.Object {
		return []client.Object{&o2operator.OpenObserveSLO{
			ObjectMeta: metav1.ObjectMeta{Name: "slo1", Namespace: "ns", UID: "uid-slo1", Generation: 1, Finalizers: []string{sloFinalizer}},
			Spec:       o2operator.OpenObserveSLOSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "api", Target: 99.9, WindowSecs: 2592000},
			Status: o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default", ObservedGeneration: 1, LastSyncTime: &metav1.Time{Time: time.Now()},
				Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonCreated, LastTransitionTime: metav1.Now()}}},
		}}
	})
	r := &SLOReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute, Readback: NewReadback(true, 5*time.Minute)}
	key := types.NamespacedName{Name: "slo1", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveSLO{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.Attainment != "99.5" || got.Status.ErrorBudgetRemaining != "-5" || got.Status.BurnRate != "1.05" {
		t.Fatalf("status = %+v", got.Status)
	}
	if h := healthyOf(got.Status.Conditions); h == nil || h.Status != metav1.ConditionFalse || h.Reason != o2operator.ReasonBudgetExhausted {
		t.Fatalf("Healthy = %+v", h)
	}
	if o2.count("GET", "/api/default/slos") != 1 {
		t.Fatal("the SLO list must be read once")
	}
}

func ptrInt(v int64) *int64 { return &v }

var yes, no = true, false

// reconcileAlertIgnoringErrors reconciles once and returns the stored alert, whatever the sync's outcome.
func reconcileAlertIgnoringErrors(t *testing.T, k8s client.Client, rb *Readback, name string) *o2operator.OpenObserveAlert {
	t.Helper()
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme(), Readback: rb}
	key := types.NamespacedName{Name: name, Namespace: "ns"}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	got := &o2operator.OpenObserveAlert{}
	if err := k8s.Get(context.Background(), key, got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestReadbackStopsAndClearsInDryRunOrAfterAFailedSync(t *testing.T) {
	for name, mutate := range map[string]func(*o2operator.OpenObserveAlert){
		"dry run":     func(a *o2operator.OpenObserveAlert) { a.Spec.ManagementPolicy = o2operator.ManagementPolicyDryRun },
		"failed sync": func(a *o2operator.OpenObserveAlert) { a.Status.Conditions[0].Status = metav1.ConditionFalse },
	} {
		t.Run(name, func(t *testing.T) {
			k8s, _ := liveFixture(t, map[string]http.HandlerFunc{}, func(url string) []client.Object {
				a := syncedLiveAlert("a1", "A1", url)
				at := int64(1750000000000000)
				a.Status.State, a.Status.LastTriggeredAt = o2operator.AlertStateFiring, &at
				a.Status.Conditions = append(a.Status.Conditions, metav1.Condition{Type: o2operator.ConditionHealthy, Status: metav1.ConditionFalse,
					Reason: o2operator.ReasonFiring, LastTransitionTime: metav1.Now()})
				mutate(a)
				return []client.Object{a}
			})
			got := reconcileAlertIgnoringErrors(t, k8s, NewReadback(true, 5*time.Minute), "a1")
			if got.Status.State != "" || got.Status.LastTriggeredAt != nil || healthyOf(got.Status.Conditions) != nil {
				t.Fatalf("a stopped read-back must not leave stale live fields or Healthy: %+v", got.Status)
			}
		})
	}
}

// endPass makes the cached lists older than a pass and every scheduled read due, as if readbackPass had gone by.
func endPass(rb *Readback) {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	for _, l := range rb.lists {
		l.at = l.at.Add(-readbackPass - time.Second)
	}
	for k := range rb.next {
		rb.next[k] = time.Now().Add(-time.Second)
	}
}

func TestReadbackSharesOneListPerPassAfterResyncs(t *testing.T) {
	var second atomic.Bool
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: func(w http.ResponseWriter, r *http.Request) {
			if second.Load() {
				fmt.Fprint(w, `{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"normal"},{"alert_id":"A2","enabled":true,"last_outcome":"firing"},`+
					`{"alert_id":"A3","enabled":true,"last_outcome":"firing"},{"alert_id":"A4","enabled":true,"last_outcome":"firing"}]}`)
				return
			}
			fmt.Fprint(w, `{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"normal"}]}`)
		},
	}, func(url string) []client.Object {
		out := []client.Object{syncedLiveAlert("a1", "A1", url)}
		for i := 2; i <= 4; i++ {
			// Resynced 5s ago, after the first alert's list call, which is set to 10s ago below.
			late := syncedLiveAlert(fmt.Sprintf("a%d", i), fmt.Sprintf("A%d", i), url)
			late.Status.LastSyncTime = &metav1.Time{Time: time.Now().Add(-5 * time.Second)}
			out = append(out, late)
		}
		return out
	})
	rb := NewReadback(true, 5*time.Minute)
	reconcileLiveAlert(t, k8s, rb, "a1")
	rb.mu.Lock()
	for _, l := range rb.lists {
		l.at = time.Now().Add(-10 * time.Second)
	}
	rb.mu.Unlock()
	second.Store(true)
	for i := 2; i <= 4; i++ {
		got, res := reconcileLiveAlert(t, k8s, rb, fmt.Sprintf("a%d", i))
		if got.Status.State != "" || healthyOf(got.Status.Conditions) != nil {
			t.Fatalf("alert %d must not be judged by a list older than its sync, got %q %+v", i, got.Status.State, healthyOf(got.Status.Conditions))
		}
		if res.RequeueAfter == 0 || res.RequeueAfter > readbackPass {
			t.Fatalf("alert %d's read must wait only for the next pass, requeue %v", i, res.RequeueAfter)
		}
	}
	if n := o2.count("GET", alertListPath); n != 1 {
		t.Fatalf("resynced alerts must not refetch the list one by one: %d calls, want 1", n)
	}
	endPass(rb)
	for i := 2; i <= 4; i++ {
		if got, _ := reconcileLiveAlert(t, k8s, rb, fmt.Sprintf("a%d", i)); got.Status.State != o2operator.AlertStateFiring {
			t.Fatalf("alert %d in the next pass: state %q", i, got.Status.State)
		}
	}
	if n := o2.count("GET", alertListPath); n != 2 {
		t.Fatalf("the next pass serves every deferred alert with one list: %d calls, want 2", n)
	}
}

func TestReadbackRetriesSoonAfterAFailedOrMissingRead(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"failed": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"busy"}`, http.StatusServiceUnavailable)
		},
		"missing": answer(`{"list":[]}`),
	} {
		t.Run(name, func(t *testing.T) {
			k8s, _ := liveFixture(t, map[string]http.HandlerFunc{"GET " + alertListPath: handler},
				func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
			rb := NewReadback(true, 5*time.Minute)
			r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme(), Readback: rb, ReconcileInterval: 10 * time.Minute}
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a1", Namespace: "ns"}})
			if err != nil {
				t.Fatal(err)
			}
			if res.RequeueAfter == 0 || res.RequeueAfter > readbackRetry {
				t.Fatalf("a read without an answer must be retried within %v, not after the %v interval; requeue %v", readbackRetry, rb.Interval, res.RequeueAfter)
			}
		})
	}
}

func TestCachedListKeepsAnEntryNotFilledYet(t *testing.T) {
	rb := NewReadback(true, 0)
	rb.lists = map[string]*readbackList{"pending": {}}
	if _, err := cachedList(rb, "other", time.Time{}, func() (int, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := rb.lists["pending"]; !ok {
		t.Fatal("an entry another reconcile has just created must not be evicted before it is filled")
	}
}

func TestStreamWithoutRecordsIsNoDataWhateverItsTime(t *testing.T) {
	now := time.Unix(1750000000, 0)
	s := newStream(false)
	applyStreamLive(s, []openobserve.StreamListItem{{StreamDetails: openobserve.StreamDetails{Name: "app_logs", StreamType: "logs"},
		Stats: openobserve.StreamStats{DocNum: 0, DocTimeMax: now.Add(-time.Minute).UnixMicro(), Reported: true}}}, now)
	if h := healthyOf(s.Status.Conditions); h == nil || h.Status != metav1.ConditionUnknown || h.Reason != o2operator.ReasonNoData {
		t.Fatalf("a stream with no records is not Healthy=True; got %+v", h)
	}
}

func TestAlertWithoutEnabledIsNotTakenAsDisabled(t *testing.T) {
	a := syncedLiveAlert("a1", "A1", "")
	applyAlertLive(a, &openobserve.AlertLiveList{List: []openobserve.AlertLiveState{{AlertID: "A1", LastOutcome: "firing"}}})
	if a.Status.State != o2operator.AlertStateFiring {
		t.Fatalf("a reply without enabled must follow the outcome, got %q", a.Status.State)
	}
}

func TestReadbackClearsAtOnceWhenTheTargetChanges(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing","last_triggered_at":1750000000000000},` +
			`{"alert_id":"NEW","enabled":true,"last_outcome":"normal"}]}`),
	}, func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
	rb := NewReadback(true, 5*time.Minute)
	first, _ := reconcileLiveAlert(t, k8s, rb, "a1")
	if first.Status.State != o2operator.AlertStateFiring {
		t.Fatalf("state = %q", first.Status.State)
	}
	// As when an organization change recreates the alert under a new ID with the same resource UID; the cached list
	// is still warm and older than this sync, so the replacement's read waits for the next pass.
	first.Status.OpenObserveID, first.Status.LastSyncTime = "NEW", &metav1.Time{Time: time.Now().Add(2 * time.Second)}
	if err := k8s.Status().Update(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	got, _ := reconcileLiveAlert(t, k8s, rb, "a1")
	h := healthyOf(got.Status.Conditions)
	if got.Status.State != "" || got.Status.LastTriggeredAt != nil || got.Status.LastTriggeredTime != nil ||
		h == nil || h.Status != metav1.ConditionUnknown || h.Reason != o2operator.ReasonStatusUnavailable {
		t.Fatalf("the replacement must not show its predecessor's state while it waits: %q %v Healthy %+v", got.Status.State, got.Status.LastTriggeredAt, h)
	}
	if n := o2.count("GET", alertListPath); n != 1 {
		t.Fatalf("clearing must not cost a list call: %d calls", n)
	}
	endPass(rb)
	if got, _ = reconcileLiveAlert(t, k8s, rb, "a1"); got.Status.State != o2operator.AlertStateOK {
		t.Fatalf("the next shared pass must read the replacement, state %q", got.Status.State)
	}
}

func TestReadbackReadsAgainOnceReEnabled(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing"}]}`),
	}, func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
	rb := NewReadback(true, 5*time.Minute)
	got, _ := reconcileLiveAlert(t, k8s, rb, "a1")
	got.Annotations = map[string]string{o2operator.StatusReadbackAnnotation: "false"}
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if got, _ = reconcileLiveAlert(t, k8s, rb, "a1"); got.Status.State != "" {
		t.Fatalf("opted out, state = %q", got.Status.State)
	}
	got.Annotations = nil
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if got, _ = reconcileLiveAlert(t, k8s, rb, "a1"); got.Status.State != o2operator.AlertStateFiring {
		t.Fatalf("re-enabled read-back must read at once, not after the interval; state %q, %d list calls", got.Status.State, o2.count("GET", alertListPath))
	}
}

func TestSLOReadbackReadsTheOrganizationTheSLOIsIn(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/previous/slos": answer(`{"list":[{"id":"S1","status":{"no_data":false,"sli":99.95,"error_budget_remaining":50,"burn_rate":0.5,"computed_at":1750000000}}]}`),
		"GET /api/default/slos":  answer(`{"list":[{"id":"S1","status":{"no_data":false,"sli":90,"error_budget_remaining":-10,"burn_rate":3,"computed_at":1750000000}}]}`),
	}, func(url string) []client.Object {
		return []client.Object{&o2operator.OpenObserveSLO{
			ObjectMeta: metav1.ObjectMeta{Name: "slo1", Namespace: "ns", UID: "uid-slo1", Generation: 1, Finalizers: []string{sloFinalizer}},
			Spec:       o2operator.OpenObserveSLOSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "api", Target: 99.9, WindowSecs: 2592000},
			Status: o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "previous", ObservedGeneration: 1, LastSyncTime: &metav1.Time{Time: time.Now()},
				Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonCreated, LastTransitionTime: metav1.Now()}}},
		}}
	})
	r := &SLOReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute, Readback: NewReadback(true, 5*time.Minute)}
	key := types.NamespacedName{Name: "slo1", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveSLO{}
	_ = k8s.Get(context.Background(), key, got)
	if got.Status.ErrorBudgetRemaining != "50" || o2.count("GET", "/api/default/slos") != 0 {
		t.Fatalf("read-back must read the SLO's own organization: budget %q, default list calls %d", got.Status.ErrorBudgetRemaining, o2.count("GET", "/api/default/slos"))
	}
}

func TestInSyncRequeueKeepsTheDriftSchedule(t *testing.T) {
	res := resyncFrom(&metav1.Time{Time: time.Now().Add(-9 * time.Minute)}, 10*time.Minute)
	if res.RequeueAfter <= 0 || res.RequeueAfter > 2*time.Minute {
		t.Fatalf("synced 9m ago with a 10m resync, the next check is due in 1m (+1m jitter), got %v", res.RequeueAfter)
	}
}

func TestCachedListFromTheSyncsSecondIsNotTakenAsFresh(t *testing.T) {
	// A second boundary in the past, so the cached list is never in the future whatever the clock's fraction is.
	synced := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	rb := NewReadback(true, 0)
	rb.lists = map[string]*readbackList{"k": {at: synced.Add(500 * time.Millisecond), val: 1}}
	// The stored sync time is cut to the second, so a list from later in that second may still predate the sync.
	_, err := cachedList(rb, "k", listNotBefore(&metav1.Time{Time: synced}), func() (int, error) { return 2, nil })
	var deferred *deferredRead
	if !errors.As(err, &deferred) || deferred.wait <= 0 || deferred.wait > readbackPass+time.Second {
		t.Fatalf("err = %v; a list from the sync's own second must defer the read to the next pass", err)
	}
}

func TestReadbackWritesOntoAFreshReadAfterAConcurrentEdit(t *testing.T) {
	for name, tc := range map[string]struct {
		edit      func(*o2operator.OpenObserveAlert)
		wantState string
	}{
		// An unrelated edit during the sync must not lose the read-back's result to a conflict.
		"label added": {func(a *o2operator.OpenObserveAlert) { a.Labels = map[string]string{"team": "a"} }, o2operator.AlertStateFiring},
		// An opt-out added during the sync must win over the read-back's result.
		"opt-out added": {func(a *o2operator.OpenObserveAlert) {
			a.Annotations = map[string]string{o2operator.StatusReadbackAnnotation: "false"}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var url string
			k8s, _ := liveFixture(t, map[string]http.HandlerFunc{
				"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing"}]}`),
			}, func(u string) []client.Object { url = u; return []client.Object{syncedLiveAlert("a1", "A1", u)} })
			ctx, key := context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}
			stale, other := &o2operator.OpenObserveAlert{}, &o2operator.OpenObserveAlert{}
			_ = k8s.Get(ctx, key, stale)
			_ = k8s.Get(ctx, key, other)
			tc.edit(other)
			if err := k8s.Update(ctx, other); err != nil {
				t.Fatal(err)
			}
			rb := NewReadback(true, 5*time.Minute)
			if _, err := rb.readBack(ctx, k8s, stale, openobserve.NewClient(url, "u", "p", "", true), alertLive(rb, stale, "default"), ctrl.Result{}); err != nil {
				t.Fatal(err)
			}
			got := &o2operator.OpenObserveAlert{}
			_ = k8s.Get(ctx, key, got)
			if got.Status.State != tc.wantState {
				t.Fatalf("stored state %q, want %q", got.Status.State, tc.wantState)
			}
			if got.Labels["team"] != other.Labels["team"] || got.Annotations[o2operator.StatusReadbackAnnotation] != other.Annotations[o2operator.StatusReadbackAnnotation] {
				t.Fatalf("the read-back wrote stale metadata: labels %v annotations %v", got.Labels, got.Annotations)
			}
		})
	}
}

func TestStatusRetryKeepsTheCallersSpecAndGeneration(t *testing.T) {
	k8s, _ := liveFixture(t, map[string]http.HandlerFunc{}, func(url string) []client.Object { return []client.Object{syncedLiveAlert("a1", "A1", url)} })
	ctx, key := context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}
	mid, other := &o2operator.OpenObserveAlert{}, &o2operator.OpenObserveAlert{}
	_ = k8s.Get(ctx, key, mid)
	_ = k8s.Get(ctx, key, other)
	// A spec edit lands while a sync, such as a StatusPage's, is between its writes.
	other.Spec.Description, other.Generation = "edited", mid.Generation+1
	if err := k8s.Update(ctx, other); err != nil {
		t.Fatal(err)
	}
	generation := mid.Generation
	mid.Status.SloID = "s1"
	if err := writeStatusRetrying(ctx, &conflictOnce{Client: k8s}, mid, func(fresh client.Object) { fresh.(*o2operator.OpenObserveAlert).Status = mid.Status }); err != nil {
		t.Fatal(err)
	}
	if mid.Spec.Description == "edited" || mid.Generation != generation {
		t.Fatalf("a conflict retry must leave the caller's spec and generation as the sync built them: description %q generation %d, want %d",
			mid.Spec.Description, mid.Generation, generation)
	}
}

// conflictOnce answers the first status update with a conflict, leaving the object as it was, as the API server does.
type conflictOnce struct {
	client.Client
	done bool
}

func (c *conflictOnce) Status() client.SubResourceWriter {
	return &conflictOnceWriter{SubResourceWriter: c.Client.Status(), parent: c}
}

type conflictOnceWriter struct {
	client.SubResourceWriter
	parent *conflictOnce
}

func (w *conflictOnceWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if !w.parent.done {
		w.parent.done = true
		return apierrors.NewConflict(schema.GroupResource{Group: "openobserve.ai", Resource: "alerts"}, obj.GetName(), fmt.Errorf("the object has been modified"))
	}
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

func TestSLOSyncsAndReadsAgainAfterAFailedReconcile(t *testing.T) {
	k8s, o2 := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos/S1": answer(`{"id":"S1","folder_id":"default","name":"api","sli_type":"count","definition_generation":1}`),
		"PUT /api/default/slos/S1": answer(`{"code":200}`),
		"GET /api/default/slos":    answer(`{"list":[{"id":"S1","status":{"no_data":false,"sli":99.95,"error_budget_remaining":50,"burn_rate":0.5,"computed_at":1750000000}}]}`),
	}, func(url string) []client.Object {
		return []client.Object{&o2operator.OpenObserveSLO{
			ObjectMeta: metav1.ObjectMeta{Name: "slo1", Namespace: "ns", UID: "uid-slo1", Generation: 1, Finalizers: []string{sloFinalizer}},
			Spec: o2operator.OpenObserveSLOSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "api", Target: 99.9, WindowSecs: 2592000, Enabled: true,
				SLI: o2operator.SLOIndicator{Count: &o2operator.SLOCountIndicator{SingleQuery: &o2operator.SLOSingleQuery{Stream: "app", StreamType: "logs", GoodExpr: "status < 500"}}}},
			// In sync with the server, but the last reconcile failed while the Config was not ready.
			Status: o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default", FolderID: "default", ObservedGeneration: 1, LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Minute)},
				Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: o2operator.ReasonConfigError, LastTransitionTime: metav1.Now()}}},
		}}
	})
	r := &SLOReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 0, Readback: NewReadback(true, 5*time.Minute)}
	key := types.NamespacedName{Name: "slo1", Namespace: "ns"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveSLO{}
	_ = k8s.Get(context.Background(), key, got)
	if !meta.IsStatusConditionTrue(got.Status.Conditions, "Ready") || o2.count("PUT", "/api/default/slos/S1") != 1 {
		t.Fatalf("an SLO whose last reconcile failed must sync again once its Config is back: Ready %+v, PUTs %d",
			meta.FindStatusCondition(got.Status.Conditions, "Ready"), o2.count("PUT", "/api/default/slos/S1"))
	}
	if h := healthyOf(got.Status.Conditions); h == nil || h.Status != metav1.ConditionTrue || got.Status.ErrorBudgetRemaining != "50" {
		t.Fatalf("read-back must resume after the recovery: Healthy %+v budget %q", h, got.Status.ErrorBudgetRemaining)
	}
}

func TestSLOClearsItsFiguresWhenItsDefinitionChanges(t *testing.T) {
	var second atomic.Bool
	k8s, _ := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/slos": func(w http.ResponseWriter, r *http.Request) {
			if second.Load() {
				fmt.Fprint(w, `{"list":[{"id":"S1","status":null}]}`)
				return
			}
			fmt.Fprint(w, `{"list":[{"id":"S1","status":{"no_data":false,"sli":99,"error_budget_remaining":-10,"burn_rate":3,"computed_at":1750000000}}]}`)
		},
	}, func(url string) []client.Object {
		return []client.Object{&o2operator.OpenObserveSLO{
			ObjectMeta: metav1.ObjectMeta{Name: "slo1", Namespace: "ns", UID: "uid-slo1", Generation: 1, Finalizers: []string{sloFinalizer}},
			Spec:       o2operator.OpenObserveSLOSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "api", Target: 99.9, WindowSecs: 2592000},
			Status: o2operator.OpenObserveSLOStatus{SloID: "S1", Organization: "default", DefinitionGeneration: 1, ObservedGeneration: 1,
				LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Minute)},
				Conditions:   []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonUpdated, LastTransitionTime: metav1.Now()}}},
		}}
	})
	rb := NewReadback(true, 5*time.Minute)
	r := &SLOReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute, Readback: rb}
	key := types.NamespacedName{Name: "slo1", Namespace: "ns"}
	reconcileSLO := func() *o2operator.OpenObserveSLO {
		t.Helper()
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		got := &o2operator.OpenObserveSLO{}
		_ = k8s.Get(context.Background(), key, got)
		return got
	}
	got := reconcileSLO()
	if got.Status.ErrorBudgetRemaining != "-10" {
		t.Fatalf("budget = %q", got.Status.ErrorBudgetRemaining)
	}
	// An edit the server answers by restarting measurement, as a window change does.
	got.Status.DefinitionGeneration, got.Status.LastSyncTime = 2, &metav1.Time{Time: time.Now().Add(2 * time.Second)}
	if err := k8s.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got = reconcileSLO()
	h := healthyOf(got.Status.Conditions)
	if got.Status.ErrorBudgetRemaining != "" || got.Status.Attainment != "" || h == nil || h.Status != metav1.ConditionUnknown {
		t.Fatalf("the previous definition's figures must not stand for the new one: budget %q Healthy %+v", got.Status.ErrorBudgetRemaining, h)
	}
	second.Store(true)
	endPass(rb)
	if got = reconcileSLO(); healthyOf(got.Status.Conditions).Reason != o2operator.ReasonNotMeasured {
		t.Fatalf("the next pass reads the new definition: Healthy %+v", healthyOf(got.Status.Conditions))
	}
}

func TestRecreatedStreamDoesNotKeepTheDeletedStreamsFigures(t *testing.T) {
	var deleted, created atomic.Bool
	recent := time.Now().Add(-time.Minute).UnixMicro()
	k8s, _ := liveFixture(t, map[string]http.HandlerFunc{
		"GET /api/default/streams": answer(fmt.Sprintf(`{"list":[{"name":"app_logs","stream_type":"logs","stats":{"doc_num":88,"doc_time_max":%d,"storage_size":1,"compressed_size":1}}]}`, recent)),
		"GET " + streamSchemaPath: func(w http.ResponseWriter, r *http.Request) {
			if deleted.Load() && !created.Load() {
				http.Error(w, `{"message":"stream not found"}`, http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `{"name":"app_logs","settings":{"data_retention":14,"full_text_search_keys":["message"]}}`)
		},
		"POST /api/default/streams/app_logs": func(w http.ResponseWriter, r *http.Request) {
			created.Store(true)
			fmt.Fprint(w, `{"code":200}`)
		},
		"PUT /api/default/streams/app_logs/settings": answer(`{"code":200}`),
	}, func(url string) []client.Object {
		s := newStream(false)
		s.UID = "uid-s1"
		s.Status = o2operator.OpenObserveStreamStatus{EffectiveName: "app_logs", Organization: "default", Endpoint: url, ObservedGeneration: 1,
			LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Minute)}, Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: o2operator.ReasonSynced, LastTransitionTime: metav1.Now()}}}
		return []client.Object{s}
	})
	r := &StreamReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute, Readback: NewReadback(true, 5*time.Minute)}
	reconcile := func() *o2operator.OpenObserveStream {
		t.Helper()
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: streamKey}); err != nil {
			t.Fatal(err)
		}
		got := &o2operator.OpenObserveStream{}
		_ = k8s.Get(context.Background(), streamKey, got)
		return got
	}
	if got := reconcile(); got.Status.DocCount == nil || *got.Status.DocCount != 88 {
		t.Fatalf("docCount = %v", got.Status.DocCount)
	}
	// Deleted in OpenObserve, then a spec change makes the next reconcile sync and create it again, empty.
	deleted.Store(true)
	got := &o2operator.OpenObserveStream{}
	_ = k8s.Get(context.Background(), streamKey, got)
	got.Status.ObservedGeneration = 0
	if err := k8s.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got = reconcile()
	if !created.Load() {
		t.Fatal("the stream was not created again")
	}
	if h := healthyOf(got.Status.Conditions); got.Status.DocCount != nil || h == nil || h.Status != metav1.ConditionUnknown {
		t.Fatalf("the recreated, empty stream must not show the deleted one's 88 records: docCount %v Healthy %+v", got.Status.DocCount, h)
	}
}

func TestStreamListedWithoutStatisticsShowsNoZeros(t *testing.T) {
	var list []openobserve.StreamListItem
	if err := json.Unmarshal([]byte(`[{"name":"app_logs","stream_type":"logs"}]`), &list); err != nil {
		t.Fatal(err)
	}
	s := newStream(false)
	docs := int64(42)
	s.Status.DocCount = &docs
	if applyStreamLive(s, list, time.Now()) {
		t.Fatal("a stream listed without statistics must be read again soon")
	}
	if h := healthyOf(s.Status.Conditions); s.Status.DocCount != nil || s.Status.StorageSizeBytes != nil || h == nil || h.Status != metav1.ConditionUnknown ||
		h.Reason != o2operator.ReasonStatusUnavailable {
		t.Fatalf("missing statistics must not be shown as zero records: docCount %v size %v Healthy %+v", s.Status.DocCount, s.Status.StorageSizeBytes, h)
	}
	if err := json.Unmarshal([]byte(`[{"name":"app_logs","stream_type":"logs","stats":{"doc_num":0,"doc_time_max":0,"storage_size":0,"compressed_size":0}}]`), &list); err != nil {
		t.Fatal(err)
	}
	applyStreamLive(s, list, time.Now())
	if h := healthyOf(s.Status.Conditions); s.Status.DocCount == nil || *s.Status.DocCount != 0 || h.Reason != o2operator.ReasonNoData {
		t.Fatalf("reported zeros are a measurement: docCount %v Healthy %+v", s.Status.DocCount, h)
	}
}

// staleGets answers every Get with the copy it was given, as an informer cache does before it sees the latest write.
type staleGets struct {
	client.Client
	stale *o2operator.OpenObserveAlert
}

func (s *staleGets) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	s.stale.DeepCopyInto(obj.(*o2operator.OpenObserveAlert))
	return nil
}

func TestReadbackReadsItsFreshCopyPastTheCache(t *testing.T) {
	var url string
	k8s, _ := liveFixture(t, map[string]http.HandlerFunc{
		"GET " + alertListPath: answer(`{"list":[{"alert_id":"A1","enabled":true,"last_outcome":"firing"}]}`),
	}, func(u string) []client.Object { url = u; return []client.Object{syncedLiveAlert("a1", "A1", u)} })
	ctx, key := context.Background(), types.NamespacedName{Name: "a1", Namespace: "ns"}
	cached := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(ctx, key, cached)
	// The sync's own status write, which the cache has not seen yet.
	synced := cached.DeepCopy()
	synced.Status.SloID = "s1"
	if err := k8s.Status().Update(ctx, synced); err != nil {
		t.Fatal(err)
	}
	rb := NewReadback(true, 5*time.Minute)
	rb.Reader = k8s
	c := &staleGets{Client: k8s, stale: cached}
	if _, err := rb.readBack(ctx, c, synced, openobserve.NewClient(url, "u", "p", "", true), alertLive(rb, synced, "default"), ctrl.Result{}); err != nil {
		t.Fatal(err)
	}
	got := &o2operator.OpenObserveAlert{}
	_ = k8s.Get(ctx, key, got)
	if got.Status.State != o2operator.AlertStateFiring || got.Status.SloID != "s1" {
		t.Fatalf("read-back must write onto a copy read past the cache: state %q sloId %q", got.Status.State, got.Status.SloID)
	}
}

func TestListKeySeparatesAccountsWithoutHashingCredentials(t *testing.T) {
	rb := NewReadback(true, 0)
	base := openobserve.NewClient("https://o2.example.com", "u@example.com", "secret-1", "", true)
	otherPassword := openobserve.NewClient("https://o2.example.com", "u@example.com", "secret-2", "", true)
	withToken := openobserve.NewClient("https://o2.example.com", "u@example.com", "secret-1", "tok", true)
	same := openobserve.NewClient("https://o2.example.com/", "u@example.com", "secret-1", "", true)
	k := rb.listKey(base, "default", "alerts")
	if k2 := rb.listKey(same, "default", "alerts"); k2 != k {
		t.Fatalf("the same account must share its lists: %q vs %q", k, k2)
	}
	for name, c := range map[string]*openobserve.Client{"password": otherPassword, "token": withToken} {
		if rb.listKey(c, "default", "alerts") == k {
			t.Fatalf("accounts differing only in %s must not share a list", name)
		}
	}
	if rb.listKey(base, "other", "alerts") == k || rb.listKey(base, "default", "slos") == k {
		t.Fatal("another organization or kind must not share a list")
	}
	for _, secret := range []string{"secret-1", "secret-2", "tok", "u@example.com"} {
		if strings.Contains(k, secret) || strings.Contains(rb.listKey(otherPassword, "default", "alerts"), secret) {
			t.Fatalf("a list key must not carry a credential: %q", k)
		}
	}
}
