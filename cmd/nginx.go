package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/repos"
	"github.com/tejus-devstree/carbon/internal/server"
	"github.com/tejus-devstree/carbon/internal/sites"
	"github.com/tejus-devstree/carbon/templates"
)

var siteTemplate = template.Must(template.New("site").Parse(templates.NginxSite))

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "nginx [carbon.toml]",
		Short: "Create the nginx config of every repo that has a domain (run in the server's repo)",
		Long: `Creates nginx/sites-available/<name>/<domain>.conf and its link in nginx/sites-enabled for
every repo in carbon.toml with a domain. Files that exist are never changed, so manual edits
are safe. To create one again, delete it first. Repos without a domain are left alone.

The config is for HTTPS from the start. Commit and push it: the deploy gets the certificate
before it turns the site on. The domain's DNS must point to the server by then.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runNginx(fileArg(args), cmd.OutOrStdout()) },
	})
}

func runNginx(file string, out io.Writer) error {
	cfg, err := repos.Load(file)
	if err != nil {
		return err
	}
	root := filepath.Join(filepath.Dir(file), "nginx")
	if _, err := os.Stat(filepath.Join(root, "nginx.conf")); err != nil {
		return fmt.Errorf("%s/nginx.conf not found: run this in the server's repo, next to its nginx folder", root)
	}
	created, domains := 0, 0
	for _, r := range cfg.Repos {
		if r.Domain == "" {
			continue
		}
		domains++
		// a domain has one file, whichever project folder it is in
		found, err := filepath.Glob(filepath.Join(root, "sites-available", "*", r.Domain+".conf"))
		if err != nil {
			return err
		}
		if len(found) > 0 {
			fmt.Fprintf(out, "exists   %s\n", found[0])
			blocks, err := sites.ParseFile(found[0])
			if err != nil {
				return err
			}
			if msg := server.Differs(blocks, r); msg != "" {
				fmt.Fprintf(out, "         WARNING: %s. Edit the file, or delete it and run this again\n", msg)
			}
			continue
		}
		folder := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(r.Name), "-"), "-")
		if folder == "" {
			return fmt.Errorf("%s: name has no letters or digits for a folder name", r.Label())
		}
		conf := filepath.Join(root, "sites-available", folder, r.Domain+".conf")
		link := filepath.Join(root, "sites-enabled", r.Domain+".conf")
		if _, err := os.Lstat(link); err == nil {
			return fmt.Errorf("%s exists without its file in sites-available: remove it first", link)
		}
		var b bytes.Buffer
		if err := siteTemplate.Execute(&b, r); err != nil {
			return err
		}
		for _, d := range []string{filepath.Dir(conf), filepath.Dir(link)} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		if err := os.WriteFile(conf, b.Bytes(), 0o644); err != nil {
			return err
		}
		if err := sites.WriteLink("../sites-available/"+folder+"/"+r.Domain+".conf", link); err != nil {
			return err
		}
		fmt.Fprintf(out, "created  %s\n", conf)
		created++
	}
	if domains == 0 {
		fmt.Fprintln(out, "no repo in carbon.toml has a domain: nothing to create")
	}
	if created > 0 {
		fmt.Fprintln(out, "\nNext: check the new files, point DNS at the server, then commit and push.")
	}
	return nil
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)
