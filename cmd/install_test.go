package cmd

import (
	"regexp"
	"testing"

	"github.com/tejus-devstree/carbon/scripts"
)

func TestEveryInstallScriptIsEmbedded(t *testing.T) {
	if installables[0].name != "git" {
		t.Error("git must be installed first")
	}
	for _, i := range installables {
		if b, err := scripts.FS.ReadFile(i.script); err != nil || len(b) == 0 {
			t.Errorf("%s: %v", i.script, err)
		}
	}
}

// With "set -o pipefail", "cmd | grep -q x" can fail although x is there: grep -q exits
// at the first match and cmd dies writing to the closed pipe.
func TestScriptsDoNotPipeIntoGrepQ(t *testing.T) {
	bad := regexp.MustCompile(`(?m)^[^#\n]*\|\s*grep\s+-[a-zA-Z]*q.*$`)
	for _, i := range installables {
		b, _ := scripts.FS.ReadFile(i.script)
		if m := bad.Find(b); m != nil {
			t.Errorf("%s: %s", i.script, m)
		}
	}
}
