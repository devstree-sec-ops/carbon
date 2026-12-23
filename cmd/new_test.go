package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestNewServer(t *testing.T) {
	t.Chdir(t.TempDir())
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	var out bytes.Buffer
	if err := runNewServer("acme/prod-1", &out); err != nil {
		t.Fatal(err)
	}
	if s := git(t, "prod-1", "status", "--porcelain"); s != "" || git(t, "prod-1", "rev-parse", "--abbrev-ref", "HEAD") != "main" {
		t.Errorf("not committed on main: %q\n%s", s, out.String())
	}
	// git grep exits 1 when nothing matches
	if m, err := exec.Command("git", "-C", "prod-1", "grep", "-nE", "__(SERVER|REPO|CARBON_VERSION)__|devstree-development").Output(); err == nil {
		t.Errorf("unfilled or foreign text:\n%s", m)
	}
	if m := git(t, "prod-1", "ls-files", "*.sh", "*.py", "appspec.yml"); m != "" {
		t.Errorf("scripts in the server repo: %s", m)
	}
	// the example is refused until it is filled in
	if err := runAWSEnv("prod-1/carbon.toml", &out); err == nil || !strings.Contains(err.Error(), "still the example") {
		t.Errorf("example accepted: %v", err)
	}
	b, _ := os.ReadFile("prod-1/carbon.toml")
	os.WriteFile("prod-1/carbon.toml", []byte(strings.NewReplacer("123456789012", "210987654321", "devstree-owner/", "acme/").Replace(string(b))), 0o644)
	out.Reset()
	if err := runAWSEnv("prod-1/carbon.toml", &out); err != nil {
		t.Fatal(err)
	}
	want := "AWS_REGION=ap-south-1\nAWS_ROLE_ARN=arn:aws:iam::210987654321:role/gh-deploy-prod-1-prod-1\n" +
		"S3_BUCKET=devstree-codedeploy-210987654321-ap-south-1\nCODEDEPLOY_APP=prod-1\nCODEDEPLOY_GROUP=prod-1\n"
	if out.String() != want {
		t.Errorf("env:\n%s", out.String())
	}
	// what CI does next: create the sites, then the repo's own checks
	if err := runNginx("prod-1/carbon.toml", &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runCheck("prod-1/carbon.toml", false, false, &out); err != nil || !strings.Contains(out.String(), "3 enabled domains, 0 errors, 0 warnings") {
		t.Errorf("check: %v\n%s", err, out.String())
	}
	if err := runNewServer("acme/prod-1", &out); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("overwrote: %v", err)
	}
	if err := runNewServer("../x", &out); err == nil {
		t.Error("bad name accepted")
	}
}
