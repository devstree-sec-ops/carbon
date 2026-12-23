package server

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tejus-devstree/carbon/internal/repos"
	"github.com/tejus-devstree/carbon/internal/sites"
	"github.com/tejus-devstree/carbon/templates"
)

const proxySite = `server {
    listen 80;
    listen [::]:80;
    server_name DOMAIN;
    include /etc/nginx/snippets/acme-challenge.conf;
    location / { return 301 https://$host$request_uri; }
}
server {
    listen 443 ssl;
    server_name DOMAIN;
    ssl_certificate     /etc/letsencrypt/live/DOMAIN/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/DOMAIN/privkey.pem;
    location / { proxy_pass http://127.0.0.1:7123; }
}
`

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(p string) string { b, _ := os.ReadFile(p); return string(b) }

// newRepo is a server repo from carbon's template with the given sites, enabled.
func newRepo(t *testing.T, domains ...string) string {
	root := t.TempDir()
	err := fs.WalkDir(templates.Server, "server/nginx", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := templates.Server.ReadFile(p)
			write(t, filepath.Join(root, strings.TrimPrefix(p, "server/")), string(b))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range domains {
		addSite(t, root, "app", d, strings.ReplaceAll(proxySite, "DOMAIN", d))
	}
	return root
}

func addSite(t *testing.T, root, project, name, body string) {
	t.Helper()
	write(t, filepath.Join(root, "nginx/sites-available", project, name+".conf"), body)
	link(t, root, "../sites-available/"+project+"/"+name+".conf", name+".conf")
}

func link(t *testing.T, root, target, name string) {
	t.Helper()
	p := filepath.Join(root, "nginx/sites-enabled", name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.Remove(p)
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
}

func TestCheck(t *testing.T) {
	site := func(d string) string { return strings.ReplaceAll(proxySite, "DOMAIN", d) }
	shop := func(edit ...string) func(string) {
		return func(root string) {
			addSite(t, root, "shop", "shop.example.com", strings.NewReplacer(edit...).Replace(site("shop.example.com")))
		}
	}
	for _, c := range []struct {
		name, want string // want: text in an error, or "" for no errors
		change     func(root string)
	}{
		{"plain repo", "", func(string) {}},
		{"good site", "", shop()},
		{"no sites folders", "", func(r string) {
			os.RemoveAll(filepath.Join(r, "nginx/sites-available"))
			os.RemoveAll(filepath.Join(r, "nginx/sites-enabled"))
		}},
		{"file not named after its domain", "must be named shop.example.com.conf", func(r string) { addSite(t, r, "shop", "wrong", site("shop.example.com")) }},
		{"domain in two enabled files", "is also served by", shop("server_name shop.example.com;", "server_name shop.example.com old.example.com;")},
		{"same file name in two projects", "has the same file name", func(r string) { addSite(t, r, "other", "old.example.com", site("old.example.com")) }},
		{"port 80 without the check path", "acme-challenge.conf", shop("include /etc/nginx/snippets/acme-challenge.conf;", "")},
		{"commented check path", "acme-challenge.conf", shop("include /etc/nginx/snippets/acme", "# include /etc/nginx/snippets/acme")},
		{"certificate of another name", "must be /etc/letsencrypt/live", shop("live/shop.example.com/", "live/other.com/")},
		{"no certificate", "without a certificate", shop("ssl_certificate ", "# ", "ssl_certificate_key ", "# ")},
		{"root under /home", "cannot read /home", shop("proxy_pass http://127.0.0.1:7123;", "root /home/ubuntu/x/dist;")},
		{"old path", "old path", shop("/etc/nginx/snippets/", "/etc/nginx/base/snippets/")},
		{"dangling link", "missing file", func(r string) { link(t, r, "../sites-available/app/gone.conf", "gone.conf") }},
		{"link with another name", "must point to", func(r string) { link(t, r, "../sites-available/app/old.example.com.conf", "x.conf") }},
		{"link out of the repo", "must point to", func(r string) { link(t, r, "/etc/passwd.conf", "passwd.conf") }},
		{"not a .conf", "loads only *.conf", func(r string) { write(t, filepath.Join(r, "nginx/sites-enabled/default"), "x") }},
		{"link as a text file", "", func(r string) {
			p := filepath.Join(r, "nginx/sites-enabled/old.example.com.conf")
			os.Remove(p)
			write(t, p, "../sites-available/app/old.example.com.conf")
		}},
		{"bad project folder", "only project folders", func(r string) { write(t, filepath.Join(r, "nginx/sites-available/Shop X/a.conf"), "x") }},
		{"new devstree.in name", "must be <app>.dev1.devstree.in", func(r string) {
			write(t, filepath.Join(r, "ci/legacy-domains.txt"), "# old\nold.devstree.in\n")
			addSite(t, r, "a", "old.devstree.in", site("old.devstree.in"))
			addSite(t, r, "a", "new.devstree.in", site("new.devstree.in"))
		}},
		{"two levels under dev1", "one level only", func(r string) {
			write(t, filepath.Join(r, "ci/legacy-domains.txt"), "")
			addSite(t, r, "a", "a.b.dev1.devstree.in", site("a.b.dev1.devstree.in"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newRepo(t, "old.example.com")
			c.change(root)
			res, err := Check(root, &repos.Config{})
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(res.Errors, "\n")
			if c.want == "" && all != "" || !strings.Contains(all, c.want) {
				t.Errorf("want %q, got:\n%s", c.want, all)
			}
		})
	}
}

func TestCheckComparesCarbonTOML(t *testing.T) {
	root := newRepo(t, "a.example.com")
	cfg := &repos.Config{Repos: []repos.Repo{{Name: "a", Type: "node-pm2", Port: 7123, Domain: "a.example.com"}}}
	if res, _ := Check(root, cfg); len(res.Errors)+len(res.Warnings) != 0 || res.Domains != 1 {
		t.Errorf("same port: %+v", res)
	}
	cfg.Repos[0].Port = 9
	if res, _ := Check(root, cfg); len(res.Errors) != 0 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "says port 9, the site file uses 7123") {
		t.Errorf("other port: %+v", res)
	}
	cfg.Repos[0].Domain = "b.example.com"
	if res, _ := Check(root, cfg); len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "run carbon nginx") {
		t.Errorf("no site: %+v", res)
	}
}

// fakeServer is a server in a temp folder. nginx, systemctl, certbot and the network are fake; tar is real.
type fakeServer struct {
	*Deployer
	t        *testing.T
	out      bytes.Buffer
	n        int
	reloads  int
	nginxBad func() bool
	codes    map[string]int // answer per domain, default 200; 0 = no answer
	onReload func()
	badDNS   map[string]bool
}

func newServer(t *testing.T) *fakeServer {
	dir := t.TempDir()
	s := &fakeServer{t: t, codes: map[string]int{}, badDNS: map[string]bool{}, nginxBad: func() bool { return false }, onReload: func() {}}
	p := func(n string) string { return filepath.Join(dir, n) }
	s.Deployer = &Deployer{Nginx: p("etc/nginx"), State: p("state"), Lock: p("lock"), Webroot: p("www"), Live: p("live"), Hook: p("hooks/reload.sh"), Out: &s.out}
	s.Run = func(name string, args ...string) (string, error) {
		switch name {
		case "tar":
			return run(name, args...)
		case "nginx":
			links, _ := filepath.Glob(s.ng("sites-enabled/*"))
			for _, l := range links {
				if _, err := os.Stat(l); err != nil {
					return "open() " + l + " failed", err
				}
			}
			if s.nginxBad() {
				return "[emerg] test failure", errors.New("exit 1")
			}
		case "systemctl":
			s.reloads++
			s.onReload()
		case "certbot":
			return "Found the following certs:\n  Certificate Name: unused.example.com\n", nil
		}
		return "", nil
	}
	s.Probe = func(d sites.Domain) (int, error) {
		code, ok := s.codes[d.Name]
		if !ok {
			return 200, nil
		}
		if code == 0 {
			return 0, errors.New("no answer")
		}
		return code, nil
	}
	s.Issue = func(d *Deployer, _ string, names []string) error {
		var err error
		for _, n := range names {
			// like Let's Encrypt, it needs our default site to be live
			if s.badDNS[n] || !strings.Contains(read(d.ng("conf.d/99-default-server.conf")), "acme-challenge") {
				err = errors.New("FAIL " + n)
				continue
			}
			s.cert(n)
		}
		return err
	}
	// a fresh Ubuntu nginx
	write(t, s.ng("nginx.conf"), "ubuntu")
	write(t, s.ng("mime.types"), "types {}")
	write(t, s.ng("snippets/snakeoil.conf"), "x")
	write(t, s.ng("sites-available/default"), "default")
	os.MkdirAll(s.ng("sites-enabled"), 0o755)
	os.Symlink("/etc/nginx/sites-available/default", s.ng("sites-enabled/default"))
	return s
}

func (s *fakeServer) cert(n string) { write(s.t, filepath.Join(s.Live, n, "fullchain.pem"), "x") }

func (s *fakeServer) deploy(root string) error {
	s.n++
	s.out.Reset()
	return s.Deploy(root, &repos.Config{Server: repos.Server{Email: "a@b.c"}}, fmt.Sprintf("d-%d", s.n))
}

func (s *fakeServer) must(root string) {
	s.t.Helper()
	if err := s.deploy(root); err != nil {
		s.t.Fatalf("%v\n%s", err, s.out.String())
	}
}

func (s *fakeServer) refused(root, want string) {
	s.t.Helper()
	if err := s.deploy(root); err == nil || !strings.Contains(err.Error(), want) {
		s.t.Fatalf("want an error with %q, got %v\n%s", want, err, s.out.String())
	}
}

func (s *fakeServer) on(domain string) bool {
	_, err := os.Stat(s.ng("sites-enabled", domain+".conf"))
	return err == nil
}

func TestDeployNewServer(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com", "b.example.com")
	s.badDNS["b.example.com"] = true
	s.refused(root, "b.example.com.conf: no certificate")
	if !s.on("a.example.com") || s.on("b.example.com") {
		t.Fatalf("one bad domain must not block the other:\n%s", s.out.String())
	}
	if read(s.ng("nginx.conf")) != read(filepath.Join(root, "nginx/nginx.conf")) || read(s.ng("mime.types")) != "types {}" || exists(s.ng("snippets/snakeoil.conf")) {
		t.Error("managed files not replaced, or others touched")
	}
	if old, _ := filepath.Glob(filepath.Join(s.State, "pre-cicd-*/snippets/snakeoil.conf")); len(old) != 1 {
		t.Error("Ubuntu's files were not kept")
	}
	if !strings.Contains(read(s.Hook), "flock -w 900 "+s.Lock) || !strings.Contains(s.out.String(), "certbot delete --cert-name unused.example.com") {
		t.Error("renewal hook or unused certificate report missing")
	}
	delete(s.badDNS, "b.example.com")
	s.must(root)
	if !s.on("b.example.com") {
		t.Error("second deploy must turn it on")
	}
	s.must(root) // nothing changed: no hand edits seen
	if left, _ := filepath.Glob(filepath.Join(s.State, "staging-*")); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
}

func TestDeployServerWithSitesNeedsOK(t *testing.T) {
	for name, prepare := range map[string]func(s *fakeServer){
		"old layout":   func(s *fakeServer) { write(t, s.ng("projects/bucket/x.conf"), "x") },
		"another site": func(s *fakeServer) { write(t, s.ng("sites-enabled/mine.conf"), "x") },
		"linked nginx.conf": func(s *fakeServer) {
			write(t, s.ng("base/nginx.conf"), "x")
			os.Remove(s.ng("nginx.conf"))
			os.Symlink(s.ng("base/nginx.conf"), s.ng("nginx.conf"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := newServer(t), newRepo(t, "a.example.com")
			prepare(s)
			s.refused(root, adoptOK)
			if s.reloads != 0 || exists(s.ng("conf.d")) {
				t.Fatal("something changed")
			}
			write(t, s.ng(adoptOK), "")
			s.must(root)
			if exists(s.ng(adoptOK)) || exists(s.ng("projects")) || exists(s.ng("base")) || exists(s.ng("sites-enabled/mine.conf")) {
				t.Error("marker or old config still there")
			}
		})
	}
}

func TestDeployHandEdits(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	s.must(root)
	write(t, s.ng("snippets/proxy.conf"), "edited")
	write(t, s.ng("conf.d/new.conf"), "new")
	os.Remove(s.ng("sites-enabled/a.example.com.conf"))
	err := s.deploy(root)
	for _, want := range []string{"snippets/proxy.conf (changed)", "conf.d/new.conf (added)", "sites-enabled/a.example.com.conf (deleted)"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if read(s.ng("snippets/proxy.conf")) != "edited" {
		t.Error("the edit was lost")
	}
	write(t, s.ng(discardEdit), "")
	s.must(root)
	if read(s.ng("snippets/proxy.conf")) == "edited" || exists(s.ng("conf.d/new.conf")) || exists(s.ng(discardEdit)) || !s.on("a.example.com") {
		t.Error("edits not discarded")
	}
}

func TestDeployPutsBackupBack(t *testing.T) {
	for name, breakIt := range map[string]func(s *fakeServer){
		"nginx refuses it": func(s *fakeServer) {
			s.nginxBad = func() bool { return strings.Contains(read(s.ng("snippets/proxy.conf")), "# change") }
		},
		"a working site breaks": func(s *fakeServer) {
			s.onReload = func() {
				s.codes["a.example.com"] = 200
				if strings.Contains(read(s.ng("snippets/proxy.conf")), "# change") {
					s.codes["a.example.com"] = 0
				}
			}
		},
		"the app goes from up to 502": func(s *fakeServer) {
			s.onReload = func() { s.codes["a.example.com"] = 502 }
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := newServer(t), newRepo(t, "a.example.com")
			s.must(root)
			good := read(s.ng("snippets/proxy.conf"))
			breakIt(s)
			write(t, filepath.Join(root, "nginx/snippets/proxy.conf"), good+"# change\n")
			s.refused(root, "The previous config is back")
			if read(s.ng("snippets/proxy.conf")) != good || !s.on("a.example.com") {
				t.Error("not restored")
			}
			s.nginxBad, s.onReload = func() bool { return false }, func() {}
			s.codes = map[string]int{}
			s.must(root) // a failed deploy is not seen as a hand edit
		})
	}
}

func TestDeploySiteAlreadyDownDoesNotBlock(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	s.codes["a.example.com"] = 502
	s.must(root)
	write(t, filepath.Join(root, "nginx/conf.d/x.conf"), "# x")
	s.must(root)
}

func TestDeployLiveSiteNeedsCertificate(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	s.must(root)
	os.RemoveAll(filepath.Join(s.Live, "a.example.com"))
	s.badDNS["a.example.com"] = true
	write(t, filepath.Join(root, "nginx/conf.d/x.conf"), "# x")
	s.refused(root, "Nothing changed")
	if !s.on("a.example.com") || exists(s.ng("conf.d/x.conf")) {
		t.Error("something changed")
	}
	delete(s.badDNS, "a.example.com")
	s.must(root)
}

func TestDeployNewSiteNginxRefuses(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	s.must(root)
	addSite(t, root, "app", "b.example.com", strings.ReplaceAll(proxySite, "DOMAIN", "b.example.com"))
	s.nginxBad = func() bool { return s.on("b.example.com") }
	s.refused(root, "nginx refuses it")
	if s.on("b.example.com") || !s.on("a.example.com") {
		t.Error("the bad site must stay off, the other on")
	}
}

func TestDeployTurnSiteOff(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com", "b.example.com")
	s.must(root)
	os.Remove(filepath.Join(root, "nginx/sites-enabled/b.example.com.conf"))
	s.must(root)
	if s.on("b.example.com") || !exists(s.ng("sites-available/app/b.example.com.conf")) {
		t.Error("link must go, file must stay")
	}
}

func TestDeployStopsOnRepoErrorsAndLock(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	link(t, root, "../sites-available/app/gone.conf", "gone.conf")
	s.refused(root, "repo checks failed")
	unlock, err := s.lock(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.lock(0); err == nil {
		t.Error("two deploys at once")
	}
	unlock()
	if s.reloads != 0 {
		t.Error("nginx was reloaded")
	}
}

func TestDeployKeepsTenReleases(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	for range keep + 3 {
		s.must(root)
	}
	for _, dir := range []string{"releases", "backups"} {
		if l, _ := os.ReadDir(filepath.Join(s.State, dir)); len(l) != keep {
			t.Errorf("%d %s", len(l), dir)
		}
	}
	if _, err := os.Stat(filepath.Join(s.State, "current/nginx/nginx.conf")); err != nil {
		t.Error("the current release was pruned")
	}
}

// The check path is fetched over HTTP, and must be the file certbot will write.
func TestChallenge(t *testing.T) {
	d := &Deployer{Webroot: t.TempDir()}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: http.FileServer(http.Dir(d.Webroot))}
	go srv.Serve(l)
	defer srv.Close()
	if err := d.challenge(fmt.Sprintf("x.example.com:%d", port), "127.0.0.1"); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(d.Webroot, ".well-known/acme-challenge/*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	srv.Handler = http.NotFoundHandler()
	if err := d.challenge(fmt.Sprintf("x.example.com:%d", port), "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("got %v", err)
	}
	if code, _, err := get("127.0.0.1", fmt.Sprintf("http://x.example.com:%d/", port), time.Second); err != nil || code != 404 {
		t.Errorf("get: %d %v", code, err)
	}
}

// A site added on Windows has a text file instead of a link.
func TestDeploySiteAddedOnWindows(t *testing.T) {
	s, root := newServer(t), newRepo(t, "a.example.com")
	p := filepath.Join(root, "nginx/sites-enabled/a.example.com.conf")
	os.Remove(p)
	write(t, p, "../sites-available/app/a.example.com.conf")
	s.must(root)
	if got, err := os.Readlink(s.ng("sites-enabled/a.example.com.conf")); err != nil || got != "../sites-available/app/a.example.com.conf" {
		t.Errorf("not a real link on the server: %q %v", got, err)
	}
	s.must(root)
}
