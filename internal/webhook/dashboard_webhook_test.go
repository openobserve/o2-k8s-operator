package webhook

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestDashboardWithoutTabsIsRefused(t *testing.T) {
	v := &DashboardValidator{Client: newFakeClient()}
	for _, body := range []string{`{}`, `{"tabs":[]}`, `{"tabs":null}`} {
		d := &v1.OpenObserveDashboard{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "ns"},
			Spec: v1.OpenObserveDashboardSpec{ConfigRef: v1.ConfigReference{Name: "o2"}, Title: "t",
				Dashboard: runtime.RawExtension{Raw: []byte(body)}}}
		err := v.validateDashboard(context.Background(), d)
		if err == nil || !strings.Contains(err.Error(), "tab") {
			t.Fatalf("dashboard %s: want a tab error, got %v", body, err)
		}
	}
}
