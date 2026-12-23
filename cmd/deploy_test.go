package cmd

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	gitIdentity(t)
	var out bytes.Buffer
	if err := runNewServer("acme/prod", false, &out); err != nil {
		t.Fatal(err)
	}
	t.Chdir("prod")
	if err := runNginx("carbon.toml", &out); err != nil {
		t.Fatal(err)
	}
	if err := runBundle("carbon.toml", "../b.zip"); err != nil {
		t.Fatal(err)
	}
	// unpack as CodeDeploy does and check the result: links are text files there
	z, err := zip.OpenReader("../b.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	dir := t.TempDir()
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, ".git") || f.Name == "README.md" {
			t.Errorf("%s does not belong in the bundle", f.Name)
		}
		if f.Name == "carbon-deploy.sh" && f.Mode()&0o100 == 0 {
			t.Error("the hook is not executable")
		}
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		p := dir + "/" + f.Name
		os.MkdirAll(p[:strings.LastIndex(p, "/")], 0o755)
		os.WriteFile(p, b, 0o644)
	}
	out.Reset()
	if err := runCheck(dir+"/carbon.toml", false, false, &out); err != nil || !strings.Contains(out.String(), "3 enabled domains, 0 errors") {
		t.Errorf("unpacked bundle: %v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(dir + "/appspec.yml"); !strings.Contains(string(b), "location: carbon-deploy.sh") {
		t.Errorf("appspec:\n%s", b)
	}
}
