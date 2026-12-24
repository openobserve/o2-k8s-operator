package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

// statusPageQuietRetries is how many quiet retries fit in statusPageQuietWindow when each check comes enterpriseRetry after
// the one before, as the requeues of a page that keeps failing do.
const statusPageQuietRetries = int(statusPageQuietWindow / enterpriseRetry)

// tickingClock reads enterpriseRetry later at each call, so a loop of reconciles spans the time the requeues would.
func tickingClock() func() time.Time {
	t := time.Now()
	return func() time.Time {
		t = t.Add(enterpriseRetry)
		return t
	}
}

var statusPageKey = types.NamespacedName{Name: "page1", Namespace: "ns"}

func newStatusPage(mutate func(*o2operator.OpenObserveStatusPageSpec)) *o2operator.OpenObserveStatusPage {
	p := &o2operator.OpenObserveStatusPage{
		ObjectMeta: metav1.ObjectMeta{Name: "page1", Namespace: "ns", Generation: 1, Finalizers: []string{statusPageFinalizer}},
		Spec: o2operator.OpenObserveStatusPageSpec{
			ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "Acme status", Description: "Live", Visibility: "draft",
			Components: []o2operator.StatusPageComponent{
				{Name: "API", SyntheticRefs: []string{"api-check"}, SyntheticIDs: []string{"K2"}},
				{Name: "Web", Description: "site"},
			},
		},
	}
	if mutate != nil {
		mutate(&p.Spec)
	}
	return p
}

// syncedSynthetic is a Synthetic named homepage whose current generation synced as check id through Config o2.
func syncedSynthetic(name, id string) *o2operator.OpenObserveSynthetic {
	syn := &o2operator.OpenObserveSynthetic{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Generation: 1},
		Spec:   o2operator.OpenObserveSyntheticSpec{ConfigRef: o2operator.ConfigReference{Name: "o2"}, Name: "homepage"},
		Status: o2operator.OpenObserveSyntheticStatus{SyntheticID: id, Organization: "default", ObservedGeneration: 1}}
	readyCondition(&syn.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	return syn
}

func reconcileStatusPage(t *testing.T, k8s client.Client) (*o2operator.OpenObserveStatusPage, ctrl.Result, error) {
	t.Helper()
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	got := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, got)
	return got, res, err
}

func readyOf(conds []metav1.Condition) metav1.Condition {
	if c := meta.FindStatusCondition(conds, "Ready"); c != nil {
		return *c
	}
	return metav1.Condition{}
}

// fakePage is one status page as OpenObserve keeps it: settings changed field by field, a password state, components
// replaced in full, and the order of the writes. The hooks make it answer as a misbehaving server would.
type fakePage struct {
	mu          sync.Mutex
	id          string
	exists      bool
	fields      map[string]interface{}
	passwordSet bool
	passwords   []string
	components  []map[string]interface{}
	order       []string
	// staleReads is how many of the next page reads answer staleRead instead of the page.
	staleReads int
	staleRead  string
	// omitComponents leaves the components out of every read.
	omitComponents bool
	// dropImages ignores logo_img and favicon_img, as an open source build does.
	dropImages bool
	// ignorePasswords answers a password write with 200 and keeps the password state as it was.
	ignorePasswords bool
	// ignoreComponents answers a components write with 200 and keeps the rows as they were.
	ignoreComponents bool
	// refuse returns an HTTP status to answer a write of kind (see writeKind) with instead of applying it, or 0.
	refuse func(kind string) int
	// echo is written as the reply to a write that carries a password, instead of the page.
	echo string
}

// newFakePage is page P1 as created from the spec's name and description, with the server's defaults; exists is false.
func newFakePage(spec o2operator.OpenObserveStatusPageSpec) *fakePage {
	return &fakePage{id: "P1", fields: map[string]interface{}{"name": spec.Name, "description": spec.Description, "visibility": 0.0,
		"noindex": true, "show_uptime_percent": true, "show_timeline_bars": true, "show_response_time": false,
		"confirm_failures": 2.0, "confirm_recovery": 2.0}, components: []map[string]interface{}{}}
}

// existingPage is page P1 already holding everything spec asks for, at visibility with the password state and components given.
func existingPage(spec o2operator.OpenObserveStatusPageSpec, visibility int, passwordSet bool, components string) *fakePage {
	p := newFakePage(spec)
	p.exists, p.passwordSet = true, passwordSet
	for k, v := range map[string]interface{}{"visibility": float64(visibility), "brand_name": "", "accent_color": "", "logo_img": "", "favicon_img": ""} {
		p.fields[k] = v
	}
	if err := json.Unmarshal([]byte(components), &p.components); err != nil {
		panic(err)
	}
	return p
}

// writeKind names a settings write for the order: a visibility-only write, a password-only clear or set, or the settings.
func writeKind(body map[string]interface{}) string {
	pw, hasPassword := body["password"]
	switch {
	case len(body) == 1 && body["visibility"] != nil:
		return fmt.Sprintf("visibility %v", body["visibility"])
	case len(body) == 2 && hasPassword && pw == "":
		return "clear"
	case len(body) == 2 && hasPassword:
		return "password"
	case hasPassword && pw == "":
		return "settings+clear"
	case hasPassword:
		return "settings+password"
	}
	return "settings"
}

func (p *fakePage) json(withComponents bool) string {
	m := map[string]interface{}{"id": p.id, "slug": "SLUG1", "password_set": p.passwordSet}
	for k, v := range p.fields {
		m[k] = v
	}
	if withComponents && !p.omitComponents {
		m["components"] = p.components
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func (p *fakePage) orderText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.order, ", ")
}

func (p *fakePage) visibility() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fields["visibility"].(float64)
}

func (p *fakePage) handlers() map[string]http.HandlerFunc {
	path := "/api/default/status_pages/" + p.id
	missing := func(w http.ResponseWriter) { http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound) }
	return map[string]http.HandlerFunc{
		"GET /api/organizations":         answer(orgsBody),
		"GET /api/default/synthetics/K1": answer(`{"id":"K1","name":"homepage"}`),
		"GET /api/default/status_pages": func(w http.ResponseWriter, _ *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.exists {
				fmt.Fprint(w, `{"pages":[],"total":0}`)
				return
			}
			fmt.Fprintf(w, `{"pages":[{"id":%q,"name":%q}],"total":1}`, p.id, p.fields["name"])
		},
		"POST /api/default/status_pages": func(w http.ResponseWriter, r *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			p.exists, p.fields["name"], p.fields["description"] = true, body["name"], body["description"]
			fmt.Fprint(w, p.json(false))
		},
		"GET " + path: func(w http.ResponseWriter, _ *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			switch {
			case !p.exists:
				missing(w)
			case p.staleReads > 0:
				p.staleReads--
				fmt.Fprint(w, p.staleRead)
			default:
				fmt.Fprint(w, p.json(true))
			}
		},
		"PUT " + path: func(w http.ResponseWriter, r *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.exists {
				missing(w)
				return
			}
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			kind := writeKind(body)
			if p.refuse != nil {
				if code := p.refuse(kind); code != 0 {
					http.Error(w, fmt.Sprintf(`{"code":%d,"message":"refused %v"}`, code, body["password"]), code)
					return
				}
			}
			p.order = append(p.order, kind)
			for k, v := range body {
				switch {
				case k == "password" && !p.ignorePasswords:
					p.passwordSet = v != ""
					if v != "" {
						p.passwords = append(p.passwords, fmt.Sprint(v))
					}
				case k == "password":
				case p.dropImages && (k == "logo_img" || k == "favicon_img"):
				default:
					p.fields[k] = v
				}
			}
			if _, sent := body["password"]; sent && p.echo != "" {
				fmt.Fprint(w, p.echo)
				return
			}
			fmt.Fprint(w, p.json(false))
		},
		"PUT " + path + "/components": func(w http.ResponseWriter, r *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.exists {
				missing(w)
				return
			}
			if p.refuse != nil {
				if code := p.refuse("components"); code != 0 {
					http.Error(w, fmt.Sprintf(`{"code":%d,"message":"refused"}`, code), code)
					return
				}
			}
			p.order = append(p.order, "components")
			var body struct{ Components []map[string]interface{} }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if p.ignoreComponents {
				fmt.Fprint(w, `{"code":200,"message":"updated"}`)
				return
			}
			for i, c := range body.Components {
				if c["id"] == nil {
					c["id"] = fmt.Sprintf("C%d", i+1)
				}
			}
			p.components = append([]map[string]interface{}{}, body.Components...)
			fmt.Fprint(w, `{"code":200,"message":"updated"}`)
		},
		"DELETE " + path: func(w http.ResponseWriter, _ *http.Request) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.exists = false
			fmt.Fprint(w, `{"code":200,"message":"deleted"}`)
		},
	}
}

// pageHandlers is a fake server with no page yet, which creates P1; refuse, when set, refuses writes of some kinds.
func pageHandlers(refuse func(kind string) int) (map[string]http.HandlerFunc, *fakePage) {
	p := newFakePage(newStatusPage(nil).Spec)
	p.refuse = refuse
	return p.handlers(), p
}

// passwordSecret is the page password Secret, labelled for that use, at resourceVersion rv ("" lets the client set one).
func passwordSecret(rv string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns", UID: "U1", ResourceVersion: rv,
		Labels: map[string]string{o2operator.StatusPagePasswordLabel: "true"}},
		Data: map[string][]byte{"password": []byte("s3cret")}}
}

// settledPasswordPage is a password page whose last sync of generation 1 succeeded with the Secret at version rv.
func settledPasswordPage(rv string, lastSync time.Time) *o2operator.OpenObserveStatusPage {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: lastSync}, PasswordSecret: &o2operator.StatusPageSecretVersion{UID: "U1", ResourceVersion: rv, Key: "password"},
		Slug: "SLUG1", Components: []o2operator.StatusPageComponentStatus{}}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	return page
}

// publicPage is a synced page P1 at generation 1 whose spec, now generation 2, asks for visibility and comps.
func publicPage(visibility string, comps []o2operator.StatusPageComponent) *o2operator.OpenObserveStatusPage {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = visibility, comps
		if visibility == "password" {
			s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
		}
	})
	page.Generation = 2
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", ObservedGeneration: 1,
		Components: []o2operator.StatusPageComponentStatus{{Name: "Staff", ID: "C1"}}, ComponentCount: 1}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	return page
}

// withSecretVersion records the Secret's current resourceVersion as the one last sent, so only a later change rotates it.
func withSecretVersion(t *testing.T, k8s client.Client) {
	t.Helper()
	sec, stored := &corev1.Secret{}, &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "page-pw"}, sec)
	_ = k8s.Get(context.Background(), statusPageKey, stored)
	stored.Status.PasswordSecret = &o2operator.StatusPageSecretVersion{UID: string(sec.UID), ResourceVersion: sec.ResourceVersion, Key: "password"}
	if err := k8s.Status().Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
}

// writes counts the requests to the fake server that are not reads.
func writes(o2 *driftO2) int {
	n := 0
	for _, c := range o2.calls {
		if c.Method != "GET" {
			n++
		}
	}
	return n
}

// passwordCheckAfter reports a requeue at the password check interval, spread by at most a tenth.
func passwordCheckAfter(res ctrl.Result) bool {
	return res.RequeueAfter >= statusPagePasswordCheck && res.RequeueAfter <= statusPagePasswordCheck+statusPagePasswordCheck/10
}

func secretRead(key client.ObjectKey, obj client.Object) bool {
	_, ok := obj.(*corev1.Secret)
	return ok && key.Name == "page-pw"
}

// timingOutSecrets wraps k8s so that every read of the page's password Secret times out.
func timingOutSecrets(k8s client.Client) client.Client {
	return interceptor.NewClient(k8s.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if secretRead(key, obj) {
				return apierrors.NewTimeoutError("etcd is slow", 1)
			}
			return c.Get(ctx, key, obj, opts...)
		}})
}

