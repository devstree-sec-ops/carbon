package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tejus-devstree/carbon/internal/awscli"
	"github.com/tejus-devstree/carbon/internal/awspolicy"
	"github.com/tejus-devstree/carbon/internal/repos"
)

type awsOpts struct {
	file              string
	dryRun, skipAgent bool
}

func init() {
	o := &awsOpts{}
	awsCmd := &cobra.Command{Use: "aws", Short: "AWS commands (run in AWS CloudShell)"}
	setup := &cobra.Command{
		Use:   "setup [carbon.toml]",
		Short: "Create or update the CodeDeploy setup: bucket, roles, application, one group and one deploy role per repo",
		Long: `Sets up pull-based CodeDeploy for one server. Safe to re-run, e.g. after adding repos to carbon.toml.

It creates what is missing and never deletes anything:
  - S3 bucket for bundles (private, old bundles expire)
  - CodeDeploy service role, and read access to the bucket for the server's role
  - the server's tag, CodeDeploy application, one deployment group per repo
  - GitHub Actions login (OIDC) and ONE ROLE PER GITHUB REPO: it trusts only that repo's
    deploy branch and may only deploy to that repo's group
  - the CodeDeploy agent on the server (through SSM), if it isn't running

Repos with deploy = false get nothing. Run with --dry-run first: it reads AWS and prints
every change it would make.`,
		Example: `  carbon aws setup --dry-run
  carbon aws setup`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.file = fileArg(args)
			return runAWSSetup(o, cmd.OutOrStdout())
		},
	}
	setup.Flags().BoolVar(&o.dryRun, "dry-run", false, "read AWS and print the changes, change nothing")
	setup.Flags().BoolVar(&o.skipAgent, "skip-agent", false, "don't check or install the CodeDeploy agent")
	awsCmd.AddCommand(setup, &cobra.Command{
		Use:   "env [carbon.toml]",
		Short: "Print the deploy settings of the server's own repo (used by its GitHub Actions workflow)",
		Args:  cobra.MaximumNArgs(1),
		RunE:  func(cmd *cobra.Command, args []string) error { return runAWSEnv(fileArg(args), cmd.OutOrStdout()) },
	})
	rootCmd.AddCommand(awsCmd)
}

// runAWSEnv prints what the server repo's workflow needs. aws setup creates the same names.
func runAWSEnv(file string, out io.Writer) error {
	c, err := repos.Load(file)
	if err != nil {
		return err
	}
	if err := c.ForAWS(); err != nil {
		return fmt.Errorf("%s:\n  %w", file, err)
	}
	s := c.ServerRepo()
	if s == nil {
		return fmt.Errorf("%s: set [server] repo to this repo, like \"owner/name\"", file)
	}
	app := c.Server.CodeDeployApp
	fmt.Fprintf(out, "AWS_REGION=%s\nAWS_ROLE_ARN=arn:aws:iam::%s:role/%s\nS3_BUCKET=%s\nCODEDEPLOY_APP=%s\nCODEDEPLOY_GROUP=%s\n",
		c.AWS.Region, c.AWS.AccountID, awspolicy.RoleName(c.AWS.RolePrefix, app, s.Name), c.AWS.Bucket, app, s.Name)
	return nil
}

// githubOwner looks up an account's numeric id, which pins the deploy roles to that account,
// and its exact spelling, because IAM compares names case-sensitively.
func githubOwner(login string) (name, id string, err error) {
	b, err := httpGet(githubAPI+"/users/"+login, "application/vnd.github+json")
	if err != nil {
		return "", "", fmt.Errorf("looking up GitHub owner %s: %w", login, err)
	}
	var u struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}
	if err := json.Unmarshal(b, &u); err != nil || u.ID <= 0 || !strings.EqualFold(u.Login, login) {
		return "", "", fmt.Errorf("looking up GitHub owner %s: unexpected answer", login)
	}
	return u.Login, strconv.FormatInt(u.ID, 10), nil
}

