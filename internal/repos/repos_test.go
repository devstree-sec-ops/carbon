package repos

import (
	"strings"
	"testing"
)

const sample = `
[server]
name = "devstree-development-001"
user = "ubuntu"
codedeploy_app = "devstree-dev"

[defaults]
branch = "development"
node_version = "24"

[[repo]]
repo = "divyesh-devstree/bucket-backend"
path = "/home/ubuntu/project/backend/bucket-backend"
type = "pm2"
port = 8888
pm2_apps = ["bucket-backend:8888"]
owner = "divyesh"

[[repo]]
repo = "owner/site.git"
name = "site-web"
branch = "main"
path = "/home/ubuntu/project/frontend/site"
type = "static"
static_src = "dist"
static_target = "/var/www/html/site/dist"
node_version = "22"

[[repo]]
repo = "https://git.devstree.in/team/sub/e-47-punch-in.git"
branch = "main"
path = "/home/ubuntu/project/backend/e47"
type = "docker"
start = "docker compose up -d --build"
auth = "ssh"
deploy = false

[[repo]]
repo = "owner/old"
path = "/home/ubuntu/project/backend/bucket-backend"
port = 8888
archived = true
`

func TestParse(t *testing.T) {
	c, err := Parse("t", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.CodeDeployApp != "devstree-dev" || c.Server.User != "ubuntu" || len(c.Repos) != 3 || c.Archived != 1 {
		t.Fatalf("config: %+v", c)
	}
	b := c.Repos[0]
	if !b.GitHub() || b.GHOwner != "divyesh-devstree" || b.Name != "bucket-backend" || b.Branch != "development" ||
		b.NodeVersion != "24" || b.Auth != "token" || !b.Deploy || b.Port != 8888 || b.Owner != "divyesh" {
		t.Errorf("bucket: %+v", b)
	}
	if b.CloneURL() != "https://github.com/divyesh-devstree/bucket-backend.git" {
		t.Errorf("bucket url %s", b.CloneURL())
	}
	s := c.Repos[1]
	if s.Name != "site-web" || s.RepoName != "site" || s.Branch != "main" || s.NodeVersion != "22" {
		t.Errorf("site: %+v", s)
	}
	g := c.Repos[2]
	if g.GitHub() || g.Deploy || g.Name != "e-47-punch-in" || g.CloneURL() != "git@git.devstree.in:team/sub/e-47-punch-in.git" {
		t.Errorf("gitlab: %+v %s", g, g.CloneURL())
	}
}

func TestUnknownFieldIsAnError(t *testing.T) {
	_, err := Parse("t", []byte("[[repo]]\nrepo = \"a/b\"\nbrnach = \"main\"\npath = \"/x\"\n"))
	if err == nil || !strings.Contains(err.Error(), "unknown field") || !strings.Contains(err.Error(), "brnach") {
		t.Fatalf("got %v", err)
	}
	_, err = Parse("t", []byte("[[repo]]\nrepo = \"a/b\"\nshared = [\"uploads\"]\npath = \"/x\"\nbranch=\"m\"\n"))
	if err == nil || !strings.Contains(err.Error(), "shared") {
		t.Fatalf("removed field accepted: %v", err)
	}
}

func TestParseErrors(t *testing.T) {
	in := `
[[repo]]
repo = "a/b"
path = "relative"
[[repo]]
repo = "a/c"
path = "/x/c"
[[repo]]
repo = "https://tok@github.com/a/d"
branch = "main"
path = "/x/d"
[[repo]]
repo = "a/e"
branch = "main"
path = "/x/e"
static_src = "dist"
type = "lambda"
auth = "password"
node_version = "latest"
port = 70000
[[repo]]
repo = "a/f"
branch = "main"
path = "/x/f"
port = 3000
[[repo]]
repo = "other/f"
branch = "main"
path = "/x/f"
port = 3000
`
	_, err := Parse("t", []byte(in))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"repo #1 (b): branch", "repo #1 (b): path", "repo #2 (c): branch", "repo #3: repo",
		"set both static_src", `type "lambda"`, "auth must be", "node_version", "port 70000",
		`repo #6 (f): name "f" is already used by repo #5`, "path /x/f is already used", "port 3000 is already used"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestFilter(t *testing.T) {
	c, _ := Parse("t", []byte("[defaults]\nbranch=\"m\"\n[[repo]]\nrepo=\"a/one\"\npath=\"/x/1\"\n[[repo]]\nrepo=\"a/two\"\npath=\"/x/2\"\n"))
	if got, _ := Filter(c.Repos, []string{"TWO"}); len(got) != 1 || got[0].Name != "two" {
		t.Errorf("filter: %+v", got)
	}
	if _, err := Filter(c.Repos, []string{"three"}); err == nil {
		t.Error("expected an error for an unknown name")
	}
}

func TestDomainRules(t *testing.T) {
	in := `[server]
name = "one"
repo = "a/server"
[defaults]
branch = "m"
[[repo]]
repo = "a/one"
path = "/x/1"
type = "pm2"
port = 1000
domain = "Bad_Name"
[[repo]]
repo = "a/two"
path = "/x/2"
type = "pm2"
domain = "two.example.com"
[[repo]]
repo = "a/three"
path = "/x/3"
type = "static"
domain = "two.example.com"
[[repo]]
repo = "a/four"
path = "/x/4"
domain = "x.com; evil"
`
	_, err := Parse("t", []byte(in))
	for _, want := range []string{`domain "Bad_Name"`, "repo #2 (two): domain needs a port", "needs static_target",
		"two.example.com is already used", `domain "x.com; evil"`, "domain needs a type", `name "one" is already used by [server]`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestStaticTargetRules(t *testing.T) {
	site := func(name, src, target, extra string) string {
		return "[[repo]]\nrepo = \"a/" + name + "\"\nbranch = \"m\"\npath = \"/x/" + name + "\"\ntype = \"static\"\nstatic_src = \"" + src + "\"\nstatic_target = \"" + target + "\"\n" + extra
	}
	for _, target := range []string{"/", "/etc/nginx", "/var/www/html", "/var/www/html/", "/var/www/html/../x", "/var/www/html/a b", "/var/www/html/a/"} {
		if _, err := Parse("t", []byte(site("one", "dist", target, ""))); err == nil {
			t.Errorf("accepted static_target %q", target)
		}
	}
	for _, src := range []string{"/etc", "../other", "."} {
		if _, err := Parse("t", []byte(site("one", src, "/var/www/html/one", ""))); err == nil {
			t.Errorf("accepted static_src %q", src)
		}
	}
	if _, err := Parse("t", []byte(site("one", "dist", "/var/www/html/one", "")+site("two", "dist", "/var/www/html/one/dist", ""))); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Errorf("overlapping folders: %v", err)
	}
	if _, err := Parse("t", []byte(site("one", "dist", "/var/www/html/one", "start = \"x\"\n"))); err == nil {
		t.Error("static site with a start command accepted")
	}
	if _, err := Parse("t", []byte(site("one", "dist", "/var/www/html/one/dist", "build = \"x\"\n")+site("onetwo", "dist", "/var/www/html/onetwo", ""))); err != nil {
		t.Error(err)
	}
}

func TestTypes(t *testing.T) {
	for typ, want := range map[string]string{
		"type = \"pm2\"":    "",
		"type = \"static\"": "",
		"type = \"docker\"\nstart = \"docker compose up -d\"": "",
		"type = \"docker\"":                 "needs a start command",
		"type = \"docker\"\nstart = \"  \"": "needs a start command",
		"type = \"node-pm2\"":               "must be one of pm2, docker, static",
		"type = \"nextjs-pm2\"":             "must be one of pm2, docker, static",
	} {
		_, err := Parse("t", []byte("[[repo]]\nrepo = \"a/b\"\nbranch = \"m\"\npath = \"/x\"\n"+typ+"\n"))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got %v, want %q", typ, err, want)
		}
	}
	// the type can come from [defaults]
	if _, err := Parse("t", []byte("[defaults]\ntype = \"docker\"\n[[repo]]\nrepo = \"a/b\"\nbranch = \"m\"\npath = \"/x\"\n")); err == nil {
		t.Error("docker from [defaults] without a start command accepted")
	}
}
