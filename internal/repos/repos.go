// Package repos reads repos.csv: one line per app repo on the server.
//
//	repo,branch,app_dir,pm2_apps,static_src,static_target
//	divyesh-devstree/bucket-backend,development,/home/ubuntu/project/backend/bucket-backend,bucket-backend:8888,,
//	https://git.devstree.in/team/e-47-punch-in.git,main,/home/ubuntu/project/backend/e-47-punch-in,,,
//
// repo is owner/name for GitHub, or a full https URL for any other host (GitLab).
// The same file drives `carbon clone` (server) and `carbon aws setup` (CloudShell).
package repos

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
)

// Columns, in order. Only the first three are required on each line.
var Columns = []string{"repo", "branch", "app_dir", "pm2_apps", "static_src", "static_target"}

type Repo struct {
	Line         int
	Repo         string // as written in the csv
	Branch       string
	AppDir       string
	PM2Apps      []string
	StaticSrc    string
	StaticTarget string

	Host  string // github.com, git.devstree.in, ...
	Owner string // GitHub owner, empty for other hosts
	Name  string // last path part without .git: the deployment group name
}

// GitHub reports whether the repo lives on github.com.
func (r Repo) GitHub() bool { return r.Host == "github.com" }

// HTTPSURL is the clone URL without any credential in it.
func (r Repo) HTTPSURL() string {
	if r.GitHub() {
		return "https://github.com/" + r.Owner + "/" + r.Name + ".git"
	}
	return r.Repo
}

// SSHURL is the clone URL for SSH keys (git@host:path.git).
func (r Repo) SSHURL() string {
	if r.GitHub() {
		return "git@github.com:" + r.Owner + "/" + r.Name + ".git"
	}
	u, _ := url.Parse(r.Repo)
	p := strings.TrimPrefix(u.Path, "/")
	if !strings.HasSuffix(p, ".git") {
		p += ".git"
	}
	return "git@" + u.Hostname() + ":" + p
}

var (
	ownerName = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(\.git)?$`)
	safeName  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Load reads and checks a repos.csv file. Every problem is reported at once.
func Load(file string) ([]Repo, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Parse(f)
}

func Parse(in io.Reader) ([]Repo, error) {
	r := csv.NewReader(in)
	r.Comment = '#'
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true

	var out []Repo
	var errs []string
	bad := func(line int, format string, a ...any) {
		errs = append(errs, fmt.Sprintf("line %d: %s", line, fmt.Sprintf(format, a...)))
	}
	seenName := map[string]int{}
	seenDir := map[string]int{}

	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		line, _ := r.FieldPos(0)
		if err != nil {
			return nil, fmt.Errorf("repos csv: %w", err)
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(strings.TrimPrefix(rec[i], "\ufeff")) // Excel BOM
			if rec[i] == "-" {
				rec[i] = ""
			}
		}
		if strings.Join(rec, "") == "" || strings.EqualFold(rec[0], "repo") {
			continue // blank line or header
		}
		if len(rec) > len(Columns) {
			bad(line, "%d columns, at most %d (%s)", len(rec), len(Columns), strings.Join(Columns, ","))
			continue
		}
		for len(rec) < len(Columns) {
			rec = append(rec, "")
		}
		rp := Repo{Line: line, Repo: rec[0], Branch: rec[1], AppDir: rec[2],
			PM2Apps: strings.Fields(rec[3]), StaticSrc: rec[4], StaticTarget: rec[5]}

		switch {
		case ownerName.MatchString(rp.Repo):
			m := ownerName.FindStringSubmatch(rp.Repo)
			rp.Host, rp.Owner, rp.Name = "github.com", m[1], m[2]
		case strings.HasPrefix(rp.Repo, "https://"):
			u, err := url.Parse(rp.Repo)
			if err != nil || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") == "" {
				bad(line, "repo %q: need owner/name or https://host/path/name.git, with no token in it", rp.Repo)
				continue
			}
			rp.Host = u.Hostname()
			rp.Name = strings.TrimSuffix(path.Base(u.Path), ".git")
			if rp.Host == "github.com" {
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) != 2 {
					bad(line, "repo %q: a GitHub URL must be https://github.com/owner/name", rp.Repo)
					continue
				}
				rp.Owner = parts[0]
			}
		default:
			bad(line, "repo %q: need owner/name (GitHub) or an https:// URL", rp.Repo)
			continue
		}
		if !safeName.MatchString(rp.Name) {
			bad(line, "repo name %q has unusual characters", rp.Name)
		}
		if rp.Branch == "" || strings.ContainsAny(rp.Branch, " \t*?[") {
			bad(line, "branch %q is empty or not a branch name", rp.Branch)
		}
		if !path.IsAbs(rp.AppDir) || path.Clean(rp.AppDir) != rp.AppDir || rp.AppDir == "/" {
			bad(line, "app_dir %q must be an absolute, clean path", rp.AppDir)
		}
		if (rp.StaticSrc == "") != (rp.StaticTarget == "") {
			bad(line, "set both static_src and static_target, or neither")
		}
		// deployment group names are repo names, so they must be unique
		if prev, ok := seenName[strings.ToLower(rp.Name)]; ok {
			bad(line, "repo name %q is already used on line %d", rp.Name, prev)
		}
		if prev, ok := seenDir[rp.AppDir]; ok {
			bad(line, "app_dir %s is already used on line %d", rp.AppDir, prev)
		}
		seenName[strings.ToLower(rp.Name)] = line
		seenDir[rp.AppDir] = line
		out = append(out, rp)
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("repos csv has %d problem(s):\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("repos csv has no repos")
	}
	return out, nil
}

// Filter keeps only the repos whose name is in names (all of them if names is empty).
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
			return nil, fmt.Errorf("no repo named %q in the csv", n)
		}
	}
	return out, nil
}
