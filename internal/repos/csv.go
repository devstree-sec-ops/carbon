package repos

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// CSVToTOML converts the old codedeploy-setup repos.csv
// (repo,branch,app_dir,pm2_apps,static_src,static_target) into repos.toml text.
// The result is checked like any repos.toml before it is returned.
func CSVToTOML(in io.Reader, server Server) (string, error) {
	r := csv.NewReader(in)
	r.Comment = '#'
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true

	var f file
	f.Server = server
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("csv: %w", err)
		}
		line, _ := r.FieldPos(0)
		for i := range rec {
			rec[i] = strings.TrimSpace(strings.TrimPrefix(rec[i], "\ufeff"))
			if rec[i] == "-" {
				rec[i] = ""
			}
		}
		if strings.Join(rec, "") == "" || strings.EqualFold(rec[0], "repo") {
			continue
		}
		if len(rec) > 6 {
			return "", fmt.Errorf("csv line %d: %d columns, at most 6", line, len(rec))
		}
		for len(rec) < 6 {
			rec = append(rec, "")
		}
		f.Repos = append(f.Repos, entry{Repo: rec[0], Branch: rec[1], Path: rec[2],
			PM2Apps: strings.Fields(rec[3]), StaticSrc: rec[4], StaticTarget: rec[5]})
	}
	if len(f.Repos) == 0 {
		return "", fmt.Errorf("the csv has no repo lines")
	}
	out := render(f)
	if _, err := Parse("converted csv", []byte(out)); err != nil {
		return "", fmt.Errorf("%w\n(repo #N is the Nth repo line of the csv)", err)
	}
	return out, nil
}

func render(f file) string {
	q := strconv.Quote
	var b strings.Builder
	b.WriteString("# Repos on this server. Read by: carbon clone (server), carbon aws setup (CloudShell).\n")
	b.WriteString("# Every field is explained in repos.toml.example.\n\n[server]\n")
	fmt.Fprintf(&b, "name           = %s\nuser           = %s\ncodedeploy_app = %s\n",
		q(f.Server.Name), q(f.Server.User), q(f.Server.CodeDeployApp))
	for _, e := range f.Repos {
		b.WriteString("\n[[repo]]\n")
		fmt.Fprintf(&b, "repo   = %s\nbranch = %s\npath   = %s\n", q(e.Repo), q(e.Branch), q(e.Path))
		if len(e.PM2Apps) > 0 {
			var apps []string
			for _, a := range e.PM2Apps {
				apps = append(apps, q(a))
			}
			fmt.Fprintf(&b, "pm2_apps = [%s]\n", strings.Join(apps, ", "))
			// a single "name:port" pm2 app gives the port
			if len(e.PM2Apps) == 1 {
				if _, p, ok := strings.Cut(e.PM2Apps[0], ":"); ok {
					if n, err := strconv.Atoi(p); err == nil {
						fmt.Fprintf(&b, "port   = %d\n", n)
					}
				}
			}
		}
		if e.StaticSrc != "" {
			fmt.Fprintf(&b, "type   = \"static\"\nstatic_src    = %s\nstatic_target = %s\n", q(e.StaticSrc), q(e.StaticTarget))
		}
	}
	return b.String()
}