// transientFixture is a settled password page P1, published on the fake server, whose reads matching fail time out.
func transientFixture(t *testing.T, lastSync time.Time, fail func(client.ObjectKey, client.Object) bool) (client.Client, client.Client, *driftO2, *fakePage) {
	t.Helper()
	page := settledPasswordPage("", lastSync)
	server := existingPage(page.Spec, 2, true, `[]`)
	base, o2 := driftFixture(t, server.handlers(), page, passwordSecret(""))
	withSecretVersion(t, base)
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if fail(key, obj) {
				return apierrors.NewTimeoutError("etcd is slow", 1)
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	return base, k8s, o2, server
}

// deletingPage is a synced page being deleted, with the fake server holding it.
func deletingPage(t *testing.T) (map[string]http.HandlerFunc, *o2operator.OpenObserveStatusPage) {
	t.Helper()
	page := newStatusPage(nil)
	now := metav1.Now()
	page.DeletionTimestamp = &now
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}
	return existingPage(page.Spec, 0, false, `[]`).handlers(), page
}

// changedReader is the API reader of a resource that changed while its page was written: its generation moved on, or its
// password Secret is gone.
type changedReader struct {
	client.Client
	secretGone bool
}

func (c changedReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	switch o := obj.(type) {
	case *o2operator.OpenObserveStatusPage:
		if !c.secretGone {
			o.Generation++
		}
	case *corev1.Secret:
		if c.secretGone {
			return apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, key.Name)
		}
	}
	return nil
}

func TestStatusPageIsCreatedWithItsSettingsAndComponents(t *testing.T) {
	h, server := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	post := o2.find("POST", "/api/default/status_pages")
	if len(post) != 1 || post[0].Body["name"] != "Acme status" || post[0].Body["description"] != "Live" {
		t.Fatalf("create = %+v", post)
	}
	put := o2.find("PUT", "/api/default/status_pages/P1")
	if len(put) != 1 {
		t.Fatalf("a new draft page is written once: %+v", put)
	}
	b := put[0].Body
	if b["visibility"] != 0.0 || b["noindex"] != true || b["show_response_time"] != false || b["confirm_failures"] != 2.0 ||
		b["brand_name"] != "" || b["accent_color"] != "" || b["logo_img"] != "" {
		t.Fatalf("every setting is sent, removed strings as \"\": %v", b)
	}
	if _, sent := b["password"]; sent {
		t.Fatalf("a draft page sends no password: %v", b)
	}
	comps := o2.find("PUT", "/api/default/status_pages/P1/components")
	if len(comps) != 1 {
		t.Fatalf("component writes = %+v", comps)
	}
	list := comps[0].Body["components"].([]interface{})
	api := list[0].(map[string]interface{})
	if len(list) != 2 || api["name"] != "API" || fmt.Sprint(api["check_ids"]) != "[K1 K2]" || api["id"] != nil {
		t.Fatalf("components = %v", list)
	}
	if server.orderText() != "settings, components" {
		t.Fatalf("a page created in this sync is already draft, so it is not set to draft again: %s", server.orderText())
	}
	s := got.Status
	if s.StatusPageID != "P1" || s.Slug != "SLUG1" || s.PublicURL != "" || s.ComponentCount != 2 ||
		s.Components[0].ID != "C1" || s.Components[1].ID != "C2" || s.Organization != "default" || s.Endpoint == "" {
		t.Fatalf("status = %+v", s)
	}
	if r := readyOf(s.Conditions); r.Status != metav1.ConditionTrue || r.Reason != "Created" {
		t.Fatalf("ready = %+v", r)
	}

	// A second pass with nothing changed writes nothing.
	before := len(o2.calls)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	if len(o2.calls) != before {
		t.Fatalf("an in-sync page made %d calls", len(o2.calls)-before)
	}
}

func TestStatusPagePublicURLIsSetOnlyOncePublished(t *testing.T) {
	// F7: a draft page answers not found at its address, so status.publicURL is set only once the page is published.
	page := publicPage("public", nil)
	page.Status.PublicURL = "http://stale/status/OLD"
	server := existingPage(page.Spec, 0, false, `[]`)
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || server.visibility() != 1 || !strings.HasSuffix(got.Status.PublicURL, "/status/SLUG1") || strings.Contains(got.Status.PublicURL, "stale") {
		t.Fatalf("a published page records its address: %v %s %q", err, server.orderText(), got.Status.PublicURL)
	}
	got.Spec.Visibility = "draft"
	got.Generation = 3
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got, _, err = reconcileStatusPage(t, k8s)
	if err != nil || server.visibility() != 0 || got.Status.PublicURL != "" {
		t.Fatalf("a page made draft records no address: %v %s %q", err, server.orderText(), got.Status.PublicURL)
	}
}

func TestStatusPageResolvesEachSyntheticOnce(t *testing.T) {
	// S4: components naming the same Synthetic resolve it once per reconcile, so the reads do not grow with the repeats.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Components = []o2operator.StatusPageComponent{
			{Name: "A", SyntheticRefs: []string{"api-check"}}, {Name: "B", SyntheticRefs: []string{"api-check"}}, {Name: "C", SyntheticRefs: []string{"api-check"}},
		}
	})
	h, _ := pageHandlers(nil)
	base, _ := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	reads := 0
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*o2operator.OpenObserveSynthetic); ok && key.Name == "api-check" {
				reads++
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || reads != 1 || got.Status.ComponentCount != 3 {
		t.Fatalf("the Synthetic is read once for three components: %v, %d reads, %+v", err, reads, got.Status)
	}
}

func TestStatusPageKeepsComponentIDsByName(t *testing.T) {
	page := newStatusPage(nil)
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}
	server := existingPage(page.Spec, 0, false, `[{"id":"C9","name":"Web","check_ids":[]},{"id":"C1","name":"API","check_ids":["K2","K1"]}]`)
	k8s, o2 := driftFixture(t, server.handlers(), page, syncedSynthetic("api-check", "K1"))
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	comps := o2.find("PUT", "/api/default/status_pages/P1/components")
	if len(comps) != 1 {
		t.Fatalf("a reordered page is written once, got %d", len(comps))
	}
	list := comps[0].Body["components"].([]interface{})
	if list[0].(map[string]interface{})["id"] != "C1" || list[1].(map[string]interface{})["id"] != "C9" {
		t.Fatalf("each component keeps its ID by name, in the spec's order: %v", list)
	}
	if o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatal("a recorded page is never created again")
	}
	if server.orderText() != "visibility 0, settings, components" {
		t.Fatalf("a page that reads as draft is still set to draft first, since a read can be stale: %s", server.orderText())
	}
}

func TestStatusPageResyncOfAMatchingPublishedPageWritesNothing(t *testing.T) {
	// A public page that already holds the spec is never taken offline by a resync.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Visibility = "public" })
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Hour)}}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	server := existingPage(page.Spec, 1, false,
		`[{"id":"C1","name":"API","check_ids":["K1","K2"]},{"id":"C2","name":"Web","description":"site","check_ids":[]}]`)
	k8s, o2 := driftFixture(t, server.handlers(), page, syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue || writes(o2) != 0 || server.visibility() != 1 {
		t.Fatalf("a matching page is only read: %v %+v %+v", err, readyOf(got.Status.Conditions), o2.calls)
	}
}

func TestStatusPageWaitsForItsSynthetic(t *testing.T) {
	h, _ := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", ""))
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "ChildNotReady" || !strings.Contains(r.Message, "api-check") || res.RequeueAfter == 0 {
		t.Fatalf("ready = %+v, requeue %v", r, res.RequeueAfter)
	}
	if o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatal("nothing is created before every reference resolves")
	}
}

func TestStatusPagePassesOnABlockedSynthetic(t *testing.T) {
	syn := syncedSynthetic("api-check", "")
	syn.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "SyntheticsDisabled", Message: "off"}}
	h, _ := pageHandlers(nil)
	k8s, _ := driftFixture(t, h, newStatusPage(nil), syn)
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "SyntheticsDisabled" || res.RequeueAfter != 5*time.Minute {
		t.Fatalf("ready = %+v, requeue %v", r, res.RequeueAfter)
	}
}

