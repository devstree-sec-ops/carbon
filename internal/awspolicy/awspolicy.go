// Package awspolicy builds the IAM documents carbon aws setup applies.
package awspolicy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type doc = map[string]any

func toJSON(d doc) string {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err) // only maps of strings: cannot fail
	}
	return string(b)
}

func policy(statements ...doc) string {
	return toJSON(doc{"Version": "2012-10-17", "Statement": statements})
}

// ServiceTrust lets an AWS service (codedeploy.amazonaws.com, ec2.amazonaws.com) use a role.
func ServiceTrust(service string) string {
	return policy(doc{"Effect": "Allow", "Principal": doc{"Service": service}, "Action": "sts:AssumeRole"})
}

// RevisionsRead lets the server download bundles from the bucket (and the agent installer).
func RevisionsRead(bucket, region string) string {
	return policy(doc{
		"Effect": "Allow",
		"Action": []string{"s3:GetObject", "s3:GetObjectVersion", "s3:ListBucket"},
		"Resource": []string{
			"arn:aws:s3:::" + bucket, "arn:aws:s3:::" + bucket + "/*",
			"arn:aws:s3:::aws-codedeploy-" + region, "arn:aws:s3:::aws-codedeploy-" + region + "/*",
		},
	})
}

// Lifecycle deletes bundles older than days.
func Lifecycle(days int) string {
	return toJSON(doc{"Rules": []doc{{"ID": "expire-old-revisions", "Status": "Enabled",
		"Filter": doc{}, "Expiration": doc{"Days": days}}}})
}

const githubOIDC = "token.actions.githubusercontent.com"

// OIDCProviderARN is the GitHub Actions identity provider in an account.
func OIDCProviderARN(account string) string {
	return "arn:aws:iam::" + account + ":oidc-provider/" + githubOIDC
}

// GitHubRepoTrust lets only pushes to one branch of one repo use the role.
// GitHub sends either the plain subject (repo:owner/name:ref:...) or the immutable one
// (repo:owner@ownerid/name@repoid:ref:...). The owner id pins the owner account, so a
// renamed or re-created account with the same login can't use the role.
func GitHubRepoTrust(account, owner, ownerID, repo, branch string) string {
	ref := ":ref:refs/heads/" + branch
	return policy(doc{
		"Effect":    "Allow",
		"Principal": doc{"Federated": OIDCProviderARN(account)},
		"Action":    "sts:AssumeRoleWithWebIdentity",
		"Condition": doc{
			"StringEquals": doc{githubOIDC + ":aud": "sts.amazonaws.com"},
			"StringLike": doc{githubOIDC + ":sub": []string{
				"repo:" + owner + "/" + repo + ref,
				"repo:" + owner + "@" + ownerID + "/" + repo + "@*" + ref,
			}},
		},
	})
}

// DeployOne lets a CI job upload bundles for one deployment group and deploy only that group.
func DeployOne(region, account, bucket, app, group string) string {
	arn := func(kind, name string) string {
		return fmt.Sprintf("arn:aws:codedeploy:%s:%s:%s:%s", region, account, kind, name)
	}
	return policy(
		doc{"Effect": "Allow", "Action": []string{"s3:PutObject", "s3:GetObject"},
			"Resource": "arn:aws:s3:::" + bucket + "/" + group + "/*"},
		doc{"Effect": "Allow",
			"Action": []string{"codedeploy:RegisterApplicationRevision", "codedeploy:GetApplicationRevision",
				"codedeploy:GetApplication"},
			"Resource": arn("application", app)},
		doc{"Effect": "Allow",
			"Action": []string{"codedeploy:CreateDeployment", "codedeploy:GetDeployment",
				"codedeploy:ListDeploymentTargets", "codedeploy:GetDeploymentTarget",
				"codedeploy:BatchGetDeploymentTargets"},
			"Resource": arn("deploymentgroup", app+"/"+group)},
		doc{"Effect": "Allow", "Action": "codedeploy:GetDeploymentConfig",
			"Resource": arn("deploymentconfig", "*")},
	)
}

var notIAM = regexp.MustCompile(`[^A-Za-z0-9+=,.@_-]+`)

// RoleName builds a valid IAM role name (max 64 characters) from parts.
func RoleName(parts ...string) string {
	n := notIAM.ReplaceAllString(strings.Join(parts, "-"), "-")
	if len(n) <= 64 {
		return n
	}
	h := fmt.Sprintf("%x", sha256.Sum256([]byte(n)))[:8]
	return strings.TrimRight(n[:55], "-") + "-" + h
}
