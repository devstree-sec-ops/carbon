# carbon

Set up Ubuntu VMs:

| Where | Command | What it does |
| --- | --- | --- |
| Your machine | `carbon new server <owner>/<name>` | Creates the repo of a new server: `carbon.toml`, nginx config and CI/CD |
| Server, with `sudo` | `sudo carbon install all` | Installs git, Node.js, PM2, pnpm, nginx (+ certbot) and PostgreSQL with the latest scripts from this repo |
| Server, as `ubuntu` | `carbon clone` | Clones every app repo into its path, builds it and starts it |
| The server's repo | `carbon nginx` | Creates the nginx config of every project with a `domain` |
| Server, with `sudo` | `sudo carbon deploy` | Puts the nginx config live and gets the certificates |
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

### Upgrade

**On the server:**

```bash
sudo carbon upgrade
```

**In AWS CloudShell:**

```bash
carbon upgrade
```

## carbon.toml

One file per server: the server, its AWS account and its repos. It lives in the server's own private repo.

**The server already has a repo:** add a `[[repo]]` block for each new project and push.

**A new server:** create its repo, then fill in `carbon.toml`:

```bash
carbon new server devstree-owner/acme-production
```

`carbon.toml` has one example of each type:

| Project | Type | Port |
| --- | --- | --- |
| `admin-panel` | `static` | none, nginx serves the build |
| `web` | `nextjs-pm2` | 3000 |
| `api-server` | `node-pm2` | 4000 |

Use the same file on the server and in CloudShell. It holds no passwords, tokens or AWS keys.

<details>
<summary>Optional fields</summary>

| Section | Field | Default |
| --- | --- | --- |
| `[server]` | `repo` | none; the server's own repo, gets a deploy role too |
| `[server]` | `codedeploy_app` | The server's `name` |
| `[aws]` | `bucket` | `devstree-codedeploy-<account_id>-<region>` |
| `[aws]` | `retention_days` | `30` |
| `[aws]` | `service_role` | `CodeDeployServiceRole` |
| `[aws]` | `ec2_role` | `DevstreeDevEC2Role`, only used if the server has no role yet |
| `[aws]` | `role_prefix` | `gh-deploy` |
| `[server]` | `public_ip` | none; CI warns when a new domain doesn't point to it |
| `[[repo]]` | `domain` | none; `carbon nginx` creates its site |
| `[[repo]]` | `node_version` | The server's Node.js |
| `[[repo]]` | `auth` | `token`; `ssh` uses your SSH keys |
| `[[repo]]` | `deploy` | `true`; `false` clones only |
| `[[repo]]` | `archived` | `false`; `true` skips the repo everywhere |
| `[[repo]]` | `pm2_apps` | none |

`[defaults]` can set `branch`, `type`, `auth` and `node_version` for every repo.
`repo` is `owner/name` for GitHub, or the `https://` URL for GitLab.

</details>

## 1. Install server software (server)

Git, Node.js (previous LTS, through nvm), PM2, pnpm, nginx (with certbot) and PostgreSQL 18:

```bash
sudo carbon install all
```

To install only some of them, name them: `git`, `node`, `nginx`, `postgres`. Useful options:

| Option | What it does |
| --- | --- |
| `--dry-run` | Prints the scripts, runs nothing |
| `--node-version lts` | The latest LTS instead of the previous one, or a version like `24` |
| `--pg-version 17` | Another PostgreSQL major version |
| `--ref <branch, tag or commit>` | Takes the scripts from there instead of the default branch |
| `--source embedded` | Uses the scripts built into this binary (offline) |

## 2. Clone the repos (server)

Run these in the folder that holds `carbon.toml`. Test access and branches first. This clones nothing:

```bash
carbon clone --check
```

Then clone. Each new clone is also built and started, if `carbon.toml` says how:

```bash
carbon clone
```

| Field | What it does | Example |
| --- | --- | --- |
| `build` | Installs and builds, in the project's folder | `pnpm install --frozen-lockfile && pnpm run build` |
| `start` | Starts or reloads the app. carbon then waits for its `port` to answer | `pnpm run start:prod` |

A `static` site has no `start`: its build (`static_src`) is copied to `static_target` instead, replacing what is there.

After a `git pull`, or after fixing a project that failed, build and start again:

```bash
carbon start --only api-server
```

Leave out `--only` for all projects. A project with an `.env.example` but no `.env` is not started until you create it.

## 3. Create the nginx config (server's repo)

CI does this on every push, for each project with a `domain`. To see or edit the config first, run it yourself:

```bash
carbon nginx
```

It creates the HTTPS config of each new domain. Existing files are never changed, so edit them freely.
Point DNS at the server, check, then commit and push:

```bash
carbon check
```

## 4. Put the sites live (server)

In the server's repo, on the server:

```bash
sudo carbon deploy
```

It backs up `/etc/nginx`, installs the repo's config, gets a certificate for each new site and turns it on. If nginx
refuses the config, or a working site stops working, the backup is put back. A site whose DNS isn't ready stays off.
Never edit `/etc/nginx` by hand: the next deploy refuses until the change is in the repo.

With CodeDeploy set up (below), GitHub Actions runs this on every push to `main`.

## 5. Set up CodeDeploy (AWS CloudShell)

Get `carbon.toml` from the server's repo. Change the first line to yours, and use a token that can read it:

```bash
REPO=devstree-owner/dev-server
read -rsp 'GitHub token: ' T; echo
curl -fsSL -H "Authorization: Bearer $T" -H "Accept: application/vnd.github.raw+json" \
  "https://api.github.com/repos/$REPO/contents/carbon.toml?ref=main" -o carbon.toml
unset T
```

The dry run reads AWS and prints every change, but changes nothing:

```bash
carbon aws setup --dry-run
```

If that looks right, apply it:

```bash
carbon aws setup
```

It creates what's missing:

- S3 bucket for bundles: private, bundles expire after `retention_days`
- CodeDeploy service role; bucket read and SSM access on the server's existing role; the server tag
- CodeDeploy application and one deployment group per repo (except `deploy = false`)
- **One deploy role per GitHub repo** (`gh-deploy-<app>-<repo>`). It accepts only pushes to that repo's
  branch from `carbon.toml`, and can only deploy to that repo's group. The old shared role trusted every repo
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

Layout: `cmd/` (one file per command), `internal/repos` (carbon.toml), `internal/server` (check and deploy nginx),
`internal/sites` (reads nginx files), `internal/awspolicy` (IAM documents),
`internal/awscli` (runs `aws`, dry-run), `internal/envfile`, `scripts/` (install scripts).
