package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A local bare repo stands in for github.com/owner/app (git's insteadOf rewrites the URL).
func setupRemote(t *testing.T) (root string) {
	if os.Geteuid() == 0 {
		t.Skip("clone refuses root")
	}
	root = t.TempDir()
	src := filepath.Join(root, "src")
	os.MkdirAll(src, 0o755)
	git(t, src, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(src, "README"), []byte("hi\n"), 0o644)
	git(t, src, "add", ".")
	git(t, src, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "one")
	git(t, src, "branch", "development")
	git(t, root, "clone", "-q", "--bare", src, filepath.Join(root, "remotes", "owner", "app.git"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+filepath.Join(root, "remotes")+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
	t.Setenv("GH_TOKEN", "not-used-by-file-urls")
	return root
}

func TestClone(t *testing.T) {
	root := setupRemote(t)
	dest := filepath.Join(root, "apps", "backend", "app")
	csv := filepath.Join(root, "repos.csv")
	os.WriteFile(csv, []byte("repo,branch,app_dir\nowner/app,development,"+dest+"\n"), 0o644)

	if err := runClone(&cloneOpts{auth: "token", check: true}, csv); err != nil {
		t.Fatalf("check: %v", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("check must not clone")
	}
	if err := runClone(&cloneOpts{auth: "token"}, csv); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if b := git(t, dest, "rev-parse", "--abbrev-ref", "HEAD"); b != "development" {
		t.Errorf("branch %s", b)
	}
	if u := git(t, dest, "rev-parse", "--abbrev-ref", "@{u}"); u != "origin/development" {
		t.Errorf("upstream %s", u)
	}
	if url := git(t, dest, "config", "remote.origin.url"); url != "https://github.com/owner/app.git" {
		t.Errorf("origin %s", url) // stored without any token
	}
	cfg, _ := os.ReadFile(filepath.Join(dest, ".git", "config"))
	if strings.Contains(string(cfg), "not-used-by-file-urls") || strings.Contains(string(cfg), "helper") {
		t.Errorf("token or helper written to .git/config:\n%s", cfg)
	}
	// second run skips the existing folder
	if err := runClone(&cloneOpts{auth: "token"}, csv); err != nil {
		t.Fatalf("re-run: %v", err)
	}
}

func TestCloneMissingBranch(t *testing.T) {
	root := setupRemote(t)
	csv := filepath.Join(root, "repos.csv")
	os.WriteFile(csv, []byte("owner/app,nope,"+filepath.Join(root, "x")+"\nowner/missing,main,"+filepath.Join(root, "y")+"\n"), 0o644)
	err := runClone(&cloneOpts{auth: "token", check: true}, csv)
	if err == nil || !strings.Contains(err.Error(), "2 of 2") {
		t.Fatalf("check: %v", err)
	}
	err = runClone(&cloneOpts{auth: "token"}, csv)
	if err == nil || !strings.Contains(err.Error(), "2 of 2") {
		t.Fatalf("clone: %v", err)
	}
}
