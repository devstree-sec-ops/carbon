package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tejus-devstree/carbon/internal/repos"
	"github.com/tejus-devstree/carbon/internal/sites"
)

// Deployer puts a server repo's nginx folder into /etc/nginx. New fills in the real
// server's paths and commands; tests replace them.
type Deployer struct {
	Nginx   string // /etc/nginx
	State   string // releases, backups and what the first deploy moved away
	Lock    string // shared with the certificate renewal hook
	Webroot string // Let's Encrypt HTTP checks are answered from here
	Live    string // certbot's certificates
	Hook    string // renewal hook
	Settle  time.Duration
	Out     io.Writer

	Run   func(name string, args ...string) (string, error)     // returns all output
	Probe func(d sites.Domain) (code int, err error)            // asks nginx on this server
	Issue func(d *Deployer, email string, names []string) error // gets certificates
}

// New is a Deployer for the server it runs on.
func New(out io.Writer) *Deployer {
	return &Deployer{
		Nginx: "/etc/nginx", State: "/var/lib/nginx-deploy", Lock: "/run/nginx-deploy.lock",
		Webroot: "/var/www/letsencrypt", Live: "/etc/letsencrypt/live",
		Hook:   "/etc/letsencrypt/renewal-hooks/deploy/reload-nginx.sh",
		Settle: 2 * time.Second, Out: out, Run: run, Probe: probe, Issue: issue,
	}
}

// What a deploy owns in /etc/nginx. The rest (mime.types, modules, ...) is left alone.
var managedDirs = []string{"conf.d", "snippets", "sites-available", "sites-enabled"}

// The layout before carbon, moved away by the first deploy.
var oldLayout = []string{"base", "base.copy-backup", "projects", "projects.failed", "projects.manual-backup", "nginx.conf.orig"}

const (
	keep        = 10
	adoptOK     = ".adopt-ok"
	discardEdit = ".discard-hand-edits"
)

func (d *Deployer) log(format string, a ...any) {
	fmt.Fprintf(d.Out, "[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func (d *Deployer) ng(p ...string) string { return filepath.Join(append([]string{d.Nginx}, p...)...) }

// Deploy applies the server repo in root:
//
//  1. checks the repo, and that nobody edited the live files since the last deploy
//  2. holds back new sites that have no certificate yet; if a site that is live now needs
//     one, gets it first
//  3. backs up /etc/nginx, installs the files, nginx -t, reload, asks every site
//  4. puts the backup back if nginx refuses the files or a working site stopped working
//  5. gets the certificates of the new sites and turns them on one by one; one that fails
//     stays off without blocking the others, and the deploy ends with an error
//
// Certificates are issued through the running nginx: its default server answers the Let's
// Encrypt check for any name. A new server has it only after step 3.
func (d *Deployer) Deploy(root string, cfg *repos.Config, id string) error {
	if !strings.Contains(cfg.Server.Email, "@") {
		return errors.New("set [server] email in carbon.toml (Let's Encrypt needs it)")
	}
	if _, err := os.Stat(filepath.Join(root, "nginx", "nginx.conf")); err != nil {
		return err
	}
	for _, p := range []string{filepath.Join(d.State, "releases"), filepath.Join(d.State, "backups"), d.Webroot} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return err
		}
	}
	unlock, err := d.lock(15 * time.Minute)
	if err != nil {
		return err
	}
	defer unlock()
	d.log("deploy %s from %s", id, root)

	res, err := Check(root, cfg)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		d.log("warning: %s", w)
	}
	if len(res.Errors) > 0 {
		return fmt.Errorf("repo checks failed, nothing changed:\n  %s", strings.Join(res.Errors, "\n  "))
	}

	current := filepath.Join(d.State, "current", "nginx")
	first := false
	if _, err := os.Stat(current); err != nil {
		if first = true; !d.fresh() && !exists(d.ng(adoptOK)) {
			return fmt.Errorf("this nginx already has sites that carbon did not put there. The first deploy moves them to %s and uses only this repo.\nIf that is right: sudo touch %s, then deploy again. Nothing changed", d.State, d.ng(adoptOK))
		}
		d.log("first deploy: taking over %s", d.Nginx)
	} else if edits, err := diffManaged(current, d.Nginx); err != nil {
		return err
	} else if len(edits) > 0 {
		if !exists(d.ng(discardEdit)) {
			return fmt.Errorf("these files in %s were changed by hand since the last deploy:\n  %s\nMove the change into the repo, or discard it: sudo touch %s, then deploy again. Nothing changed",
				d.Nginx, strings.Join(edits, "\n  "), d.ng(discardEdit))
		}
		d.log("discarding hand edits: %s", strings.Join(edits, ", "))
	}

	stage := filepath.Join(d.State, "staging-"+id)
	defer os.RemoveAll(stage)
	if err := stageFiles(filepath.Join(root, "nginx"), stage); err != nil {
		return err
	}

	// certificates
	needs, err := sites.Certs(stage)
	if err != nil {
		return err
	}
	var held []string
	target, now := map[string]string{}, map[string]bool{}
	for entry, certs := range needs {
		missing := d.missing(certs)
		if len(missing) == 0 {
			continue
		}
		if !first && exists(d.ng("sites-enabled", entry)) {
			for _, c := range missing {
				now[c] = true
			}
			continue
		}
		link := filepath.Join(stage, "sites-enabled", entry)
		if target[entry], err = os.Readlink(link); err != nil {
			return err
		}
		if err := os.Remove(link); err != nil {
			return err
		}
		held = append(held, entry)
	}
	sort.Strings(held)
	if len(now) > 0 {
		names := sites.Keys(now)
		d.log("getting certificates for live sites: %s", strings.Join(names, ", "))
		err := d.Issue(d, cfg.Server.Email, names)
		if left := d.missing(names); len(left) > 0 {
			return fmt.Errorf("a site that is live now needs a certificate for %s and it could not be issued (%v). Nothing changed", strings.Join(left, ", "), err)
		}
	}
	if len(held) > 0 {
		d.log("new sites waiting for a certificate: %s", strings.Join(held, ", "))
	}

	// backup, then replace; a closed terminal or Ctrl-C must not stop it halfway
	backup := filepath.Join(d.State, "backups", "before-"+id+".tgz")
	if out, err := d.Run("tar", "czf", backup, "-C", filepath.Dir(d.Nginx), filepath.Base(d.Nginx)); err != nil {
		return fmt.Errorf("backup failed, nothing changed: %s", out)
	}
	d.log("backup: %s", backup)
	before, err := d.smoke(stage)
	if err != nil {
		return err
	}
	signal.Ignore(syscall.SIGINT, syscall.SIGHUP)
	err = d.apply(stage, first, before)
	signal.Reset(syscall.SIGINT, syscall.SIGHUP)
	if err != nil {
		return d.restore(backup, err)
	}

	off := d.turnOn(held, needs, target, cfg.Server.Email)
	if err := d.record(id); err != nil {
		return err
	}
	d.reportUnused()
	if len(off) > 0 {
		return fmt.Errorf("everything else is live, but these new sites are still off:\n  %s\nFix the reason and deploy again", strings.Join(off, "\n  "))
	}
	d.log("deploy %s done", id)
	return nil
}

