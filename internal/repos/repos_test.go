package repos

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	in := "\ufeffrepo,branch,app_dir,pm2_apps,static_src,static_target\r\n" +
		"# comment\n\n" +
		"divyesh-devstree/bucket-backend,development,/home/ubuntu/project/backend/bucket-backend,bucket-backend:8888,,\n" +
		"owner/site.git,main,/home/ubuntu/project/frontend/site,-,dist,/var/www/html/site/dist\n" +
		"https://git.devstree.in/team/sub/e-47-punch-in.git,main,/home/ubuntu/project/backend/e47\n"
	got, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d repos", len(got))
	}
	b := got[0]
	if !b.GitHub() || b.Owner != "divyesh-devstree" || b.Name != "bucket-backend" || b.PM2Apps[0] != "bucket-backend:8888" {
		t.Errorf("bucket: %+v", b)
	}
	if b.HTTPSURL() != "https://github.com/divyesh-devstree/bucket-backend.git" || b.SSHURL() != "git@github.com:divyesh-devstree/bucket-backend.git" {
		t.Errorf("bucket urls: %s %s", b.HTTPSURL(), b.SSHURL())
	}
	if got[1].Name != "site" || len(got[1].PM2Apps) != 0 || got[1].StaticSrc != "dist" {
		t.Errorf("site: %+v", got[1])
	}
	g := got[2]
	if g.GitHub() || g.Host != "git.devstree.in" || g.Name != "e-47-punch-in" || g.SSHURL() != "git@git.devstree.in:team/sub/e-47-punch-in.git" {
		t.Errorf("gitlab: %+v %s", g, g.SSHURL())
	}
}

func TestParseErrors(t *testing.T) {
	in := "a/b,main,relative/dir\n" +
		"a/c,,/x/c\n" +
		"https://tok@github.com/a/d,main,/x/d\n" +
		"a/e,main,/x/e,,dist,\n" +
		"a/f,main,/x/f\n" +
		"other/f,main,/x/g\n" +
		"a/h,main,/x/f\n" +
		"a/i,main,/x/i,,,,extra\n"
	_, err := Parse(strings.NewReader(in))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"line 1: app_dir", "line 2: branch", "line 3: repo", "line 4: set both",
		"line 6: repo name \"f\" is already used on line 5", "line 7: app_dir /x/f is already used", "line 8: 7 columns"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestFilter(t *testing.T) {
	all, _ := Parse(strings.NewReader("a/one,main,/x/1\na/two,main,/x/2\n"))
	if got, _ := Filter(all, []string{"TWO"}); len(got) != 1 || got[0].Name != "two" {
		t.Errorf("filter: %+v", got)
	}
	if _, err := Filter(all, []string{"three"}); err == nil {
		t.Error("expected an error for an unknown name")
	}
}
