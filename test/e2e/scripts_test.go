package e2e

import (
	"os/exec"
	"testing"
)

// TestRemoteStatusPageHelpers runs the shell test of the status page helpers remote.sh sources.
func TestRemoteStatusPageHelpers(t *testing.T) {
	runShellTest(t, "remote-statuspages-test.sh")
}

// TestRemoteCleanup runs the shell test of the preflight inventory and the ledger that remote.sh deletes from.
func TestRemoteCleanup(t *testing.T) {
	runShellTest(t, "remote-cleanup-test.sh")
}

func runShellTest(t *testing.T, script string) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	out, err := exec.Command("bash", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
