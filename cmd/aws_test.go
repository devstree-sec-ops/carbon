package cmd

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAWS puts an "aws" on PATH that logs every call and answers like an account where
// the server, its instance profile, the service role and the application already exist.
func fakeAWS(t *testing.T) (log string) {
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	script := `#!/bin/bash
echo "$*" >> "` + log + `"
case "$1 $2" in
  "sts get-caller-identity") echo 111122223333 ;;
  "s3api head-bucket") exit 254 ;;
  "iam get-role") [ "$4" = CodeDeployServiceRole ] || exit 254 ;;
  "ec2 describe-instances") echo i-0abc ;;
  "ec2 describe-iam-instance-profile-associations") echo arn:aws:iam::111122223333:instance-profile/DevstreeDevEC2Role ;;
  "iam get-instance-profile") echo DevstreeDevEC2Role ;;
  "deploy get-application") ;;
  "deploy get-deployment-group") [ "$6" = bucket-backend ] || exit 254 ;;
  "iam get-open-id-connect-provider") ;;
  "ssm describe-instance-information") echo Online ;;
  "ssm send-command") echo cmd-1 ;;
  "ssm get-command-invocation") printf 'Success\tcodedeploy-agent: active (restarted: 0)\n' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return log
}

// awsFixtures writes a carbon.toml and serves GitHub's owner lookup for the given login@id pairs.
func awsFixtures(t *testing.T, owners string) *awsOpts {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, o := range strings.Split(owners, ",") {
			if login, id, _ := strings.Cut(o, "@"); strings.EqualFold(r.URL.Path, "/users/"+login) {
				fmt.Fprintf(w, `{"login":%q,"id":%s}`, login, id)
				return
			}
		}
		http.NotFound(w, r)
	}))
	old := githubAPI
	githubAPI = srv.URL
	t.Cleanup(func() { srv.Close(); githubAPI = old })
	toml := `[server]
name = "devstree-dev"
repo = "divyesh-devstree/dev-server"
private_ip = "172.31.2.141"

[aws]
account_id = "111122223333"
region = "ap-south-1"

[[repo]]
repo = "divyesh-devstree/bucket-backend"
branch = "development"
path = "/home/ubuntu/project/backend/bucket-backend"

[[repo]]
repo = "PavanDeepDev/nexa-admin" # other spelling than on GitHub
name = "nexa-admin-web"
branch = "main"
path = "/home/ubuntu/project/frontend/nexa-admin"

[[repo]]
repo = "https://git.devstree.in/team/e-47-punch-in.git"
branch = "main"
path = "/home/ubuntu/project/backend/e47"

[[repo]]
repo = "pavandeepdev/manual-only"
branch = "main"
path = "/home/ubuntu/project/backend/manual"
deploy = false
`
	f := filepath.Join(t.TempDir(), "carbon.toml")
	if err := os.WriteFile(f, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return &awsOpts{file: f}
}

const owners = "divyesh-devstree@222025968,pavandeepdev@179100963"

func calls(t *testing.T, log string) string {
	b, _ := os.ReadFile(log)
	return string(b)
}

func TestAWSSetupDryRunChangesNothing(t *testing.T) {
	log := fakeAWS(t)
	o := awsFixtures(t, owners)
	o.dryRun = true
	var out bytes.Buffer
	if err := runAWSSetup(o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, l := range strings.Split(strings.TrimSpace(calls(t, log)), "\n") {
		verb := strings.Fields(l)[1]
		if !(strings.HasPrefix(verb, "get-") || strings.HasPrefix(verb, "describe-") || verb == "head-bucket") {
			t.Errorf("dry run called a changing command: %s", l)
		}
	}
	for _, want := range []string{"would run: aws s3api create-bucket", "would run: aws iam create-role --role-name gh-deploy-devstree-dev-bucket-backend",
		"would run: aws deploy create-deployment-group --application-name devstree-dev --deployment-group-name nexa-admin-web",
		"would run: aws ssm send-command", "Not on GitHub, so no deploy role yet (group only): e-47-punch-in", "DRY RUN: nothing was changed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAWSSetupApplies(t *testing.T) {
	log := fakeAWS(t)
	o := awsFixtures(t, owners)
	var out bytes.Buffer
	if err := runAWSSetup(o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	c := calls(t, log)
	for _, want := range []string{
		"s3api create-bucket --bucket devstree-codedeploy-111122223333-ap-south-1 --create-bucket-configuration LocationConstraint=ap-south-1",
		"s3api put-bucket-lifecycle-configuration",
		"--deployment-group-name devstree-dev ",
		"repo:divyesh-devstree@222025968/dev-server@*:ref:refs/heads/main",
		"iam put-role-policy --role-name DevstreeDevEC2Role --policy-name codedeploy-revisions-read",
		"ec2 create-tags --resources i-0abc --tags Key=CodeDeploy,Value=devstree-dev",
		"deploy create-deployment-group --application-name devstree-dev --deployment-group-name nexa-admin-web",
		"deploy create-deployment-group --application-name devstree-dev --deployment-group-name e-47-punch-in",
		"iam create-role --role-name gh-deploy-devstree-dev-nexa-admin-web",
		"arn:aws:s3:::devstree-codedeploy-111122223333-ap-south-1/nexa-admin-web/*",
		"repo:pavandeepdev@179100963/nexa-admin@*:ref:refs/heads/main",
		"iam put-role-policy --role-name gh-deploy-devstree-dev-bucket-backend --policy-name codedeploy-deploy",
		"ssm send-command --instance-ids i-0abc",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("no call containing %q", want)
		}
	}
	for _, not := range []string{"create-role --role-name CodeDeployServiceRole", "deployment-group-name bucket-backend --service-role",
		"associate-iam-instance-profile", "create-open-id-connect-provider", "GitHubActionsCodeDeploy", "e-47-punch-in --policy", "manual-only"} {
		if strings.Contains(c, not) {
			t.Errorf("unexpected call containing %q", not)
		}
	}
	if !strings.Contains(out.String(), "AWS_ROLE_ARN=arn:aws:iam::111122223333:role/gh-deploy-devstree-dev-bucket-backend") {
		t.Errorf("summary lacks the role arn:\n%s", out.String())
	}
}

func TestAWSSetupStopsBeforeChanges(t *testing.T) {
	log := fakeAWS(t)
	o := awsFixtures(t, "divyesh-devstree@222025968") // pavandeepdev missing
	err := runAWSSetup(o, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "looking up GitHub owner PavanDeepDev") {
		t.Fatalf("got %v", err)
	}
	if c := calls(t, log); c != "" {
		t.Errorf("aws was called before the check:\n%s", c)
	}

	o = awsFixtures(t, owners)
	b, _ := os.ReadFile(o.file)
	os.WriteFile(o.file, bytes.Replace(b, []byte("111122223333"), []byte("999999999999"), 1), 0o644)
	if err := runAWSSetup(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "logged in to account 111122223333") {
		t.Fatalf("got %v", err)
	}
}

func TestAWSConfigErrors(t *testing.T) {
	log := fakeAWS(t)
	f := filepath.Join(t.TempDir(), "carbon.toml")
	os.WriteFile(f, []byte("[aws]\naccount_id = \"12\"\nregion = \"mumbai\"\n[[repo]]\nrepo = \"a/b\"\nbranch = \"main\"\npath = \"/x\"\n"), 0o644)
	err := runAWSSetup(&awsOpts{file: f}, &bytes.Buffer{})
	for _, want := range []string{"[server] name", "private_ip", "12 digits", "ap-south-1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if c := calls(t, log); c != "" {
		t.Errorf("aws was called:\n%s", c)
	}
}

func TestAWSSetupTwoCopiesOfOneRepo(t *testing.T) {
	log := fakeAWS(t)
	o := awsFixtures(t, owners)
	b, _ := os.ReadFile(o.file)
	os.WriteFile(o.file, append(b, []byte("[[repo]]\nrepo = \"divyesh-devstree/bucket-backend\"\nname = \"bucket-staging\"\nbranch = \"staging\"\npath = \"/home/ubuntu/project/bucket-staging\"\n")...), 0o644)
	if err := runAWSSetup(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	c := calls(t, log)
	for _, want := range []string{"--deployment-group-name bucket-staging", "--role-name gh-deploy-devstree-dev-bucket-staging",
		"repo:divyesh-devstree@222025968/bucket-backend@*:ref:refs/heads/staging", "repo:divyesh-devstree@222025968/bucket-backend@*:ref:refs/heads/development"} {
		if !strings.Contains(c, want) {
			t.Errorf("no call containing %q", want)
		}
	}
}
