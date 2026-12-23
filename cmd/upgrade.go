package cmd

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var githubAPI = "https://api.github.com" // replaced in tests

var releaseTag = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"assets"`
}

func init() {
	var check bool
	var to string
	c := &cobra.Command{
		Use:   "upgrade",
		Short: "Upgrade carbon itself to the latest release",
		Long: `Downloads the latest carbon release, checks it against the release's SHA256SUMS,
test-runs it, and only then replaces this binary. If anything fails, the current one stays.
It upgrades carbon only, not nginx, git or PostgreSQL.`,
		Example: `  carbon upgrade --check
  sudo carbon upgrade
  sudo carbon upgrade --to v0.1.2   # a specific version, also to go back`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			if self, err = filepath.EvalSymlinks(self); err != nil {
				return err
			}
			return runUpgrade(cmd.OutOrStdout(), self, version, to, check)
		},
	}
	c.Flags().BoolVar(&check, "check", false, "only say whether there is a newer release")
	c.Flags().StringVar(&to, "to", "", "install this version instead of the latest, e.g. v0.1.2")
	rootCmd.AddCommand(c)
}

func runUpgrade(out io.Writer, self, current, to string, check bool) error {
	path := "latest"
	if to != "" {
		if !releaseTag.MatchString(to) {
			return errors.New("--to must look like v0.1.2")
		}
		path = "tags/" + to
	}
	b, err := httpGet(fmt.Sprintf("%s/repos/%s/releases/%s", githubAPI, scriptsRepo, path), "application/vnd.github+json")
	if err != nil {
		return fmt.Errorf("looking up the release: %w", err)
	}
	var rel release
	if err := json.Unmarshal(b, &rel); err != nil {
		return fmt.Errorf("looking up the release: %w", err)
	}
	if !releaseTag.MatchString(rel.Tag) {
		return fmt.Errorf("unexpected release tag %q", rel.Tag)
	}
	if rel.Tag == current {
		fmt.Fprintf(out, "carbon %s is already installed\n", current)
		return nil
	}
	// without --to, never replace a newer or self-built binary
	if to == "" && !newer(rel.Tag, current) {
		fmt.Fprintf(out, "carbon %s is not older than the latest release %s: nothing to do (--to %s installs it anyway)\n", current, rel.Tag, rel.Tag)
		return nil
	}
	if check {
		fmt.Fprintf(out, "available: %s (installed: %s)\n", rel.Tag, current)
		return nil
	}

	// a temp file next to the binary: shows early whether we may write there, and
	// makes the final rename atomic
	pattern := ".carbon-upgrade-*"
	if runtime.GOOS == "windows" {
		pattern += ".exe" // it is test-run below
		os.Remove(self + ".old")
	}
	tmp, err := os.CreateTemp(filepath.Dir(self), pattern)
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("can't write to %s. Run: sudo %s upgrade", filepath.Dir(self), self)
	} else if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	name := assetName()
	bin, err := rel.download(name)
	if err != nil {
		return err
	}
	sums, err := rel.download("SHA256SUMS")
	if err != nil {
		return err
	}
	if want := sumFor(string(sums), name); want == "" || want != fmt.Sprintf("%x", sha256.Sum256(bin)) {
		return fmt.Errorf("checksum of %s does not match SHA256SUMS: not installed", name)
	}
	if _, err := tmp.Write(bin); err != nil {
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	got, err := exec.Command(tmp.Name(), "--version").Output()
	if err != nil || !strings.Contains(string(got), rel.Tag+" ") {
		return fmt.Errorf("the new binary does not run properly (%v, %.80q): not installed", err, got)
	}
	if runtime.GOOS == "windows" {
		// Windows can't replace a running program, but it can rename it
		if err := os.Rename(self, self+".old"); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp.Name(), self); err != nil {
		if runtime.GOOS == "windows" {
			err = errors.Join(err, os.Rename(self+".old", self))
		}
		return err
	}
	fmt.Fprintf(out, "upgraded %s: %s -> %s\n", self, current, rel.Tag)
	return nil
}

func assetName() string {
	n := "carbon-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

func (r release) download(name string) ([]byte, error) {
	for _, a := range r.Assets {
		if a.Name == name {
			b, err := httpGetMax(a.URL, "application/octet-stream", 100<<20, 5*time.Minute)
			if err != nil {
				return nil, fmt.Errorf("downloading %s: %w", name, err)
			}
			return b, nil
		}
	}
	return nil, fmt.Errorf("release %s has no %s", r.Tag, name)
}

// sumFor finds a file's checksum in sha256sum output.
func sumFor(sums, name string) string {
	for _, l := range strings.Split(sums, "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0]
		}
	}
	return ""
}

// newer reports whether release a is newer than b. A b that isn't a release ("dev") is never older.
func newer(a, b string) bool {
	x, y := releaseTag.FindStringSubmatch(a), releaseTag.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}
