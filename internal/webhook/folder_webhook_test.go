package webhook

import (
	"strings"
	"testing"

	v1 "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

func TestFolderSpecErrors(t *testing.T) {
	icon := func(s string) *string { return &s }
	cases := []struct {
		name string
		spec v1.OpenObserveFolderSpec
		want string
	}{
		{"valid", v1.OpenObserveFolderSpec{Type: "alerts", Name: "Team", Icon: icon("o2:redis")}, ""},
		{"icon cleared", v1.OpenObserveFolderSpec{Type: "alerts", Name: "Team", Icon: icon("")}, ""},
		{"blank name", v1.OpenObserveFolderSpec{Type: "alerts", Name: "  "}, "needs a name"},
		{"padded name", v1.OpenObserveFolderSpec{Type: "alerts", Name: " Team"}, "whitespace"},
		{"built-in default folder", v1.OpenObserveFolderSpec{Type: "dashboards", Name: "Default"}, "built-in folder"},
		{"padded icon", v1.OpenObserveFolderSpec{Type: "alerts", Name: "Team", Icon: icon(" x")}, "spec.icon"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := folderSpecErrors(&v1.OpenObserveFolder{Spec: tc.spec})
			joined := strings.Join(errs, "\n")
			if (tc.want == "") != (len(errs) == 0) || (tc.want != "" && !strings.Contains(joined, tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, errs)
			}
		})
	}
}
