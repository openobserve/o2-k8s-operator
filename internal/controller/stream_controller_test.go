package controller

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

var streamKey = types.NamespacedName{Name: "s1", Namespace: "ns"}

const streamSchemaPath = "/api/default/streams/app_logs/schema"

func newStream(adopt bool) *o2operator.OpenObserveStream {
	retention, fts := int64(14), []string{"message"}
	return &o2operator.OpenObserveStream{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "ns", Generation: 1, Finalizers: []string{streamFinalizer}},
		Spec: o2operator.OpenObserveStreamSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"},
			Name: "app_logs", StreamType: "logs", DataRetentionDays: &retention, FullTextSearchKeys: &fts, Adopt: adopt},
	}
}

func reconcileStream(t *testing.T, k8s client.Client) (*o2operator.OpenObserveStream, error) {
	t.Helper()
	r := &StreamReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: streamKey})
	got := &o2operator.OpenObserveStream{}
	_ = k8s.Get(context.Background(), streamKey, got)
	return got, err
}

func streamReady(t *testing.T, s *o2operator.OpenObserveStream) *metav1.Condition {
	t.Helper()
	c := meta.FindStatusCondition(s.Status.Conditions, "Ready")
	if c == nil {
		t.Fatalf("no Ready condition: %+v", s.Status)
	}
	return c
}

func TestAbsentStreamIsCreatedEmptyThenConfigured(t *testing.T) {
	var created atomic.Bool
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath: func(w http.ResponseWriter, r *http.Request) {
			if !created.Load() {
				http.Error(w, `{"message":"stream not found"}`, http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `{"name":"app_logs","settings":{"data_retention":0,"full_text_search_keys":["log"]}}`)
		},
		"POST /api/default/streams/app_logs": func(w http.ResponseWriter, r *http.Request) {
			created.Store(true)
			fmt.Fprint(w, `{"code":200}`)
		},
		"PUT /api/default/streams/app_logs/settings": answer(`{"code":200}`),
	}, newStream(false))
	got, err := reconcileStream(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := streamReady(t, got); r.Status != metav1.ConditionTrue || got.Status.EffectiveName != "app_logs" || got.Status.Adopted {
		t.Fatalf("status = %+v", got.Status)
	}
	post := o2.find("POST", "/api/default/streams/app_logs")
	if len(post) != 1 || post[0].Query != "type=logs" || len(post[0].Body["fields"].([]interface{})) != 0 {
		t.Fatalf("create calls = %+v", post)
	}
	put := o2.find("PUT", "/api/default/streams/app_logs/settings")
	if len(put) != 1 || put[0].Body["data_retention"] != float64(14) ||
		fmt.Sprint(put[0].Body["full_text_search_keys"]) != "map[add:[message] remove:[log]]" {
		t.Fatalf("settings calls = %+v", put)
	}
	if _, sent := put[0].Body["max_query_range"]; sent {
		t.Fatal("a setting the spec leaves out must not be sent")
	}
}

func TestExistingStreamIsNotTouchedWithoutAdopt(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath: answer(`{"name":"app_logs","settings":{"data_retention":30}}`),
	}, newStream(false))
	got, err := reconcileStream(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := streamReady(t, got); r.Reason != "StreamExists" || got.Status.EffectiveName != "" {
		t.Fatalf("want Ready=False StreamExists and no effective name, got %+v %q", r, got.Status.EffectiveName)
	}
	if o2.count("PUT", "/api/default/streams/app_logs/settings") != 0 || o2.count("POST", "/api/default/streams/app_logs") != 0 {
		t.Fatal("an existing stream must not be created again or changed without spec.adopt")
	}
}

func TestAdoptedStreamGetsOnlyTheDifferences(t *testing.T) {
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET " + streamSchemaPath:                    answer(`{"name":"app_logs","settings":{"data_retention":14,"full_text_search_keys":["message"]}}`),
		"PUT /api/default/streams/app_logs/settings": answer(`{"code":200}`),
	}, newStream(true))
	got, err := reconcileStream(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := streamReady(t, got); r.Status != metav1.ConditionTrue || !got.Status.Adopted {
		t.Fatalf("status = %+v", got.Status)
	}
	if o2.count("PUT", "/api/default/streams/app_logs/settings") != 0 {
		t.Fatal("a stream already matching the spec must not be written")
	}
}

func deletingStream(policy string) *o2operator.OpenObserveStream {
	s := newStream(false)
	now := metav1.Now()
	s.DeletionTimestamp = &now
	s.Spec.DeletionPolicy = policy
	s.Status.EffectiveName, s.Status.Organization = "app_logs", "default"
	return s
}

func TestStreamDeletionFollowsThePolicy(t *testing.T) {
	handlers := map[string]http.HandlerFunc{
		"GET " + streamSchemaPath:              answer(`{"name":"app_logs","settings":{}}`),
		"DELETE /api/default/streams/app_logs": answer(`{"code":200}`),
	}
	k8s, o2 := driftFixture(t, handlers, deletingStream("Retain"))
	if _, err := reconcileStream(t, k8s); err != nil {
		t.Fatal(err)
	}
	if len(o2.calls) != 0 {
		t.Fatalf("Retain must leave the stream alone, got %+v", o2.calls)
	}
	k8s, o2 = driftFixture(t, handlers, deletingStream("Delete"))
	if _, err := reconcileStream(t, k8s); err != nil {
		t.Fatal(err)
	}
	if del := o2.find("DELETE", "/api/default/streams/app_logs"); len(del) != 1 || del[0].Query != "type=logs" {
		t.Fatalf("Delete must delete the stream once, got %+v", del)
	}
}