func runAWSSetup(o *awsOpts, out io.Writer) error {
	rc, err := repos.Load(o.file)
	if err != nil {
		return err
	}
	if err := rc.ForAWS(); err != nil {
		return fmt.Errorf("%s:\n  %w", o.file, err)
	}
	cfg := rc.AWS
	app := rc.Server.CodeDeployApp

	// every check before the first change
	var list []repos.Repo
	ownerID := map[string]string{}
	exact := map[string]string{}
	all := rc.Repos
	if s := rc.ServerRepo(); s != nil {
		all = append([]repos.Repo{*s}, all...)
	}
	for _, r := range all {
		if !r.Deploy {
			continue
		}
		if r.GitHub() {
			key := strings.ToLower(r.GHOwner)
			if ownerID[key] == "" {
				if exact[key], ownerID[key], err = githubOwner(r.GHOwner); err != nil {
					return fmt.Errorf("%s: %w", r.Label(), err)
				}
			}
			r.GHOwner = exact[key]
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
	if acct != cfg.AccountID {
		return fmt.Errorf("logged in to account %s, %s says %s", acct, o.file, cfg.AccountID)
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
	serviceRoleARN := "arn:aws:iam::" + cfg.AccountID + ":role/" + cfg.ServiceRole

	// ------------------------------------------------------------ the server
	say("EC2 server %s", rc.Server.PrivateIP)
	instance, err := a.Read("ec2", "describe-instances", "--filters", "Name=private-ip-address,Values="+rc.Server.PrivateIP,
		"--query", "Reservations[0].Instances[0].InstanceId", "--output", "text")
	if err != nil || !strings.HasPrefix(instance, "i-") {
		return fmt.Errorf("no instance with private IP %s in %s", rc.Server.PrivateIP, cfg.Region)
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
		"--tags", "Key=CodeDeploy,Value="+app); err != nil {
		return err
	}
	fmt.Fprintf(out, "   tag CodeDeploy=%s, bucket read access, SSM access\n", app)

	// ------------------------------------------------------------ application and groups
	say("CodeDeploy application %s", app)
	if !a.Exists("deploy", "get-application", "--application-name", app) {
		if err := a.MustWrite("application", "deploy", "create-application", "--application-name", app,
			"--compute-platform", "Server"); err != nil {
			return err
		}
	}
	for _, r := range list {
		if a.Exists("deploy", "get-deployment-group", "--application-name", app, "--deployment-group-name", r.Name) {
			fmt.Fprintf(out, "   group %-32s exists\n", r.Name)
			continue
		}
		if err := a.MustWrite("group "+r.Name, "deploy", "create-deployment-group", "--application-name", app,
			"--deployment-group-name", r.Name, "--service-role-arn", serviceRoleARN,
			"--deployment-config-name", "CodeDeployDefault.AllAtOnce",
			"--ec2-tag-filters", "Key=CodeDeploy,Value="+app+",Type=KEY_AND_VALUE",
			"--deployment-style", "deploymentType=IN_PLACE,deploymentOption=WITHOUT_TRAFFIC_CONTROL",
			"--auto-rollback-configuration", "enabled=false"); err != nil {
			return err
		}
		fmt.Fprintf(out, "   group %-32s created\n", r.Name)
	}

	// ------------------------------------------------------------ GitHub Actions: one role per repo
	say("GitHub Actions deploy roles (one per repo)")
	oidc := awspolicy.OIDCProviderARN(cfg.AccountID)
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
		role := awspolicy.RoleName(cfg.RolePrefix, app, r.Name)
		trust := awspolicy.GitHubRepoTrust(cfg.AccountID, r.GHOwner, ownerID[strings.ToLower(r.GHOwner)], r.RepoName, r.Branch)
		if err := ensureRole(a, out, role, trust, true); err != nil {
			return err
		}
		if err := a.MustWrite("deploy policy "+role, "iam", "put-role-policy", "--role-name", role,
			"--policy-name", "codedeploy-deploy",
			"--policy-document", awspolicy.DeployOne(cfg.Region, cfg.AccountID, cfg.Bucket, app, r.Name)); err != nil {
			return err
		}
		rows = append(rows, row{r.GHOwner + "/" + r.RepoName, r.Branch, "arn:aws:iam::" + cfg.AccountID + ":role/" + role})
	}

	// ------------------------------------------------------------ agent
	if o.skipAgent {
		say("CodeDeploy agent: skipped (--skip-agent)")
	} else if err := ensureAgent(a, out, cfg.Region, instance); err != nil {
		return err
	}

	// ------------------------------------------------------------ summary
	say("Done. Values for each repo's deploy workflow")
	fmt.Fprintf(out, "   AWS_REGION=%s  CODEDEPLOY_APP=%s  S3_BUCKET=%s  CODEDEPLOY_GROUP=<repo name>\n\n", cfg.Region, app, cfg.Bucket)
	sort.Slice(rows, func(i, j int) bool { return rows[i].repo < rows[j].repo })
	for _, r := range rows {
		fmt.Fprintf(out, "   %-50s %-12s AWS_ROLE_ARN=%s\n", r.repo, r.branch, r.role)
	}
	if len(other) > 0 {
		fmt.Fprintf(out, "\n   Not on GitHub, so no deploy role yet (group only): %s\n", strings.Join(other, ", "))
	}
	fmt.Fprintln(out, "\n   Each role only accepts pushes to the branch in carbon.toml. Once every workflow uses")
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

func ensureAgent(a *awscli.CLI, out io.Writer, region, instance string) error {
	fmt.Fprintf(out, "\n==> CodeDeploy agent on %s\n", instance)
	script := strings.ReplaceAll(agentScript, "__REGION__", region)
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
