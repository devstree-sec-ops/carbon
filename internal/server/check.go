// Package server checks a server repo and deploys its nginx config.
package server

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tejus-devstree/carbon/internal/repos"
	"github.com/tejus-devstree/carbon/internal/sites"
)

// Result of a check. Errors block a deploy, warnings don't.
type Result struct {
	Errors, Warnings []string
	Domains          int
}

func (r *Result) err(where, format string, a ...any) {
	r.Errors = append(r.Errors, where+": "+fmt.Sprintf(format, a...))
}

var (
	projectDir = regexp.MustCompile(`^[a-z0-9-]+$`)
	oldPath    = regexp.MustCompile(`/etc/nginx/(base|projects)/`)
	dev1Name   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?\.dev1\.devstree\.in$`)
	devstree   = regexp.MustCompile(`(^|\.)devstree\.in$`)
	localProxy = regexp.MustCompile(`^https?://(?:127\.0\.0\.1|localhost):([0-9]+)`)
)

// Check applies the rules of a server repo (the folder with carbon.toml and nginx/):
//
//   - sites-available holds <project>/<domain>.conf, named after the file's first server_name
//   - sites-enabled holds only links named <domain>.conf to those files; nginx loads only *.conf
//   - no domain is served by two enabled files
//   - every port-80 block keeps the Let's Encrypt path, or its certificate stops renewing
//   - every port-443 block has its own certificate, /etc/letsencrypt/live/<one of its names>/
//   - no root under /home: nginx can't read it, and a repo as web root publishes .env and .git
//   - every domain in carbon.toml has a site file
//   - only if ci/legacy-domains.txt exists: a devstree.in name is <app>.dev1.devstree.in or listed there
func Check(root string, cfg *repos.Config) (*Result, error) {
	res := &Result{}
	ng := filepath.Join(root, "nginx")
	av := filepath.Join(ng, "sites-available")
	rel := func(p string) string {
		if s, err := filepath.Rel(root, p); err == nil {
			return s
		}
		return p
	}
	legacy, err := legacyDomains(filepath.Join(root, "ci", "legacy-domains.txt"))
	if err != nil {
		return nil, err
	}

	files := map[string]string{} // file name -> path; a name can be enabled only once
	blocks := map[string][]sites.Block{}
	projects, err := os.ReadDir(av)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, p := range projects {
		dir := filepath.Join(av, p.Name())
		if !p.IsDir() || !projectDir.MatchString(p.Name()) {
			res.err(rel(dir), "sites-available holds only project folders named a-z, 0-9, -")
			continue
		}
		list, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range list {
			path := filepath.Join(dir, f.Name())
			if strings.HasSuffix(f.Name(), ".md") {
				continue
			}
			if !strings.HasSuffix(f.Name(), ".conf") || !f.Type().IsRegular() {
				res.err(rel(path), "only <domain>.conf files (and .md notes) belong in a project folder")
				continue
			}
			if other, ok := files[f.Name()]; ok {
				res.err(rel(path), "%s has the same file name; a domain belongs to one project", rel(other))
			} else {
				files[f.Name()] = path
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			blocks[path] = sites.Parse(string(b))
			if oldPath.MatchString(sites.StripComments(string(b))) {
				res.err(rel(path), "uses an old path (/etc/nginx/base or /etc/nginx/projects); use /etc/nginx/snippets/...")
			}
			checkSite(res, rel(path), f.Name(), blocks[path], legacy)
		}
	}
	checkConfig(res, cfg, files, blocks, rel)

	entries, err := sites.Enabled(ng)
	if err != nil {
		return nil, err
	}
	served, ports := map[string]string{}, map[string]map[string]bool{}
	for _, e := range entries {
		where := "nginx/sites-enabled/" + e.Name
		switch {
		case !strings.HasSuffix(e.Name, ".conf"):
			res.err(where, "nginx loads only *.conf here; name the link <domain>.conf")
			continue
		case e.Path == "":
			res.err(where, "must be a link to ../sites-available/<project>/<domain>.conf")
			continue
		case filepath.Dir(filepath.Dir(e.Path)) != filepath.Clean(av) || filepath.Base(e.Path) != e.Name:
			res.err(where, "must point to ../sites-available/<project>/%s", e.Name)
			continue
		}
		if _, err := os.Stat(e.Path); err != nil {
			res.err(where, "points to a missing file (%s)", rel(e.Path))
			continue
		}
		for _, b := range blocks[e.Path] {
			for _, n := range b.Names {
				if other, ok := served[n]; ok && other != e.Path {
					res.err(where, "%s is also served by %s", n, rel(other))
				} else {
					served[n] = e.Path
				}
			}
			for _, p := range b.Proxies {
				if m := localProxy.FindStringSubmatch(p); m != nil {
					if ports[m[1]] == nil {
						ports[m[1]] = map[string]bool{}
					}
					ports[m[1]][rel(e.Path)] = true
				}
			}
		}
	}
	for port, in := range ports {
		if len(in) > 1 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("port %s is used by %d enabled files: %s", port, len(in), strings.Join(sites.Keys(in), ", ")))
		}
	}
	sort.Strings(res.Warnings)
	res.Domains = len(served)
	return res, nil
}

