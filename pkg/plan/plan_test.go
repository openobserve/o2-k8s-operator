package plan

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	o2types "github.com/openobserve/o2-k8s-operator/v2/api/v1"
	"github.com/openobserve/o2-k8s-operator/v2/pkg/openobserve"
)

func TestFormatDiffShowsValuesAndHidesSecrets(t *testing.T) {
	diffs := Compare(map[string]interface{}{"name": "b", "password": "new", "n": 2.0}, map[string]interface{}{"name": "a", "password": "old", "n": 2},
		Rules{})
	var lines []string
	for _, d := range diffs {
		lines = append(lines, FormatDiff("spec", d))
	}
	want := []string{`spec.name: server "a", file "b"`, "spec.password: differs (secret, not shown)"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("FormatDiff =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestCompareSpecsNeverComparesManagementPolicy(t *testing.T) {
	diffs, err := CompareSpecs(map[string]interface{}{"managementPolicy": "DryRun", "name": "a"}, map[string]interface{}{"name": "a"}, Rules{})
	if err != nil || len(diffs) != 0 {
		t.Errorf("diffs = %+v, %v; managementPolicy says how a resource is managed and is never compared", diffs, err)
	}
}

func TestChangesTruncatesAndHidesSecrets(t *testing.T) {
	var diffs []Diff
	for i := 0; i < o2types.PlannedChangesLimit+5; i++ {
		diffs = append(diffs, Diff{Path: []string{"f" + strconv.Itoa(i)}, Server: "a", File: "b"})
	}
	changes, truncated := Changes("spec", diffs)
	if len(changes) != o2types.PlannedChangesLimit || !truncated {
		t.Errorf("%d changes, truncated %t; want %d and true", len(changes), truncated, o2types.PlannedChangesLimit)
	}
	long := strings.Repeat("x", 1000)
	changes, truncated = Changes("spec", []Diff{{Path: []string{"body"}, Server: long, File: long + "y"}, {Path: []string{"token"}, Server: "s1", File: "s2"}})
	if !truncated || len(changes[0].Server) > o2types.PlannedValueLimit+10 || len(changes[0].Desired) > o2types.PlannedValueLimit+10 {
		t.Errorf("long values were not cut: %d, %d, truncated %t", len(changes[0].Server), len(changes[0].Desired), truncated)
	}
	if c := changes[1]; !c.Secret || c.Server != "" || c.Desired != "" || c.Path != "spec.token" {
		t.Errorf("a token is shown: %+v", c)
	}
}

func TestActionTellsCreateUpdateAndNoChange(t *testing.T) {
	for _, tc := range []struct {
		exists bool
		diffs  []Diff
		want   string
	}{{false, nil, o2types.PlanActionCreate}, {true, []Diff{{Path: []string{"a"}}}, o2types.PlanActionUpdate}, {true, nil, o2types.PlanActionNoChange}} {
		if got := Action(tc.exists, tc.diffs); got != tc.want {
			t.Errorf("Action(%t, %d diffs) = %s, want %s", tc.exists, len(tc.diffs), got, tc.want)
		}
	}
}

func TestDestinationWithholdsResolvedHeaders(t *testing.T) {
	want := o2types.OpenObserveDestinationSpec{Name: "d", Type: "http", URL: "https://h.example.com", Method: "post",
		Headers: map[string]string{"Authorization": "Bearer new-value"}}
	body := map[string]interface{}{"name": "d", "type": "http", "url": "https://h.example.com", "method": "post",
		"headers": map[string]interface{}{"Authorization": "Bearer old-value"}}
	diffs, secrets, err := Destination(want, body, false, map[string]string{"Authorization": "Bearer new-value"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || !diffs[0].Secret || diffs[0].Server != nil || diffs[0].File != nil {
		t.Fatalf("diffs = %+v, want the header hidden", diffs)
	}
	if !strings.Contains(strings.Join(secrets, " "), "old-value") {
		t.Errorf("secrets %v miss the server's header value", secrets)
	}
}

func TestLowerSortedTrimsAndLowersAsTheCLIDid(t *testing.T) {
	in := []string{" Bob@Example.com ", "alice@example.com\t"}
	got := LowerSorted(&in)
	if got == nil || strings.Join(*got, ",") != "alice@example.com,bob@example.com" {
		t.Fatalf("LowerSorted = %v, want trimmed, lowercased and sorted", got)
	}
	if LowerSorted(nil) != nil {
		t.Error("LowerSorted(nil) must stay nil")
	}
	spec := o2types.OpenObserveGroupSpec{Name: "g", Users: &[]string{" Bob@Example.com "}}
	diffs, err := Group(spec, nil, openobserve.FGAGroup{Name: "g", Users: []string{"bob@example.com"}})
	if err != nil || len(diffs) != 0 {
		t.Errorf("a user with surrounding spaces shows %+v, %v; o2 diff printed none", diffs, err)
	}
}

func TestChangesKeepEveryValueWithinTheLimit(t *testing.T) {
	long := strings.Repeat("x", 500)
	changes, truncated := Changes("spec", []Diff{{Path: []string{"description"}, Server: "b", File: long},
		{Path: []string{"body"}, Server: strings.Repeat("é", 400), File: strings.Repeat("é", 399) + "z"}})
	if !truncated {
		t.Error("cut values must set truncated")
	}
	for _, c := range changes {
		for _, v := range []string{c.Server, c.Desired} {
			if n := len([]rune(v)); n > o2types.PlannedValueLimit || !utf8.ValidString(v) {
				t.Errorf("%s: a value of %d characters (valid UTF-8 %t); the limit is %d", c.Path, n, utf8.ValidString(v), o2types.PlannedValueLimit)
			}
		}
	}
	if changes, _ := Changes("spec", nil); changes != nil {
		t.Errorf("no diffs must give no list, so a stored plan compares equal: %#v", changes)
	}
}
