package cmd

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRelease serves release v0.2.0 whose binary is a small script.
func fakeRelease(t *testing.T, bin, sum string) (self string) {
	name := assetName()
	if sum == "" {
		sum = fmt.Sprintf("%x", sha256.Sum256([]byte(bin)))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/" + scriptsRepo + "/releases/"
		switch r.URL.Path {
		case base + "latest":
			http.Redirect(w, r, base+"tag/v0.2.0", http.StatusFound)
		case base + "tag/v0.2.0":
		case base + "download/v0.2.0/" + name:
			fmt.Fprint(w, bin)
		case base + "download/v0.2.0/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", sum, name)
		default:
			http.NotFound(w, r)
		}
	}))
	old := githubWeb
	githubWeb = srv.URL
	t.Cleanup(func() { srv.Close(); githubWeb = old })
	self = filepath.Join(t.TempDir(), "carbon")
	os.WriteFile(self, []byte("old"), 0o755)
	return self
}

const goodBin = "#!/bin/sh\necho 'carbon version v0.2.0 (abc)'\n"

func TestUpgrade(t *testing.T) {
	for _, c := range []struct {
		name, bin, sum, current, to string
		check, replaced             bool
		says                        string // in the output or the error
	}{
		{name: "older", bin: goodBin, current: "v0.1.9", replaced: true, says: "v0.1.9 -> v0.2.0"},
		{name: "check", bin: goodBin, current: "v0.1.9", check: true, says: "available: v0.2.0"},
		{name: "same", bin: goodBin, current: "v0.2.0", says: "already installed"},
		{name: "newer", bin: goodBin, current: "v0.10.0", says: "nothing to do"},
		{name: "dev", bin: goodBin, current: "dev", says: "nothing to do"},
		{name: "downgrade", bin: goodBin, current: "v0.10.0", to: "v0.2.0", replaced: true, says: "-> v0.2.0"},
		{name: "missing version", bin: goodBin, current: "v0.1.0", to: "v9.9.9", says: "404"},
		{name: "bad --to", bin: goodBin, current: "v0.1.0", to: "../x", says: "not a version like"},
		{name: "bad checksum", bin: goodBin, sum: strings.Repeat("0", 64), current: "v0.1.0", says: "checksum"},
		{name: "broken binary", bin: "#!/bin/sh\nexit 1\n", current: "v0.1.0", says: "does not run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			self := fakeRelease(t, c.bin, c.sum)
			var out bytes.Buffer
			err := runUpgrade(&out, self, c.current, c.to, c.check)
			if all := out.String() + fmt.Sprint(err); !strings.Contains(all, c.says) {
				t.Errorf("got %q, want %q", all, c.says)
			}
			b, _ := os.ReadFile(self)
			if (string(b) != "old") != c.replaced {
				t.Errorf("replaced = %v, want %v", !c.replaced, c.replaced)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(self), ".carbon-upgrade-*")); len(left) > 0 {
				t.Errorf("temp file left: %v", left)
			}
		})
	}
}

func TestUpgradeNeedsWriteAccess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	self := fakeRelease(t, goodBin, "")
	os.Chmod(filepath.Dir(self), 0o555)
	defer os.Chmod(filepath.Dir(self), 0o755)
	if err := runUpgrade(&bytes.Buffer{}, self, "v0.1.0", "", false); err == nil || !strings.Contains(err.Error(), "Run: sudo") {
		t.Fatalf("got %v", err)
	}
}
