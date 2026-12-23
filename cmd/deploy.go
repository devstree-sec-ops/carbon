package cmd

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/repos"
	"github.com/tejus-devstree/carbon/internal/server"
	"github.com/tejus-devstree/carbon/internal/sites"
)

func init() {
	rootCmd.AddCommand(&cobra.Command{
		Use:   "deploy [carbon.toml]",
		Short: "Put the server repo's nginx config live and get missing certificates (run on the server with sudo)",
		Long: `Applies the nginx folder next to carbon.toml to /etc/nginx on this server:

  1. checks the repo, and that nobody edited /etc/nginx by hand since the last deploy
  2. backs up /etc/nginx, installs the files, tests and reloads nginx, and asks every site
  3. gets a Let's Encrypt certificate for each new site and turns it on

If nginx refuses the files, or a site that worked stops working, the backup is put back.
A new site without a certificate (usually DNS) stays off; the others go live.

The first deploy on a server that already has sites needs a marker file; it says which.`,
		Example: `  sudo carbon deploy`,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Geteuid() != 0 {
				return errors.New("run with sudo: sudo carbon deploy")
			}
			for _, c := range []string{"nginx", "certbot"} {
				if _, err := exec.LookPath(c); err != nil {
					return fmt.Errorf("%s is not installed: sudo carbon install nginx", c)
				}
			}
			root, cfg, err := serverRepoAt(fileArg(args))
			if err != nil {
				return err
			}
			id := os.Getenv("DEPLOYMENT_ID") // set by CodeDeploy
			if !regexp.MustCompile(`^[A-Za-z0-9-]+$`).MatchString(id) {
				id = "manual-" + time.Now().Format("20060102-150405")
			}
			return server.New(cmd.OutOrStdout()).Deploy(root, cfg, id)
		},
	})

	var docker, dns bool
	check := &cobra.Command{
		Use:   "check [carbon.toml]",
		Short: "Check a server repo: site files, links, certificates, carbon.toml (GitHub Actions runs this)",
		Example: `  carbon check
  carbon check --docker   # also a real nginx -t, in Docker
  carbon check --dns      # also warn about domains that don't point to [server] public_ip`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck(fileArg(args), docker, dns, cmd.OutOrStdout())
		},
	}
	check.Flags().BoolVar(&docker, "docker", false, "also run nginx -t in Docker")
	check.Flags().BoolVar(&dns, "dns", false, "also warn about domains whose DNS doesn't point to the server")
	rootCmd.AddCommand(check)

	rootCmd.AddCommand(&cobra.Command{
		Use:   "bundle <file.zip>",
		Short: "Pack carbon.toml and nginx/ for CodeDeploy (GitHub Actions runs this in the server's repo)",
		Args:  cobra.ExactArgs(1),
		RunE:  func(cmd *cobra.Command, args []string) error { return runBundle("carbon.toml", args[0]) },
	})
}

// serverRepoAt loads carbon.toml and returns the folder it is in.
func serverRepoAt(file string) (string, *repos.Config, error) {
	cfg, err := repos.Load(file)
	if err != nil {
		return "", nil, err
	}
	root, err := filepath.Abs(filepath.Dir(file))
	if err != nil {
		return "", nil, err
	}
	if !exists(filepath.Join(root, "nginx", "nginx.conf")) {
		return "", nil, fmt.Errorf("%s/nginx/nginx.conf not found: run this in the server's repo", root)
	}
	return root, cfg, nil
}

func runCheck(file string, docker, dns bool, out io.Writer) error {
	root, cfg, err := serverRepoAt(file)
	if err != nil {
		return err
	}
	res, err := server.Check(root, cfg)
	if err != nil {
		return err
	}
	warn, fail := "WARN   ", "ERROR  "
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		warn, fail = "::warning::", "::error::"
	}
	if dns && len(res.Errors) == 0 {
		w, err := dnsWarnings(root, cfg.Server.PublicIP)
		if err != nil {
			return err
		}
		res.Warnings = append(res.Warnings, w...)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(out, warn+w)
	}
	for _, e := range res.Errors {
		fmt.Fprintln(out, fail+e)
	}
	fmt.Fprintf(out, "%d enabled domains, %d errors, %d warnings\n", res.Domains, len(res.Errors), len(res.Warnings))
	if len(res.Errors) > 0 {
		return errors.New("the server repo has errors")
	}
	if docker {
		return dockerTest(root, out)
	}
	return nil
}

