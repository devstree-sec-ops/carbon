package cmd

import (
	"bytes"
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
  "sts get-caller-identity") echo 123456789012 ;;
  "s3api head-bucket") exit 254 ;;
  "iam get-role") [ "$4" = CodeDeployServiceRole ] || exit 254 ;;
  "ec2 describe-instances") echo i-0abc ;;
  "ec2 describe-iam-instance-profile-associations") echo arn:aws:iam::123456789012:instance-profile/DevstreeDevEC2Role ;;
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

func awsFixtures(t *testing.T, owners string) *awsOpts {
	dir := t.TempDir()
	env := `# test
AWS_ACCOUNT_ID="123456789012"
REGION="ap-south-1"
INSTANCE_PRIVATE_IP="172.31.2.141"
APP_USER="ubuntu"
S3_BUCKET="devstree-codedeploy-123456789012-ap-south-1"
BUNDLE_RETENTION_DAYS="30"
SERVICE_ROLE="CodeDeployServiceRole"
EC2_ROLE="DevstreeDevEC2Role"
GH_ROLE="GitHubActionsCodeDeploy"
GH_OWNERS="` + owners + `"
`
	toml := `[server]
codedeploy_app = "devstree-dev"

[[repo]]
repo = "divyesh-devstree/bucket-backend"
branch = "development"
path = "/home/ubuntu/project/backend/bucket-backend"

[[repo]]
repo = "pavandeepdev/nexa-admin"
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
	os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600)
	os.WriteFile(filepath.Join(dir, "repos.toml"), []byte(toml), 0o644)
	return &awsOpts{envFile: filepath.Join(dir, ".env"), reposFile: filepath.Join(dir, "repos.toml")}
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
		"s3api create-bucket --bucket devstree-codedeploy-123456789012-ap-south-1 --create-bucket-configuration LocationConstraint=ap-south-1",
		"s3api put-bucket-lifecycle-configuration",
		"iam put-role-policy --role-name DevstreeDevEC2Role --policy-name codedeploy-revisions-read",
		"ec2 create-tags --resources i-0abc --tags Key=CodeDeploy,Value=devstree-dev",
		"deploy create-deployment-group --application-name devstree-dev --deployment-group-name nexa-admin-web",
		"deploy create-deployment-group --application-name devstree-dev --deployment-group-name e-47-punch-in",
		"iam create-role --role-name gh-deploy-devstree-dev-nexa-admin-web",
		"arn:aws:s3:::devstree-codedeploy-123456789012-ap-south-1/nexa-admin-web/*",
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
	if !strings.Contains(out.String(), "AWS_ROLE_ARN=arn:aws:iam::123456789012:role/gh-deploy-devstree-dev-bucket-backend") {
		t.Errorf("summary lacks the role arn:\n%s", out.String())
	}
}

func TestAWSSetupStopsBeforeChanges(t *testing.T) {
	log := fakeAWS(t)
	o := awsFixtures(t, "divyesh-devstree@222025968") // pavandeepdev missing
	err := runAWSSetup(o, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "GitHub owner pavandeepdev is not in GH_OWNERS") {
		t.Fatalf("got %v", err)
	}
	if c := calls(t, log); c != "" {
		t.Errorf("aws was called before the check:\n%s", c)
	}

	o = awsFixtures(t, owners)
	os.WriteFile(o.envFile, []byte("AWS_ACCOUNT_ID=999999999999\nREGION=ap-south-1\nINSTANCE_PRIVATE_IP=1\nS3_BUCKET=b\nBUNDLE_RETENTION_DAYS=3\nSERVICE_ROLE=s\nEC2_ROLE=e\nGH_OWNERS="+owners+"\n"), 0o600)
	if err := runAWSSetup(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "logged in to account 123456789012") {
		t.Fatalf("got %v", err)
	}
}

func TestAWSSetupAppMismatch(t *testing.T) {
	fakeAWS(t)
	o := awsFixtures(t, owners)
	b, _ := os.ReadFile(o.envFile)
	os.WriteFile(o.envFile, append(b, []byte("APP=other\n")...), 0o600)
	if err := runAWSSetup(o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "keep one") {
		t.Fatalf("got %v", err)
	}
}

func TestAWSConfigErrors(t *testing.T) {
	o := awsFixtures(t, "nobody")
	os.WriteFile(o.envFile, []byte("AWS_ACCOUNT_ID=12\nREGION=mumbai\nBUNDLE_RETENTION_DAYS=x\nGH_OWNERS=nobody\n"), 0o600)
	_, err := loadAWSConfig(o.envFile)
	for _, want := range []string{"S3_BUCKET is empty", "12 digits", "ap-south-1", "whole number", `"nobody" must be login@id`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}