func TestStatusPageWithTheSameNameIsNotAdoptedByDefault(t *testing.T) {
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"OLD","name":"Acme status","slug":"S","visibility":1,"password_set":false}],"total":1}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "StatusPageExists" || !strings.Contains(r.Message, "spec.adopt") {
		t.Fatalf("ready = %+v", r)
	}
	if o2.count("POST", "/api/default/status_pages") != 0 || o2.count("PUT", "/api/default/status_pages/OLD") != 0 {
		t.Fatal("an existing page must not be changed without spec.adopt")
	}

	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"A","name":"Acme status"},{"id":"B","name":"Acme status"}],"total":2}`)
	k8s, o2 = driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Adopt = true }), syncedSynthetic("api-check", "K1"))
	got, _, err = reconcileStatusPage(t, k8s)
	if err == nil || !strings.Contains(readyOf(got.Status.Conditions).Message, "adopt needs exactly one") {
		t.Fatalf("two pages of the name cannot be adopted, got %v %+v", err, got.Status.Conditions)
	}
	if o2.count("PUT", "/api/default/status_pages/A") != 0 || o2.count("PUT", "/api/default/status_pages/B") != 0 {
		t.Fatal("neither page may be written")
	}
}

func TestStatusPageCreatedThenFailedKeepsItsID(t *testing.T) {
	fail := true
	h, _ := pageHandlers(func(kind string) int {
		if fail && kind == "settings" {
			return http.StatusInternalServerError
		}
		return 0
	})
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "P1" || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
		t.Fatalf("the created page is recorded before the failed settings write: %v %+v", err, got.Status)
	}
	fail = false
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	if o2.count("POST", "/api/default/status_pages") != 1 {
		t.Fatal("the retry must update the recorded page, not create a second one")
	}
}

func TestStatusPageRecreatedIsNotSyncedUntilItsSettingsAre(t *testing.T) {
	var k8s client.Client
	var syncedAtPut, readyAtPut *metav1.Condition
	h, _ := pageHandlers(func(string) int {
		got := &o2operator.OpenObserveStatusPage{}
		_ = k8s.Get(context.Background(), statusPageKey, got)
		syncedAtPut = meta.FindStatusCondition(got.Status.Conditions, "Synced")
		readyAtPut = meta.FindStatusCondition(got.Status.Conditions, "Ready")
		return http.StatusInternalServerError
	})
	h["GET /api/default/status_pages/OLD"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	}
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil })
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "OLD", Organization: "default", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: time.Now().Add(-time.Hour)}}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	k8s, _ = driftFixture(t, h, page)
	if _, _, err := reconcileStatusPage(t, k8s); err == nil {
		t.Fatal("the failed settings write is an error")
	}
	if syncedAtPut == nil || syncedAtPut.Status == metav1.ConditionTrue {
		t.Fatalf("the re-created page is recorded as not synced before its settings are written: %+v", syncedAtPut)
	}
	if readyAtPut == nil || readyAtPut.Status == metav1.ConditionTrue || readyAtPut.Reason != "Creating" {
		t.Fatalf("Ready moves with Synced, so nothing waits on an unconfigured page: %+v", readyAtPut)
	}
}

func TestStatusPageReportsADroppedLogo(t *testing.T) {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8=", BrandName: "Acme"}
	})
	h, server := pageHandlers(nil)
	server.dropImages = true
	k8s, o2 := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	r := readyOf(got.Status.Conditions)
	if r.Status != metav1.ConditionFalse || r.Reason != "EnterpriseRequired" || !strings.Contains(r.Message, "spec.branding.logoImage") {
		t.Fatalf("ready = %+v", r)
	}
	if got.Status.StatusPageID != "P1" || got.Status.ObservedGeneration != 1 || got.Status.ComponentCount != 2 {
		t.Fatalf("the rest of the page is synced: %+v", got.Status)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, "Synced"); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("a page whose logo was dropped is still synced: %+v", c)
	}

	// Neither the next pass nor a due resync writes the page again for an image the server keeps dropping.
	before := writes(o2)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	old := metav1.NewTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	_ = k8s.Get(context.Background(), statusPageKey, got)
	for i := range got.Status.Conditions {
		got.Status.Conditions[i].LastTransitionTime = old
	}
	got.Status.LastSyncTime = &metav1.Time{Time: time.Now().Add(-time.Hour)}
	if err := k8s.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got, _, err = reconcileStatusPage(t, k8s)
	if err != nil || writes(o2) != before {
		t.Fatalf("the dropped logo is not written in a loop: %v, %d writes", err, writes(o2)-before)
	}
	for _, typ := range []string{"Synced", "Ready"} {
		if c := meta.FindStatusCondition(got.Status.Conditions, typ); c == nil || !c.LastTransitionTime.Equal(&old) {
			t.Fatalf("%s did not change status, so its lastTransitionTime stays: %+v", typ, c)
		}
	}
}

func TestStatusPageDroppedLogoIsWrittenWithTheNextSpecChange(t *testing.T) {
	// F3, F14: after an upgrade a resync does not treat the dropped logo as drift; the next spec change writes it.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8=", BrandName: "Acme"}
	})
	h, server := pageHandlers(nil)
	server.dropImages = true
	build := "opensource"
	h["GET /config"] = func(w http.ResponseWriter, _ *http.Request) {
		server.mu.Lock()
		defer server.mu.Unlock()
		fmt.Fprintf(w, `{"build_type":%q}`, build)
	}
	k8s, o2 := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "EnterpriseRequired" {
		t.Fatalf("the open source build drops the logo: %v %+v", err, readyOf(got.Status.Conditions))
	}
	server.mu.Lock()
	server.dropImages, build = false, "enterprise"
	server.mu.Unlock()
	got.Status.LastSyncTime = &metav1.Time{Time: time.Now().Add(-time.Hour)}
	if err := k8s.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	before := writes(o2)
	if got, _, err = reconcileStatusPage(t, k8s); err != nil || writes(o2) != before {
		t.Fatalf("a resync does not write a logo the server dropped at this generation: %v, %d writes", err, writes(o2)-before)
	}
	got.Spec.Description = "edited"
	got.Generation = 2
	if err := k8s.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	got, _, err = reconcileStatusPage(t, k8s)
	server.mu.Lock()
	logo := server.fields["logo_img"]
	server.mu.Unlock()
	if err != nil || logo != "aGVsbG8=" || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("the spec change writes the logo to the upgraded server and the page is Ready: %v %v %+v", err, logo, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageDroppedImageNeverTakesAPublishedPageOffline(t *testing.T) {
	// F14: a logo the server does not keep is never drift, so a published page is not drafted for it.
	for name, tc := range map[string]struct {
		build   string
		dropped bool
	}{
		"open source, logo added by a spec edit":              {"opensource", false},
		"enterprise build that dropped it at this generation": {"enterprise", true},
	} {
		page := publicPage("public", nil)
		page.Spec.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8="}
		page.Status.Components = []o2operator.StatusPageComponentStatus{}
		if tc.dropped {
			page.Status.ObservedGeneration = 2
			page.Status.LastSyncTime = &metav1.Time{Time: time.Now().Add(-time.Hour)}
			readyCondition(&page.Status.Conditions, 2, metav1.ConditionTrue, "Updated", "synced")
			meta.SetStatusCondition(&page.Status.Conditions, metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse,
				Reason: "EnterpriseRequired", ObservedGeneration: 2, Message: "logo dropped"})
		}
		server := existingPage(page.Spec, 1, false, `[]`)
		server.dropImages = true
		h := server.handlers()
		h["GET /config"] = answer(fmt.Sprintf(`{"build_type":%q}`, tc.build))
		k8s, o2 := driftFixture(t, h, page)
		got, _, err := reconcileStatusPage(t, k8s)
		if err != nil || writes(o2) != 0 || server.visibility() != 1 {
			t.Fatalf("%s: the published page is not edited for its logo: %v %s", name, err, server.orderText())
		}
		if r := readyOf(got.Status.Conditions); r.Reason != "EnterpriseRequired" || !strings.Contains(r.Message, "spec.branding.logoImage") {
			t.Fatalf("%s: the missing logo is reported: %+v", name, r)
		}
	}
}

func TestStatusPagePasswordRotationIsConfirmedClearedThenSet(t *testing.T) {
	// DP-05, DP-06: a password page whose Secret rotated; the new password is installed while the page is draft, and the
	// server's password state is seen cleared before it is set, so an old password still in place cannot pass as the new.
	page := settledPasswordPage("before", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	k8s, o2 := driftFixture(t, server.handlers(), page, passwordSecret(""))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if server.orderText() != "visibility 0, clear, settings+password, components, visibility 2" {
		t.Fatalf("draft, clear, set while draft, rows, then publish: %s", server.orderText())
	}
	puts := o2.find("PUT", "/api/default/status_pages/P1")
	if last := puts[len(puts)-1]; last.Body["password"] != nil || len(last.Body) != 1 {
		t.Fatalf("the publishing write carries only the visibility: %+v", last.Body)
	}
	sec := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "page-pw"}, sec)
	if v := got.Status.PasswordSecret; v == nil || v.ResourceVersion != sec.ResourceVersion || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("the new version is recorded once confirmed: %+v %+v", v, readyOf(got.Status.Conditions))
	}
	if strings.Contains(fmt.Sprintf("%+v", got.Status), "s3cret") {
		t.Fatal("the password must never reach the status")
	}
}

func TestStatusPageFailedRotationLeavesThePageDraft(t *testing.T) {
	// DP-05: the new password cannot be written; the old one must not keep granting access.
	page := settledPasswordPage("before", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	server.refuse = func(kind string) int {
		if kind == "settings+password" {
			return http.StatusInternalServerError
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page, passwordSecret(""))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
		t.Fatalf("a failed rotation is not Ready: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if server.visibility() != 0 || server.passwordSet || got.Status.PasswordSecret != nil {
		t.Fatalf("the page is draft, its old password cleared, and no version recorded: %v %v %+v", server.visibility(), server.passwordSet,
			got.Status.PasswordSecret)
	}
}

func TestStatusPageTransientCheckDuringRotationStillDraftsThePage(t *testing.T) {
	// DP-05: the Secret rotated, and the check read answers 503: the rotation is known, so the page goes draft at once.
	page := settledPasswordPage("before", time.Now())
	page.Spec.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}}
	server := existingPage(page.Spec, 2, true, `[{"id":"C1","name":"API","check_ids":["K1"]}]`)
	h := server.handlers()
	h["GET /api/default/synthetics/K1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":503,"message":"busy"}`, http.StatusServiceUnavailable)
	}
	k8s, _ := driftFixture(t, h, page, passwordSecret(""), syncedSynthetic("api-check", "K1"))
	got, _, _ := reconcileStatusPage(t, k8s)
	if server.orderText() != "visibility 0" || len(server.passwords) != 0 || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue ||
		got.Status.PasswordSecret.ResourceVersion != "before" {
		t.Fatalf("the page is set to draft and nothing else is written: %s %v %+v", server.orderText(), server.passwords, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageKeptPasswordIsNotARotation(t *testing.T) {
	// DP-06: a server that keeps the old password whatever is sent; password_set alone cannot confirm the new one.
	page := settledPasswordPage("before", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	server.ignorePasswords = true
	k8s, _ := driftFixture(t, server.handlers(), page, passwordSecret(""))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue || got.Status.PasswordSecret != nil || server.visibility() != 0 {
		t.Fatalf("an unconfirmed rotation leaves the page draft and records nothing: %v %+v %s", err, got.Status.PasswordSecret, server.orderText())
	}

	// A server that never stores the password is caught when the page should read back with one.
	page = publicPage("password", nil)
	server = existingPage(page.Spec, 1, false, `[]`)
	server.ignorePasswords = true
	k8s, _ = driftFixture(t, server.handlers(), page, passwordSecret(""))
	for pass := 1; pass <= 2; pass++ {
		got, _, err := reconcileStatusPage(t, k8s)
		if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue || got.Status.PasswordSecret != nil || server.visibility() != 0 {
			t.Fatalf("pass %d: an ignored password is not Ready and the page stays draft: %v %+v", pass, err, readyOf(got.Status.Conditions))
		}
	}
}

func TestStatusPageStaleDraftReadStillDraftsFirst(t *testing.T) {
	// DP-07: the page is public, but the first read is an older draft version; the page is set to draft before any row is sent.
	page := publicPage("public", []o2operator.StatusPageComponent{{Name: "Private", SyntheticIDs: []string{"K5"}}})
	server := existingPage(page.Spec, 1, false, `[{"id":"C1","name":"Staff","check_ids":[]}]`)
	server.staleReads, server.staleRead = 1, `{"id":"P1","name":"Acme status","slug":"SLUG1","visibility":0,"password_set":false,"components":[]}`
	k8s, _ := driftFixture(t, server.handlers(), page)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	if server.orderText() != "visibility 0, settings, components, visibility 1" {
		t.Fatalf("draft before the rows, publish after them: %s", server.orderText())
	}
}

func TestStatusPageStaleRowsAreStillReplaced(t *testing.T) {
	// DP-08: the live draft holds private rows, and a stale read shows none, as the spec asks; the rows are still replaced.
	page := publicPage("public", nil)
	server := existingPage(page.Spec, 0, false, `[{"id":"C1","name":"Private","check_ids":["K9"]}]`)
	server.staleReads, server.staleRead = 1, `{"id":"P1","name":"Acme status","slug":"SLUG1","visibility":0,"password_set":false,"components":[]}`
	k8s, o2 := driftFixture(t, server.handlers(), page)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	comps := o2.find("PUT", "/api/default/status_pages/P1/components")
	if len(comps) != 1 || len(comps[0].Body["components"].([]interface{})) != 0 || len(server.components) != 0 {
		t.Fatalf("an empty list is written before the page is published: %+v", comps)
	}
	if !strings.HasSuffix(server.orderText(), "components, visibility 1") {
		t.Fatalf("published only after the rows: %s", server.orderText())
	}
}

func TestStatusPageChangedWhilePublishingStaysDraft(t *testing.T) {
	// DP-09: the spec or the password Secret changed while the page was written, so it is not published from stale state.
	for name, tc := range map[string]struct {
		visibility string
		secretGone bool
	}{
		"spec edited": {"public", false},
		"Secret gone": {"password", true},
	} {
		page := publicPage(tc.visibility, nil)
		server := existingPage(page.Spec, 0, false, `[]`)
		k8s, _ := driftFixture(t, server.handlers(), page, passwordSecret(""))
		r := &StatusPageReconciler{Client: k8s, APIReader: changedReader{Client: k8s, secretGone: tc.secretGone}, Scheme: k8s.Scheme()}
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		if err == nil || server.visibility() != 0 || strings.Contains(server.orderText(), "visibility 1") || strings.Contains(server.orderText(), "visibility 2") {
			t.Fatalf("%s: the page stays draft: %v %s", name, err, server.orderText())
		}
	}
}

func TestStatusPageMissingSecretDraftsAPageReadWithoutRows(t *testing.T) {
	// DP-10: the Secret is deleted to revoke the password, and reads leave the components out; the page still goes draft.
	page := settledPasswordPage("1", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	server.omitComponents = true
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); err != nil || r.Reason != "SecretError" || !strings.Contains(r.Message, "draft") {
		t.Fatalf("reported as SecretError with the restriction: %v %+v", err, r)
	}
	if server.visibility() != 0 || len(server.passwords) != 0 {
		t.Fatalf("the page is draft and no password is sent: %s", server.orderText())
	}
}

func TestStatusPageUnusablePasswordTakesAccessAway(t *testing.T) {
	for name, tc := range map[string]struct {
		from   int
		secret *corev1.Secret
	}{
		"public page narrowed to password, Secret missing": {1, nil},
		"password page, key emptied to revoke it": {2, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns",
			Labels: map[string]string{o2operator.StatusPagePasswordLabel: "true"}}, Data: map[string][]byte{"password": {}}}},
		"password page, Secret not labelled for page passwords": {2, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns"},
			Data: map[string][]byte{"password": []byte("s3cret")}}},
	} {
		page := publicPage("password", nil)
		page.Status.Components = nil
		page.Status.PasswordSecret = &o2operator.StatusPageSecretVersion{UID: "U1", ResourceVersion: "1", Key: "password"}
		server := existingPage(page.Spec, tc.from, tc.from == 2, `[]`)
		objs := []client.Object{page}
		if tc.secret != nil {
			objs = append(objs, tc.secret)
		}
		k8s, _ := driftFixture(t, server.handlers(), objs...)
		got, _, err := reconcileStatusPage(t, k8s)
		r := readyOf(got.Status.Conditions)
		if err != nil || r.Status != metav1.ConditionFalse || r.Reason != "SecretError" || !strings.Contains(r.Message, "draft") {
			t.Fatalf("%s: reported as SecretError with the restriction: %v %+v", name, err, r)
		}
		if server.visibility() != 0 || len(server.passwords) != 0 {
			t.Fatalf("%s: the page falls back to draft and no password is sent: %s", name, server.orderText())
		}
	}
}

