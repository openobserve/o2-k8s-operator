package controller

import (
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// notUTF8 holds bytes that JSON encoding would replace with U+FFFD.
var notUTF8 = []byte{'p', 0xff, 0xfe, 'w'}

func TestSecretTextRefusesBytesThatAreNotUTF8(t *testing.T) {
	if v, err := secretText("spec.x", "s", "k", []byte("héllo")); err != nil || v != "héllo" {
		t.Fatalf("UTF-8 text is returned unchanged: %q %v", v, err)
	}
	_, err := secretText("spec.x", "s", "k", notUTF8)
	if err == nil || !strings.Contains(err.Error(), `spec.x: key "k" of Secret s is not UTF-8 text`) || strings.Contains(err.Error(), "\xff") {
		t.Fatalf("invalid bytes are refused, naming field, Secret and key only: %v", err)
	}
}

func TestSyntheticRefusesSecretValuesThatAreNotUTF8(t *testing.T) {
	for name, set := range map[string]func(*corev1.Secret, *o2operator.OpenObserveSynthetic){
		"auth.secretRef":        func(s *corev1.Secret, _ *o2operator.OpenObserveSynthetic) { s.Data["password"] = notUTF8 },
		"variables[].valueFrom": func(s *corev1.Secret, _ *o2operator.OpenObserveSynthetic) { s.Data["api-key"] = notUTF8 },
		"cookies[].valueFrom": func(s *corev1.Secret, syn *o2operator.OpenObserveSynthetic) {
			s.Data["session"] = notUTF8
			syn.Spec.Type = "browser"
			syn.Spec.Cookies = []o2operator.SyntheticCookie{{Name: "sid", Domain: "example.com",
				ValueFrom: o2operator.SecretKeyRef{Name: "probe", Key: "session"}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			syn, sec := newSynthetic(false), probeSecret()
			set(sec, syn)
			k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
				"GET /api/organizations":       answer(orgsBody),
				"GET /api/default/synthetics":  answer(`{"checks":[],"total":0}`),
				"POST /api/default/synthetics": answer(`{"id":"SYN1","name":"homepage"}`),
			}, syn, sec)
			got, _ := reconcileSynthetic(t, k8s)
			ready := readyOf(got.Status.Conditions)
			if ready.Reason != "SecretError" || !strings.Contains(ready.Message, "is not UTF-8 text") || strings.Contains(ready.Message, "\xff") {
				t.Fatalf("Ready = %+v", ready)
			}
			if o2.count("POST", "/api/default/synthetics") != 0 {
				t.Fatal("nothing is sent while a Secret value is not UTF-8")
			}
		})
	}
}

func TestOncallTeamRefusesAnEmailSecretThatIsNotUTF8(t *testing.T) {
	team := newTeam()
	team.Spec.Members[0].EmailFrom = &o2operator.OncallSecretKeyRef{Name: "people", Key: "email"}
	people := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "people", Namespace: "ns"}, Data: map[string][]byte{"email": notUTF8}}
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody)}, team, people)
	ready := reconcileOnce(t, k8s, &OncallTeamReconciler{Client: k8s, Scheme: k8s.Scheme()}, &o2operator.OpenObserveOncallTeam{})
	if ready == nil || ready.Reason != "SecretError" || !strings.Contains(ready.Message, `key "email" of Secret people is not UTF-8 text`) {
		t.Fatalf("Ready = %+v", ready)
	}
	if o2.count("POST", "/api/default/oncall/teams") != 0 {
		t.Fatal("no team is written while a Secret value is not UTF-8")
	}
}

func TestPlainAlertUpdateAndDeleteSendTheDefaultFolder(t *testing.T) {
	// #10: a service account's update and delete of an alert in the default folder are refused without folder=default.
	alert := syncedAlert("")
	alert.Status.FolderID = "default"
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{
		"GET /api/organizations":        answer(orgsBody),
		"GET /api/v2/default/alerts":    answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`),
		"GET /api/v2/default/alerts/A1": answer(`{"id":"A1","name":"a1"}`),
		"PUT /api/v2/default/alerts/A1": answer(`{}`),
		"DELETE /api/v2/default/alerts/A1": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("folder") != "default" {
				http.Error(w, "Unauthorized Access", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		},
	}, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	if err := reconcileKey(t, r, client.ObjectKeyFromObject(alert)); err != nil {
		t.Fatal(err)
	}
	if put := o2.find("PUT", "/api/v2/default/alerts/A1"); len(put) != 1 || put[0].Query != "folder=default" {
		t.Fatalf("the update sends folder=default: %+v", put)
	}
	if err := deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r); err != nil {
		t.Fatal(err)
	}
	if del := o2.find("DELETE", "/api/v2/default/alerts/A1"); len(del) != 1 || del[0].Query != "folder=default" {
		t.Fatalf("the delete sends folder=default: %+v", del)
	}
}

func TestLegacyAlertMovedOnTheServerIsDeletedFromItsFolder(t *testing.T) {
	// R14: an alert with no recorded folder may have been moved in the UI, so its folder is looked up even when the spec has none.
	alert := syncedAlert("")
	alert.Status.FolderID = ""
	k8s, o2 := driftFixture(t, map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody),
		"GET /api/v2/default/alerts": answer(`{"list":[{"alert_id":"A1","name":"a1","folder_id":"F7"}]}`),
		"DELETE /api/v2/default/alerts/A1": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("folder") != "F7" {
				http.Error(w, "Unauthorized Access", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}}, alert)
	r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
	_ = deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r)
	if del := o2.find("DELETE", "/api/v2/default/alerts/A1"); len(del) != 1 || del[0].Query != "folder=F7" || finalizerKept(t, k8s, alert) {
		t.Fatalf("the delete goes to the folder the server lists the alert in: %+v", del)
	}
}

func TestAlertFromV140IsDeletedWithItsFolder(t *testing.T) {
	// An alert v1.4.0 synced has no recorded folder; deleted before any v2 reconcile, it still sends one.
	for name, tc := range map[string]struct {
		folderName string
		list       string
		want       string
	}{
		"default folder": {"", `{"list":[{"alert_id":"A1","name":"a1","folder_id":"default"}]}`, "folder=default"},
		"named folder":   {"team", `{"list":[{"alert_id":"A1","name":"a1","folder_id":"F7"}]}`, "folder=F7"},
	} {
		t.Run(name, func(t *testing.T) {
			alert := syncedAlert(tc.folderName)
			alert.Status.FolderID = ""
			handlers := map[string]http.HandlerFunc{"GET /api/organizations": answer(orgsBody), "DELETE /api/v2/default/alerts/A1": answer(`{}`)}
			if tc.list != "" {
				handlers["GET /api/v2/default/alerts"] = answer(tc.list)
			}
			k8s, o2 := driftFixture(t, handlers, alert)
			r := &AlertReconciler{Client: k8s, Scheme: k8s.Scheme()}
			if err := deleteAndReconcile(t, k8s, &o2operator.OpenObserveAlert{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}, r); err != nil {
				t.Fatal(err)
			}
			if del := o2.find("DELETE", "/api/v2/default/alerts/A1"); len(del) != 1 || del[0].Query != tc.want {
				t.Fatalf("the delete sends %s: %+v", tc.want, del)
			}
		})
	}
}
