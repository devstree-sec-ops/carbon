package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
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
		Use:   "clone <repos.toml>",
		Short: "Clone every repo into its path, on its branch (run on the server)",
		Long: `Clones every repo in repos.toml into its path, on its branch.
Folders that already exist are skipped, so it is safe to run again after adding repos.

Authentication is your own token by default (auth = "token"):
  carbon asks once for a GitHub token, and once for a GitLab token if a GitLab repo
  needs cloning, and only when something is left to clone. The token stays in memory:
  it is never written to disk or .git/config. Skip the question by setting GH_TOKEN /
  GL_TOKEN, or by being logged in with the gh command.
auth = "ssh" in the file (or --auth ssh) uses the user's SSH keys instead.`,
		Example: `  carbon clone repos.toml --check        # test access and branches, clone nothing
  carbon clone repos.toml
  carbon clone repos.toml --only bucket-backend --only nexa-admin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runClone(o, args[0]) },
	}
	c.Flags().BoolVar(&o.check, "check", false, "only test access and branch for each repo; clone nothing")
	c.Flags().StringVar(&o.auth, "auth", "", "token or ssh for every repo (default: each repo's auth, else token)")
	c.Flags().StringSliceVar(&o.only, "only", nil, "only these repo names (repeat or comma separate)")
	c.Flags().BoolVar(&o.allowRoot, "allow-root", false, "allow root when [server] user is not set")
	rootCmd.AddCommand(c)
}

func runClone(o *cloneOpts, file string) error {
	if o.auth != "" && o.auth != "token" && o.auth != "ssh" {
		return errors.New("--auth must be token or ssh")
	}
	cfg, err := repos.Load(file)
	if err != nil {
		return err
	}
	if !o.check {
		if err := checkUser(cfg.Server.User, o.allowRoot); err != nil {
			return err
		}
	}
	list, err := repos.Filter(cfg.Repos, o.only)
	if err != nil {
		return err
	}
	for i := range list {
		if o.auth != "" {
			list[i].Auth = o.auth
		}
	}

	// what is left to do decides which tokens are needed
	var todo []repos.Repo
	for _, r := range list {
		if msg, ok := existing(r); ok && !o.check {
			fmt.Printf("SKIP       %-55s %s\n", r.Path, msg)
			continue
		}
		todo = append(todo, r)
	}
	if len(todo) == 0 {
		fmt.Println("nothing to clone")
		return nil
	}

	g := &gitRunner{env: append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), quiet: o.check}
	if err := g.setupAuth(todo); err != nil {
		return err
	}

	failed := 0
	for _, r := range todo {
		url := r.CloneURL()
		if o.check {
			status := "OK"
			switch g.run("ls-remote", "--exit-code", "--heads", url, r.Branch) {
			case 0:
			case 2:
				status, failed = "NO-BRANCH", failed+1
			default:
				status, failed = "NO-ACCESS", failed+1
			}
			fmt.Printf("%-10s %-14s %s\n", status, r.Branch, url)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
			fmt.Printf("FAIL       %-55s %v\n", r.Path, err)
			failed++
			continue
		}
		if g.run("clone", "-q", "--branch", r.Branch, url, r.Path) != 0 {
			fmt.Printf("FAIL       %-55s clone %s (branch %s): no access, or no such branch\n", r.Path, url, r.Branch)
			failed++
			continue
		}
		head, _ := exec.Command("git", "-C", r.Path, "rev-parse", "--short=12", "HEAD").Output()
		fmt.Printf("DONE       %-55s %s @ %s\n", r.Path, r.Branch, strings.TrimSpace(string(head)))
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d repos failed", failed, len(todo))
	}
	return nil
}

// checkUser makes sure the clones get the right owner.
func checkUser(want string, allowRoot bool) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	if want != "" && u.Username != want {
		return fmt.Errorf("run this as %s ([server] user), not %s: the clones would get the wrong owner", want, u.Username)
	}
	if want == "" && u.Uid == "0" && !allowRoot {
		return errors.New("run this as the app user (ubuntu), not root: root would own the clones")
	}
	return nil
}

// existing says why a path is skipped, if it exists already.
func existing(r repos.Repo) (string, bool) {
	if _, err := os.Stat(r.Path); err != nil {
		return "", false
	}
	out, err := exec.Command("git", "-C", r.Path, "remote", "get-url", "origin").Output()
	if err != nil {
		return "exists, but is not a git clone: check it by hand", true
	}
	remote := strings.TrimSpace(string(out))
	if !strings.Contains(strings.ToLower(remote), strings.ToLower(r.RepoName)) {
		return "exists, but its origin is " + remote, true
	}
	return "already cloned", true
}

type gitRunner struct {
	config []string
	env    []string
	quiet  bool // hide git's own error output
}

// setupAuth gets one token per host that the token repos need (asking at most once
// per host) and tells git to read it from the environment. Nothing is stored.
func (g *gitRunner) setupAuth(list []repos.Repo) error {
	g.config = []string{"-c", "credential.helper=",
		"-c", "core.sshCommand=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new"}
	hostSet := map[string]bool{}
	for _, r := range list {
		if r.Auth == "token" {
			hostSet[r.Host] = true
		}
	}
	hosts := make([]string, 0, len(hostSet))
	for h := range hostSet {
		hosts = append(hosts, h)
	}
	sort.Slice(hosts, func(i, j int) bool { // GitHub first, then the others by name
		if gi, gj := hosts[i] == "github.com", hosts[j] == "github.com"; gi != gj {
			return gi
		}
		return hosts[i] < hosts[j]
	})

	for n, host := range hosts {
		tok, err := tokenFor(host)
		if err != nil {
			return err
		}
		if tok == "" {
			continue // public repos need none
		}
		user := "oauth2" // GitLab
		if host == "github.com" {
			user = "x-access-token"
		}
		v := fmt.Sprintf("CARBON_TOKEN_%d", n)
		g.env = append(g.env, v+"="+tok)
		helper := fmt.Sprintf(`!f(){ test "$1" = get || exit 0; echo username=%s; echo "password=$%s"; }; f`, user, v)
		g.config = append(g.config, "-c", "credential.https://"+host+".helper="+helper)
	}
	return nil
}

var ghBin = "gh" // replaced in tests

// tokenFor finds a token for a host: environment, then the gh login, then one question.
func tokenFor(host string) (string, error) {
	envName, label := "GL_TOKEN", "GitLab ("+host+")"
	if host == "github.com" {
		envName, label = "GH_TOKEN", "GitHub"
	}
	if t := strings.TrimSpace(os.Getenv(envName)); t != "" {
		return t, nil
	}
	if host == "github.com" {
		if out, err := exec.Command(ghBin, "auth", "token").Output(); err == nil && len(out) > 0 {
			fmt.Fprintln(os.Stderr, "GitHub: using the token of your gh login")
			return strings.TrimSpace(string(out)), nil
		}
	}
	fmt.Fprintf(os.Stderr, "%s token (asked once; empty for public repos): ", label)
	b, err := askSecret()
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("reading the %s token: %w (or set %s)", label, err, envName)
	}
	return strings.TrimSpace(string(b)), nil
}

// askSecret reads a hidden answer from the terminal (replaced in tests).
var askSecret = func() ([]byte, error) {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return nil, err
	}
	defer tty.Close()
	return term.ReadPassword(int(tty.Fd()))
}

// run runs git and returns its exit code.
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
