package awspolicy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDocumentsAreValidJSON(t *testing.T) {
	for name, d := range map[string]string{
		"service":   ServiceTrust("codedeploy.amazonaws.com"),
		"read":      RevisionsRead("bkt", "ap-south-1"),
		"lifecycle": Lifecycle(30),
		"trust":     GitHubRepoTrust("123456789012", "divyesh-devstree", "222025968", "bucket-backend", "development"),
		"deploy":    DeployOne("ap-south-1", "123456789012", "bkt", "devstree-dev", "bucket-backend"),
	} {
		if !json.Valid([]byte(d)) {
			t.Errorf("%s: invalid json: %s", name, d)
		}
	}
}

func TestGitHubRepoTrust(t *testing.T) {
	d := GitHubRepoTrust("123456789012", "divyesh-devstree", "222025968", "bucket-backend", "development")
	for _, want := range []string{
		`"repo:divyesh-devstree/bucket-backend:ref:refs/heads/development"`,
		`"repo:divyesh-devstree@222025968/bucket-backend@*:ref:refs/heads/development"`,
		`"token.actions.githubusercontent.com:aud":"sts.amazonaws.com"`,
	} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %s in %s", want, d)
		}
	}
	if strings.Contains(d, `/*"`) {
		t.Error("trust must not allow every repo of an owner")
	}
	if len(d) > 2048 {
		t.Errorf("trust is %d characters", len(d))
	}
}

func TestDeployOneIsScoped(t *testing.T) {
	d := DeployOne("ap-south-1", "123456789012", "bkt", "devstree-dev", "bucket-backend")
	for _, want := range []string{`arn:aws:s3:::bkt/bucket-backend/*`, `deploymentgroup:devstree-dev/bucket-backend"`} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(d, "devstree-dev/*") {
		t.Error("policy must not allow every deployment group")
	}
}

func TestRoleName(t *testing.T) {
	if got := RoleName("gh-deploy", "devstree-dev", "bucket_backend"); got != "gh-deploy-devstree-dev-bucket_backend" {
		t.Errorf("got %s", got)
	}
	long := RoleName("gh-deploy", "devstree-dev", strings.Repeat("x", 80))
	if len(long) > 64 || long != RoleName("gh-deploy", "devstree-dev", strings.Repeat("x", 80)) {
		t.Errorf("long name %q (%d)", long, len(long))
	}
	if RoleName("a", "b c/d") != "a-b-c-d" {
		t.Errorf("got %s", RoleName("a", "b c/d"))
	}
}
