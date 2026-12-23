package server

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/tejus-devstree/carbon/internal/sites"
)

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// stageFiles copies nginx.conf and the managed folders, with real links in sites-enabled.
func stageFiles(from, to string) error {
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	for _, p := range append([]string{"nginx.conf"}, managedDirs...) {
		if !exists(filepath.Join(from, p)) && p != "nginx.conf" {
			if err := os.Mkdir(filepath.Join(to, p), 0o755); err != nil { // git keeps no empty folders
				return err
			}
			continue
		}
		if err := copyTree(filepath.Join(from, p), filepath.Join(to, p)); err != nil {
			return err
		}
	}
	entries, err := sites.Enabled(to)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Target == "" {
			return fmt.Errorf("sites-enabled/%s is not a link into sites-available", e.Name)
		}
		p := filepath.Join(to, "sites-enabled", e.Name)
		if err := os.Remove(p); err != nil {
			return err
		}
		if err := os.Symlink(e.Target, p); err != nil {
			return err
		}
	}
	return nil
}

// copyTree copies files (0644), folders (0755) and links. Everything belongs to the user running it.
func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		switch {
		case e.IsDir():
			if err := os.Mkdir(dst, 0o755); err != nil {
				return err
			}
			return os.Chmod(dst, 0o755) // whatever the umask
		case e.Type()&fs.ModeSymlink != 0:
			t, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(t, dst)
		case e.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				return err
			}
			return os.Chmod(dst, 0o644)
		}
		return fmt.Errorf("%s is not a file, folder or link", p)
	})
}

// diffManaged lists the managed files that differ between a release and the live folder.
func diffManaged(release, live string) ([]string, error) {
	a, err := managedFiles(release)
	if err != nil {
		return nil, err
	}
	b, err := managedFiles(live)
	if err != nil {
		return nil, err
	}
	var out []string
	for p, x := range a {
		if y, ok := b[p]; !ok {
			out = append(out, p+" (deleted)")
		} else if !bytes.Equal(x, y) {
			out = append(out, p+" (changed)")
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			out = append(out, p+" (added)")
		}
	}
	sort.Strings(out)
	return out, nil
}

func managedFiles(root string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, m := range append([]string{"nginx.conf"}, managedDirs...) {
		err := filepath.WalkDir(filepath.Join(root, m), func(p string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // reported as deleted
			}
			if err != nil || e.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			if e.Type()&fs.ModeSymlink != 0 {
				t, err := os.Readlink(p)
				out[rel] = []byte("link " + t)
				return err
			}
			b, err := os.ReadFile(p)
			out[rel] = append([]byte("file "), b...)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// move renames, or copies when /etc and /var are different file systems.
func move(from, to string) error {
	err := os.Rename(from, to)
	if errors.Is(err, syscall.EXDEV) {
		if b, err := exec.Command("mv", "-T", from, to).CombinedOutput(); err != nil {
			return errors.New(strings.TrimSpace(string(b)))
		}
		return nil
	}
	return err
}

// prune keeps the newest entries of a folder.
func prune(dir string) {
	list, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	age := func(e fs.DirEntry) int64 {
		if fi, err := e.Info(); err == nil {
			return fi.ModTime().UnixNano()
		}
		return 0
	}
	sort.Slice(list, func(i, j int) bool { return age(list[i]) > age(list[j]) })
	for i, e := range list {
		if i >= keep {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}
