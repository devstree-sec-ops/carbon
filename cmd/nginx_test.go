package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tejus-devstree/carbon/internal/sites"
)

func TestNginx(t *testing.T) {
	dir := t.TempDir()
	tpl, err := os.ReadFile("../templates/carbon.toml")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "carbon.toml")
	os.WriteFile(f, tpl, 0o644)
	run := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := runNginx(f, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if err := runNginx(f, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "server's repo") {
		t.Fatalf("ran outside a server repo: %v", err)
	}
	// app.example.com is hand-written, in a folder with another name
	os.MkdirAll(filepath.Join(dir, "nginx/sites-available/old-web"), 0o755)
	os.WriteFile(filepath.Join(dir, "nginx/nginx.conf"), nil, 0o644)
	hand := filepath.Join(dir, "nginx/sites-available/old-web/app.example.com.conf")
	os.WriteFile(hand, []byte("server {\n# proxy_pass http://127.0.0.1:3000;\nlocation / { proxy_pass http://127.0.0.1:3999; }\n}\n"), 0o644)

	out := run()
	if strings.Count(out, "created") != 2 || !strings.Contains(out, "says port 3000, the site file uses 3999") {
		t.Errorf("first run:\n%s", out)
	}
	target := sites.LinkTarget(filepath.Join(dir, "nginx/sites-enabled/api.example.com.conf"))
	if target != "../sites-available/api-server/api.example.com.conf" {
		t.Errorf("link: %q", target)
	}
	api, err := os.ReadFile(filepath.Join(dir, "nginx/sites-enabled", target))
	if err != nil || !strings.Contains(string(api), "proxy_pass http://127.0.0.1:4000;") || strings.Contains(string(api), "root ") {
		t.Errorf("api: %v\n%s", err, api)
	}
	admin, _ := os.ReadFile(filepath.Join(dir, "nginx/sites-available/admin-panel/admin.example.com.conf"))
	if !strings.Contains(string(admin), "root /var/www/html/admin-panel;") || strings.Contains(string(admin), "proxy_pass") {
		t.Errorf("admin:\n%s", admin)
	}

	// manual edits stay, and a site that was turned off is not turned on again
	conf := filepath.Join(dir, "nginx/sites-available/api-server/api.example.com.conf")
	os.WriteFile(conf, append(api, []byte("# my edit\n")...), 0o644)
	os.Remove(filepath.Join(dir, "nginx/sites-enabled/api.example.com.conf"))
	if out = run(); strings.Contains(out, "created") || strings.Contains(out, "says port 4000") {
		t.Errorf("second run:\n%s", out)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "# my edit") {
		t.Error("manual edit was overwritten")
	}
	if _, err := os.Lstat(filepath.Join(dir, "nginx/sites-enabled/api.example.com.conf")); err == nil {
		t.Error("a site that was off is on again")
	}
}