func TestStatusPageConfigCredentialsAreNeverAPagePassword(t *testing.T) {
	// DP-19: the Config's credentials Secret is in the namespace, but it is not labelled for page passwords.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "creds", Key: "password"}
	})
	h, server := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, page)
	got, _, _ := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "SecretError" || !strings.Contains(r.Message, o2operator.StatusPagePasswordLabel) {
		t.Fatalf("an unlabelled Secret is refused, naming the label: %+v", r)
	}
	if len(server.passwords) != 0 || o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatalf("nothing is created and no password is sent: %v", server.passwords)
	}
}

func TestStatusPageBrokenReferenceWithARotatedSecretDraftsThePage(t *testing.T) {
	// The page's Synthetic is gone and its password Secret was rotated to shut the old readers out.
	comps := []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}}
	page := settledPasswordPage("before", time.Now())
	page.Spec.Components = comps
	server := existingPage(page.Spec, 2, true, `[{"id":"C1","name":"API","check_ids":["K1"]}]`)
	k8s, _ := driftFixture(t, server.handlers(), page, passwordSecret(""))
	for pass := 1; pass <= 2; pass++ {
		got, res, err := reconcileStatusPage(t, k8s)
		if err != nil || res.RequeueAfter == 0 || readyOf(got.Status.Conditions).Reason != "ChildNotReady" {
			t.Fatalf("pass %d: the page waits for its Synthetic: %v %+v", pass, err, readyOf(got.Status.Conditions))
		}
	}
	if server.visibility() != 0 || len(server.passwords) != 0 {
		t.Fatalf("the old password stops working at once, and the new one waits for the rows: %s", server.orderText())
	}

	// Without a known change a broken reference leaves the published page as it is.
	page = newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Visibility, s.Components = "public", comps })
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", ObservedGeneration: 1}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionTrue, "Updated", "synced")
	server = existingPage(page.Spec, 1, false, `[{"id":"C1","name":"API","check_ids":["K1"]}]`)
	k8s, _ = driftFixture(t, server.handlers(), page)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil || server.orderText() != "" {
		t.Fatalf("a public page is not taken down for a broken reference alone: %v %s", err, server.orderText())
	}
}

