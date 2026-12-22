# carbon

Sets up a Devstree dev server with three commands:

| Where | Command | What it does |
| --- | --- | --- |
| Server, as `ubuntu` | `carbon clone repos.toml` | Clones every app repo into its path, on its branch |
| Server, with `sudo` | `sudo carbon install all` | Installs git, nginx (+ certbot) and PostgreSQL with the latest scripts from this repo |
| AWS CloudShell | `carbon aws setup` | Creates the CodeDeploy bucket, roles, application, one group and one deploy role per repo |

Every command is safe to run again: it skips what exists and never deletes anything.

## Install

```bash
URL=https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.sh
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

### Upgrade

```bash
carbon upgrade --check             # is there a newer release? changes nothing
sudo carbon upgrade                # server (CloudShell: without sudo)
sudo carbon upgrade --to v0.1.2    # a specific version, also to go back
```

The download is checked against `SHA256SUMS` and test-run before it replaces the current binary.
This upgrades carbon only. nginx, git and PostgreSQL are upgraded with `apt`, as usual.
v0.1.2 and older have no `upgrade` command: run `get.sh` again once.

## repos.toml

One file per server lists its app repos. [`repos.toml.example`](repos.toml.example) shows every field.

```toml
[server]
user           = "ubuntu"
codedeploy_app = "devstree-dev"

[defaults]
branch = "development"

[[repo]]
repo = "divyesh-devstree/bucket-backend"
path = "/home/ubuntu/project/backend/bucket-backend"
type = "node-pm2"
port = 8888
```

| Field | Required | Meaning |
| --- | --- | --- |
| `repo` | yes | `owner/name` for GitHub, or the `https://` URL for GitLab (no token in it) |
| `path` | yes | Clone location on the server |
| `branch` | yes, here or in `[defaults]` | Cloned branch, and the only branch that can deploy |
| `name` | no | Deployment group and role name. Default: the repo name. Must be unique |
| `type` | no | `node-pm2`, `nextjs-pm2`, `static` or `docker`: picks the deploy template |
| `port` | no | Port the app listens on. Two repos can't share one |
| `node_version` | no | Node version to build and run with, e.g. `"22"` |
| `auth` | no | `token` (default) or `ssh` |
| `deploy` | no | `false`: clone only, no CodeDeploy group or role |
| `archived` | no | `true`: kept for the record, skipped by every command |
| `owner` | no | Who to ask about the app |
| `pm2_apps`, `static_src`, `static_target` | no | For today's deploy hooks |

`[defaults]` can set `branch`, `auth`, `type` and `node_version` for every repo.
A misspelt or unknown field is an error, and carbon lists every problem in the file before it does anything.

Coming from `codedeploy-setup`'s `repos.csv`? Convert it once:

```bash
carbon import repos.csv --server-name devstree-development-001 --codedeploy-app devstree-dev -o repos.toml
```

## 1. Clone the repos (server)

```bash
carbon clone repos.toml --check     # test access and branches, clone nothing
carbon clone repos.toml             # asks for your GitHub token once
carbon clone repos.toml --only bucket-backend
```

Clones use **your own token** by default. carbon asks once per run, and only if something is left to clone.
It asks a second time only if a GitLab repo needs cloning, since that needs a GitLab token.
The token stays in memory: carbon never writes it to disk or `.git/config`.
To skip the question, pass a file with `--env`, set `GH_TOKEN` / `GL_TOKEN`, or be logged in with `gh`:

```bash
# .env, chmod 600, never committed:   GH_TOKEN=ghp_...   (and GL_TOKEN=... for GitLab)
carbon clone repos.toml --env .env
```

The file is a stored token, so delete it once the clones are done.
`auth = "ssh"` (or `--auth ssh`) uses your SSH keys instead.

Existing folders are skipped. If `[server] user` is set, carbon only runs as that user.

## 2. Install server software (server)

```bash
sudo carbon install all                      # git, nginx + certbot, PostgreSQL 18
sudo carbon install git                      # only git, enough for carbon clone
sudo carbon install postgres --pg-version 18
carbon install nginx --dry-run               # print the script that would run
sudo carbon install nginx --source embedded  # the copy built into this binary (offline)
```

The scripts live in [`scripts/`](scripts). By default carbon downloads them from the default branch on GitHub (`--ref` picks another),
so a fix to a script works without a new release. It prints the commit and the script's sha256 first.
Private repo: run with `sudo -E` and `GITHUB_TOKEN` set.

- **git**: from apt (Ubuntu) or dnf (Amazon Linux). The other two only support Ubuntu.
- **nginx**: Ubuntu's package, plus certbot and its Route 53 plugin (for the `dev1` wildcard certificate),
  and the `/var/www/letsencrypt` webroot. The config itself comes from the server's nginx repo through CI/CD.
- **postgres**: Ubuntu's package if it has the version, otherwise the PostgreSQL apt repo. Localhost only;
  existing clusters are never touched.

## 3. Set up CodeDeploy (AWS CloudShell)

```bash
cp .env.template .env && nano .env           # account, region, bucket, role names, GitHub owners
carbon aws setup --env .env --repos repos.toml --dry-run   # reads AWS, prints every change
carbon aws setup --env .env --repos repos.toml
```

It creates what's missing:

- S3 bucket for bundles: private, bundles expire after `BUNDLE_RETENTION_DAYS`
- CodeDeploy service role; bucket read and SSM access on the server's existing role; the server tag
- CodeDeploy application and one deployment group per repo (except `deploy = false`)
- **One deploy role per GitHub repo** (`gh-deploy-<app>-<repo>`). It accepts only pushes to that repo's
  branch from `repos.toml`, and can only deploy to that repo's group. The old shared role trusted every repo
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

Layout: `cmd/` (one file per command), `internal/repos` (repos.toml, csv import), `internal/awspolicy` (IAM documents),
`internal/awscli` (runs `aws`, dry-run), `internal/envfile`, `scripts/` (install scripts).