// fresh reports whether this is an untouched Ubuntu nginx, with only its default site.
func (d *Deployer) fresh() bool {
	for _, p := range oldLayout {
		if exists(d.ng(p)) {
			return false
		}
	}
	if fi, err := os.Lstat(d.ng("nginx.conf")); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	for _, dir := range []string{"conf.d", "sites-enabled"} {
		list, _ := os.ReadDir(d.ng(dir))
		for _, e := range list {
			if e.Name() != "default" {
				return false
			}
		}
	}
	return true
}

func (d *Deployer) missing(names []string) []string {
	var out []string
	for _, n := range names {
		if !exists(filepath.Join(d.Live, n, "fullchain.pem")) {
			out = append(out, n)
		}
	}
	return out
}

// apply installs the staged files. Any error means: put the backup back.
func (d *Deployer) apply(stage string, first bool, before map[string]probed) error {
	if first {
		old := filepath.Join(d.State, "pre-cicd-"+time.Now().Format("20060102-150405"))
		if err := os.MkdirAll(old, 0o755); err != nil {
			return err
		}
		for _, p := range append(append([]string{}, oldLayout...), managedDirs...) {
			if exists(d.ng(p)) {
				if err := move(d.ng(p), filepath.Join(old, p)); err != nil {
					return err
				}
			}
		}
		d.log("previous config moved to %s", old)
	}
	for _, p := range append([]string{"nginx.conf"}, managedDirs...) {
		next := d.ng(".carbon-new-" + p)
		if err := os.RemoveAll(next); err != nil {
			return err
		}
		if err := copyTree(filepath.Join(stage, p), next); err != nil {
			return err
		}
		if err := os.RemoveAll(d.ng(p)); err != nil {
			return err
		}
		if err := os.Rename(next, d.ng(p)); err != nil {
			return err
		}
	}
	if out, err := d.Run("nginx", "-t"); err != nil {
		return fmt.Errorf("nginx refuses the new config:\n%s", indent(out))
	}
	if err := d.reload(); err != nil {
		return err
	}
	d.log("nginx reloaded")
	after, err := d.smoke(d.Nginx)
	if err != nil {
		return err
	}
	var worse []string
	for _, n := range names(after) {
		a, b := after[n], before[n]
		fmt.Fprintf(d.Out, "    %s\n", a)
		if a.failed() && b.worked() || a.state == "FAIL" && b.state == "DOWN" {
			worse = append(worse, fmt.Sprintf("%s (before: %s)", a, b.state))
		}
	}
	if len(worse) > 0 {
		return fmt.Errorf("sites that answered before fail now:\n  %s", strings.Join(worse, "\n  "))
	}
	return nil
}

func (d *Deployer) reload() error {
	if out, err := d.Run("systemctl", "reload", "nginx"); err != nil {
		return fmt.Errorf("reloading nginx failed: %s", out)
	}
	time.Sleep(d.Settle)
	return nil
}