func TestStatusPageRepointedSyntheticPublishesNoUnrelatedCheck(t *testing.T) {
	// DP-11: the page's server has a check with the Synthetic's ID that is another check, or none at all.
	for name, check := range map[string]string{
		"another name": `{"id":"K1","name":"unrelated"}`,
		"not found":    `{"code":404,"message":"Synthetic not found"}`,
	} {
		h, _ := pageHandlers(nil)
		h["GET /api/default/synthetics/K1"] = func(w http.ResponseWriter, _ *http.Request) {
			if strings.Contains(check, "404") {
				http.Error(w, check, http.StatusNotFound)
				return
			}
			fmt.Fprint(w, check)
		}
		k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
		got, res, err := reconcileStatusPage(t, k8s)
		if err != nil || res.RequeueAfter == 0 || readyOf(got.Status.Conditions).Reason != "ChildNotReady" || writes(o2) != 0 {
			t.Fatalf("%s: nothing is written while the check is not the Synthetic's: %v %+v %+v", name, err, readyOf(got.Status.Conditions), o2.calls)
		}
	}

	// Moved to another organization of the same server and not synced there yet.
	syn := syncedSynthetic("api-check", "K1")
	syn.Status.Organization = "old_org"
	h, _ := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syn)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "ChildNotReady" || o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatalf("a check synced into the organization its Config named before is waited for: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageMismatchedCheckReplyWritesNothing(t *testing.T) {
	// DP-12: a read of check K1 answers with check K9.
	h, _ := pageHandlers(nil)
	h["GET /api/default/synthetics/K1"] = answer(`{"id":"K9","name":"homepage"}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue || writes(o2) != 0 {
		t.Fatalf("a reply for another check is an error and nothing is written: %v %+v", err, o2.calls)
	}
}

func TestStatusPageCreateAnsweredWithAnExistingIDIsRefused(t *testing.T) {
	// DP-13: the list holds an unrelated P1, and the create answers with P1 under the spec's name.
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"P1","name":"Unrelated"}],"total":1}`)
	h["POST /api/default/status_pages"] = answer(`{"id":"P1","name":"Acme status","slug":"S","visibility":0,"password_set":false}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "" || o2.count("PUT", "/api/default/status_pages/P1") != 0 {
		t.Fatalf("nothing is recorded or written to a page that existed before the create: %v %q %+v", err, got.Status.StatusPageID, o2.calls)
	}
}

func TestStatusPageCreateWithoutAnIDSaysHowToRecover(t *testing.T) {
	// DP-21: a create whose reply names no page leaves nothing recorded, and says how to take the page over.
	h, _ := pageHandlers(nil)
	h["POST /api/default/status_pages"] = answer(`{}`)
	k8s, _ := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "" || !strings.Contains(readyOf(got.Status.Conditions).Message, "spec.adopt") {
		t.Fatalf("an unconfirmed create is reported with the way back: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageMovedConfigKeepsTheRecordedPage(t *testing.T) {
	// DP-20: the Config now points at another server; the recorded page is neither abandoned nor duplicated there.
	page := newStatusPage(nil)
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", Endpoint: "https://old.example.com"}
	h, _ := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "ServerChanged" || got.Status.StatusPageID != "P1" || res.RequeueAfter == 0 {
		t.Fatalf("a moved Config is reported and the page kept: %v %+v %+v", err, got.Status, res)
	}
	if writes(o2) != 0 || o2.count("GET", "/api/default/status_pages") != 0 {
		t.Fatalf("nothing is read or written on the new server: %+v", o2.calls)
	}
}

func TestStatusPageLeavingPasswordClearsItWhileDraft(t *testing.T) {
	page := publicPage("public", nil)
	page.Status.PasswordSecret = &o2operator.StatusPageSecretVersion{UID: "U1", ResourceVersion: "1"}
	server := existingPage(page.Spec, 2, true, `[]`)
	k8s, o2 := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if server.orderText() != "visibility 0, settings+clear, components, visibility 1" || server.passwordSet {
		t.Fatalf("the password is cleared while draft, then the page is published: %s", server.orderText())
	}
	for _, put := range o2.find("PUT", "/api/default/status_pages/P1") {
		if put.Body["password"] == "" && put.Body["visibility"] != 0.0 {
			t.Fatalf("the clearing write keeps the page draft: %+v", put.Body)
		}
	}
	if got.Status.PasswordSecret != nil {
		t.Fatalf("no Secret version is kept for a page without a password: %+v", got.Status.PasswordSecret)
	}
}

func TestStatusPageFailedPublishGoesBackToDraft(t *testing.T) {
	page := publicPage("public", nil)
	server := existingPage(page.Spec, 0, false, `[]`)
	server.refuse = func(kind string) int {
		if kind == "visibility 1" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || server.visibility() != 0 || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
		t.Fatalf("a refused publish leaves the page draft and not Ready: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageFailedComponentWriteLeavesItDraftUntilRetried(t *testing.T) {
	page := publicPage("public", nil)
	server := existingPage(page.Spec, 1, false, `[{"id":"C1","name":"Staff","check_ids":[]}]`)
	fail := true
	server.refuse = func(kind string) int {
		if fail && kind == "components" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page)
	if _, _, err := reconcileStatusPage(t, k8s); err == nil || server.visibility() != 0 || len(server.components) != 1 {
		t.Fatalf("the page is draft while its old rows are still there: %v %s", err, server.orderText())
	}
	fail = false
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || server.visibility() != 1 || len(server.components) != 0 || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("the retry writes the rows, then publishes: %v %s", err, server.orderText())
	}
}

func TestStatusPageComponentReadbackMustMatch(t *testing.T) {
	h, server := pageHandlers(nil)
	server.ignoreComponents = true
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status == metav1.ConditionTrue {
		t.Fatalf("components that read back other than written are not Ready: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if o2.count("PUT", "/api/default/status_pages/P1/components") != 1 {
		t.Fatal("one write per reconcile")
	}
}

func TestStatusPagePasswordReplyNeverReachesTheResource(t *testing.T) {
	// DP-03: the reply to a password write repeats the password; it is never read, so it reaches nothing.
	for name, echo := range map[string]string{
		"another page id": `{"id":"s3cret","name":"Acme status","slug":"S","visibility":2,"password_set":true}`,
		"slug":            `{"id":"P1","name":"Acme status","slug":"s3cret","visibility":2,"password_set":true}`,
	} {
		page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
			s.Visibility, s.Components = "password", nil
			s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
		})
		h, server := pageHandlers(nil)
		server.echo = echo
		rec := record.NewFakeRecorder(10)
		k8s, _ := driftFixture(t, h, page, passwordSecret(""))
		r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: rec, ResyncInterval: 10 * time.Minute}
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		got := &o2operator.OpenObserveStatusPage{}
		_ = k8s.Get(context.Background(), statusPageKey, got)
		close(rec.Events)
		var events []string
		for e := range rec.Events {
			events = append(events, e)
		}
		if leaked := fmt.Sprintf("%v %+v %v", err, got.Status, events); strings.Contains(leaked, "s3cret") {
			t.Fatalf("%s: the reply to a password PUT reached the resource: %s", name, leaked)
		}
		if err != nil || got.Status.Slug != "SLUG1" {
			t.Fatalf("%s: the page is read back without the password, so the sync succeeds with the read's slug: %v %q", name, err, got.Status.Slug)
		}
	}
}

func TestStatusPageEchoedPasswordNeverReachesTheStatus(t *testing.T) {
	// The refusal of a password write echoes the password; only the status and fixed text are kept.
	h, _ := pageHandlers(func(kind string) int {
		if strings.Contains(kind, "password") {
			return http.StatusBadRequest
		}
		return 0
	})
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	k8s, _ := driftFixture(t, h, page, passwordSecret(""))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("the reconcile error must not carry the password: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v", got.Status), "s3cret") {
		t.Fatalf("the password must never reach the status: %+v", got.Status.Conditions)
	}
}

func TestStatusPageAuthorizationEchoNeverReachesTheResource(t *testing.T) {
	// DP-01: a proxy answers the page list with a 502 that echoes the request's Authorization header.
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages"] = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway; request had Authorization: "+r.Header.Get("Authorization"), http.StatusBadGateway)
	}
	k8s, _ := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil {
		t.Fatal("the failed list is an error")
	}
	if leaked := fmt.Sprintf("%v %+v", err, got.Status); strings.Contains(leaked, "Basic") || strings.Contains(leaked, "Authorization") {
		t.Fatalf("the reply reached the resource or the returned error: %s", leaked)
	}
}

func TestStatusPagePasswordFormatsRedacted(t *testing.T) {
	// DP-04: any formatting of a resolved password hides its value.
	p := &statusPagePassword{value: "s3cret", version: &o2operator.StatusPageSecretVersion{UID: "U1"}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		if out := fmt.Sprintf(verb, p) + fmt.Sprintf(verb, *p); strings.Contains(out, "s3cret") {
			t.Fatalf("%s printed the password: %s", verb, out)
		}
	}
}

func TestStatusPageComponentChecksAreDeduplicatedInOrder(t *testing.T) {
	// DP-35: duplicates are dropped in one pass, keeping the first position of each ID.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticIDs: []string{"K3", "K1", "K3", "K2", "K1"}}}
	})
	r := &StatusPageReconciler{}
	comps, _, err := r.components(context.Background(), page, nil, "default", "")
	if err != nil || fmt.Sprint(comps[0].CheckIDs) != "[K3 K1 K2]" {
		t.Fatalf("checks = %v, %v", comps, err)
	}
}

func TestStatusPageMissingPasswordSecret(t *testing.T) {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility = "password"
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	h, _ := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "SecretError" || res.RequeueAfter != 30*time.Second {
		t.Fatalf("ready = %+v, requeue %v", r, res.RequeueAfter)
	}
	if o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatal("nothing is created without the password")
	}
}

func TestStatusPageNonUTF8PasswordIsRefused(t *testing.T) {
	page := publicPage("password", nil)
	server := existingPage(page.Spec, 1, false, `[]`)
	k8s, _ := driftFixture(t, server.handlers(), page)
	sec := passwordSecret("")
	sec.Data["password"] = []byte{0xff, 0xfe, 0x80}
	if err := k8s.Create(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
	got, _, _ := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "SecretError" || strings.Contains(r.Message, "�") || strings.Contains(r.Message, string([]byte{0xff})) {
		t.Fatalf("bytes that are not UTF-8 are a SecretError that does not show them: %+v", r)
	}
	if len(server.passwords) != 0 || server.visibility() != 0 {
		t.Fatalf("no password is sent and the page is draft: %s", server.orderText())
	}
}

func TestStatusPageOnAServerWithoutStatusPages(t *testing.T) {
	h := map[string]http.HandlerFunc{
		"GET /api/organizations": answer(orgsBody),
		"GET /config":            answer(`{"build_type":"enterprise"}`),
	}
	k8s, _ := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if r := readyOf(got.Status.Conditions); r.Reason != "SyntheticsDisabled" || res.RequeueAfter != 5*time.Minute {
		t.Fatalf("ready = %+v, requeue %v", r, res.RequeueAfter)
	}
}

func TestStatusPageDeletionDeletesOnlyOnItsServer(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		deletes  int
		released bool
	}{{"", 1, true}, {"https://other.example.com", 0, false}} {
		h, page := deletingPage(t)
		page.Status.Endpoint = tc.endpoint
		k8s, o2 := driftFixture(t, h, page)
		_, res, _ := reconcileStatusPage(t, k8s)
		if got := o2.count("DELETE", "/api/default/status_pages/P1"); got != tc.deletes {
			t.Fatalf("endpoint %q: %d deletes, want %d", tc.endpoint, got, tc.deletes)
		}
		gone := apierrors.IsNotFound(k8s.Get(context.Background(), statusPageKey, &o2operator.OpenObserveStatusPage{}))
		if gone != tc.released || (!tc.released && res.RequeueAfter == 0) {
			t.Fatalf("endpoint %q: finalizer released %v, want %v; a page on another server keeps it and is retried", tc.endpoint, gone, tc.released)
		}
	}
}

func TestStatusPageDeletionNeedsAConfirmedDelete(t *testing.T) {
	// DP-22, DP-23: a 503 quoting a 404, and a 403 saying the feature is not supported, both keep the finalizer.
	for name, reply := range map[string]struct {
		code int
		body string
	}{
		"503 quoting a 404":   {http.StatusServiceUnavailable, `upstream said (status 404): not found`},
		"unsupported for you": {http.StatusForbidden, `{"code":403,"message":"Not Supported for this account"}`},
	} {
		h, page := deletingPage(t)
		h["DELETE /api/default/status_pages/P1"] = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, reply.body, reply.code) }
		k8s, _ := driftFixture(t, h, page)
		_, res, _ := reconcileStatusPage(t, k8s)
		got := &o2operator.OpenObserveStatusPage{}
		if err := k8s.Get(context.Background(), statusPageKey, got); err != nil || !slices.Contains(got.Finalizers, statusPageFinalizer) ||
			res.RequeueAfter == 0 {
			t.Fatalf("%s: the finalizer stays and the delete is retried: %v %v", name, err, res)
		}
	}
}

func TestStatusPagesReferencingASynthetic(t *testing.T) {
	other := newStatusPage(nil)
	other.Name = "page2"
	other.Spec.Components = []o2operator.StatusPageComponent{{Name: "x", SyntheticRefs: []string{"else"}}}
	k8s, _ := driftFixture(t, nil, newStatusPage(nil), other)
	r := &StatusPageReconciler{Client: k8s}
	reqs := r.pagesReferencing(context.Background(), syncedSynthetic("api-check", "K1"))
	if len(reqs) != 1 || reqs[0].Name != "page1" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestStatusPageRecoversReadyAfterATransientFailure(t *testing.T) {
	page := newStatusPage(nil)
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", ObservedGeneration: 1,
		LastSyncTime: &metav1.Time{Time: time.Now()},
		Components:   []o2operator.StatusPageComponentStatus{{Name: "API", ID: "C1", CheckIDs: []string{"K1", "K2"}}, {Name: "Web", ID: "C2"}}}
	readyCondition(&page.Status.Conditions, 1, metav1.ConditionFalse, "ConfigError", "OpenObserveConfig 'o2' is not ready")
	server := existingPage(page.Spec, 0, false,
		`[{"id":"C1","name":"API","check_ids":["K1","K2"]},{"id":"C2","name":"Web","description":"site","check_ids":[]}]`)
	k8s, o2 := driftFixture(t, server.handlers(), page, syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue || writes(o2) != 0 {
		t.Fatalf("a page whose last reconcile failed is read again and, matching, reported Ready without a write: %v %+v", err,
			readyOf(got.Status.Conditions))
	}
}

func TestStatusPagePublishingWritesTheComponentsFirst(t *testing.T) {
	h, server := pageHandlers(nil)
	k8s, _ := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Visibility = "public" }),
		syncedSynthetic("api-check", "K1"))
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	if server.orderText() != "settings, components, visibility 1" || server.visibility() != 1 {
		t.Fatalf("a new page is published only after its settings and rows: %s", server.orderText())
	}
}

func TestStatusPageRefusedPasswordWriteLeavesItDraft(t *testing.T) {
	// public -> password on a server that refuses the password write but takes a visibility-only one.
	page := publicPage("password", nil)
	page.Status.Components = nil
	server := existingPage(page.Spec, 1, false, `[]`)
	server.refuse = func(kind string) int {
		if strings.Contains(kind, "password") {
			return http.StatusForbidden
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page, passwordSecret(""))
	got, _, _ := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); server.visibility() != 0 || r.Status != metav1.ConditionFalse || !strings.Contains(r.Message, "draft") {
		t.Fatalf("a refused change leaves the page draft and says so: %s %+v", server.orderText(), r)
	}
}

func TestStatusPageAdoptedPageIsDraftedBeforeItsFirstWrite(t *testing.T) {
	// One public page with the spec's name; adopting it sets it to draft first, and the settings write then fails.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Adopt, s.Components = true, nil })
	server := existingPage(page.Spec, 1, false, `[]`)
	server.fields["description"] = "changed in the UI"
	server.refuse = func(kind string) int {
		if kind == "settings" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || server.visibility() != 0 || got.Status.StatusPageID != "" {
		t.Fatalf("the adopted page goes to draft though nothing is recorded yet: %v %s %q", err, server.orderText(), got.Status.StatusPageID)
	}
}

func TestStatusPageGoneThenAdoptedSendsThePassword(t *testing.T) {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Adopt, s.Visibility, s.Components = true, "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}
	server := existingPage(page.Spec, 2, true, `[]`)
	server.id = "P2"
	h := server.handlers()
	h["GET /api/default/status_pages/P1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	}
	k8s, _ := driftFixture(t, h, page, passwordSecret(""))
	// The recorded version is the Secret's current one, so only the replaced page can make the password go out.
	withSecretVersion(t, k8s)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(server.passwords, "s3cret") || got.Status.StatusPageID != "P2" {
		t.Fatalf("an adopted replacement page gets the Secret's password: %v %+v", server.passwords, got.Status)
	}
}

func TestStatusPageKeyChangeSendsThePassword(t *testing.T) {
	page := settledPasswordPage("", time.Now())
	page.Spec.PasswordSecretRef.Key, page.Generation = "next", 2
	server := existingPage(page.Spec, 2, true, `[]`)
	sec := passwordSecret("")
	sec.Data["next"] = []byte("n3xt")
	k8s, _ := driftFixture(t, server.handlers(), page, sec)
	withSecretVersion(t, k8s)
	if _, _, err := reconcileStatusPage(t, k8s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(server.passwords, "n3xt") {
		t.Fatalf("a new key sends the value it holds: %v", server.passwords)
	}
	got := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, got)
	if v := got.Status.PasswordSecret; v == nil || v.Key != "next" || v.UID != "U1" {
		t.Fatalf("status records the key with the version: %+v", v)
	}
}

func TestStatusPageListedPageAnsweringNotFoundIsKept(t *testing.T) {
	// A 404 for a page the list still shows proves nothing: the page stays recorded and is read again next time.
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil })
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default"}
	server := existingPage(page.Spec, 0, false, `[]`)
	h := server.handlers()
	reads, get := 0, h["GET /api/default/status_pages/P1"]
	h["GET /api/default/status_pages/P1"] = func(w http.ResponseWriter, r *http.Request) {
		if reads++; reads == 1 {
			http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
			return
		}
		get(w, r)
	}
	k8s, o2 := driftFixture(t, h, page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "P1" || o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatalf("a page the list still shows is the recorded one: %v %q", err, got.Status.StatusPageID)
	}
	got, _, err = reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue || got.Status.StatusPageID != "P1" {
		t.Fatalf("the next read finds it: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageForgottenPageResetsItsComponentCount(t *testing.T) {
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages/P1"] = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":404,"message":"not found"}`, http.StatusNotFound)
	}
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"P2","name":"Acme status","slug":"S2","visibility":0,"password_set":false}],"total":1}`)
	page := newStatusPage(nil)
	page.Status = o2operator.OpenObserveStatusPageStatus{StatusPageID: "P1", Organization: "default", Slug: "S", ComponentCount: 2,
		Components: []o2operator.StatusPageComponentStatus{{Name: "API", ID: "C1"}, {Name: "Web", ID: "C2"}}}
	k8s, _ := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Status
	if readyOf(s.Conditions).Reason != "StatusPageExists" || s.StatusPageID != "" || len(s.Components) != 0 || s.ComponentCount != 0 || s.Slug != "" {
		t.Fatalf("every page-specific field goes with the page: %+v", s)
	}
}

func TestStatusPageSyntheticOnAnotherServerIsRefused(t *testing.T) {
	other := &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "ns"},
		Spec: o2operator.OpenObserveConfigSpec{Endpoint: "https://other.example.com", Organization: "default",
			CredentialsSecretRef: o2operator.SecretReference{Name: "creds"}}}
	syn := syncedSynthetic("api-check", "K1")
	syn.Spec.ConfigRef = o2operator.ConfigReference{Name: "other"}
	h, _ := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syn, other)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason != "InvalidReference" || writes(o2) != 0 {
		t.Fatalf("a check of another server is refused: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageSyntheticOfAnotherOrganizationIsRefused(t *testing.T) {
	syn := syncedSynthetic("api-check", "K1")
	syn.Spec.Org = "team"
	h, _ := pageHandlers(nil)
	h["GET /api/organizations"] = answer(`{"data":[{"identifier":"default","name":"default"},{"identifier":"team_1","name":"team"}]}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(nil), syn)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason != "InvalidReference" || o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatalf("a Synthetic meant for another organization is refused: %v %+v", err, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageWaitsForTheSyntheticsCurrentGeneration(t *testing.T) {
	for name, mutate := range map[string]func(*o2operator.OpenObserveSynthetic){
		"new generation not synced": func(syn *o2operator.OpenObserveSynthetic) { syn.Generation = 2 },
		"current generation failed": func(syn *o2operator.OpenObserveSynthetic) {
			readyCondition(&syn.Status.Conditions, 1, metav1.ConditionFalse, "SecretError", "Secret api-creds not found")
		},
	} {
		syn := syncedSynthetic("api-check", "K1")
		mutate(syn)
		page := publicPage("public", []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}})
		server := existingPage(page.Spec, 1, false, `[{"id":"C1","name":"Staff","check_ids":[]}]`)
		k8s, o2 := driftFixture(t, server.handlers(), page, syn)
		got, res, err := reconcileStatusPage(t, k8s)
		if err != nil || res.RequeueAfter == 0 || readyOf(got.Status.Conditions).Reason != "ChildNotReady" {
			t.Fatalf("%s: the page waits for the Synthetic: %v %v %+v", name, err, res, readyOf(got.Status.Conditions))
		}
		// The spec changed and cannot be applied yet, so the page is only set to draft; no check ID is published.
		if server.orderText() != "visibility 0" || o2.count("PUT", "/api/default/status_pages/P1/components") != 0 {
			t.Fatalf("%s: a check ID kept from an earlier generation is not published: %s", name, server.orderText())
		}
	}
}

