package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/awscli"
	"github.com/tejus-devstree/carbon/internal/awspolicy"
	"github.com/tejus-devstree/carbon/internal/envfile"
	"github.com/tejus-devstree/carbon/internal/repos"
)

// Settings read from aws.env (template: templates/aws.env). They are not credentials.
// APP may instead come from [server] codedeploy_app in repos.toml.
var awsRequired = []string{"AWS_ACCOUNT_ID", "REGION", "INSTANCE_PRIVATE_IP", "S3_BUCKET",
	"BUNDLE_RETENTION_DAYS", "SERVICE_ROLE", "EC2_ROLE", "GH_OWNERS"}

type awsOpts struct {
	envFile, reposFile string
	dryRun, skipAgent  bool
}

type awsConfig struct {
	Account, Region, InstanceIP, App, Bucket string
	RetentionDays                            int
	ServiceRole, EC2Role, RolePrefix         string
	Owners                                   map[string]string // GitHub login -> numeric id
}

func init() {
	o := &awsOpts{}
	awsCmd := &cobra.Command{Use: "aws", Short: "AWS commands (run in AWS CloudShell)"}
	setup := &cobra.Command{
		Use:   "setup",
		Short: "Create or update the CodeDeploy setup: bucket, roles, application, one group and one deploy role per repo",
		Long: `Sets up pull-based CodeDeploy for one server. Safe to re-run, e.g. after adding repos to repos.toml.

It creates what is missing and never deletes anything:
  - S3 bucket for bundles (private, old bundles expire)
  - CodeDeploy service role, and read access to the bucket for the server's role
  - the server's tag, CodeDeploy application, one deployment group per repo
  - GitHub Actions login (OIDC) and ONE ROLE PER GITHUB REPO: it trusts only that repo's
    deploy branch and may only deploy to that repo's group
  - the CodeDeploy agent on the server (through SSM), if it isn't running

Repos with deploy = false get nothing. Run with --dry-run first: it reads AWS and prints
every change it would make.`,
		Example: `  carbon aws setup --env aws.env --repos repos.toml --dry-run
  carbon aws setup --env aws.env --repos repos.toml`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runAWSSetup(o, cmd.OutOrStdout()) },
	}
	setup.Flags().StringVar(&o.envFile, "env", "aws.env", "AWS settings file (see templates/aws.env)")
	setup.Flags().StringVar(&o.reposFile, "repos", "repos.toml", "repos file")
	setup.Flags().BoolVar(&o.dryRun, "dry-run", false, "read AWS and print the changes, change nothing")
	setup.Flags().BoolVar(&o.skipAgent, "skip-agent", false, "don't check or install the CodeDeploy agent")
	awsCmd.AddCommand(setup)
	rootCmd.AddCommand(awsCmd)
}

