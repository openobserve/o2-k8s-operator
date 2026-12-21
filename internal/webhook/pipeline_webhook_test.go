package webhook

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// newPipelineServer fakes an OpenObserve org "default" whose only realtime pipeline
// is existingName reading from logs stream "app"
func newPipelineServer(t *testing.T, existingName string) *openobserve.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"build_type":"cloud"}`)
	})
	mux.HandleFunc("/api/default/pipelines", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"list":[{"pipeline_id":"1","name":%q,"enabled":true,
			"source":{"source_type":"realtime","org_id":"default","stream_name":"app","stream_type":"logs"}}]}`, existingName)
	})
	mux.HandleFunc("/api/default/pipelines/streams", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"list":[{"org_id":"default","stream_name":"app","stream_type":"logs"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return openobserve.NewClient(srv.URL, "user@example.com", "pass", "", true)
}

func newRealtimePipeline(name string) *v1.OpenObservePipeline {
	return &v1.OpenObservePipeline{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"},
		Spec: v1.OpenObservePipelineSpec{
			ConfigRef: v1.ConfigReference{Name: "o2"},
			Name:      name,
			Org:       "default",
			Source:    v1.PipelineSource{StreamName: "app", StreamType: "logs", SourceType: "realtime"},
		},
	}
}

func TestPipelineStreamInUse(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	v := &PipelineValidator{Client: fake.NewClientBuilder().WithScheme(scheme).Build()}

	cases := []struct {
		name, existing string
		synced         bool
		conflict       bool
	}{
		{"synced pipeline re-applied is not a conflict with its own copy", "mine", true, false},
		{"another pipeline on the stream is a conflict", "theirs", true, true},
		{"new pipeline sharing a name with an unmanaged one is a conflict", "mine", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o2Client := newPipelineServer(t, tc.existing)
			pipeline := newRealtimePipeline("mine")
			if tc.synced {
				pipeline.Status.OpenObservePipelineID = "1"
			}
			errs := v.performOpenObserveValidation(context.Background(), pipeline, o2Client)

			if !tc.conflict {
				if len(errs) != 0 {
					t.Fatalf("expected no errors, got %v", errs)
				}
				return
			}
			want := fmt.Sprintf("already in use by pipeline '%s'", tc.existing)
			if !strings.Contains(strings.Join(errs, "; "), want) {
				t.Fatalf("expected %q, got %v", want, errs)
			}
		})
	}
}

func TestPipelineRenameRejectedOnceSynced(t *testing.T) {
	v := &PipelineValidator{}
	synced := newRealtimePipeline("old")
	synced.Status.OpenObservePipelineID = "1"
	renamed := synced.DeepCopy()
	renamed.Spec.Name = "new"

	_, err := v.ValidateUpdate(context.Background(), synced, renamed)
	if err == nil || !strings.Contains(err.Error(), "renaming a realtime pipeline") {
		t.Fatalf("expected rename to be rejected, got %v", err)
	}
}

// pipelineFallbackValidator holds Configs east/o2 and west/o2 on different servers, and ops/o2 with organization ops.
func pipelineFallbackValidator(existing ...*v1.OpenObservePipeline) *PipelineValidator {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "east"}, Spec: v1.OpenObserveConfigSpec{Endpoint: "https://east.example"}},
		&v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "west"}, Spec: v1.OpenObserveConfigSpec{Endpoint: "https://west.example"}},
		&v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ops"}, Spec: v1.OpenObserveConfigSpec{Endpoint: "https://ops.example", Organization: "ops"}},
		&v1.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "alias", Namespace: "ops"}, Spec: v1.OpenObserveConfigSpec{Endpoint: "https://OPS.example:443/", Organization: "ops"}},
	)
	for _, p := range existing {
		b = b.WithObjects(p)
	}
	return &PipelineValidator{Client: b.Build()}
}

func fallbackPipeline(ns, name, config, org, streamType string) *v1.OpenObservePipeline {
	return &v1.OpenObservePipeline{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: v1.OpenObservePipelineSpec{
			ConfigRef: v1.ConfigReference{Name: config},
			Name:      name,
			Org:       org,
			Source:    v1.PipelineSource{StreamName: "app", StreamType: streamType},
		},
	}
}

func TestPipelineFallbackResolvesConfigAndOrg(t *testing.T) {
	cases := []struct {
		name               string
		existing, incoming *v1.OpenObservePipeline
		conflict           bool
	}{
		{"namespace-local Configs in different namespaces are different servers",
			fallbackPipeline("east", "p", "o2", "", "logs"), fallbackPipeline("west", "p", "o2", "", "logs"), false},
		{"same namespace-local Config is a conflict",
			fallbackPipeline("east", "p", "o2", "", "logs"), fallbackPipeline("east", "q", "o2", "", "logs"), true},
		{"inherited organization matches the one named",
			fallbackPipeline("ops", "p", "o2", "", "logs"), fallbackPipeline("ops", "q", "o2", "ops", "logs"), true},
		{"named organization matches the inherited one",
			fallbackPipeline("ops", "p", "o2", "ops", "logs"), fallbackPipeline("ops", "q", "o2", "", "logs"), true},
		{"inherited organization differs from default",
			fallbackPipeline("ops", "p", "o2", "", "logs"), fallbackPipeline("ops", "q", "o2", "default", "logs"), false},
		{"two Configs on one server are the same server",
			fallbackPipeline("ops", "p", "o2", "", "logs"), fallbackPipeline("ops", "q", "alias", "", "logs"), true},
		{"omitted stream type is logs",
			fallbackPipeline("east", "p", "o2", "", ""), fallbackPipeline("east", "q", "o2", "", "logs"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := pipelineFallbackValidator(tc.existing)
			errs := v.checkDuplicateStreamsInCluster(context.Background(), tc.incoming)
			if got := len(errs) > 0; got != tc.conflict {
				t.Fatalf("conflict = %v, want %v: %v", got, tc.conflict, errs)
			}
		})
	}
}