func dnsWarnings(root, ip string) ([]string, error) {
	if ip == "" {
		return []string{"no [server] public_ip in carbon.toml: DNS not checked"}, nil
	}
	list, err := sites.Domains(filepath.Join(root, "nginx"))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(list))
	done := make(chan struct{})
	for i, d := range list {
		go func() {
			defer func() { done <- struct{}{} }()
			got, err := server.LookupA(d.Name)
			if err != nil {
				out[i] = d.Name + ": " + err.Error()
			} else if len(got) != 1 || got[0] != ip {
				out[i] = fmt.Sprintf("%s: DNS says [%s], not %s. A new site stays off until its A record is right", d.Name, strings.Join(got, " "), ip)
			}
		}()
	}
	for range list {
		<-done
	}
	var w []string
	for _, s := range out {
		if s != "" {
			w = append(w, s)
		}
	}
	return w, nil
}

const nginxImage = "nginx:1.30-alpine"

// dockerTest runs nginx -t on the repo's config. The certificates exist only on the server,
// so a throwaway one is put at every path the config names.
func dockerTest(root string, out io.Writer) error {
	const script = `
rm -rf /etc/nginx/conf.d
cp -a /repo-nginx/. /etc/nginx/
for e in /etc/nginx/sites-enabled/*; do   # links kept as text files (git on Windows)
  [ -e "$e" ] || [ -L "$e" ] || continue
  [ -L "$e" ] || { t=$(cat "$e"); rm "$e"; ln -s "$t" "$e"; }
done
id www-data >/dev/null 2>&1 || adduser -D -H -G www-data www-data
mkdir -p /etc/nginx/modules-enabled /var/www/letsencrypt
paths=$(cat /etc/nginx/snippets/*.conf /etc/nginx/conf.d/*.conf /etc/nginx/sites-enabled/*.conf 2>/dev/null \
  | sed -nE "s/^[[:space:]]*ssl_certificate(_key)?[[:space:]]+([^;]*);.*/\2/p" | sort -u)
if [ -n "$paths" ]; then
  command -v openssl >/dev/null || apk add -q --no-cache openssl >/dev/null
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=check -keyout /tmp/key.pem -out /tmp/cert.pem 2>/dev/null
  for p in $paths; do
    mkdir -p "$(dirname "$p")"
    case "$p" in *privkey*|*.key) cp /tmp/key.pem "$p" ;; *) cp /tmp/cert.pem "$p" ;; esac
  done
fi
nginx -t`
	c := exec.Command("docker", "run", "--rm", "-v", filepath.Join(root, "nginx")+":/repo-nginx:ro", nginxImage, "sh", "-ec", script)
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return fmt.Errorf("nginx -t in Docker failed: %w", err)
	}
	return nil
}

// CodeDeploy starts a deploy by running a script from the bundle. Both files exist only there.
const (
	bundleAppspec = `version: 0.0
os: linux
hooks:
  AfterInstall:
    - location: carbon-deploy.sh
      timeout: 1500
      runas: root
`
	bundleHook = `#!/bin/bash
# made by carbon bundle
export PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
command -v carbon >/dev/null || { echo "carbon is not installed on this server"; exit 1; }
cd "$(dirname "$0")" && exec carbon deploy
`
)

func runBundle(file, zipFile string) (err error) {
	root, _, err := serverRepoAt(file)
	if err != nil {
		return err
	}
	f, err := os.Create(zipFile)
	if err != nil {
		return err
	}
	z := zip.NewWriter(f)
	defer func() {
		if e := errors.Join(z.Close(), f.Close()); err == nil {
			err = e
		}
	}()
	add := func(name string, mode fs.FileMode, body []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}
	if err := errors.Join(add("appspec.yml", 0o644, []byte(bundleAppspec)), add("carbon-deploy.sh", 0o755, []byte(bundleHook))); err != nil {
		return err
	}
	paths := []string{"carbon.toml"}
	if legacy := filepath.Join("ci", "legacy-domains.txt"); exists(filepath.Join(root, legacy)) {
		paths = append(paths, legacy)
	}
	err = filepath.WalkDir(filepath.Join(root, "nginx"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			paths = append(paths, rel)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, rel := range paths {
		p := filepath.Join(root, rel)
		// links travel as text files with their target; carbon deploy makes them links again
		body, err := os.ReadFile(p)
		if t, e := os.Readlink(p); e == nil {
			body, err = []byte(filepath.ToSlash(t)), nil
		}
		if err != nil {
			return err
		}
		if err := add(filepath.ToSlash(rel), 0o644, body); err != nil {
			return err
		}
	}
	return nil
}
