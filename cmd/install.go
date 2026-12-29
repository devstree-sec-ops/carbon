package cmd

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/scripts"
)

// Software carbon can install, and the script for each (in scripts/).
var installables = []struct{ name, script, about string }{
	{"git", "install-git.sh", "git, needed by carbon clone (Ubuntu and Amazon Linux)"},
	{"node", "install-node.sh", "nvm, Node.js (previous LTS), PM2 and pnpm, for the user who runs sudo"},
	{"docker", "install-docker.sh", "Docker with compose; the user who runs sudo may use it (group docker)"},
	{"nginx", "install-nginx.sh", "nginx and certbot (Ubuntu only); config comes from the nginx repo"},
	{"postgres", "install-postgres.sh", "PostgreSQL, localhost only (Ubuntu only)"},
}

// Where the latest scripts live. Override with --scripts-repo or at build time.
var scriptsRepo = "tejus-devstree/carbon"

type installOpts struct {
	source, ref, repo, pgVersion, nodeVersion string
	dryRun                                    bool
}

func init() {
	o := &installOpts{}
	var names []string
	for _, i := range installables {
		names = append(names, fmt.Sprintf("  %-9s %s", i.name, i.about))
	}
	c := &cobra.Command{
		Use:   "install <software>... | all",
		Short: "Install git, Node.js, PM2, pnpm, Docker, nginx and PostgreSQL with the latest scripts from GitHub (run on the server with sudo)",
		Long: "Installs server software with the scripts in the carbon repo's scripts/ folder.\n" +
			"By default the latest version is downloaded from the default branch on GitHub (--ref), so a fixed\n" +
			"script takes effect without a new carbon release. The commit and checksum are printed first.\n\n" +
			"Software:\n" + strings.Join(names, "\n") + "\n\n" +
			"Private repo: set GITHUB_TOKEN (read access) or use --source embedded.",
		Example: `  sudo carbon install all
  sudo carbon install node --node-version lts   # the latest LTS
  sudo carbon install postgres --pg-version 18
  carbon install nginx --dry-run              # print the script, run nothing
  sudo carbon install nginx --source embedded # the copy inside this carbon binary`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runInstall(o, args) },
	}
	c.Flags().StringVar(&o.source, "source", "github", "github (latest scripts) or embedded (the copy in this binary)")
	c.Flags().StringVar(&o.ref, "ref", "HEAD", "branch, tag or commit to take the scripts from (HEAD: the default branch)")
	c.Flags().StringVar(&o.repo, "scripts-repo", scriptsRepo, "GitHub repo (owner/name) that holds scripts/")
	c.Flags().StringVar(&o.pgVersion, "pg-version", "18", "PostgreSQL major version")
	c.Flags().StringVar(&o.nodeVersion, "node-version", "previous-lts", "previous-lts, lts (latest) or a version like 24")
	c.Flags().BoolVar(&o.dryRun, "dry-run", false, "print the scripts instead of running them")
	rootCmd.AddCommand(c)
}

func runInstall(o *installOpts, args []string) error {
	if o.source != "github" && o.source != "embedded" {
		return errors.New("--source must be github or embedded")
	}
	if !regexp.MustCompile(`^[0-9]+$`).MatchString(o.pgVersion) {
		return errors.New("--pg-version must be a number like 18")
	}
	if !regexp.MustCompile(`^(previous-lts|lts|[0-9]+(\.[0-9]+){0,2})$`).MatchString(o.nodeVersion) {
		return errors.New("--node-version must be previous-lts, lts or a version like 24")
	}
	var picked []string
	for _, a := range args {
		found := false
		for _, i := range installables {
			if a == "all" || a == i.name {
				picked = append(picked, i.script)
				found = true
			}
		}
		if !found {
			return fmt.Errorf("unknown software %q (see carbon install --help)", a)
		}
	}
	if !o.dryRun && os.Geteuid() != 0 {
		return errors.New("run with sudo: installing packages needs root")
	}

	ref := "embedded in carbon " + version
	if o.source == "github" {
		sha, err := githubCommit(o.repo, o.ref)
		if err != nil {
			return fmt.Errorf("finding %s@%s on GitHub: %w\n(private repo: set GITHUB_TOKEN; offline: --source embedded)", o.repo, o.ref, err)
		}
		ref = fmt.Sprintf("github.com/%s @ %s (%s)", o.repo, sha[:12], o.ref)
		o.ref = sha // every script comes from this one commit
	}

	done := map[string]bool{}
	for _, s := range picked {
		if done[s] {
			continue
		}
		done[s] = true
		body, err := loadScript(o, s)
		if err != nil {
			return err
		}
		fmt.Printf("\n### %s  from %s  sha256 %x\n", s, ref, sha256.Sum256(body))
		if o.dryRun {
			fmt.Println(string(body))
			continue
		}
		if err := runScript(s, body, "PG_VERSION="+o.pgVersion, "CARBON_NODE_VERSION="+o.nodeVersion); err != nil {
			return fmt.Errorf("%s failed: %w", s, err)
		}
	}
	return nil
}

func loadScript(o *installOpts, name string) ([]byte, error) {
	if o.source == "embedded" {
		return scripts.FS.ReadFile(name)
	}
	url := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/scripts/%s", o.repo, o.ref, name)
	b, err := httpGet(url, "")
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", name, err)
	}
	if !strings.HasPrefix(string(b), "#!") {
		return nil, fmt.Errorf("downloading %s: not a script (got %.40q)", name, b)
	}
	return b, nil
}

// githubCommit resolves a branch, tag or commit to its full commit id.
func githubCommit(repo, ref string) (string, error) {
	b, err := httpGet(fmt.Sprintf("https://api.github.com/repos/%s/commits/%s", repo, ref), "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(b))
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha) {
		return "", fmt.Errorf("unexpected answer %.60q", sha)
	}
	return sha, nil
}

func httpGet(url, accept string) ([]byte, error) {
	return httpGetMax(url, accept, 1<<20, 30*time.Second)
}

// httpGetMax downloads at most max bytes; a longer answer is an error, never cut short.
func httpGetMax(url, accept string, max int64, timeout time.Duration) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	res, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s (404 also means a private repo without GITHUB_TOKEN)", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err == nil && int64(len(b)) > max {
		return nil, fmt.Errorf("answer is larger than %d bytes", max)
	}
	return b, err
}

// runScript writes the script to a private temp file and runs it with bash.
func runScript(name string, body []byte, env ...string) error {
	f, err := os.CreateTemp("", "carbon-"+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(body); err != nil {
		return err
	}
	f.Close()
	c := exec.Command("bash", f.Name())
	c.Stdin, c.Stdout, c.Stderr = nil, os.Stdout, os.Stderr
	c.Env = append(os.Environ(), env...)
	return c.Run()
}
