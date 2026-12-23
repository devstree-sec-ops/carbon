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
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/tejus-devstree/carbon/internal/envfile"
	"github.com/tejus-devstree/carbon/internal/repos"
)

type cloneOpts struct {
	check     bool
	auth      string
	envFile   string
	only      []string
	allowRoot bool
	noStart   bool
}

func init() {
	o := &cloneOpts{}
	c := &cobra.Command{
		Use:   "clone [carbon.toml]",
		Short: "Clone every repo into its path, on its branch (run on the server)",
		Long: `Clones every repo in carbon.toml into its path, on its branch.
Folders that already exist are skipped, so it is safe to run again after adding repos.
Each newly cloned repo with build or start in carbon.toml is then built and started, as
carbon start does.

Authentication is your own token by default (auth = "token"):
  carbon asks once for a GitHub token, and once for a GitLab token if a GitLab repo
  needs cloning, and only when something is left to clone. The token stays in memory:
  carbon never writes it to disk or .git/config. Skip the question with --env <file>
  (GH_TOKEN=... / GL_TOKEN=...), the same variables in the environment, or a gh login.
auth = "ssh" in the file (or --auth ssh) uses the user's SSH keys instead.`,
		Example: `  carbon clone --check       # test access and branches, clone nothing
  carbon clone
  carbon clone --env .env    # take the tokens from a file
  carbon clone --only api-server,web`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runClone(o, fileArg(args)) },
	}
	c.Flags().BoolVar(&o.check, "check", false, "only test access and branch for each repo; clone nothing")
	c.Flags().StringVar(&o.auth, "auth", "", "token or ssh for every repo (default: each repo's auth, else token)")
	c.Flags().StringVar(&o.envFile, "env", "", "file with GH_TOKEN=... and/or GL_TOKEN=... (keep it chmod 600)")
	c.Flags().StringSliceVar(&o.only, "only", nil, "only these repo names (repeat or comma separate)")
	c.Flags().BoolVar(&o.allowRoot, "allow-root", false, "allow root when [server] user is not set")
	c.Flags().BoolVar(&o.noStart, "no-start", false, "only clone: don't run the build and start commands")
	rootCmd.AddCommand(c)
}

func runClone(o *cloneOpts, file string) error {
	if o.auth != "" && o.auth != "token" && o.auth != "ssh" {
		return errors.New("--auth must be token or ssh")
	}
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("git is not installed. Run: sudo carbon install git")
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

	g := &gitRunner{env: append(os.Environ(), "GIT_TERMINAL_PROMPT=0")}
	fileTokens, err := loadTokens(o.envFile)
	if err != nil {
		return err
	}
	if err := g.setupAuth(todo, fileTokens); err != nil {
		return err
	}

	if o.check {
		return g.checkAll(todo)
	}
	failed := 0
	var fresh []repos.Repo
	for _, r := range todo {
		url := r.CloneURL()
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
		fresh = append(fresh, r)
	}
	var startErr error
	if !o.noStart {
		startErr = startAll(fresh, true)
	}
	if failed > 0 {
		return errors.Join(fmt.Errorf("%d of %d repos failed to clone", failed, len(todo)), startErr)
	}
	return startErr
}

// checkAll tests access and branch of every repo, a few at a time, and prints in file order.
func (g *gitRunner) checkAll(list []repos.Repo) error {
	lines, ok := make([]string, len(list)), make([]bool, len(list))
	slots := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, r := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			url, status, why := r.CloneURL(), "OK", ""
			switch code, stderr := g.output("ls-remote", "--exit-code", "--heads", url, "refs/heads/"+r.Branch); code {
			case 0:
				ok[i] = true
			case 2:
				status = "NO-BRANCH"
			default:
				status, why = "NO-ACCESS", "  ("+gitReason(stderr, g.hasToken[r.Host])+")"
			}
			lines[i] = fmt.Sprintf("%-10s %-23s %s%s", status, r.Branch, url, why)
		}()
	}
	wg.Wait()
	failed := 0
	for i, l := range lines {
		fmt.Println(l)
		if !ok[i] {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d repos failed", failed, len(list))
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
	config   []string
	env      []string
	hasToken map[string]bool // hosts a token was given for
}

// setupAuth gets one token per host that the token repos need (asking at most once
// per host) and tells git to read it from the environment. Nothing is stored.
func (g *gitRunner) setupAuth(list []repos.Repo, fileTokens map[string]string) error {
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
		tok, err := tokenFor(host, fileTokens)
		if err != nil {
			return err
		}
		if tok == "" {
			fmt.Fprintf(os.Stderr, "No token for %s: only public repos will work.\n", host)
			continue
		}
		if g.hasToken == nil {
			g.hasToken = map[string]bool{}
		}
		g.hasToken[host] = true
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

// loadTokens reads the --env file. Its values are never printed.
func loadTokens(file string) (map[string]string, error) {
	if file == "" {
		return nil, nil
	}
	v, err := envfile.Load(file)
	if err != nil {
		return nil, err
	}
	if v["GH_TOKEN"] == "" {
		v["GH_TOKEN"] = v["GITHUB_TOKEN"]
	}
	if v["GH_TOKEN"] == "" && v["GL_TOKEN"] == "" {
		return nil, fmt.Errorf("%s has no GH_TOKEN or GL_TOKEN", file)
	}
	if fi, err := os.Stat(file); err == nil && fi.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(os.Stderr, "Warning: other users can read %s. Run: chmod 600 %s\n", file, file)
	}
	return v, nil
}

// tokenFor finds a token for a host: --env file, environment, then the gh login, then one question.
func tokenFor(host string, fileTokens map[string]string) (string, error) {
	envName, label := "GL_TOKEN", "GitLab ("+host+")"
	if host == "github.com" {
		envName, label = "GH_TOKEN", "GitHub"
	}
	if t := strings.TrimSpace(fileTokens[envName]); t != "" {
		return t, nil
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
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}

// output runs git and returns its exit code and error output, without showing it.
func (g *gitRunner) output(args ...string) (int, string) {
	c := exec.Command("git", append(append([]string{}, g.config...), args...)...)
	c.Env = g.env
	var errb strings.Builder
	c.Stderr = &errb
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), errb.String()
		}
		return 1, err.Error()
	}
	return 0, errb.String()
}

// gitReason turns git's error output into a short reason.
func gitReason(stderr string, hadToken bool) string {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "terminal prompts disabled") || strings.Contains(low, "could not read username"):
		if hadToken {
			return "the token was not accepted"
		}
		return "no token given: private repos need one"
	case strings.Contains(low, "repository not found") || strings.Contains(low, "not found"):
		return "repo not found, or this token's account can't read it"
	case strings.Contains(low, "authentication failed") || strings.Contains(low, "invalid username or token"):
		return "the token was rejected: expired or mistyped?"
	case strings.Contains(low, "permission denied (publickey)"):
		return "no SSH key this host accepts"
	case strings.Contains(low, "could not resolve host") || strings.Contains(low, "timed out") || strings.Contains(low, "connection refused"):
		return "network: can't reach the host"
	}
	for _, l := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return "unknown git error"
}
