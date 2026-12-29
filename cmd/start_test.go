package cmd

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tejus-devstree/carbon/internal/repos"
)

// startSetup puts a sudo on PATH that just runs its command (rsync without --chown), and shortens the wait.
func startSetup(t *testing.T) string {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "sudo"), []byte("#!/bin/bash\nargs=()\nfor a; do [[ $a == --chown=* ]] || args+=(\"$a\"); done\nexec \"${args[@]}\"\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	old := portWait
	portWait = 2 * time.Second
	t.Cleanup(func() { portWait = old })
	return dir
}

func app(t *testing.T, dir, name string) repos.Repo {
	p := filepath.Join(dir, name)
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return repos.Repo{Name: name, Path: p}
}

func TestStartOneFailureDoesNotStopTheOthers(t *testing.T) {
	dir := startSetup(t)
	t.Setenv("GH_TOKEN", "sekret")
	bad, good, none := app(t, dir, "bad"), app(t, dir, "good"), app(t, dir, "none")
	bad.Build, bad.Start = "exit 3", "touch started"
	good.Build, good.Start = "echo built > out; echo \"[$GH_TOKEN]\" > token", "cat out > started"
	err := startAll([]repos.Repo{bad, good, none}, true)
	if err == nil || !strings.Contains(err.Error(), "1 of 2 apps failed") {
		t.Fatalf("got %v", err)
	}
	if exists(filepath.Join(bad.Path, "started")) {
		t.Error("started after a failed build")
	}
	if b, _ := os.ReadFile(filepath.Join(good.Path, "started")); string(b) != "built\n" {
		t.Errorf("good was not built and started: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(good.Path, "token")); string(b) != "[]\n" {
		t.Errorf("the clone token reached the repo's commands: %q", b)
	}
}

func TestStartPublishesStaticBuild(t *testing.T) {
	dir := startSetup(t)
	r := app(t, dir, "web")
	r.Build, r.StaticSrc, r.StaticTarget = "mkdir -p dist && echo new > dist/index.html", "dist", filepath.Join(dir, "www", "web")
	os.MkdirAll(r.StaticTarget, 0o755)
	os.WriteFile(filepath.Join(r.StaticTarget, "old.js"), nil, 0o644)
	other := filepath.Join(dir, "www", "other")
	os.WriteFile(other, nil, 0o644)
	if _, err := startOne(r, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.StaticTarget, "index.html")); string(b) != "new\n" {
		t.Errorf("index.html: %q", b)
	}
	if exists(filepath.Join(r.StaticTarget, "old.js")) || !exists(other) {
		t.Error("must remove old files of this site only")
	}
	// a build without index.html must not empty the live site
	r.Build = "rm dist/index.html"
	if _, err := startOne(r, false); err == nil || !exists(filepath.Join(r.StaticTarget, "index.html")) {
		t.Errorf("published an empty build: %v", err)
	}
}

func TestStartChecks(t *testing.T) {
	dir := startSetup(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	r := app(t, dir, "api")
	r.Start, r.Port = "true", port
	if _, err := startOne(r, true); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Errorf("busy port on a new clone: %v", err)
	}
	if msg, err := startOne(r, false); err != nil || msg != fmt.Sprintf("running on port %d", port) {
		t.Errorf("running app: %q %v", msg, err)
	}
	l.Close()
	if _, err := startOne(r, false); err == nil || !strings.Contains(err.Error(), "nothing answers") {
		t.Errorf("dead app: %v", err)
	}
	os.WriteFile(filepath.Join(r.Path, ".env.example"), nil, 0o644)
	if _, err := startOne(r, false); err == nil || !strings.Contains(err.Error(), "/.env first") {
		t.Errorf("missing .env: %v", err)
	}
	// node_version: uses nvm, and says what to do when the version is missing
	home := filepath.Join(dir, "home")
	os.MkdirAll(filepath.Join(home, ".nvm"), 0o755)
	os.WriteFile(filepath.Join(home, ".nvm/nvm.sh"), []byte("nvm() { [ \"$3\" = 22 ] && NODE=22; }\n"), 0o644)
	t.Setenv("HOME", home)
	n := app(t, dir, "node")
	n.NodeVersion = "22"
	if err := runIn(n, `test "$NODE" = 22`); err != nil {
		t.Errorf("node 22: %v", err)
	}
	n.NodeVersion = "19"
	if err := runIn(n, "touch ran"); err == nil || exists(filepath.Join(n.Path, "ran")) {
		t.Error("ran without the right Node.js")
	}
}

func TestCloneStartsNewClonesOnly(t *testing.T) {
	root, _ := setupRemote(t, "app")
	startSetup(t)
	p := filepath.Join(root, "a")
	f := writeTOML(t, root, "[[repo]]\nrepo = \"owner/app\"\nbranch = \"main\"\npath = \""+p+"\"\nbuild = \"echo x >> built\"\n")
	for range 2 {
		if err := runClone(&cloneOpts{}, f); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(p, "built")); string(b) != "x\n" {
		t.Errorf("built %q, want once", b)
	}
}

func TestStartDocker(t *testing.T) {
	dir := startSetup(t)
	r := app(t, dir, "box")
	r.Type, r.Start = "docker", "docker compose up -d > ran"
	fake := filepath.Join(dir, "bin", "docker")
	os.WriteFile(fake, []byte("#!/bin/bash\necho \"$*\"\n"), 0o755)
	if msg, err := startOne(r, true); err != nil || msg != "started" {
		t.Errorf("%q %v", msg, err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Path, "ran")); string(b) != "compose up -d\n" {
		t.Errorf("ran %q", b)
	}
	os.WriteFile(fake, []byte("#!/bin/bash\necho 'permission denied while trying to connect' >&2; exit 1\n"), 0o755)
	if _, err := startOne(r, true); err == nil || !strings.Contains(err.Error(), "log out and back in") {
		t.Errorf("no access: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := startOne(r, true); err == nil || !strings.Contains(err.Error(), "docker is not installed") {
		t.Errorf("got %v", err)
	}
}

func TestTwoCopiesOfOneRepo(t *testing.T) {
	root, _ := setupRemote(t, "app")
	startSetup(t)
	block := func(name, branch, port, path string) string {
		return "[[repo]]\nrepo = \"owner/app\"\nname = \"" + name + "\"\nbranch = \"" + branch + "\"\npath = \"" + filepath.Join(root, path) +
			"\"\ntype = \"docker\"\nport = " + port + "\nbuild = \"echo $CARBON_NAME $PORT $COMPOSE_PROJECT_NAME > env; git branch --show-current >> env\"\nstart = \"true\"\n"
	}
	old := portWait
	portWait = 0
	t.Cleanup(func() { portWait = old })
	os.WriteFile(filepath.Join(root, "docker"), []byte("#!/bin/bash\n"), 0o755)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	f := writeTOML(t, root, block("API.dev", "development", "41001", "dev/api")+block("api-staging", "main", "41002", "staging/api"))
	if err := runClone(&cloneOpts{}, f); err == nil || !strings.Contains(err.Error(), "2 of 2 apps failed") { // nothing listens in this test
		t.Fatalf("got %v", err)
	}
	for path, want := range map[string]string{
		"dev/api":     "API.dev 41001 api-dev\ndevelopment\n",
		"staging/api": "api-staging 41002 api-staging\nmain\n",
	} {
		if b, _ := os.ReadFile(filepath.Join(root, path, "env")); string(b) != want {
			t.Errorf("%s: got %q, want %q", path, b, want)
		}
	}
}
