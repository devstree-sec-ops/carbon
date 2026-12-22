# carbon

Sets up a Devstree dev server with three commands:

| Where | Command | What it does |
| --- | --- | --- |
| Server, as `ubuntu` | `carbon clone repos.csv` | Clones every app repo in the csv into its folder, on its branch |
| Server, with `sudo` | `sudo carbon install all` | Installs nginx (+ certbot) and PostgreSQL with the latest scripts from this repo |
| AWS CloudShell | `carbon aws setup` | Creates the CodeDeploy bucket, roles, application, one group and one deploy role per repo |

Every command is safe to run again: it skips what exists and never deletes anything.

## Install

```bash
URL=https://raw.githubusercontent.com/tejus-devstree/carbon/main/get.sh
curl -fsSL $URL | sudo bash      # server: installs to /usr/local/bin
curl -fsSL $URL | bash           # CloudShell: installs to ~/.local/bin
carbon --version
```

While the repo is private, read the token without echoing it, and pass it along:

```bash
read -rsp 'GitHub token: ' GITHUB_TOKEN; export GITHUB_TOKEN; echo
curl -fsSL -H "Authorization: Bearer $GITHUB_TOKEN" $URL | sudo -E bash
```

`get.sh` checks the download against the release's `SHA256SUMS`. Pick a version with `CARBON_VERSION=v0.1.0`.

## repos.csv

One file lists the server's app repos. `clone` uses the first three columns, `aws setup` uses `repo` and `branch`.

```csv
repo,branch,app_dir,pm2_apps,static_src,static_target
divyesh-devstree/bucket-backend,development,/home/ubuntu/project/backend/bucket-backend,bucket-backend:8888,,
pavandeepdev/nexa-admin,main,/home/ubuntu/project/frontend/nexa-admin,nexa-admin:7742,,
https://git.devstree.in/team/e-47-punch-in.git,main,/home/ubuntu/project/backend/e-47-punch-in,,,
```

| Column | Value |
| --- | --- |
| `repo` | `owner/name` for GitHub, or the `https://` URL for GitLab (no token in it) |
| `branch` | Branch that is cloned and deploys on push |
| `app_dir` | App folder on the server (absolute path) |
| `pm2_apps`, `static_src`, `static_target` | Optional, for the deploy hooks; `-` or empty means none |

Lines starting with `#` are ignored. Repo names must be unique: they become the deployment group names.
carbon checks the whole file first and lists every problem before it does anything.

## 1. Clone the repos (server)

```bash
carbon clone repos.csv --check     # test access and branches, clone nothing
carbon clone repos.csv             # asks for a GitHub token (and a GitLab token if needed)
carbon clone repos.csv --only bucket-backend
carbon clone repos.csv --auth ssh  # use the user's SSH keys (deploy keys) instead of tokens
```

Tokens stay in memory: they are never written to disk or `.git/config`, so the runbook rule holds.
Set `GH_TOKEN` / `GL_TOKEN` to skip the questions. Existing folders are skipped. Run it as `ubuntu`, not root.

## 2. Install server software (server)

```bash
sudo carbon install all                      # nginx + certbot, PostgreSQL 18
sudo carbon install postgres --pg-version 18
carbon install nginx --dry-run               # print the script that would run
sudo carbon install nginx --source embedded  # the copy built into this binary (offline)
```

The scripts live in [`scripts/`](scripts). By default carbon downloads them from GitHub at `--ref main`,
so a fix to a script works without a new release. It prints the commit and the script's sha256 first.
Private repo: run with `sudo -E` and `GITHUB_TOKEN` set.

- **nginx**: Ubuntu's package, plus certbot and its Route 53 plugin (for the `dev1` wildcard certificate),
  and the `/var/www/letsencrypt` webroot. The config itself comes from the server's nginx repo through CI/CD.
- **postgres**: Ubuntu's package if it has the version, otherwise the PostgreSQL apt repo. Localhost only;
  existing clusters are never touched.

## 3. Set up CodeDeploy (AWS CloudShell)

```bash
cp .env.template .env && nano .env           # same values as codedeploy-setup's .env
carbon aws setup --env .env --repos repos.csv --dry-run   # reads AWS, prints every change
carbon aws setup --env .env --repos repos.csv
```

It creates what's missing:

- S3 bucket for bundles: private, bundles expire after `BUNDLE_RETENTION_DAYS`
- CodeDeploy service role; bucket read and SSM access on the server's existing role; the server tag
- CodeDeploy application and one deployment group per repo
- **One deploy role per GitHub repo** (`gh-deploy-<app>-<repo>`). It accepts only pushes to that repo's
  branch from the csv, and can only deploy to that repo's group. The old shared role trusted every repo
  of 5 accounts and could deploy anywhere; carbon leaves it alone, so delete it once every workflow
  uses its own role.
- The CodeDeploy agent, through SSM, if it isn't running. It is only restarted when it was just
  installed or its config changed, so a re-run doesn't break a deployment in progress.

At the end it prints each repo's `AWS_ROLE_ARN` for its workflow.
GitLab repos get a deployment group but no deploy role yet.

## Development

```bash
go test ./...                       # includes clone against local git repos and aws setup against a fake aws
go build -o bin/carbon .
git tag v0.1.0 && git push --tags   # the release workflow builds and publishes the binaries
```

Layout: `cmd/` (one file per command), `internal/repos` (csv), `internal/awspolicy` (IAM documents),
`internal/awscli` (runs `aws`, dry-run), `internal/envfile`, `scripts/` (install scripts).
