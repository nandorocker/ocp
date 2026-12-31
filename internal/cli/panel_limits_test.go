package cli

import (
	"os/exec"
	"testing"
)

// The panel's own arithmetic on limits runs in the browser. Node checks it here
// where Node is installed.
func TestPanelLimitPlans(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "testdata/limits_check.js").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
