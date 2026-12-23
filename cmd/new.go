package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/templates"
)

func init() {
	var noPush bool
	server := &cobra.Command{
		Use:   "server <owner>/<name>",
		Short: "Create the private GitHub repo of a new server: carbon.toml, nginx config and CI/CD",
		Long: `Creates the folder <name> with everything a server needs (carbon.toml, the shared nginx
config and the GitHub Actions workflows), commits it, creates the private GitHub repo
<owner>/<name> with the gh command and pushes. <name> is also the server's name.

Needs gh, logged in (gh auth login) as someone who may create repos for <owner>.
With --no-push nothing is sent to GitHub.`,
		Example: `  carbon new server devstree-owner/acme-production`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runNewServer(args[0], !noPush, cmd.OutOrStdout())
		},
	}
	server.Flags().BoolVar(&noPush, "no-push", false, "only create the folder and commit; no GitHub repo")
	newCmd := &cobra.Command{Use: "new", Short: "Create something new from carbon's templates"}
	newCmd.AddCommand(server)
	rootCmd.AddCommand(newCmd)
}

// ghCreate makes the private repo from the folder and pushes it (replaced in tests).
var ghCreate = func(dir, repo string) error {
	c := exec.Command(ghBin, ghCreateArgs(repo)...)
	c.Dir = dir
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

func ghCreateArgs(repo string) []string {
	return []string{"repo", "create", repo, "--private", "--source", ".", "--push"}
}

// ghReady says whether gh can be used, before anything is created (replaced in tests).
var ghReady = func() error {
	if _, err := exec.LookPath(ghBin); err != nil {
		return errors.New("the gh command is not installed (https://cli.github.com)")
	}
	if err := exec.Command(ghBin, "auth", "status", "--hostname", "github.com").Run(); err != nil {
		return errors.New("gh is not logged in: run gh auth login")
	}
	return nil
}

var serverRepo = regexp.MustCompile(`^[A-Za-z0-9-]+/([A-Za-z0-9][A-Za-z0-9._-]*)$`)

func runNewServer(repo string, push bool, out io.Writer) error {
	m := serverRepo.FindStringSubmatch(repo)
	if m == nil {
		return errors.New("give the GitHub repo as <owner>/<name>, like devstree-owner/acme-production")
	}
	name := m[1]
	// git needs a name and email to commit; a new laptop often has none
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("git is not installed (https://git-scm.com). Nothing was created")
	}
	if err := exec.Command("git", "var", "GIT_COMMITTER_IDENT").Run(); err != nil {
		return errors.New("git doesn't know who you are. Nothing was created. Run these, then try again:\n" +
			"  git config --global user.name \"Your Name\"\n  git config --global user.email you@example.com")
	}
	if push {
		if err := ghReady(); err != nil {
			return fmt.Errorf("%w. Nothing was created. To create only the local folder, add --no-push", err)
		}
	}
	if err := os.Mkdir(name, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists here: nothing changed", name)
		}
		return err
	}

	// CI installs the carbon version that made the repo; a self-built carbon has no release
	pin := version
	if !releaseTag.MatchString(pin) {
		pin = "HEAD"
	}
	fill := strings.NewReplacer("__SERVER__", name, "__REPO__", repo, "__CARBON_VERSION__", pin)
	write := func(path, text string) error {
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		p := filepath.Join(name, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(fill.Replace(text)), mode)
	}
	err := fs.WalkDir(templates.Server, "server", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templates.Server.ReadFile(p)
		if err != nil {
			return err
		}
		return write(strings.TrimPrefix(p, "server/"), string(b))
	})
	if err != nil {
		return err
	}
	toml := strings.Replace(templates.CarbonTOML, `"dev-server"`, `"`+name+`"`, 1)
	toml = strings.Replace(toml, `"devstree-owner/dev-server"`, `"`+repo+`"`, 1)
	if err := write("carbon.toml", toml); err != nil {
		return err
	}
	fmt.Fprintf(out, "created %s/\n", name)

	// the example carbon.toml can't be deployed yet, so this commit starts no workflow
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"commit", "-q", "-m", "Create server repo with carbon [skip ci]"}} {
		c := exec.Command("git", append([]string{"-C", name}, args...)...)
		if b, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s failed: %s\nThe files are in %s/. Fix git, delete that folder and run this again", args[0], strings.TrimSpace(string(b)), name)
		}
	}
	first := "Commit and push them"
	if push {
		if err := ghCreate(name, repo); err != nil {
			return fmt.Errorf("could not create or push %s on GitHub (%v, see above). The folder %s/ is ready; try again in it with:\n  gh %s",
				repo, err, name, strings.Join(ghCreateArgs(repo), " "))
		}
		fmt.Fprintf(out, "created https://github.com/%s (private) and pushed\n", repo)
	} else {
		first = "Commit them, create a private GitHub repo and push. In " + name + "/:\n       gh " + strings.Join(ghCreateArgs(repo), " ")
	}
	fmt.Fprintf(out, `
Next:
  1. Fill in %[1]s/carbon.toml. Then, in %[1]s/: carbon nginx, and carbon check.
  2. %[3]s.
  3. On the server, after installing carbon:
       sudo carbon install all
       git clone https://github.com/%[2]s.git ~/server && cd ~/server
       carbon clone
       sudo carbon deploy
  4. For automatic deploys on every push: carbon aws setup, in AWS CloudShell.
`, name, repo, first)
	return nil
}
