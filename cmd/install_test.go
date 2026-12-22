package cmd

import (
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