func TestStatusPageExistsSaysItMayBeTheResourcesOwn(t *testing.T) {
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"OLD","name":"Acme status","slug":"S","visibility":0,"password_set":false}],"total":1}`)
	k8s, _ := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, _, _ := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); r.Reason != "StatusPageExists" || !strings.Contains(r.Message, "could not confirm") {
		t.Fatalf("the message says an unconfirmed create of this resource is taken back with spec.adopt: %+v", r)
	}
}

func TestStatusPagePasswordSecretIsCheckedWithResyncOff(t *testing.T) {
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	h, server := pageHandlers(nil)
	k8s, o2 := driftFixture(t, h, page, passwordSecret(""))
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	if err != nil || !passwordCheckAfter(res) {
		t.Fatalf("with resync off a password page still comes back every %v, got %v %v", statusPagePasswordCheck, res.RequeueAfter, err)
	}
	before := writes(o2)
	res, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	if err != nil || !passwordCheckAfter(res) || writes(o2) != before {
		t.Fatalf("an unchanged Secret writes nothing: %v %v %d", res, err, writes(o2)-before)
	}
	sec := &corev1.Secret{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "page-pw"}, sec)
	sec.Data["password"] = []byte("r0tated")
	if err := k8s.Update(context.Background(), sec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(server.passwords, "r0tated") || server.visibility() != 2 {
		t.Fatalf("the rotated password is sent at the next check and the page published again: %v %s", server.passwords, server.orderText())
	}
}

func TestStatusPagePasswordCheckRetriesATransientReadOnly(t *testing.T) {
	base, k8s, o2, _ := transientFixture(t, time.Now(), secretRead)
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if err != nil || res.RequeueAfter == 0 || !syncedAt(got.Status.Conditions, 1) || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("a timed-out Secret read on a synced page is retried, not reported: %v %v %+v", err, res, got.Status.Conditions)
	}
	if writes(o2) != 0 {
		t.Fatalf("nothing is written to OpenObserve: %+v", o2.calls)
	}
}

func TestStatusPageCheckReportsADefiniteConfigError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(client.Client)
	}{
		{"Config deleted", func(c client.Client) {
			_ = c.Delete(context.Background(), &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Name: "o2", Namespace: "ns"}})
		}},
		{"Config not Ready", func(c client.Client) {
			cfg := &o2operator.OpenObserveConfig{}
			_ = c.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg)
			cfg.Status.Conditions[0].Status = metav1.ConditionFalse
			_ = c.Status().Update(context.Background(), cfg)
		}},
	} {
		base, k8s, _, _ := transientFixture(t, time.Now(), func(client.ObjectKey, client.Object) bool { return false })
		tc.mutate(base)
		r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme()}
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		got := &o2operator.OpenObserveStatusPage{}
		_ = base.Get(context.Background(), statusPageKey, got)
		if r := readyOf(got.Status.Conditions); r.Status != metav1.ConditionFalse || r.Reason != "ConfigError" {
			t.Fatalf("%s: a synced page reports a Config it cannot use: %+v", tc.name, r)
		}
	}
}

func TestStatusPageQuietRetriesAreBoundedThenDraftThePage(t *testing.T) {
	base, k8s, _, server := transientFixture(t, time.Now(), secretRead)
	events := record.NewFakeRecorder(10)
	r := &StatusPageReconciler{now: tickingClock(), Client: k8s, Scheme: k8s.Scheme(), Recorder: events}
	got := &o2operator.OpenObserveStatusPage{}
	for i := 1; i <= statusPageQuietRetries; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		_ = base.Get(context.Background(), statusPageKey, got)
		if readyOf(got.Status.Conditions).Status != metav1.ConditionTrue || server.orderText() != "" {
			t.Fatalf("retry %d of %d stays quiet and changes nothing: %+v %s", i, statusPageQuietRetries, readyOf(got.Status.Conditions), server.orderText())
		}
		select {
		case e := <-events.Events:
			if !strings.Contains(e, "Warning") || !strings.Contains(e, "etcd is slow") {
				t.Fatalf("event = %s", e)
			}
		default:
			t.Fatalf("retry %d leaves a Warning event", i)
		}
	}
	// A Secret unreadable past the retries can no longer be trusted to protect the page.
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	_ = base.Get(context.Background(), statusPageKey, got)
	if r := readyOf(got.Status.Conditions); r.Status != metav1.ConditionFalse || r.Reason != "SecretError" || server.visibility() != 0 {
		t.Fatalf("after %d quiet retries the failure is reported and the page is draft: %+v %s", statusPageQuietRetries, r, server.orderText())
	}
}

func TestStatusPageDraftedPageIsNeverLeftReportedSynced(t *testing.T) {
	// F2, F16: every status write made once the page is draft fails, so only a record made before the draft can say the
	// page is not synced; the next pass with a readable Secret must then publish it again.
	base, _, _, server := transientFixture(t, time.Now(), func(client.ObjectKey, client.Object) bool { return false })
	secretBusy, failOnceDraft := true, false
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if secretBusy && secretRead(key, obj) {
				return apierrors.NewTimeoutError("etcd is slow", 1)
			}
			return c.Get(ctx, key, obj, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if failOnceDraft && server.visibility() == 0 {
				return apierrors.NewServiceUnavailable("the API server is busy")
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}})
	r := &StatusPageReconciler{now: tickingClock(), Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	for i := 0; i < statusPageQuietRetries; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	}
	failOnceDraft = true
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if server.visibility() != 0 {
		t.Fatalf("a Secret unreadable past the quiet retries drafts the page: %s", server.orderText())
	}
	if syncedAt(got.Status.Conditions, got.Generation) {
		t.Fatalf("a drafted page whose later status write failed is still recorded as synced: %+v", got.Status.Conditions)
	}
	secretBusy, failOnceDraft = false, false
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	_ = base.Get(context.Background(), statusPageKey, got)
	if server.visibility() != 2 || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("once the Secret reads again the page is published and Ready: %s %+v", server.orderText(), readyOf(got.Status.Conditions))
	}
}

func TestStatusPageUnrecordedRestrictionDraftsOnlyAKnownChange(t *testing.T) {
	// F13, F17: a Secret that only a write to it can change again is drafted even when the status cannot be written; a read
	// that times out or is refused leaves no trace once it clears, so that page is drafted only once the record is stored.
	unlabelled := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns"}, Data: map[string][]byte{"password": []byte("s3cret")}}
	for name, tc := range map[string]struct {
		secret     *corev1.Secret
		readErr    error
		visibility float64
	}{
		"Secret unlabelled":            {unlabelled, nil, 0},
		"Secret deleted":               {nil, nil, 0},
		"Secret read keeps timing out": {passwordSecret(""), apierrors.NewTimeoutError("etcd is slow", 1), 2},
		"Secret read forbidden":        {passwordSecret(""), apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "page-pw", fmt.Errorf("RBAC")), 2},
	} {
		page := settledPasswordPage("", time.Now())
		server := existingPage(page.Spec, 2, true, `[]`)
		objs := []client.Object{page}
		if tc.secret != nil {
			objs = append(objs, tc.secret)
		}
		base, _ := driftFixture(t, server.handlers(), objs...)
		k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if tc.readErr != nil && secretRead(key, obj) {
					return tc.readErr
				}
				return c.Get(ctx, key, obj, opts...)
			},
			SubResourceUpdate: func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
				return apierrors.NewServiceUnavailable("the API server is busy")
			}})
		r := &StatusPageReconciler{now: tickingClock(), Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
		var err error
		for i := 0; i <= statusPageQuietRetries; i++ {
			_, err = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		}
		if err == nil || server.visibility() != tc.visibility {
			t.Fatalf("%s: the failed record is retried and the page is at visibility %v: %v %s", name, tc.visibility, err, server.orderText())
		}
	}
}

func TestStatusPageBlockedPageIsReportedOnce(t *testing.T) {
	// F12, F21: a page that stays blocked gets the idempotent draft write on each recheck, since a draft read can be stale,
	// but no further event and no status change.
	page := settledPasswordPage("", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	unlabelled := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns"}, Data: map[string][]byte{"password": []byte("s3cret")}}
	k8s, o2 := driftFixture(t, server.handlers(), page, unlabelled)
	events := record.NewFakeRecorder(10)
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: events, ResyncInterval: 10 * time.Minute}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey}); err != nil {
		t.Fatal(err)
	}
	first := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, first)
	if r := readyOf(first.Status.Conditions); server.visibility() != 0 || len(events.Events) != 1 || r.Reason != "SecretError" ||
		!strings.HasPrefix(r.Message, restrictedPrefix) {
		t.Fatalf("the first pass drafts the page and says so: %s, %d events, %+v", server.orderText(), len(events.Events), r)
	}
	<-events.Events
	before := writes(o2)
	for i := 0; i < 3; i++ {
		res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		if err != nil || res.RequeueAfter <= 0 {
			t.Fatalf("pass %d waits for its requeue: %v %+v", i+2, err, res)
		}
	}
	again := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, again)
	if writes(o2)-before != 3 || !strings.HasSuffix(server.orderText(), "visibility 0, visibility 0, visibility 0") || len(events.Events) != 0 {
		t.Fatalf("each recheck sends only the draft write and no event: %d writes (%s), %d events", writes(o2)-before, server.orderText(), len(events.Events))
	}
	if fmt.Sprint(again.Status.Conditions) != fmt.Sprint(first.Status.Conditions) || again.Status.PublicURL != "" {
		t.Fatalf("the stored status does not change:\n%+v\n%+v", first.Status.Conditions, again.Status.Conditions)
	}
}

func TestStatusPageBlockedReferenceKeepsTheDraftedNote(t *testing.T) {
	// F20: a blocked Synthetic's message carries an API status; the drafted note must survive the reply stripping, or every
	// recheck would report the page drafted anew.
	page := publicPage("public", []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}})
	syn := syncedSynthetic("api-check", "")
	syn.Status.Conditions = nil
	readyCondition(&syn.Status.Conditions, 1, metav1.ConditionFalse, "SyntheticsDisabled", "API error (status 404): synthetics are off")
	server := existingPage(page.Spec, 1, false, `[]`)
	k8s, _ := driftFixture(t, server.handlers(), page, syn)
	events := record.NewFakeRecorder(10)
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), Recorder: events, ResyncInterval: 10 * time.Minute}
	for i := 0; i < 2; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	}
	got := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, got)
	if c := readyOf(got.Status.Conditions); server.visibility() != 0 || c.Reason != "SyntheticsDisabled" || !strings.HasPrefix(c.Message, restrictedPrefix) ||
		len(events.Events) != 1 {
		t.Fatalf("the page is drafted, reported as drafted, and the event is sent once: %s %+v, %d events", server.orderText(), c, len(events.Events))
	}
}

func TestStatusPageBlockedStatusSurvivesAConflict(t *testing.T) {
	// F19: own status writes no longer re-enqueue the page, so a block written over a conflict is retried on a fresh copy.
	page := publicPage("password", nil)
	unlabelled := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns"}, Data: map[string][]byte{"password": []byte("s3cret")}}
	server := existingPage(page.Spec, 1, false, `[]`)
	base, _ := driftFixture(t, server.handlers(), page, unlabelled)
	conflicted := false
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if !conflicted {
				conflicted = true
				return apierrors.NewConflict(schema.GroupResource{Resource: "statuspages"}, obj.GetName(), fmt.Errorf("stale"))
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}})
	_, _, _ = reconcileStatusPage(t, k8s)
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if r := readyOf(got.Status.Conditions); !conflicted || server.visibility() != 0 || r.Reason != "SecretError" {
		t.Fatalf("the drafted page's block is stored despite the conflict: %s %+v", server.orderText(), r)
	}
}

func TestStatusPageUnreadablePageWithAKnownChangeIsDrafted(t *testing.T) {
	// S1: the spec narrows a public page but the page cannot be read, so it is drafted with a visibility-only write.
	page := publicPage("draft", nil)
	server := existingPage(page.Spec, 1, false, `[]`)
	server.staleReads, server.staleRead = 1, "not json"
	k8s, _ := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if r := readyOf(got.Status.Conditions); err == nil || server.visibility() != 0 || server.orderText() != "visibility 0" ||
		r.Reason != "SyncFailed" || !strings.HasPrefix(r.Message, restrictedPrefix) {
		t.Fatalf("a page that cannot be read is drafted when a change is known: %v %s %+v", err, server.orderText(), r)
	}
}

func TestStatusPageUnreadableConfigNeverHoldsBackAChange(t *testing.T) {
	// F22: images are optional, so a narrowing change goes through without /config, which is never read for it.
	page := publicPage("draft", nil)
	page.Spec.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8="}
	page.Status.Components = []o2operator.StatusPageComponentStatus{}
	server := existingPage(page.Spec, 1, false, `[]`)
	h := server.handlers()
	h["GET /config"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://sso.example/login?state=TOKEN", http.StatusFound)
	}
	k8s, o2 := driftFixture(t, h, page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || server.visibility() != 0 || o2.count("GET", "/config") != 0 || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("the page is drafted as the spec asks without reading /config: %v %s %+v", err, server.orderText(), readyOf(got.Status.Conditions))
	}
}

func TestStatusPageConfigRedirectNeverReachesTheCondition(t *testing.T) {
	// F23: when only the logo differs /config is read; its redirect target never reaches the condition or the error.
	page := publicPage("public", nil)
	page.Spec.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8="}
	page.Status.Components = []o2operator.StatusPageComponentStatus{}
	server := existingPage(page.Spec, 1, false, `[]`)
	h := server.handlers()
	h["GET /config"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://sso.example/login?state=TOKEN", http.StatusFound)
	}
	k8s, o2 := driftFixture(t, h, page)
	got, _, err := reconcileStatusPage(t, k8s)
	msg := readyOf(got.Status.Conditions).Message
	if err == nil || strings.Contains(err.Error(), "TOKEN") || strings.Contains(err.Error(), "sso.example") ||
		strings.Contains(msg, "TOKEN") || strings.Contains(msg, "sso.example") || writes(o2) != 0 {
		t.Fatalf("the sync is retried without the redirect target: %v / %q", err, msg)
	}
}

func TestWithoutReplyDropsARedirectTarget(t *testing.T) {
	// F23: a redirect refused by any request, not only a status page call, names its Location; that never reaches status.
	raw := fmt.Errorf("failed to send request: %w", &url.Error{Op: "Get", URL: "https://sso.example/login?state=TOKEN",
		Err: fmt.Errorf("%w to https://sso.example/login?state=TOKEN", openobserve.ErrRedirect)})
	if got := withoutReply(raw).Error(); strings.Contains(got, "TOKEN") || strings.Contains(got, "sso.example") {
		t.Fatalf("the redirect target is kept: %s", got)
	}
}

func TestStatusPageFailedCreateIsNotRestricted(t *testing.T) {
	// F24: a page this sync just created and could not confirm is not drafted or reported as restricted.
	h, server := pageHandlers(nil)
	server.staleReads, server.staleRead = 1, `{"id":"P1","name":"Other","slug":"S","visibility":0,"password_set":false,"components":[]}`
	k8s, _ := driftFixture(t, h, newStatusPage(nil), syncedSynthetic("api-check", "K1"))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || server.orderText() != "" || strings.HasPrefix(readyOf(got.Status.Conditions).Message, restrictedPrefix) {
		t.Fatalf("the unconfirmed create writes nothing more and is not reported as restricted: %v %s %+v", err, server.orderText(), readyOf(got.Status.Conditions))
	}
}

func TestStatusPageConflictRetryKeepsANewerSync(t *testing.T) {
	// F25: a block written over a conflict copies only its conditions, so what a newer sync recorded is kept.
	page := publicPage("password", nil)
	unlabelled := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "page-pw", Namespace: "ns"}, Data: map[string][]byte{"password": []byte("s3cret")}}
	server := existingPage(page.Spec, 1, false, `[]`)
	base, _ := driftFixture(t, server.handlers(), page, unlabelled)
	conflicted := false
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if !conflicted {
				conflicted = true
				newer := &o2operator.OpenObserveStatusPage{}
				_ = base.Get(ctx, statusPageKey, newer)
				newer.Status.Slug = "NEWER"
				if err := base.Status().Update(ctx, newer); err != nil {
					return err
				}
				return apierrors.NewConflict(schema.GroupResource{Resource: "statuspages"}, obj.GetName(), fmt.Errorf("stale"))
			}
			return c.SubResource(sub).Update(ctx, obj, opts...)
		}})
	_, _, _ = reconcileStatusPage(t, k8s)
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if got.Status.Slug != "NEWER" || readyOf(got.Status.Conditions).Reason != "SecretError" {
		t.Fatalf("the retried write keeps the newer record and stores the block: %q %+v", got.Status.Slug, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageFailedDraftWarningSurvivesTheReplyStripping(t *testing.T) {
	// F26: a blocked cause carries an API status; the warning that the draft write failed must still lead the message.
	page := publicPage("public", []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}})
	syn := syncedSynthetic("api-check", "")
	syn.Status.Conditions = nil
	readyCondition(&syn.Status.Conditions, 1, metav1.ConditionFalse, "SyntheticsDisabled", "API error (status 404): synthetics are off")
	server := existingPage(page.Spec, 1, false, `[]`)
	server.refuse = func(kind string) int {
		if kind == "visibility 0" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	k8s, _ := driftFixture(t, server.handlers(), page, syn)
	got, _, _ := reconcileStatusPage(t, k8s)
	if c := readyOf(got.Status.Conditions); server.visibility() != 1 || !strings.HasPrefix(c.Message, draftFailedPrefix) {
		t.Fatalf("the message says the page may still be published: %+v", c)
	}
}

func TestStatusPageUnreadableConfigNeverLatchesADroppedImage(t *testing.T) {
	// F18: on a generation's first sync an unreadable /config is retried, so it cannot record EnterpriseRequired for an
	// Enterprise server that would keep the logo.
	page := publicPage("public", nil)
	page.Spec.Branding = &o2operator.StatusPageBranding{LogoImage: "aGVsbG8="}
	page.Status.Components = []o2operator.StatusPageComponentStatus{}
	server := existingPage(page.Spec, 1, false, `[]`)
	h := server.handlers()
	calls := 0
	h["GET /config"] = func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "busy", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `{"build_type":"enterprise"}`)
	}
	k8s, _ := driftFixture(t, h, page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Reason == "EnterpriseRequired" {
		t.Fatalf("an unreadable /config on a new generation is retried, not taken as open source: %v %+v", err, readyOf(got.Status.Conditions))
	}
	got, _, err = reconcileStatusPage(t, k8s)
	server.mu.Lock()
	logo := server.fields["logo_img"]
	server.mu.Unlock()
	if err != nil || logo != "aGVsbG8=" || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("the retry writes the logo to the Enterprise server: %v %v %+v", err, logo, readyOf(got.Status.Conditions))
	}
}

func TestStatusPageOwnStatusWritesDoNotRequeue(t *testing.T) {
	// F12: the controller's own status writes must not re-enqueue the page, or a blocked page loops past its RequeueAfter.
	old := newStatusPage(nil)
	statusOnly := old.DeepCopy()
	readyCondition(&statusOnly.Status.Conditions, 1, metav1.ConditionFalse, "SecretError", "blocked")
	if statusPageChanges.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: statusOnly}) {
		t.Fatal("a status-only update is not a reconcile trigger")
	}
	edited := old.DeepCopy()
	edited.Generation = 2
	if !statusPageChanges.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: edited}) {
		t.Fatal("a spec edit, or a deletion, bumps the generation and is a trigger")
	}
}

func TestStatusPageRestrictedPageIsPublishedAgainOnceTheSecretReads(t *testing.T) {
	base, k8s, _, server := transientFixture(t, time.Now(), secretRead)
	r := &StatusPageReconciler{now: tickingClock(), Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	for i := 0; i <= statusPageQuietRetries; i++ {
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	}
	if server.visibility() != 0 {
		t.Fatalf("the page is drafted past the quiet retries: %s", server.orderText())
	}
	r.Client = base
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if server.visibility() != 2 || readyOf(got.Status.Conditions).Status != metav1.ConditionTrue {
		t.Fatalf("a drafted page is published again once its Secret reads: %s %+v", server.orderText(), readyOf(got.Status.Conditions))
	}
}

func TestStatusPageToleranceHoldsWhenTheResyncIsDue(t *testing.T) {
	base, k8s, _, _ := transientFixture(t, time.Now().Add(-time.Hour), secretRead)
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(), ResyncInterval: 10 * time.Minute}
	_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	got := &o2operator.OpenObserveStatusPage{}
	_ = base.Get(context.Background(), statusPageKey, got)
	if !syncedAt(got.Status.Conditions, 1) {
		t.Fatalf("a transient read at a due resync leaves the last good sync in place: %+v", got.Status.Conditions)
	}
}

func TestStatusPageTransientReadOnAnEditedSpecDraftsAtOnce(t *testing.T) {
	// The spec changed, so the change is known even though its Secret or check cannot be read: the page goes draft now.
	for name, tc := range map[string]struct {
		spec      string
		secret    bool
		checkBusy bool
		reason    string
	}{
		"public edited to password, Secret read times out": {"password", true, false, "SecretError"},
		"public edited to draft, check read answers 503":   {"draft", false, true, "SyncFailed"},
	} {
		page := publicPage(tc.spec, nil)
		server := existingPage(page.Spec, 1, false, `[]`)
		h := server.handlers()
		if tc.checkBusy {
			page.Spec.Components = []o2operator.StatusPageComponent{{Name: "API", SyntheticRefs: []string{"api-check"}}}
			h["GET /api/default/synthetics/K1"] = func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, `{"code":503,"message":"busy"}`, http.StatusServiceUnavailable)
			}
		}
		base, _ := driftFixture(t, h, page, syncedSynthetic("api-check", "K1"))
		k8s := base
		if tc.secret {
			k8s = timingOutSecrets(base)
		}
		got, _, _ := reconcileStatusPage(t, k8s)
		r := readyOf(got.Status.Conditions)
		if server.visibility() != 0 || len(server.passwords) != 0 || r.Status != metav1.ConditionFalse || r.Reason != tc.reason {
			t.Fatalf("%s: a change that cannot be applied sets the page to draft at once and is reported: %s %+v", name, server.orderText(), r)
		}
	}
}

func TestStatusPageOnlyASecretBlockIsRecheckedSooner(t *testing.T) {
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"OLD","name":"Acme status","slug":"S","visibility":0,"password_set":false}],"total":1}`)
	page := newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) {
		s.Visibility, s.Components = "password", nil
		s.PasswordSecretRef = &o2operator.StatusPageSecretKeyRef{Name: "page-pw", Key: "password"}
	})
	k8s, _ := driftFixture(t, h, page, passwordSecret(""))
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "StatusPageExists" || res.RequeueAfter != 5*time.Minute {
		t.Fatalf("a block the Secret cannot lift keeps the 5-minute recheck: %v %v %+v", err, res, readyOf(got.Status.Conditions))
	}
}

