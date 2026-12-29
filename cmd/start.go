package cmd

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/repos"
)

func init() {
	var only []string
	c := &cobra.Command{
		Use:   "start [carbon.toml]",
		Short: "Build and start the cloned repos; copy static builds to their web folder (run on the server)",
		Long: `For every cloned repo with build or start in carbon.toml:
  1. runs build in its folder
  2. static sites: replaces static_target with the build (static_src), using sudo
     others: runs start, then waits until the app answers on its port

Both commands get PORT and CARBON_NAME (the port and name in carbon.toml), so the same repo can
run more than once: give each block its own name, path and port.

A failed repo does not stop the others. carbon clone does this for new clones by itself;
use carbon start after a git pull, or after fixing what failed. It does not pull.`,
		Example: `  carbon start
  carbon start --only api-server,web`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := repos.Load(fileArg(args))
			if err != nil {
				return err
			}
			if err := checkUser(cfg.Server.User, false); err != nil {
				return err
			}
			list, err := repos.Filter(cfg.Repos, only)
			if err != nil {
				return err
			}
			return startAll(list, false)
		},
	}
	c.Flags().StringSliceVar(&only, "only", nil, "only these repo names (repeat or comma separate)")
	rootCmd.AddCommand(c)
}

var portWait = 30 * time.Second // shorter in tests

// startAll builds and starts every repo that has commands for it, and reports at the end.
// fresh: the repos were just cloned, so nothing of theirs can be running yet.
func startAll(list []repos.Repo, fresh bool) error {
	var report, silent []string
	failed := 0
	for _, r := range list {
		if r.Build == "" && r.Start == "" {
			silent = append(silent, r.Name)
			continue
		}
		fmt.Printf("\n==> %s\n", r.Name)
		done, err := startOne(r, fresh)
		if err != nil {
			failed++
			done = "FAIL   " + r.Name + ": " + err.Error()
		} else {
			done = "OK     " + r.Name + ": " + done
		}
		report = append(report, done)
	}
	if len(silent) > 0 {
		fmt.Printf("\nNot built or started, because carbon.toml has no build or start for: %s\n", strings.Join(silent, ", "))
	}
	if len(report) == 0 {
		return nil
	}
	fmt.Printf("\n%s\n", strings.Join(report, "\n"))
	if failed > 0 {
		return fmt.Errorf("%d of %d apps failed. Fix the reason, then: carbon start --only <name>", failed, len(report))
	}
	return nil
}

func startOne(r repos.Repo, fresh bool) (string, error) {
	if _, err := os.Stat(r.Path); err != nil {
		return "", errors.New("not cloned yet: run carbon clone")
	}
	if exists(filepath.Join(r.Path, ".env.example")) && !exists(filepath.Join(r.Path, ".env")) {
		return "", fmt.Errorf("create %s/.env first (see .env.example)", r.Path)
	}
	if r.Type == "docker" {
		if _, err := exec.LookPath("docker"); err != nil {
			return "", errors.New("docker is not installed: sudo carbon install docker")
		}
		if out, err := exec.Command("docker", "info").CombinedOutput(); err != nil {
			if strings.Contains(string(out), "permission denied") {
				return "", errors.New("this login may not use docker yet. After sudo carbon install docker, log out and back in")
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			return "", fmt.Errorf("docker does not work: %s", lines[len(lines)-1])
		}
	}
	if fresh && r.Start != "" && r.Port != 0 && answers(r.Port) {
		return "", fmt.Errorf("port %d is already used by another program", r.Port)
	}
	if r.Build != "" {
		if err := runIn(r, r.Build); err != nil {
			return "", fmt.Errorf("build failed (%v)", err)
		}
	}
	if r.StaticTarget != "" {
		if err := publish(r); err != nil {
			return "", err
		}
		return "published to " + r.StaticTarget, nil
	}
	if r.Start == "" {
		return "built", nil
	}
	if err := runIn(r, r.Start); err != nil {
		return "", fmt.Errorf("start failed (%v)", err)
	}
	if r.Port == 0 {
		return "started", nil
	}
	for end := time.Now().Add(portWait); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if answers(r.Port) {
			return fmt.Sprintf("running on port %d", r.Port), nil
		}
	}
	logs := "pm2 logs"
	if r.Type == "docker" {
		logs = "docker compose logs in " + r.Path
	}
	return "", fmt.Errorf("started, but nothing answers on port %d after %s: does it listen on $PORT? See %s", r.Port, portWait, logs)
}

// runIn runs a command from carbon.toml in the repo's folder, with the repo's Node.js version.
func runIn(r repos.Repo, command string) error {
	fmt.Printf("$ %s\n", command)
	script := command
	if r.NodeVersion != "" {
		script = `. "$HOME/.nvm/nvm.sh" --no-use && nvm use --silent "$CARBON_NODE" || { echo "Node.js $CARBON_NODE is missing: nvm install $CARBON_NODE"; exit 1; }` + "\n" + command
	}
	c := exec.Command("bash", "-c", script)
	c.Dir = r.Path
	for _, kv := range os.Environ() { // the repo's code has no business with the clone tokens
		if k, _, _ := strings.Cut(kv, "="); k != "GH_TOKEN" && k != "GL_TOKEN" && k != "GITHUB_TOKEN" {
			c.Env = append(c.Env, kv)
		}
	}
	c.Env = append(c.Env, "CARBON_NODE="+r.NodeVersion)
	c.Env = append(c.Env, instanceEnv(r)...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	return c.Run()
}

// instanceEnv tells the commands which copy of the project they run, so one repo can run
// several times on a server (dev and staging, say).
func instanceEnv(r repos.Repo) []string {
	env := []string{"CARBON_NAME=" + r.Name}
	if r.Port != 0 {
		env = append(env, fmt.Sprintf("PORT=%d", r.Port))
	}
	if r.Type == "docker" {
		// compose names its containers after the folder, which two copies may share
		p := strings.TrimLeft(notCompose.ReplaceAllString(strings.ToLower(r.Name), "-"), "-_")
		if p != "" {
			env = append(env, "COMPOSE_PROJECT_NAME="+p)
		}
	}
	return env
}

var notCompose = regexp.MustCompile(`[^a-z0-9_-]+`)

// publish replaces static_target with the build. The target is always a folder of its own
// inside /var/www/html (checked when carbon.toml is loaded). www-data can't read home
// folders, so it is a copy, not a link.
func publish(r repos.Repo) error {
	src := filepath.Join(r.Path, r.StaticSrc)
	if !exists(filepath.Join(src, "index.html")) {
		return fmt.Errorf("no index.html in %s: nothing published", src)
	}
	for _, args := range [][]string{
		{"mkdir", "-p", r.StaticTarget},
		{"rsync", "-a", "--delete", "--chown=root:root", "--chmod=D755,F644", src + "/", r.StaticTarget + "/"},
	} {
		fmt.Printf("$ sudo %s\n", strings.Join(args, " "))
		c := exec.Command("sudo", args...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("copying to %s failed (%v)", r.StaticTarget, err)
		}
	}
	return nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func answers(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