func loadAWSConfig(file string) (*awsConfig, error) {
	v, err := envfile.Load(file)
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, k := range awsRequired {
		if v[k] == "" {
			errs = append(errs, k+" is empty")
		}
	}
	c := &awsConfig{Account: v["AWS_ACCOUNT_ID"], Region: v["REGION"], InstanceIP: v["INSTANCE_PRIVATE_IP"],
		App: v["APP"], Bucket: v["S3_BUCKET"], ServiceRole: v["SERVICE_ROLE"], EC2Role: v["EC2_ROLE"],
		RolePrefix: v["ROLE_PREFIX"], Owners: map[string]string{}}
	if c.RolePrefix == "" {
		c.RolePrefix = "gh-deploy"
	}
	if c.Account != "" && !regexp.MustCompile(`^[0-9]{12}$`).MatchString(c.Account) {
		errs = append(errs, "AWS_ACCOUNT_ID must be 12 digits")
	}
	if c.Region != "" && !regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`).MatchString(c.Region) {
		errs = append(errs, "REGION must look like ap-south-1")
	}
	if d := v["BUNDLE_RETENTION_DAYS"]; d != "" {
		if c.RetentionDays, err = strconv.Atoi(d); err != nil || c.RetentionDays < 1 {
			errs = append(errs, "BUNDLE_RETENTION_DAYS must be a whole number of days")
		}
	}
	for _, o := range strings.Split(v["GH_OWNERS"], ",") {
		login, id, ok := strings.Cut(strings.TrimSpace(o), "@")
		if o == "" {
			continue
		}
		if !ok || login == "" || !regexp.MustCompile(`^[0-9]+$`).MatchString(id) {
			errs = append(errs, fmt.Sprintf("GH_OWNERS entry %q must be login@id (id: gh api users/<login> --jq .id)", o))
			continue
		}
		c.Owners[strings.ToLower(login)] = id
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s:\n  %s", file, strings.Join(errs, "\n  "))
	}
	return c, nil
}

func runAWSSetup(o *awsOpts, out io.Writer) error {
	cfg, err := loadAWSConfig(o.envFile)
	if err != nil {
		return err
	}
	rc, err := repos.Load(o.reposFile)
	if err != nil {
		return err
	}
	// every check before the first change
	switch app := rc.Server.CodeDeployApp; {
	case app != "" && cfg.App != "" && app != cfg.App:
		return fmt.Errorf("[server] codedeploy_app is %s but APP in %s is %s: keep one", app, o.envFile, cfg.App)
	case app != "":
		cfg.App = app
	case cfg.App == "":
		return fmt.Errorf("set [server] codedeploy_app in %s (or APP in %s)", o.reposFile, o.envFile)
	}
	var list []repos.Repo
	for _, r := range rc.Repos {
		if !r.Deploy {
			continue
		}
		if r.GitHub() && cfg.Owners[strings.ToLower(r.GHOwner)] == "" {
			return fmt.Errorf("%s: GitHub owner %s is not in GH_OWNERS", r.Label(), r.GHOwner)
		}
		list = append(list, r)
	}
	if len(list) == 0 {
		return errors.New("no repo has deploy enabled")
	}

	a := &awscli.CLI{Region: cfg.Region, DryRun: o.dryRun, Out: out}
	say := func(f string, x ...any) { fmt.Fprintf(out, "\n==> "+f+"\n", x...) }
	if o.dryRun {
		fmt.Fprintln(out, "DRY RUN: reading AWS, changing nothing")
	}

	acct, err := a.Read("sts", "get-caller-identity", "--query", "Account", "--output", "text")
	if err != nil {
		return err
	}
	if acct != cfg.Account {
		return fmt.Errorf("logged in to account %s, %s says %s", acct, o.envFile, cfg.Account)
	}

	// ------------------------------------------------------------ bucket
	say("S3 bucket %s", cfg.Bucket)
	if a.Exists("s3api", "head-bucket", "--bucket", cfg.Bucket) {
		fmt.Fprintln(out, "   exists: used as it is")
	} else {
		args := []string{"s3api", "create-bucket", "--bucket", cfg.Bucket}
		if cfg.Region != "us-east-1" { // us-east-1 refuses a LocationConstraint
			args = append(args, "--create-bucket-configuration", "LocationConstraint="+cfg.Region)
		}
		if err := a.MustWrite("create bucket", args...); err != nil {
			return err
		}
		if err := a.MustWrite("block public access", "s3api", "put-public-access-block", "--bucket", cfg.Bucket,
			"--public-access-block-configuration",
			"BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true"); err != nil {
			return err
		}
		// only on a bucket carbon created: this deletes every object older than the retention
		if err := a.MustWrite("bundle expiry", "s3api", "put-bucket-lifecycle-configuration", "--bucket", cfg.Bucket,
			"--lifecycle-configuration", awspolicy.Lifecycle(cfg.RetentionDays)); err != nil {
			return err
		}
		fmt.Fprintf(out, "   created (private, bundles expire after %d days)\n", cfg.RetentionDays)
	}

	// ------------------------------------------------------------ CodeDeploy service role
	say("CodeDeploy service role %s", cfg.ServiceRole)
	if err := ensureRole(a, out, cfg.ServiceRole, awspolicy.ServiceTrust("codedeploy.amazonaws.com"), false); err != nil {
		return err
	}
	if err := a.MustWrite("attach AWSCodeDeployRole", "iam", "attach-role-policy", "--role-name", cfg.ServiceRole,
		"--policy-arn", "arn:aws:iam::aws:policy/service-role/AWSCodeDeployRole"); err != nil {
		return err
	}
	serviceRoleARN := "arn:aws:iam::" + cfg.Account + ":role/" + cfg.ServiceRole

	// ------------------------------------------------------------ the server
	say("EC2 server %s", cfg.InstanceIP)
	instance, err := a.Read("ec2", "describe-instances", "--filters", "Name=private-ip-address,Values="+cfg.InstanceIP,
		"--query", "Reservations[0].Instances[0].InstanceId", "--output", "text")
	if err != nil || !strings.HasPrefix(instance, "i-") {
		return fmt.Errorf("no instance with private IP %s in %s", cfg.InstanceIP, cfg.Region)
	}
	fmt.Fprintln(out, "   instance:", instance)
	profile, _ := a.Read("ec2", "describe-iam-instance-profile-associations", "--filters", "Name=instance-id,Values="+instance,
		"--query", "IamInstanceProfileAssociations[?State==`associated`].IamInstanceProfile.Arn | [0]", "--output", "text")
	ec2Role := cfg.EC2Role
	if strings.HasPrefix(profile, "arn:") {
		name := profile[strings.LastIndex(profile, "/")+1:]
		if ec2Role, err = a.Read("iam", "get-instance-profile", "--instance-profile-name", name,
			"--query", "InstanceProfile.Roles[0].RoleName", "--output", "text"); err != nil {
			return err
		}
		fmt.Fprintf(out, "   has instance profile %s (role %s): adding permissions to it\n", name, ec2Role)
	} else {
		if err := ensureRole(a, out, ec2Role, awspolicy.ServiceTrust("ec2.amazonaws.com"), false); err != nil {
			return err
		}
		if !a.Exists("iam", "get-instance-profile", "--instance-profile-name", ec2Role) {
			if err := a.MustWrite("instance profile", "iam", "create-instance-profile", "--instance-profile-name", ec2Role); err != nil {
				return err
			}
			if err := a.MustWrite("instance profile role", "iam", "add-role-to-instance-profile",
				"--instance-profile-name", ec2Role, "--role-name", ec2Role); err != nil {
				return err
			}
			if !o.dryRun {
				time.Sleep(10 * time.Second) // IAM needs a moment before EC2 can use the profile
			}
		}
		if err := a.MustWrite("attach instance profile", "ec2", "associate-iam-instance-profile",
			"--instance-id", instance, "--iam-instance-profile", "Name="+ec2Role); err != nil {
			return err
		}
	}
	if err := a.MustWrite("server bucket access", "iam", "put-role-policy", "--role-name", ec2Role,
		"--policy-name", "codedeploy-revisions-read", "--policy-document", awspolicy.RevisionsRead(cfg.Bucket, cfg.Region)); err != nil {
		return err
	}
	if err := a.MustWrite("SSM access", "iam", "attach-role-policy", "--role-name", ec2Role,
		"--policy-arn", "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"); err != nil {
		return err
	}
	if err := a.MustWrite("server tag", "ec2", "create-tags", "--resources", instance,
		"--tags", "Key=CodeDeploy,Value="+cfg.App); err != nil {
		return err
	}
	fmt.Fprintf(out, "   tag CodeDeploy=%s, bucket read access, SSM access\n", cfg.App)

	// ------------------------------------------------------------ application and groups
	say("CodeDeploy application %s", cfg.App)
	if !a.Exists("deploy", "get-application", "--application-name", cfg.App) {
		if err := a.MustWrite("application", "deploy", "create-application", "--application-name", cfg.App,
			"--compute-platform", "Server"); err != nil {
			return err
		}
	}
	for _, r := range list {
		if a.Exists("deploy", "get-deployment-group", "--application-name", cfg.App, "--deployment-group-name", r.Name) {
			fmt.Fprintf(out, "   group %-32s exists\n", r.Name)
			continue
		}
		if err := a.MustWrite("group "+r.Name, "deploy", "create-deployment-group", "--application-name", cfg.App,
			"--deployment-group-name", r.Name, "--service-role-arn", serviceRoleARN,
			"--deployment-config-name", "CodeDeployDefault.AllAtOnce",
			"--ec2-tag-filters", "Key=CodeDeploy,Value="+cfg.App+",Type=KEY_AND_VALUE",
			"--deployment-style", "deploymentType=IN_PLACE,deploymentOption=WITHOUT_TRAFFIC_CONTROL",
			"--auto-rollback-configuration", "enabled=false"); err != nil {
			return err
		}
		fmt.Fprintf(out, "   group %-32s created\n", r.Name)
	}

	// ------------------------------------------------------------ GitHub Actions: one role per repo
	say("GitHub Actions deploy roles (one per repo)")
	oidc := awspolicy.OIDCProviderARN(cfg.Account)
	if !a.Exists("iam", "get-open-id-connect-provider", "--open-id-connect-provider-arn", oidc) {
		if err := a.MustWrite("GitHub OIDC provider", "iam", "create-open-id-connect-provider",
			"--url", "https://token.actions.githubusercontent.com", "--client-id-list", "sts.amazonaws.com",
			"--thumbprint-list", "6938fd4d98bab03faadb97b34396831e3780aea1"); err != nil {
			return err
		}
	}
	type row struct{ repo, branch, role string }
	var rows []row
	var other []string
	for _, r := range list {
		if !r.GitHub() {
			other = append(other, r.Name)
			continue
		}
		role := awspolicy.RoleName(cfg.RolePrefix, cfg.App, r.Name)
		trust := awspolicy.GitHubRepoTrust(cfg.Account, r.GHOwner, cfg.Owners[strings.ToLower(r.GHOwner)], r.RepoName, r.Branch)
		if err := ensureRole(a, out, role, trust, true); err != nil {
			return err
		}
		if err := a.MustWrite("deploy policy "+role, "iam", "put-role-policy", "--role-name", role,
			"--policy-name", "codedeploy-deploy",
			"--policy-document", awspolicy.DeployOne(cfg.Region, cfg.Account, cfg.Bucket, cfg.App, r.Name)); err != nil {
			return err
		}
		rows = append(rows, row{r.GHOwner + "/" + r.RepoName, r.Branch, "arn:aws:iam::" + cfg.Account + ":role/" + role})
	}

	// ------------------------------------------------------------ agent
	if o.skipAgent {
		say("CodeDeploy agent: skipped (--skip-agent)")
	} else if err := ensureAgent(a, out, cfg, instance); err != nil {
		return err
	}

	// ------------------------------------------------------------ summary
	say("Done. Values for each repo's deploy workflow")
	fmt.Fprintf(out, "   AWS_REGION=%s  CODEDEPLOY_APP=%s  S3_BUCKET=%s  CODEDEPLOY_GROUP=<repo name>\n\n", cfg.Region, cfg.App, cfg.Bucket)
	sort.Slice(rows, func(i, j int) bool { return rows[i].repo < rows[j].repo })
	for _, r := range rows {
		fmt.Fprintf(out, "   %-50s %-12s AWS_ROLE_ARN=%s\n", r.repo, r.branch, r.role)
	}
	if len(other) > 0 {
		fmt.Fprintf(out, "\n   Not on GitHub, so no deploy role yet (group only): %s\n", strings.Join(other, ", "))
	}
	fmt.Fprintln(out, "\n   Each role only accepts pushes to the branch in repos.toml. Once every workflow uses")
	fmt.Fprintln(out, "   its own role, the old shared GitHub role can be deleted (carbon never deletes it).")
	if o.dryRun {
		fmt.Fprintln(out, "\nDRY RUN: nothing was changed")
	}
	return nil
}

// ensureRole creates a role, or (if updateTrust) replaces the trust policy of an existing one.
func ensureRole(a *awscli.CLI, out io.Writer, name, trust string, updateTrust bool) error {
	if len(trust) > 2048 {
		return fmt.Errorf("trust policy for %s is %d characters; IAM allows 2048", name, len(trust))
	}
	if a.Exists("iam", "get-role", "--role-name", name) {
		if !updateTrust {
			fmt.Fprintf(out, "   role %s exists\n", name)
			return nil
		}
		if err := a.MustWrite("trust "+name, "iam", "update-assume-role-policy", "--role-name", name,
			"--policy-document", trust); err != nil {
			return err
		}
		fmt.Fprintf(out, "   role %-50s trust updated\n", name)
		return nil
	}
	if err := a.MustWrite("role "+name, "iam", "create-role", "--role-name", name,
		"--assume-role-policy-document", trust, "--tags", "Key=managed-by,Value=carbon"); err != nil {
		return err
	}
	fmt.Fprintf(out, "   role %-50s created\n", name)
	return nil
}

// The agent is installed if missing; it is only restarted when installed or reconfigured,
// so re-running setup never interrupts a deployment in progress.
const agentScript = `set -e
changed=0
if ! systemctl is-active --quiet codedeploy-agent; then
  apt-get update -qq && apt-get install -y -qq ruby-full wget
  cd /tmp && wget -q https://aws-codedeploy-__REGION__.s3.__REGION__.amazonaws.com/latest/install
  chmod +x install && ./install auto && rm -f install
  changed=1
fi
f=/etc/codedeploy-agent/conf/codedeployagent.yml
grep -q '^:max_revisions:' "$f" || { echo ':max_revisions: 2' >> "$f"; changed=1; }
systemctl enable --quiet codedeploy-agent
[ "$changed" = 0 ] || systemctl restart codedeploy-agent
echo "codedeploy-agent: $(systemctl is-active codedeploy-agent) (restarted: $changed)"`

func ensureAgent(a *awscli.CLI, out io.Writer, cfg *awsConfig, instance string) error {
	fmt.Fprintf(out, "\n==> CodeDeploy agent on %s\n", instance)
	script := strings.ReplaceAll(agentScript, "__REGION__", cfg.Region)
	ping, _ := a.Read("ssm", "describe-instance-information", "--filters", "Key=InstanceIds,Values="+instance,
		"--query", "InstanceInformationList[0].PingStatus", "--output", "text")
	if ping != "Online" {
		fmt.Fprintf(out, "   SSM can't reach the server (%s). Run this on the server with sudo bash:\n----\n%s\n----\n", ping, script)
		return nil
	}
	params, _ := json.Marshal(map[string][]string{"commands": {script}})
	id, err := a.Write("ssm", "send-command", "--instance-ids", instance, "--document-name", "AWS-RunShellScript",
		"--parameters", string(params), "--query", "Command.CommandId", "--output", "text")
	if err != nil || a.DryRun {
		return err
	}
	_, _ = a.Read("ssm", "wait", "command-executed", "--command-id", id, "--instance-id", instance)
	res, err := a.Read("ssm", "get-command-invocation", "--command-id", id, "--instance-id", instance,
		"--query", "[Status,StandardOutputContent,StandardErrorContent]", "--output", "text")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "  ", strings.ReplaceAll(strings.TrimSpace(res), "\n", "\n   "))
	if !strings.HasPrefix(res, "Success") {
		return errors.New("installing the CodeDeploy agent failed (output above)")
	}
	return nil
}