func TestStatusPagePasswordCheckKeepsTheResyncScheduleAndJitter(t *testing.T) {
	r := &StatusPageReconciler{ResyncInterval: 3 * time.Minute}
	page := settledPasswordPage("1", time.Now().Add(-150*time.Second))
	if res := r.next(page); res.RequeueAfter > 50*time.Second {
		t.Fatalf("a resync due in 30s is not pushed to the next 2-minute tick: %v", res.RequeueAfter)
	}
	r.ResyncInterval = 0
	seen := map[time.Duration]bool{}
	for range 20 {
		res := r.next(settledPasswordPage("1", time.Now()))
		if !passwordCheckAfter(res) {
			t.Fatalf("the check comes every %v plus at most a tenth: %v", statusPagePasswordCheck, res.RequeueAfter)
		}
		seen[res.RequeueAfter] = true
	}
	if len(seen) < 2 {
		t.Fatal("the checks of many pages are spread, not all at the same moment")
	}
}

func TestStatusPageBlockedPasswordPageIsCheckedEveryTwoMinutes(t *testing.T) {
	page := settledPasswordPage("1", time.Now())
	h, _ := pageHandlers(nil)
	sec := passwordSecret("")
	sec.Data["password"] = []byte(openobserve.SecretPlaceholder)
	k8s, _ := driftFixture(t, h, page, sec)
	got, res, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "UnresolvedCredentials" || !passwordCheckAfter(res) {
		t.Fatalf("a page blocked on its Secret rereads it every %v: %v %v %+v", statusPagePasswordCheck, err, res, readyOf(got.Status.Conditions))
	}
}

