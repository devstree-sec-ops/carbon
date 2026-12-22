// Package repos reads repos.toml: the server and the app repos on it.
//
//	[server]
//	name           = "devstree-development-001"
//	user           = "ubuntu"
//	codedeploy_app = "devstree-dev"
//
//	[defaults]
//	branch = "development"
//
//	[[repo]]
//	repo = "divyesh-devstree/bucket-backend"
//	path = "/home/ubuntu/project/backend/bucket-backend"
//	type = "node-pm2"
//	port = 8888
//
// The same file drives carbon clone (server) and carbon aws setup (CloudShell).
package repos

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// Types of app; each will have its own deploy template.
var Types = []string{"node-pm2", "nextjs-pm2", "static", "docker"}

type Server struct {
	Name          string `toml:"name"`
	User          string `toml:"user"`           // owns the clones; clone refuses any other user
	CodeDeployApp string `toml:"codedeploy_app"` // CodeDeploy application of this server
}

type Defaults struct {
	Branch      string `toml:"branch"`
	Auth        string `toml:"auth"`
	Type        string `toml:"type"`
	NodeVersion string `toml:"node_version"`
}

// entry is one [[repo]] table as written in the file.
type entry struct {
	Repo         string   `toml:"repo"`
	Name         string   `toml:"name"`
	Branch       string   `toml:"branch"`
	Path         string   `toml:"path"`
	Type         string   `toml:"type"`
	Port         int      `toml:"port"`
	NodeVersion  string   `toml:"node_version"`
	Auth         string   `toml:"auth"`
	Deploy       *bool    `toml:"deploy"`
	Archived     bool     `toml:"archived"`
	Owner        string   `toml:"owner"`
	PM2Apps      []string `toml:"pm2_apps"`
	StaticSrc    string   `toml:"static_src"`
	StaticTarget string   `toml:"static_target"`
}

type file struct {
	Server   Server   `toml:"server"`
	Defaults Defaults `toml:"defaults"`
	Repos    []entry  `toml:"repo"`
}

// Repo is one app repo, with defaults applied.
type Repo struct {
	Index        int    // 1-based position in the file, for messages
	Repo         string // as written: owner/name or https URL
	Name         string // deployment group and role name; default: the repo's name
	Branch       string
	Path         string // clone location on the server
	Type         string
	Port         int
	NodeVersion  string
	Auth         string // token or ssh
	Deploy       bool   // false: clone only, no CodeDeploy group or role
	Owner        string // person to ask about the app
	PM2Apps      []string
	StaticSrc    string
	StaticTarget string

	Host     string // github.com, git.devstree.in, ...
	GHOwner  string // GitHub owner; empty for other hosts
	RepoName string // last part of the repo path, without .git
}

// Config is a loaded repos.toml. Archived repos are left out of Repos.
type Config struct {
	Server   Server
	Repos    []Repo
	Archived int
}

func (r Repo) GitHub() bool { return r.Host == "github.com" }

// Label names the repo in messages.
func (r Repo) Label() string { return fmt.Sprintf("repo #%d (%s)", r.Index, r.Name) }

// HTTPSURL is the clone URL, with no credential in it.
func (r Repo) HTTPSURL() string {
	if r.GitHub() {
		return "https://github.com/" + r.GHOwner + "/" + r.RepoName + ".git"
	}
	return r.Repo
}

// SSHURL is the clone URL for SSH keys.
func (r Repo) SSHURL() string {
	if r.GitHub() {
		return "git@github.com:" + r.GHOwner + "/" + r.RepoName + ".git"
	}
	u, _ := url.Parse(r.Repo)
	p := strings.TrimPrefix(u.Path, "/")
	if !strings.HasSuffix(p, ".git") {
		p += ".git"
	}
	return "git@" + u.Hostname() + ":" + p
}

// CloneURL is the URL for the repo's auth method.
func (r Repo) CloneURL() string {
	if r.Auth == "ssh" {
		return r.SSHURL()
	}
	return r.HTTPSURL()
}

