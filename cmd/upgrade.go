package cmd

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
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

// replaced in tests
var (
	githubAPI = "https://api.github.com"
	githubWeb = "https://github.com"
)

var releaseTag = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)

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
	tag := to
	if to == "" {
		var err error
		if tag, err = latestRelease(); err != nil {
			return fmt.Errorf("looking up the latest release: %w", err)
		}
	}
	if !releaseTag.MatchString(tag) {
		return fmt.Errorf("%q is not a version like v0.1.2", tag)
	}
	if tag == current {
		fmt.Fprintf(out, "carbon %s is already installed\n", current)
		return nil
	}
	// without --to, never replace a newer or self-built binary
	if to == "" && !newer(tag, current) {
		fmt.Fprintf(out, "carbon %s is not older than the latest release %s: nothing to do (--to %s installs it anyway)\n", current, tag, tag)
		return nil
	}
	if check {
		fmt.Fprintf(out, "available: %s (installed: %s)\n", tag, current)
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
	bin, err := downloadAsset(tag, name)
	if err != nil {
		return err
	}
	sums, err := downloadAsset(tag, "SHA256SUMS")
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
	if err != nil || !strings.Contains(string(got), tag+" ") {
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
	fmt.Fprintf(out, "upgraded %s: %s -> %s\n", self, current, tag)
	return nil
}

func assetName() string {
	n := "carbon-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}

// latestRelease follows GitHub's redirect from releases/latest to releases/tag/<version>.
// The API would say it too, but allows only 60 requests an hour for a whole office.
func latestRelease() (string, error) {
	res, err := (&http.Client{Timeout: 30 * time.Second}).Head(githubWeb + "/" + scriptsRepo + "/releases/latest")
	if err != nil {
		return "", err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %s", res.Status)
	}
	p := res.Request.URL.Path
	return p[strings.LastIndex(p, "/")+1:], nil
}

func downloadAsset(tag, name string) ([]byte, error) {
	b, err := httpGetMax(fmt.Sprintf("%s/%s/releases/download/%s/%s", githubWeb, scriptsRepo, tag, name), "", 100<<20, 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("downloading %s of release %s: %w", name, tag, err)
	}
	return b, nil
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
