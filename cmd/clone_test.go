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

// Local bare repos stand in for github.com/owner/<name> (git's insteadOf rewrites the URL).
// The token question is replaced by a counter.
func setupRemote(t *testing.T, names ...string) (root string, asked *int) {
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
	for _, n := range names {
		git(t, root, "clone", "-q", "--bare", src, filepath.Join(root, "remotes", "owner", n+".git"))
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+filepath.Join(root, "remotes")+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GL_TOKEN", "")
	ghBin = filepath.Join(root, "no-gh")
	asked = new(int)
	old := askSecret
	askSecret = func() ([]byte, error) { *asked++; return []byte("sekret-token"), nil }
	t.Cleanup(func() { askSecret, ghBin = old, "gh" })
	return root, asked
}

func writeTOML(t *testing.T, root, body string) string {
	f := filepath.Join(root, "carbon.toml")
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestClone(t *testing.T) {
	root, asked := setupRemote(t, "app", "web")
	app := filepath.Join(root, "apps", "backend", "app")
	web := filepath.Join(root, "apps", "frontend", "web")
	f := writeTOML(t, root, `[defaults]
branch = "development"
[[repo]]
repo = "owner/app"
path = "`+app+`"
[[repo]]
repo = "owner/web"
branch = "main"
path = "`+web+`"
[[repo]]
repo = "owner/gone"
path = "`+filepath.Join(root, "gone")+`"
archived = true
`)
	if err := runClone(&cloneOpts{check: true}, f); err != nil {
		t.Fatalf("check: %v", err)
	}
	if _, err := os.Stat(app); err == nil {
		t.Fatal("check must not clone")
	}
	if err := runClone(&cloneOpts{}, f); err != nil {
		t.Fatalf("clone: %v", err)
	}
	if *asked != 2 { // once for --check, once for the clone run; never once per repo
		t.Errorf("token asked %d times, want 2 (once per run)", *asked)
	}
	if b := git(t, app, "rev-parse", "--abbrev-ref", "HEAD"); b != "development" {
		t.Errorf("app branch %s", b)
	}
	if b := git(t, web, "rev-parse", "--abbrev-ref", "@{u}"); b != "origin/main" {
		t.Errorf("web upstream %s", b)
	}
	if url := git(t, app, "config", "remote.origin.url"); url != "https://github.com/owner/app.git" {
		t.Errorf("origin %s", url)
	}
	cfg, _ := os.ReadFile(filepath.Join(app, ".git", "config"))
	if strings.Contains(string(cfg), "sekret-token") || strings.Contains(string(cfg), "helper") {
		t.Errorf("token or helper written to .git/config:\n%s", cfg)
	}
	if _, err := os.Stat(filepath.Join(root, "gone")); err == nil {
		t.Error("archived repo was cloned")
	}
	// everything exists now: no question at all
	if err := runClone(&cloneOpts{}, f); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if *asked != 2 {
		t.Errorf("token asked again although nothing was left to clone")
	}
}

func TestCloneUsesEnvToken(t *testing.T) {
	root, asked := setupRemote(t, "app")
	t.Setenv("GH_TOKEN", "from-env")
	f := writeTOML(t, root, "[[repo]]\nrepo = \"owner/app\"\nbranch = \"main\"\npath = \""+filepath.Join(root, "a")+"\"\n")
	if err := runClone(&cloneOpts{}, f); err != nil {
		t.Fatal(err)
	}
	if *asked != 0 {
		t.Errorf("asked although GH_TOKEN was set")
	}
}

func TestCloneFailures(t *testing.T) {
	root, _ := setupRemote(t, "app")
	f := writeTOML(t, root, "[[repo]]\nrepo = \"owner/app\"\nbranch = \"nope\"\npath = \""+filepath.Join(root, "x")+
		"\"\n[[repo]]\nrepo = \"owner/missing\"\nbranch = \"main\"\npath = \""+filepath.Join(root, "y")+"\"\n")
	if err := runClone(&cloneOpts{check: true}, f); err == nil || !strings.Contains(err.Error(), "2 of 2") {
		t.Fatalf("check: %v", err)
	}
	if err := runClone(&cloneOpts{}, f); err == nil || !strings.Contains(err.Error(), "2 of 2") {
		t.Fatalf("clone: %v", err)
	}
}

func TestCloneWrongUser(t *testing.T) {
	root, _ := setupRemote(t, "app")
	f := writeTOML(t, root, "[server]\nuser = \"someone-else\"\n[[repo]]\nrepo = \"owner/app\"\nbranch = \"main\"\npath = \""+filepath.Join(root, "a")+"\"\n")
	if err := runClone(&cloneOpts{}, f); err == nil || !strings.Contains(err.Error(), "run this as someone-else") {
		t.Fatalf("got %v", err)
	}
}

func TestCloneTokenFromFile(t *testing.T) {
	root, asked := setupRemote(t, "app")
	f := writeTOML(t, root, "[[repo]]\nrepo = \"owner/app\"\nbranch = \"main\"\npath = \""+filepath.Join(root, "a")+"\"\n")
	env := filepath.Join(root, "tokens")
	for body, want := range map[string]string{"GH_TOKEN=from-file\n": "from-file", "GITHUB_TOKEN=\"alt\"\n": "alt"} {
		os.WriteFile(env, []byte(body), 0o600)
		v, err := loadTokens(env)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := tokenFor("github.com", v); got != want {
			t.Errorf("%q gave token %q", body, got)
		}
	}
	if err := runClone(&cloneOpts{envFile: env}, f); err != nil {
		t.Fatal(err)
	}
	if *asked != 0 {
		t.Error("asked although the file has a token")
	}
	os.WriteFile(env, []byte("OTHER=sekret\n"), 0o600)
	if _, err := loadTokens(env); err == nil || strings.Contains(err.Error(), "sekret") {
		t.Errorf("got %v", err)
	}
}

func TestGitReason(t *testing.T) {
	for in, want := range map[string]string{
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled": "no token given",
		"remote: Repository not found.":                "can't read it",
		"fatal: Authentication failed for 'https://x'": "rejected",
		"fatal: Could not resolve host: github.com":    "network",
		"git: 'remote-https' is not a git command":     "remote-https",
	} {
		if got := gitReason(in, false); !strings.Contains(got, want) {
			t.Errorf("%q gave %q", in, got)
		}
	}
}