var (
	ownerName  = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(\.git)?$`)
	safeName   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	nodeVer    = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	serverUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
)

// Load reads and checks a repos.toml file. Unknown fields are errors, so a typo never
// passes silently, and every problem is listed at once.
func Load(name string) (*Config, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return Parse(name, b)
}

// Parse reads repos.toml content; name is only used in messages.
func Parse(name string, b []byte) (*Config, error) {
	var f file
	d := toml.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		var sm *toml.StrictMissingError
		if errors.As(err, &sm) {
			return nil, fmt.Errorf("%s: unknown field (typo?):\n%s", name, sm.String())
		}
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return nil, fmt.Errorf("%s:%d:%d: %s", name, row, col, de.Error())
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	c, err := build(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return c, nil
}

func oneOf(v string, list ...string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

func build(f file) (*Config, error) {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	if f.Server.User != "" && !serverUser.MatchString(f.Server.User) {
		bad("[server] user %q is not a Linux user name", f.Server.User)
	}
	if f.Server.CodeDeployApp != "" && !safeName.MatchString(f.Server.CodeDeployApp) {
		bad("[server] codedeploy_app %q has unusual characters", f.Server.CodeDeployApp)
	}
	def := f.Defaults
	if def.Auth != "" && !oneOf(def.Auth, "token", "ssh") {
		bad("[defaults] auth must be token or ssh")
	}
	if def.Type != "" && !oneOf(def.Type, Types...) {
		bad("[defaults] type must be one of %s", strings.Join(Types, ", "))
	}

	c := &Config{Server: f.Server}
	seenName, seenPath, seenPort := map[string]string{}, map[string]string{}, map[int]string{}
	for i, e := range f.Repos {
		pick := func(v, d string) string {
			if v != "" {
				return v
			}
			return d
		}
		r := Repo{Index: i + 1, Repo: strings.TrimSpace(e.Repo), Branch: pick(e.Branch, def.Branch),
			Path: e.Path, Type: pick(e.Type, def.Type), Port: e.Port,
			NodeVersion: pick(e.NodeVersion, def.NodeVersion), Auth: pick(pick(e.Auth, def.Auth), "token"),
			Deploy: e.Deploy == nil || *e.Deploy, Owner: e.Owner, PM2Apps: e.PM2Apps,
			StaticSrc: e.StaticSrc, StaticTarget: e.StaticTarget}
		where := fmt.Sprintf("repo #%d", r.Index)

		if err := r.parseRepo(); err != nil {
			bad("%s: %v", where, err)
			continue
		}
		r.Name = pick(e.Name, r.RepoName)
		where = r.Label()
		if e.Archived {
			c.Archived++
			continue // kept in the file for the record; every command skips it
		}
		if !safeName.MatchString(r.Name) {
			bad("%s: name %q may only use letters, digits, . _ -", where, r.Name)
		}
		if r.Branch == "" || strings.ContainsAny(r.Branch, " \t*?[~^:\\") {
			bad("%s: branch %q is empty or not a branch name (set it here or in [defaults])", where, r.Branch)
		}
		if !path.IsAbs(r.Path) || path.Clean(r.Path) != r.Path || r.Path == "/" {
			bad("%s: path %q must be an absolute, clean path", where, r.Path)
		}
		if r.Type != "" && !oneOf(r.Type, Types...) {
			bad("%s: type %q must be one of %s", where, r.Type, strings.Join(Types, ", "))
		}
		if r.Port != 0 && (r.Port < 1 || r.Port > 65535) {
			bad("%s: port %d is out of range", where, r.Port)
		}
		if r.NodeVersion != "" && !nodeVer.MatchString(r.NodeVersion) {
			bad("%s: node_version %q must look like 22 or 22.11.0", where, r.NodeVersion)
		}
		if !oneOf(r.Auth, "token", "ssh") {
			bad("%s: auth must be token or ssh", where)
		}
		if (r.StaticSrc == "") != (r.StaticTarget == "") {
			bad("%s: set both static_src and static_target, or neither", where)
		}
		// names become deployment group and role names, so they must be unique
		if prev, ok := seenName[strings.ToLower(r.Name)]; ok {
			bad("%s: name %q is already used by %s (set name = \"...\" on one of them)", where, r.Name, prev)
		}
		if prev, ok := seenPath[r.Path]; ok {
			bad("%s: path %s is already used by %s", where, r.Path, prev)
		}
		if prev, ok := seenPort[r.Port]; ok && r.Port != 0 {
			bad("%s: port %d is already used by %s", where, r.Port, prev)
		}
		seenName[strings.ToLower(r.Name)], seenPath[r.Path] = where, where
		if r.Port != 0 {
			seenPort[r.Port] = where
		}
		c.Repos = append(c.Repos, r)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%d problem(s):\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
	if len(c.Repos) == 0 {
		return nil, errors.New("no repos (add [[repo]] tables)")
	}
	return c, nil
}

// parseRepo fills Host, GHOwner and RepoName from Repo.
func (r *Repo) parseRepo() error {
	switch {
	case ownerName.MatchString(r.Repo):
		m := ownerName.FindStringSubmatch(r.Repo)
		r.Host, r.GHOwner, r.RepoName = "github.com", m[1], m[2]
	case strings.HasPrefix(r.Repo, "https://"):
		u, err := url.Parse(r.Repo)
		if err != nil || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") == "" {
			return fmt.Errorf("repo %q: need owner/name or https://host/path/name.git, with no token in it", r.Repo)
		}
		r.Host = u.Hostname()
		r.RepoName = strings.TrimSuffix(path.Base(u.Path), ".git")
		if r.Host == "github.com" {
			parts := strings.Split(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
			if len(parts) != 2 {
				return fmt.Errorf("repo %q: a GitHub URL must be https://github.com/owner/name", r.Repo)
			}
			r.GHOwner = parts[0]
		}
	default:
		return fmt.Errorf("repo %q: need owner/name (GitHub) or an https:// URL", r.Repo)
	}
	if !safeName.MatchString(r.RepoName) {
		return fmt.Errorf("repo name %q has unusual characters", r.RepoName)
	}
	return nil
}

// Filter keeps the repos named in names (all of them if names is empty).
func Filter(all []Repo, names []string) ([]Repo, error) {
	if len(names) == 0 {
		return all, nil
	}
	var out []Repo
	for _, n := range names {
		found := false
		for _, r := range all {
			if strings.EqualFold(r.Name, n) {
				out = append(out, r)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("no repo named %q (archived repos are skipped)", n)
		}
	}
	return out, nil
}