func checkSite(res *Result, where, file string, blocks []sites.Block, legacy map[string]bool) {
	if len(blocks) == 0 {
		res.err(where, "no server { } block")
		return
	}
	if len(blocks[0].Names) > 0 {
		want := blocks[0].Names[0] + ".conf"
		if strings.HasPrefix(want, "*.") {
			want = "wildcard" + want[1:]
		}
		if file != want {
			res.err(where, "file must be named %s (after its first server_name)", want)
		}
	}
	for _, b := range blocks {
		if len(b.Names) == 0 {
			res.err(where, "a server block has no server_name")
			continue
		}
		own := map[string]bool{}
		for _, n := range b.Names {
			own[n] = true
			if legacy == nil {
				continue
			}
			if strings.HasSuffix(n, ".dev1.devstree.in") {
				if !dev1Name.MatchString(n) {
					res.err(where, "%s: dev1 names are one level only (<app>.dev1.devstree.in, letters, digits, -)", n)
				}
			} else if devstree.MatchString(n) && !legacy[n] {
				res.err(where, "%s: new devstree.in names must be <app>.dev1.devstree.in", n)
			}
		}
		if b.HTTP {
			ok := false
			for _, i := range b.Includes {
				ok = ok || strings.HasSuffix(i, "/snippets/acme-challenge.conf")
			}
			if !ok {
				res.err(where, "%s: the port-80 block must include /etc/nginx/snippets/acme-challenge.conf", b.Names[0])
			}
		}
		if b.HTTPS {
			if len(b.Certs) == 0 {
				res.err(where, "%s: listen 443 without a certificate", b.Names[0])
			}
			for _, c := range b.Certs {
				if m := sites.CertPath.FindStringSubmatch(c); m == nil || !own[m[1]] {
					res.err(where, "%s: must be /etc/letsencrypt/live/<one of this block's names>/fullchain.pem|privkey.pem", c)
				}
			}
		}
		for _, r := range b.Roots {
			if strings.HasPrefix(strings.Trim(r, `"'`), "/home") {
				res.err(where, "root %s: nginx cannot read /home; publish the build to /var/www/html/<folder>", r)
			}
		}
	}
}

// checkConfig compares carbon.toml with the site files.
func checkConfig(res *Result, cfg *repos.Config, files map[string]string, blocks map[string][]sites.Block, rel func(string) string) {
	for _, r := range cfg.Repos {
		if r.Domain == "" {
			continue
		}
		path, ok := files[r.Domain+".conf"]
		if !ok {
			res.err("carbon.toml", "%s has no site file: run carbon nginx and commit the result", r.Domain)
			continue
		}
		if msg := Differs(blocks[path], r); msg != "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %s (%s)", r.Domain, msg, rel(path)))
		}
	}
}

// Differs says how a site disagrees with carbon.toml about its port or folder, or "".
func Differs(blocks []sites.Block, r repos.Repo) string {
	what, want, have := "port", fmt.Sprint(r.Port), map[string]bool{}
	for _, b := range blocks {
		if r.Type == "static" {
			what, want = "static_target", r.StaticTarget
			for _, x := range b.Roots {
				have[strings.Trim(x, `"'`)] = true
			}
			continue
		}
		for _, x := range b.Proxies {
			if m := localProxy.FindStringSubmatch(x); m != nil {
				have[m[1]] = true
			}
		}
	}
	if len(have) == 0 || have[want] {
		return "" // the same, or built differently by hand
	}
	return fmt.Sprintf("carbon.toml says %s %s, the site file uses %s", what, want, strings.Join(sites.Keys(have), ", "))
}

func legacyDomains(file string) (map[string]bool, error) {
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out[l] = true
		}
	}
	return out, nil
}