// restore puts the backup back and returns why.
func (d *Deployer) restore(backup string, why error) error {
	d.log("PUTTING THE PREVIOUS CONFIG BACK")
	failed := d.Nginx + ".failed"
	fail := func(err error) error {
		return fmt.Errorf("%w\nPUTTING THE BACKUP BACK FAILED TOO (%v). nginx keeps running its old config until a reload. Restore by hand from %s", why, err, backup)
	}
	if err := os.RemoveAll(failed); err != nil {
		return fail(err)
	}
	if err := os.Rename(d.Nginx, failed); err != nil {
		return fail(err)
	}
	if out, err := d.Run("tar", "xzf", backup, "-C", filepath.Dir(d.Nginx)); err != nil {
		return fail(errors.New(out))
	}
	if out, err := d.Run("nginx", "-t"); err != nil {
		return fail(errors.New(out))
	}
	if err := d.reload(); err != nil {
		return fail(err)
	}
	return fmt.Errorf("%w\nThe previous config is back and running. The failed one is in %s", why, failed)
}

// turnOn gets the certificates of the held sites and enables each one that has them.
// It returns the sites that stay off, with the reason.
func (d *Deployer) turnOn(held []string, needs map[string][]string, target map[string]string, email string) []string {
	if len(held) == 0 {
		return nil
	}
	want := map[string]bool{}
	for _, e := range held {
		for _, c := range d.missing(needs[e]) {
			want[c] = true
		}
	}
	if len(want) > 0 {
		if err := d.Issue(d, email, sites.Keys(want)); err != nil {
			d.log("%v", err) // the others go on; each site is checked below
		}
	}
	var off []string
	for _, e := range held {
		if left := d.missing(needs[e]); len(left) > 0 {
			off = append(off, e+": no certificate for "+strings.Join(left, ", ")+" (reason above, usually DNS)")
			continue
		}
		link := d.ng("sites-enabled", e)
		if err := os.Symlink(target[e], link); err != nil {
			off = append(off, e+": "+err.Error())
			continue
		}
		if out, err := d.Run("nginx", "-t"); err != nil {
			os.Remove(link)
			off = append(off, e+": nginx refuses it:\n"+indent(out))
			continue
		}
		d.log("on: %s", strings.TrimSuffix(e, ".conf"))
	}
	if err := d.reload(); err != nil {
		return append(off, err.Error())
	}
	if after, err := d.smoke(d.Nginx); err == nil {
		for _, e := range held {
			if p, ok := after[strings.TrimSuffix(e, ".conf")]; ok {
				fmt.Fprintf(d.Out, "    new: %s\n", p)
			}
		}
	}
	return off
}

// record keeps what is live now, so the next deploy can see hand edits.
func (d *Deployer) record(id string) error {
	rel := filepath.Join(d.State, "releases", id)
	if err := os.RemoveAll(rel); err != nil {
		return err
	}
	if err := stageFiles(d.Nginx, filepath.Join(rel, "nginx")); err != nil {
		return err
	}
	cur, tmp := filepath.Join(d.State, "current"), filepath.Join(d.State, ".current-new")
	os.Remove(tmp)
	if err := os.Symlink(rel, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, cur); err != nil {
		return err
	}
	os.Remove(d.ng(adoptOK))
	os.Remove(d.ng(discardEdit))
	prune(filepath.Join(d.State, "releases"))
	prune(filepath.Join(d.State, "backups"))

	if err := os.MkdirAll(filepath.Dir(d.Hook), 0o755); err != nil {
		return err
	}
	hook := "#!/bin/sh\n# installed by carbon deploy: reload nginx after a renewal, never during a deploy\n" +
		"exec flock -w 900 " + d.Lock + " sh -c \"nginx -t -q && systemctl reload nginx\"\n"
	if err := os.WriteFile(d.Hook, []byte(hook), 0o755); err != nil {
		return err
	}
	return os.Chmod(d.Hook, 0o755)
}

func (d *Deployer) reportUnused() {
	out, err := d.Run("certbot", "certificates")
	if err != nil {
		return
	}
	used := map[string]bool{}
	needs, _ := sites.Certs(d.Nginx)
	for _, certs := range needs {
		for _, c := range certs {
			used[c] = true
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if n, ok := strings.CutPrefix(strings.TrimSpace(l), "Certificate Name: "); ok && !used[n] {
			d.log("no enabled site uses the certificate %s. Delete it with: sudo certbot delete --cert-name %s", n, n)
		}
	}
}

func (d *Deployer) lock(wait time.Duration) (func(), error) {
	f, err := os.OpenFile(d.Lock, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; time.Sleep(time.Second) {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { f.Close() }, nil
		}
		if time.Now().After(end) {
			f.Close()
			return nil, errors.New("another deploy or certificate renewal is still running")
		}
	}
}

func run(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	b, err := c.CombinedOutput()
	out := strings.TrimSpace(string(b))
	if out == "" && err != nil {
		out = err.Error()
	}
	return out, err
}

func indent(s string) string { return "    " + strings.ReplaceAll(s, "\n", "\n    ") }
