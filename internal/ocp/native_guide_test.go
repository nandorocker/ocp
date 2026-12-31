package ocp

import (
	"bytes"
	"strings"
	"testing"
)

// installedGuide installs the test setup under the user's own text and returns
// the guide's path.
func installedGuide(t *testing.T, p Paths, user string) string {
	t.Helper()
	path := nativeTestPath(t, p, "claude", "guide")
	nativeTestWrite(t, path, []byte(user))
	nativeTestInstall(t, p, "claude", nativeTestSetup())
	return path
}

// Deleting text around the block often takes the newlines next to the markers
// with it. That is not an edit, and the user's own text stays byte for byte.
func TestNativeGuideToleratesWhitespaceAroundMarkers(t *testing.T) {
	block := strings.Trim(string(guideBlock(nativeTestSetup().Guide)), "\n")
	for _, tc := range []struct {
		name, edited, user string
	}{
		{"missing leading newline", block + "\n", ""},
		{"missing final newline", "mine\n\n" + block, "mine\n"},
		{"missing both", block, ""},
		{"blank line deleted above text below", "above\n" + block + "\nbelow\n", "above\nbelow\n"},
		{"text on both sides, newlines gone", "above\n" + block, "above"},
		{"extra blank lines", "mine\n\n\n" + block + "\n\nbelow\n", "mine\n\n\nbelow\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := nativeTestPaths(t)
			path := installedGuide(t, p, "mine\n")
			nativeTestWrite(t, path, []byte(tc.edited))

			nativeTestInstall(t, p, "claude", nativeTestSetup())
			want := tc.user + string(guideBlock(nativeTestSetup().Guide))
			if got := string(nativeTestRead(t, path)); got != want {
				t.Errorf("applied guide = %q, want %q", got, want)
			}
			again, err := PlanNativeInstall(p, "claude", nativeTestSetup())
			if err != nil || len(again.Changes) != 0 {
				t.Errorf("second apply changes = %v, %v", again.Changes, err)
			}

			// Removal works on the edited file as well, without applying first.
			nativeTestWrite(t, path, []byte(tc.edited))
			nativeTestReset(t, p, "claude")
			if got := string(nativeTestRead(t, path)); got != tc.user {
				t.Errorf("reset guide = %q, want %q", got, tc.user)
			}
		})
	}
}

func TestNativeGuideRemovesBlockOnlyFile(t *testing.T) {
	p := nativeTestPaths(t)
	nativeTestInstall(t, p, "claude", nativeTestSetup())
	path := nativeTestPath(t, p, "claude", "guide")
	nativeTestWrite(t, path, bytes.Trim(nativeTestRead(t, path), "\n"))
	nativeTestReset(t, p, "claude")
	nativeTestAbsent(t, path)
}

func TestNativeGuideStillReportsEdits(t *testing.T) {
	block := string(guideBlock(nativeTestSetup().Guide))
	for _, tc := range []struct{ name, edited string }{
		{"text changed", strings.Replace(block, "managed instructions", "my instructions", 1)},
		{"blank line added inside", strings.Replace(block, "instructions\n", "instructions\n\n", 1)},
		{"newline after begin marker removed", strings.Replace(block, "MANAGED -->\n", "MANAGED -->", 1)},
		{"begin marker removed", strings.Replace(block, "<!-- BEGIN OCP MANAGED -->", "", 1)},
		{"end marker removed", strings.Replace(block, "<!-- END OCP MANAGED -->", "", 1)},
		{"block removed", "mine\n"},
		{"second copy", block + strings.TrimSpace(block)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := nativeTestPaths(t)
			path := installedGuide(t, p, "mine\n")
			nativeTestWrite(t, path, []byte(tc.edited))
			before := nativeTestSnapshot(t, p.Home)
			_, applyErr := PlanNativeInstall(p, "claude", nativeTestSetup())
			_, resetErr := PlanNativeReset(p, "claude")
			for _, err := range []error{applyErr, resetErr} {
				if err == nil || !strings.Contains(err.Error(), "edited outside OCP") {
					t.Errorf("err = %v", err)
				}
			}
			nativeTestUnchanged(t, p, before)
		})
	}
}
