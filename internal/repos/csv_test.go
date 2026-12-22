package repos

import (
	"strings"
	"testing"
)

func TestCSVToTOML(t *testing.T) {
	in := "\ufeffrepo,branch,app_dir,pm2_apps,static_src,static_target\r\n# comment\n\n" +
		"divyesh-devstree/bucket-backend,development,/home/ubuntu/project/backend/bucket-backend,bucket-backend:8888,,\n" +
		"owner/site,main,/home/ubuntu/project/frontend/site,-,dist,/var/www/html/site/dist\n" +
		"owner/two-apps,main,/home/ubuntu/project/x,a:1 b:2,,\n"
	out, err := CSVToTOML(strings.NewReader(in), Server{Name: "s1", User: "ubuntu", CodeDeployApp: "devstree-dev"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse("out", []byte(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(c.Repos) != 3 || c.Repos[0].Port != 8888 || c.Repos[1].Type != "static" || c.Repos[2].Port != 0 || c.Server.CodeDeployApp != "devstree-dev" {
		t.Errorf("converted:\n%s", out)
	}
}

func TestCSVToTOMLReportsProblems(t *testing.T) {
	in := "a/one,main,/x/1,one:3000,,\na/two,main,/x/2,two:3000,,\n"
	_, err := CSVToTOML(strings.NewReader(in), Server{})
	if err == nil || !strings.Contains(err.Error(), "port 3000 is already used") {
		t.Fatalf("got %v", err)
	}
}
