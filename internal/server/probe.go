package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tejus-devstree/carbon/internal/sites"
)

// probed is one site's answer.
//
//	OK    nginx routed the domain and something answered
//	DOWN  502, 503, 504: nginx is fine, the app is not running on its port
//	WARN  the app returned another 5xx
//	FAIL  no answer, a certificate error, or a static site with 403/404
type probed struct {
	name, state, note string
	code              int
}

func (p probed) String() string {
	return strings.TrimSpace(fmt.Sprintf("%-4s %s %d %s", p.state, p.name, p.code, p.note))
}
func (p probed) failed() bool { return p.state == "FAIL" || p.state == "DOWN" }
func (p probed) worked() bool { return p.state == "OK" || p.state == "WARN" }

// smoke asks this server's nginx for every enabled domain of an nginx folder.
func (d *Deployer) smoke(nginx string) (map[string]probed, error) {
	list, err := sites.Domains(nginx)
	if err != nil {
		return nil, err
	}
	out := make([]probed, len(list))
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, s := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			code, err := d.Probe(s)
			p := probed{name: s.Name, code: code, state: "OK"}
			switch {
			case err != nil:
				p.state, p.note = "FAIL", err.Error()
			case code == 502 || code == 503 || code == 504:
				p.state, p.note = "DOWN", "the app is not running on its port"
			case code >= 500:
				p.state, p.note = "WARN", "the app returned a server error"
			case s.Static && (code == 403 || code == 404):
				p.state, p.note = "FAIL", "the static build is missing or nginx can't read it"
			}
			out[i] = p
		}()
	}
	wg.Wait()
	m := map[string]probed{}
	for _, p := range out {
		m[p.name] = p
	}
	return m, nil
}

func names(m map[string]probed) []string {
	var out []string
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// client sends every request to one address, whatever DNS says, and follows no redirects.
func client(ip string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip, port))
			},
		},
	}
}

func get(ip, url string, timeout time.Duration) (int, string, error) {
	res, err := client(ip, timeout).Get(url)
	if err != nil {
		var u interface{ Unwrap() error }
		if errors.As(err, &u) && u.Unwrap() != nil {
			err = u.Unwrap() // without the URL
		}
		return 0, "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return res.StatusCode, string(b), nil
}

// probe asks nginx on this server. HTTPS checks the certificate too.
func probe(s sites.Domain) (int, error) {
	scheme := "http"
	if s.HTTPS {
		scheme = "https"
	}
	code, _, err := get("127.0.0.1", scheme+"://"+s.Name+"/", 10*time.Second)
	return code, err
}

// issue gets a Let's Encrypt certificate for each name with certbot's webroot method, which
// never edits the nginx config. DNS and the check path are tested first, because Let's
// Encrypt limits failed attempts.
func issue(d *Deployer, email string, list []string) error {
	ip, err := publicIP()
	if err != nil {
		return err
	}
	var failed []string
	for _, n := range list {
		if err := d.issueOne(email, n, ip); err != nil {
			fmt.Fprintf(d.Out, "    FAIL %s: %v\n", n, err)
			failed = append(failed, n)
			continue
		}
		fmt.Fprintf(d.Out, "    OK   certificate for %s\n", n)
	}
	if len(failed) > 0 {
		return fmt.Errorf("no certificate for: %s", strings.Join(failed, ", "))
	}
	return nil
}

func (d *Deployer) issueOne(email, name, ip string) error {
	got, err := LookupA(name)
	if err != nil {
		return err
	}
	if len(got) != 1 || got[0] != ip {
		return fmt.Errorf("DNS says [%s], this server is %s: create or fix the A record, or wait until it is visible", strings.Join(got, " "), ip)
	}
	for _, at := range []struct{ ip, hint string }{
		{"127.0.0.1", "nginx does not answer the Let's Encrypt check path"},
		{ip, "port 80 is not reachable from outside: open it to 0.0.0.0/0 in the security group"},
	} {
		if err := d.challenge(name, at.ip); err != nil {
			return fmt.Errorf("%s (%v)", at.hint, err)
		}
	}
	out, err := d.Run("certbot", "certonly", "--webroot", "-w", d.Webroot, "-d", name, "--cert-name", name,
		"-m", email, "--agree-tos", "--no-eff-email", "--non-interactive")
	if err != nil {
		lines := strings.Split(out, "\n")
		return fmt.Errorf("certbot failed:\n%s", indent(strings.Join(lines[max(0, len(lines)-15):], "\n")))
	}
	return nil
}

// challenge puts a file where certbot will and fetches it through nginx.
func (d *Deployer) challenge(name, ip string) error {
	dir := filepath.Join(d.Webroot, ".well-known", "acme-challenge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tok := fmt.Sprintf("carbon-check-%d", time.Now().UnixNano())
	file := filepath.Join(dir, tok)
	if err := os.WriteFile(file, []byte(tok), 0o644); err != nil {
		return err
	}
	defer os.Remove(file)
	if err := os.Chmod(file, 0o644); err != nil {
		return err
	}
	code, body, err := get(ip, "http://"+name+"/.well-known/acme-challenge/"+tok, 10*time.Second)
	if err != nil {
		return err
	}
	if code != 200 || body != tok {
		return fmt.Errorf("HTTP %d", code)
	}
	return nil
}

// LookupA asks public DNS (8.8.8.8) for a name's IPv4 addresses, sorted. No record gives none.
func LookupA(name string) ([]string, error) {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, "8.8.8.8:53")
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ips, err := r.LookupIP(ctx, "ip4", name+".")
	var de *net.DNSError
	if errors.As(err, &de) && de.IsNotFound {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("DNS lookup failed: %w", err)
	}
	set := map[string]bool{}
	for _, ip := range ips {
		set[ip.String()] = true
	}
	return sites.Keys(set), nil
}

// publicIP asks the EC2 metadata service, then a public echo service.
func publicIP() (string, error) {
	c := &http.Client{Timeout: 2 * time.Second}
	ask := func(method, url string, h map[string]string) string {
		req, err := http.NewRequest(method, url, nil)
		if err != nil {
			return ""
		}
		for k, v := range h {
			req.Header.Set(k, v)
		}
		res, err := c.Do(req)
		if err != nil {
			return ""
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		if res.StatusCode != 200 {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	const meta = "http://169.254.169.254/latest/"
	tok := ask("PUT", meta+"api/token", map[string]string{"X-aws-ec2-metadata-token-ttl-seconds": "60"})
	ip := ask("GET", meta+"meta-data/public-ipv4", map[string]string{"X-aws-ec2-metadata-token": tok})
	if net.ParseIP(ip) == nil {
		c.Timeout = 10 * time.Second
		ip = ask("GET", "https://checkip.amazonaws.com", nil)
	}
	if net.ParseIP(ip) == nil {
		return "", errors.New("could not find this server's public IP")
	}
	return ip, nil
}