func TestStatusPagePasswordCheckReportsAMissingKey(t *testing.T) {
	page := settledPasswordPage("1", time.Now())
	server := existingPage(page.Spec, 2, true, `[]`)
	sec := passwordSecret("")
	sec.Data = map[string][]byte{"other": []byte("x")}
	k8s, _ := driftFixture(t, server.handlers(), page, sec)
	got, _, err := reconcileStatusPage(t, k8s)
	if err != nil || readyOf(got.Status.Conditions).Reason != "SecretError" || server.orderText() != "visibility 0" {
		t.Fatalf("a Secret that lacks the key is reported, and the page it should protect goes draft: %v %+v %s", err,
			readyOf(got.Status.Conditions), server.orderText())
	}
}

func TestStatusPageCheckSortsOrganizationLookupErrors(t *testing.T) {
	for _, tc := range []struct {
		code  int
		ready metav1.ConditionStatus
	}{{http.StatusServiceUnavailable, metav1.ConditionTrue}, {http.StatusTooManyRequests, metav1.ConditionTrue}, {http.StatusUnauthorized, metav1.ConditionFalse}} {
		page := settledPasswordPage("1", time.Now())
		page.Spec.Org = "team"
		h, _ := pageHandlers(nil)
		h["GET /api/organizations"] = func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code":0,"message":"no"}`, tc.code)
		}
		k8s, _ := driftFixture(t, h, page)
		r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme()}
		_, _ = r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
		got := &o2operator.OpenObserveStatusPage{}
		_ = k8s.Get(context.Background(), statusPageKey, got)
		if r := readyOf(got.Status.Conditions); r.Status != tc.ready {
			t.Fatalf("organization lookup answering %d: Ready %s, want %s (%+v)", tc.code, r.Status, tc.ready, r)
		}
	}
}

func TestStatusPageMissingComponentsAreNotPublished(t *testing.T) {
	page := publicPage("public", nil)
	server := existingPage(page.Spec, 2, true, `[{"id":"C1","name":"Staff","check_ids":[]}]`)
	// The read omits the page's private Staff row, so an empty spec list would look as if it were already gone.
	server.omitComponents = true
	k8s, o2 := driftFixture(t, server.handlers(), page)
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status != metav1.ConditionFalse {
		t.Fatalf("a read without components is an error: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if o2.count("PUT", "/api/default/status_pages/P1/components") != 0 || server.visibility() == 1 {
		t.Fatalf("the page is not made public: %s", server.orderText())
	}
}

func TestStatusPageMismatchedReadWritesNothing(t *testing.T) {
	h, _ := pageHandlers(nil)
	h["GET /api/default/status_pages/P1"] = answer(`{"id":"P2","name":"Other","slug":"S2","visibility":0,"password_set":false,
		"components":[{"id":"C9","name":"Theirs","check_ids":[]}]}`)
	k8s, o2 := driftFixture(t, h, publicPage("draft", nil))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "P1" || writes(o2) != 0 {
		t.Fatalf("a read of P1 that returns P2 is an error, nothing is written, and P1 stays recorded: %v %q", err, got.Status.StatusPageID)
	}

	// A page listed under the spec's name that reads back renamed is not adopted.
	h, _ = pageHandlers(nil)
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"P3","name":"Acme status","slug":"S3","visibility":0,"password_set":false}],"total":1}`)
	h["GET /api/default/status_pages/P3"] = answer(`{"id":"P3","name":"Renamed","slug":"S3","visibility":0,"password_set":false,"components":[]}`)
	k8s, o2 = driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Adopt, s.Components = true, nil }))
	got, _, err = reconcileStatusPage(t, k8s)
	if err == nil || got.Status.StatusPageID != "" || o2.count("PUT", "/api/default/status_pages/P3") != 0 {
		t.Fatalf("a renamed page is not adopted: %v %+v %+v", err, got.Status, o2.calls)
	}
}

func TestStatusPageNamelessListedPageIsNotACreate(t *testing.T) {
	h, _ := pageHandlers(nil)
	// The page the spec names exists, but the list leaves its name out, so a name lookup would miss it.
	h["GET /api/default/status_pages"] = answer(`{"pages":[{"id":"P1","name":null,"slug":"S","visibility":0,"password_set":false}],"total":1}`)
	k8s, o2 := driftFixture(t, h, newStatusPage(func(s *o2operator.OpenObserveStatusPageSpec) { s.Components = nil }))
	got, _, err := reconcileStatusPage(t, k8s)
	if err == nil || readyOf(got.Status.Conditions).Status != metav1.ConditionFalse {
		t.Fatalf("a list with a nameless page is an error: %v %+v", err, readyOf(got.Status.Conditions))
	}
	if o2.count("POST", "/api/default/status_pages") != 0 {
		t.Fatalf("no second page is created: %+v", o2.calls)
	}
}

func TestStatusPageRetriesAreForgottenWithThePage(t *testing.T) {
	page := newStatusPage(nil)
	h, _ := pageHandlers(nil)
	k8s, _ := driftFixture(t, h, page)
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme(),
		retries: map[types.NamespacedName]quietRetries{statusPageKey: {uid: "old", n: 2}}}
	// A page re-created under the same name starts its count again.
	stored := &o2operator.OpenObserveStatusPage{}
	_ = k8s.Get(context.Background(), statusPageKey, stored)
	stored.Status.StatusPageID, stored.Status.ObservedGeneration = "P1", stored.Generation
	readyCondition(&stored.Status.Conditions, stored.Generation, metav1.ConditionTrue, "Updated", "synced")
	if !r.quietRetry(context.Background(), stored, apierrors.NewTimeoutError("slow", 1)) || r.retries[statusPageKey].n != 1 {
		t.Fatalf("a new page does not inherit another's retries: %+v", r.retries)
	}
	// Deleting the page, or finding it gone, drops its count.
	now := metav1.Now()
	stored.DeletionTimestamp = &now
	if err := k8s.Delete(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.retries[statusPageKey]; ok {
		t.Fatalf("a deleted page's retries are dropped: %+v", r.retries)
	}
	r.retries[statusPageKey] = quietRetries{uid: "x", n: 1}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.retries[statusPageKey]; ok {
		t.Fatalf("a page that is gone has no retries: %+v", r.retries)
	}
}

func TestStatusPageDeletionUsesOneCheckedConnection(t *testing.T) {
	h, page := deletingPage(t)
	base, o2 := driftFixture(t, h, page)
	// The API server answers the first credentials read and times out on the next.
	reads := 0
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == "creds" {
				if reads++; reads > 1 {
					return apierrors.NewTimeoutError("etcd is slow", 1)
				}
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	_, _, err := reconcileStatusPage(t, k8s)
	if o2.count("DELETE", "/api/default/status_pages/P1") != 1 {
		t.Fatalf("the page is deleted through the connection that was checked: %v", err)
	}
}

func TestStatusPageDeletionWaitsForARecoverableConfig(t *testing.T) {
	kept := func(name string, k8s client.Client, base client.Client, o2 *driftO2) {
		t.Helper()
		_, res, _ := reconcileStatusPage(t, k8s)
		got := &o2operator.OpenObserveStatusPage{}
		if err := base.Get(context.Background(), statusPageKey, got); err != nil || !slices.Contains(got.Finalizers, statusPageFinalizer) ||
			res.RequeueAfter == 0 || o2.count("DELETE", "/api/default/status_pages/P1") != 0 {
			t.Fatalf("%s: the finalizer stays and the delete is retried: %v %v", name, err, res)
		}
	}
	// A Config whose new generation is not validated yet.
	h, page := deletingPage(t)
	k8s, o2 := driftFixture(t, h, page)
	cfg := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg)
	cfg.Generation = 2
	cfg.Status.Conditions[0].ObservedGeneration = 1
	cfg.Status.Conditions[0].Status = metav1.ConditionFalse
	cfg.Status.Conditions[0].Reason = "Validating"
	if err := k8s.Status().Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	kept("Config awaiting validation", k8s, k8s, o2)

	// A credentials read that answers 502 with reason Unknown.
	h, page = deletingPage(t)
	base, o2 := driftFixture(t, h, page)
	k8s = interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == "creds" {
				return &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: http.StatusBadGateway, Reason: metav1.StatusReasonUnknown}}
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	kept("credentials read 502", k8s, base, o2)

	// A Config that is gone for good releases the finalizer without a delete.
	h, page = deletingPage(t)
	k8s, _ = driftFixture(t, h, page)
	if err := k8s.Delete(context.Background(), &o2operator.OpenObserveConfig{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "o2"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reconcileStatusPage(t, k8s); err != nil || !apierrors.IsNotFound(k8s.Get(context.Background(), statusPageKey, &o2operator.OpenObserveStatusPage{})) {
		t.Fatalf("a deleted Config releases the finalizer: %v", err)
	}
}

func TestStatusPageDeletionWaitsOutATimedOutCredentialsRead(t *testing.T) {
	h, page := deletingPage(t)
	base, o2 := driftFixture(t, h, page)
	slow := true
	k8s := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == "creds" && slow {
				return apierrors.NewTimeoutError("etcd is slow", 1)
			}
			return c.Get(ctx, key, obj, opts...)
		}})
	r := &StatusPageReconciler{Client: k8s, Scheme: k8s.Scheme()}
	res, _ := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey})
	if err := base.Get(context.Background(), statusPageKey, &o2operator.OpenObserveStatusPage{}); err != nil || res.RequeueAfter == 0 {
		t.Fatalf("a timed-out read of the credentials keeps the finalizer and retries: %v %v", err, res)
	}
	slow = false
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: statusPageKey}); err != nil {
		t.Fatal(err)
	}
	if o2.count("DELETE", "/api/default/status_pages/P1") != 1 {
		t.Fatal("once the credentials can be read, the page is deleted")
	}
}

func TestStatusPageDomainDeletionWaitsForARecoverableConfig(t *testing.T) {
	d := newDomain(o2operator.OpenObserveStatusPageDomainStatus{DomainID: "D1", StatusPageID: "P1", Organization: "default"})
	now := metav1.Now()
	d.DeletionTimestamp = &now
	k8s, o2 := driftFixture(t, domainHandlers(`[]`), d)
	cfg := &o2operator.OpenObserveConfig{}
	_ = k8s.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "o2"}, cfg)
	cfg.Status.Conditions[0].Status, cfg.Status.Conditions[0].Reason = metav1.ConditionFalse, "Validating"
	if err := k8s.Status().Update(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	_, res, _, _ := reconcileDomain(t, k8s)
	got := &o2operator.OpenObserveStatusPageDomain{}
	if err := k8s.Get(context.Background(), domainKey, got); err != nil || !slices.Contains(got.Finalizers, statusPageDomainFinalizer) ||
		res.RequeueAfter == 0 || o2.count("DELETE", "/api/default/status_pages/domains/D1") != 0 {
		t.Fatalf("an unready Config keeps the claim's finalizer: %v %v", err, res)
	}
}
