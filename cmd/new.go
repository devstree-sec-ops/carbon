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
	newCmd := &cobra.Command{Use: "new", Short: "Create something new from carbon's templates"}
	newCmd.AddCommand(&cobra.Command{
		Use:   "server <owner>/<name>",
		Short: "Create the repo of a new server: carbon.toml, nginx config and CI/CD, with a first commit",
		Long: `Creates the folder <name> with everything a server needs: carbon.toml, the shared nginx
config, the deploy scripts and the GitHub Actions workflows. It is a git repo with a first commit.
Nothing is sent to GitHub.

<owner>/<name> is the GitHub repo it will live in. <name> is also the server's name.`,
		Example: `  carbon new server devstree-owner/acme-production`,
		Args:    cobra.ExactArgs(1),
		RunE:    func(cmd *cobra.Command, args []string) error { return runNewServer(args[0], cmd.OutOrStdout()) },
	})
	rootCmd.AddCommand(newCmd)
}

var serverRepo = regexp.MustCompile(`^[A-Za-z0-9-]+/([A-Za-z0-9][A-Za-z0-9._-]*)$`)

func runNewServer(repo string, out io.Writer) error {
	m := serverRepo.FindStringSubmatch(repo)
	if m == nil {
		return errors.New("give the GitHub repo as <owner>/<name>, like devstree-owner/acme-production")
	}
	name := m[1]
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

	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"commit", "-q", "-m", "Create server repo with carbon"}} {
		c := exec.Command("git", append([]string{"-C", name}, args...)...)
		if b, err := c.CombinedOutput(); err != nil {
			fmt.Fprintf(out, "git %s did not work, do it by hand: %v\n%s\n", args[0], err, strings.TrimSpace(string(b)))
			break
		}
	}
	fmt.Fprintf(out, `
Next:
  1. Fill in %[1]s/carbon.toml, then in %[1]s/: carbon nginx, carbon check, and commit.
  2. Create a private GitHub repo and push to it. With the gh command, in %[1]s/:
       gh repo create %[2]s --private --source . --push
  3. On the server, after installing carbon:
       sudo carbon install all
       git clone https://github.com/%[2]s.git ~/server && cd ~/server
       carbon clone
       sudo carbon deploy
  4. For automatic deploys on every push: carbon aws setup, in AWS CloudShell.
`, name, repo)
	return nil
}
