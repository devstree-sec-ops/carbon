# carbon

Set up Ubuntu VMs:

| Where | Command | What it does |
| --- | --- | --- |
| Server, with `sudo` | `sudo carbon install all` | Installs git, nginx (+ certbot) and PostgreSQL with the latest scripts from this repo |
| Server, as `ubuntu` | `carbon clone repos.toml` | Clones every app repo into its path, on its branch |
| AWS CloudShell | `carbon aws setup` | Creates the CodeDeploy bucket, roles, application, one group and one deploy role per repo |

Every command is safe to run again: it skips what exists and never deletes anything.

## Install

**On the server** (installs to `/usr/local/bin`):

```bash
curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.sh | sudo bash
carbon --version
```

**In AWS CloudShell** (installs to `~/.local/bin`):

```bash
curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.sh | bash
carbon --version
```

`get.sh` checks the download against the release's `SHA256SUMS`.

### Upgrade

**On the server:**

```bash
sudo carbon upgrade
```

**In AWS CloudShell:**

```bash
carbon upgrade
```

To see whether there is a newer release without installing it, run `carbon upgrade --check`.
For a specific version, also to go back, add `--to`, e.g. `--to v0.1.3`.

The download is checked against `SHA256SUMS` and test-run before it replaces the current binary.
This upgrades carbon only. nginx, git and PostgreSQL are upgraded with `apt`, as usual.
v0.1.2 and older have no `upgrade` command: run the install command again once.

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

## 1. Install server software (server)

Git, nginx (with certbot) and PostgreSQL 18:

```bash
sudo carbon install all
```

To install only some of them, name them: `git`, `nginx`, `postgres`. Useful options:

| Option | What it does |
| --- | --- |
| `--dry-run` | Prints the scripts, runs nothing |
| `--pg-version 17` | Another PostgreSQL major version |
| `--ref <branch, tag or commit>` | Takes the scripts from there instead of the default branch |
| `--source embedded` | Uses the scripts built into this binary (offline) |

The scripts live in [`scripts/`](scripts) and are downloaded from GitHub, so a fix to a script works without a
new release. carbon prints the commit and the script's sha256 first.

- **git**: Ubuntu's package. `carbon clone` needs it.
- **nginx**: Ubuntu's package, plus certbot and its Route 53 plugin (for the `dev1` wildcard certificate),
  and the `/var/www/letsencrypt` webroot. The config itself comes from the server's nginx repo through CI/CD.
- **postgres**: Ubuntu's package if it has the version, otherwise the PostgreSQL apt repo. Localhost only;
  existing clusters are never touched.

## 2. Clone the repos (server)

Test access and branches first. This clones nothing:

```bash
carbon clone repos.toml --check
```

Then clone:

```bash
carbon clone repos.toml
```

Add `--only bucket-backend,Bucket` to clone just those repos. Existing folders are skipped.
If `[server] user` is set, carbon only clones as that user.

Clones use **your own token** by default. carbon asks once per run, and only if something is left to clone.
It asks a second time only if a GitLab repo needs cloning, since that needs a GitLab token.
The token stays in memory: carbon never writes it to disk or `.git/config`.

To skip the question, set `GH_TOKEN` / `GL_TOKEN`, be logged in with `gh`, or put the token in a file:

```bash
(umask 077; touch .env)
nano .env
```

Add the line `GH_TOKEN=ghp_...` (and `GL_TOKEN=...` for GitLab), then:

```bash
carbon clone repos.toml --env .env
```

Delete the file once the clones are done: it is a stored token.
`auth = "ssh"` (or `--auth ssh`) uses your SSH keys instead.

## 3. Set up CodeDeploy (AWS CloudShell)

Upload your `repos.toml` to CloudShell, then create the settings file and fill in the account, region, bucket,
role names and GitHub owners:

```bash
curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/.env.template -o .env
nano .env
```

Dry run: reads AWS and prints every change, changes nothing:

```bash
carbon aws setup --env .env --repos repos.toml --dry-run
```

If that looks right, apply it:

```bash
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

Tests include clone against local git repos and aws setup against a fake `aws`:

```bash
go test ./...
go build -o bin/carbon .
```

To release, push a tag. The release workflow builds and publishes the binaries:

```bash
git tag vX.Y.Z
git push origin vX.Y.Z
```

Layout: `cmd/` (one file per command), `internal/repos` (repos.toml, csv import), `internal/awspolicy` (IAM documents),
`internal/awscli` (runs `aws`, dry-run), `internal/envfile`, `scripts/` (install scripts).
