package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tejus-devstree/carbon/internal/repos"
)

type cloneOpts struct {
	check     bool
	auth      string
	only      []string
	allowRoot bool
}

func init() {
	o := &cloneOpts{}
	c := &cobra.Command{
		Use:   "clone <repos.csv>",
		Short: "Clone every repo in the csv into its app_dir (run on the server as ubuntu)",
		Long: `Clones every repo listed in repos.csv into its app_dir, on its branch.
Folders that already exist are skipped, so it is safe to run again after adding lines.

Authentication (--auth):
  token  (default) asks for a GitHub token and, if the csv has other hosts, a GitLab token.
         They are kept in memory only: never written to disk or to .git/config.
         Set GH_TOKEN / GL_TOKEN to skip the questions.
  ssh    uses the SSH keys of the current user (deploy keys or a personal key).`,
		Example: `  carbon clone repos.csv --check        # test access and branches, clone nothing
  carbon clone repos.csv
  carbon clone repos.csv --only bucket-backend --only nexa-admin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runClone(o, args[0]) },
	}
	c.Flags().BoolVar(&o.check, "check", false, "only test access and branch for each repo; clone nothing")
	c.Flags().StringVar(&o.auth, "auth", "token", "token or ssh")
	c.Flags().StringSliceVar(&o.only, "only", nil, "clone only these repo names (repeat or comma separate)")
	c.Flags().BoolVar(&o.allowRoot, "allow-root", false, "allow running as root (the clones would be owned by root)")
	rootCmd.AddCommand(c)
}

func runClone(o *cloneOpts, csvFile string) error {
	if o.auth != "token" && o.auth != "ssh" {
		return fmt.Errorf("--auth must be token or ssh")
	}
	if os.Geteuid() == 0 && !o.allowRoot && !o.check {
		return errors.New("run this as the app user (ubuntu), not root: root would own the clones")
	}
	all, err := repos.Load(csvFile)
	if err != nil {
		return err
	}
	list, err := repos.Filter(all, o.only)
	if err != nil {
		return err
	}

	g := &gitRunner{env: append(os.Environ(), "GIT_TERMINAL_PROMPT=0")}
	if o.auth == "ssh" {
		g.config = []string{"-c", "core.sshCommand=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new"}
	} else if err := g.setupTokens(list); err != nil {
		return err
	}

	g.quiet = o.check
	failed := 0
	for _, r := range list {
		url := r.HTTPSURL()
		if o.auth == "ssh" {
			url = r.SSHURL()
		}
		if o.check {
			status := "OK"
			switch code := g.run("ls-remote", "--exit-code", "--heads", url, r.Branch); code {
			case 0:
			case 2:
				status, failed = "NO-BRANCH", failed+1
			default:
				status, failed = "NO-ACCESS", failed+1
			}
			fmt.Printf("%-10s %-14s %s\n", status, r.Branch, url)
			continue
		}
		if msg, ok := existing(r); ok {
			fmt.Printf("SKIP       %-55s %s\n", r.AppDir, msg)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(r.AppDir), 0o755); err != nil {
			fmt.Printf("FAIL       %-55s %v\n", r.AppDir, err)
			failed++
			continue
		}
		if code := g.run("clone", "-q", "--branch", r.Branch, url, r.AppDir); code != 0 {
			fmt.Printf("FAIL       %-55s clone %s (branch %s): no access, or no such branch\n", r.AppDir, url, r.Branch)
			failed++
			continue
		}
		head, _ := exec.Command("git", "-C", r.AppDir, "rev-parse", "--short=12", "HEAD").Output()
		fmt.Printf("DONE       %-55s %s @ %s\n", r.AppDir, r.Branch, strings.TrimSpace(string(head)))
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d repos failed", failed, len(list))
	}
	return nil
}

// existing says why an app_dir is skipped, if it exists already.
func existing(r repos.Repo) (string, bool) {
	if _, err := os.Stat(r.AppDir); err != nil {
		return "", false
	}
	out, err := exec.Command("git", "-C", r.AppDir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "exists, but is not a git clone: check it by hand", true
	}
	remote := strings.TrimSpace(string(out))
	if !strings.Contains(strings.ToLower(remote), strings.ToLower(r.Name)) {
		return "exists, but its origin is " + remote, true
	}
	return "already cloned", true
}

type gitRunner struct {
	config []string
	env    []string
	quiet  bool // hide git's own error output
}

// setupTokens asks for the tokens the list needs and tells git to read them from the
// environment. The helper prints them to git on demand; nothing is stored.
func (g *gitRunner) setupTokens(list []repos.Repo) error {
	g.config = []string{"-c", "credential.helper="}
	hosts := map[string]bool{}
	for _, r := range list {
		hosts[r.Host] = true
	}
	n := 0
	for host := range hosts {
		envName, user, label := "GL_TOKEN", "oauth2", "GitLab ("+host+")"
		if host == "github.com" {
			envName, user, label = "GH_TOKEN", "x-access-token", "GitHub"
		}
		tok := os.Getenv(envName)
		if tok == "" {
			fmt.Fprintf(os.Stderr, "%s token (empty for public repos): ", label)
			b, err := readSecret()
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return fmt.Errorf("reading the %s token: %w (or set %s)", label, err, envName)
			}
			tok = strings.TrimSpace(string(b))
		}
		if tok == "" {
			continue
		}
		v := fmt.Sprintf("CARBON_TOKEN_%d", n)
		n++
		g.env = append(g.env, v+"="+tok)
		helper := fmt.Sprintf(`!f(){ test "$1" = get || exit 0; echo username=%s; echo "password=$%s"; }; f`, user, v)
		g.config = append(g.config, "-c", "credential.https://"+host+".helper="+helper)
	}
	return nil
}

func readSecret() ([]byte, error) {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return nil, err
	}
	defer tty.Close()
	return term.ReadPassword(int(tty.Fd()))
}

// run runs git and returns its exit code. git's own error output is shown.
func (g *gitRunner) run(args ...string) int {
	c := exec.Command("git", append(append([]string{}, g.config...), args...)...)
	c.Env = g.env
	if !g.quiet {
		c.Stderr = os.Stderr
	}
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}
