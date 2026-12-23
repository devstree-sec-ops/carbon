// Package sites reads the nginx site files of a server repo, or of /etc/nginx.
package sites

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Block is one server { } block.
type Block struct {
	Names       []string
	HTTP, HTTPS bool     // listens on 80, 443
	Includes    []string // arguments of each directive, at any depth
	Certs       []string // ssl_certificate and ssl_certificate_key
	Roots       []string
	Proxies     []string
}

var (
	// CertPath matches the certificate files certbot keeps for a name.
	CertPath = regexp.MustCompile(`^/etc/letsencrypt/live/([^/]+)/(fullchain|privkey)\.pem$`)

	serverRe = regexp.MustCompile(`(?m)^\s*server\s*\{`)
	on80     = regexp.MustCompile(`^(\[::\]:)?80(\s|$)`)
	on443    = regexp.MustCompile(`^(\[::\]:)?443(\s|$)`)
	dirRe    = map[string]*regexp.Regexp{}
)

func init() {
	for _, d := range []string{"listen", "server_name", "include", "ssl_certificate", "ssl_certificate_key", "root", "proxy_pass"} {
		dirRe[d] = regexp.MustCompile(`(?m)(?:^|[;{}])\s*` + d + `\s+([^;{}]*);`)
	}
}

// StripComments removes # comments, but not a # inside quotes.
func StripComments(text string) string {
	lines := strings.Split(text, "\n")
	for n, line := range lines {
		quote := rune(0)
		for i, ch := range line {
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '#' {
				lines[n] = line[:i]
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// Parse returns the server blocks of a config text.
func Parse(text string) []Block {
	text = StripComments(text)
	var out []Block
	end := 0
	for _, m := range serverRe.FindAllStringIndex(text, -1) {
		if m[0] < end {
			continue
		}
		depth, j := 0, m[1]-1
		for ; j < len(text); j++ {
			if text[j] == '{' {
				depth++
			} else if text[j] == '}' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		b := text[m[1]:j]
		end = j
		blk := Block{Includes: args(b, "include"), Roots: args(b, "root"), Proxies: args(b, "proxy_pass"),
			Certs: append(args(b, "ssl_certificate"), args(b, "ssl_certificate_key")...)}
		for _, s := range args(b, "server_name") {
			blk.Names = append(blk.Names, strings.Fields(s)...)
		}
		for _, l := range args(b, "listen") {
			blk.HTTP = blk.HTTP || on80.MatchString(l)
			blk.HTTPS = blk.HTTPS || on443.MatchString(l)
		}
		out = append(out, blk)
	}
	return out
}

func args(block, name string) []string {
	var out []string
	// matches share their separators, so search again from just before each ;
	for pos := 0; pos < len(block); {
		m := dirRe[name].FindStringSubmatchIndex(block[pos:])
		if m == nil {
			break
		}
		out = append(out, strings.TrimSpace(block[pos+m[2]:pos+m[3]]))
		pos += m[1] - 1
	}
	return out
}

// ParseFile is Parse for a file.
func ParseFile(path string) ([]Block, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(b)), nil
}

// Entry is one entry of sites-enabled.
type Entry struct {
	Name   string
	Target string // as written in the link; empty if it is not a link
	Path   string // the file it points to; empty if it is not a link
}

// LinkTarget says where a sites-enabled entry points. Git on Windows, and carbon's deploy
// bundle, keep a link as a small text file that holds the target.
func LinkTarget(entry string) string {
	if t, err := os.Readlink(entry); err == nil {
		return filepath.ToSlash(t)
	}
	fi, err := os.Stat(entry)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() >= 512 {
		return ""
	}
	b, _ := os.ReadFile(entry)
	t := strings.TrimSpace(string(b))
	if strings.HasPrefix(t, "../sites-available/") && !strings.Contains(t, "\n") {
		return t
	}
	return ""
}

// WriteLink creates a sites-enabled entry. Windows allows links only with extra rights, so
// there it is the text file git would make of it; carbon deploy turns it into a real link.
func WriteLink(target, entry string) error {
	if runtime.GOOS == "windows" {
		return os.WriteFile(entry, []byte(target), 0o644)
	}
	return os.Symlink(target, entry)
}

// Enabled lists sites-enabled of an nginx folder, sorted.
func Enabled(nginx string) ([]Entry, error) {
	dir := filepath.Join(nginx, "sites-enabled")
	list, err := os.ReadDir(dir) // sorted by name
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var out []Entry
	for _, d := range list {
		e := Entry{Name: d.Name(), Target: LinkTarget(filepath.Join(dir, d.Name()))}
		if filepath.IsAbs(e.Target) {
			e.Path = filepath.Clean(e.Target)
		} else if e.Target != "" {
			e.Path = filepath.Join(dir, e.Target)
		}
		out = append(out, e)
	}
	return out, nil
}

// Certs maps each enabled entry to the certificate names it uses.
func Certs(nginx string) (map[string][]string, error) {
	return eachEnabled(nginx, func(b Block) []string {
		var names []string
		for _, c := range b.Certs {
			if m := CertPath.FindStringSubmatch(c); m != nil {
				names = append(names, m[1])
			}
		}
		return names
	})
}

func eachEnabled(nginx string, get func(Block) []string) (map[string][]string, error) {
	entries, err := Enabled(nginx)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, e := range entries {
		blocks, err := ParseFile(e.Path)
		if err != nil {
			continue // a dangling link: carbon check reports it, nginx -t refuses it
		}
		set := map[string]bool{}
		for _, b := range blocks {
			for _, v := range get(b) {
				set[v] = true
			}
		}
		out[e.Name] = Keys(set)
	}
	return out, nil
}

// Domain is an enabled domain and how to ask for it.
type Domain struct {
	Name   string
	HTTPS  bool
	Static bool
}

// Domains lists every enabled domain (no wildcards), sorted.
func Domains(nginx string) ([]Domain, error) {
	entries, err := Enabled(nginx)
	if err != nil {
		return nil, err
	}
	found := map[string]Domain{}
	for _, e := range entries {
		blocks, err := ParseFile(e.Path)
		if err != nil {
			continue
		}
		for _, b := range blocks {
			for _, n := range b.Names {
				if n == "_" || strings.Contains(n, "*") {
					continue
				}
				if _, seen := found[n]; b.HTTPS || !seen {
					found[n] = Domain{n, b.HTTPS, len(b.Roots) > 0}
				}
			}
		}
	}
	var out []Domain
	for _, d := range found {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Keys returns a set's members, sorted.
func Keys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
