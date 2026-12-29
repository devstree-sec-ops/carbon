# carbon

Set up Ubuntu VMs:

| Where | Command | What it does |
| --- | --- | --- |
| Your machine | `carbon new server <owner>/<name>` | Creates and pushes the private repo of a new server: `carbon.toml`, nginx config and CI/CD |
| Server, with `sudo` | `sudo carbon install all` | Installs git, Node.js, PM2, pnpm, Docker, nginx (+ certbot) and PostgreSQL with the latest scripts from this repo |
| Server, as `ubuntu` | `carbon clone` | Clones every app repo into its path, builds it and starts it |
| The server's repo | `carbon nginx` | Creates the nginx config of every project with a `domain` |
| Server, with `sudo` | `sudo carbon deploy` | Puts the nginx config live and gets the certificates |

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

**On a Mac or Linux laptop:**

```bash
curl -fsSL https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.sh | sudo bash
carbon --version
```

**On a Windows laptop**, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.ps1 | iex
```

On a laptop, use carbon for the server's repo: `carbon new server`, `carbon nginx` and `carbon check`.
`install`, `clone`, `start` and `deploy` run on the Ubuntu server.

### Upgrade

**On the server, a Mac or Linux:**

```bash
sudo carbon upgrade
```

**In AWS CloudShell or on Windows:**

```bash
carbon upgrade
```

## carbon.toml

One file per server: the server, its AWS account and its repos. It lives in the server's own private repo.

**The server already has a repo:** add a `[[repo]]` block for each new project and push.

**A new server:** create its private GitHub repo, then fill in `carbon.toml`. This needs the
[gh](https://cli.github.com) command, logged in with `gh auth login`:

```bash
carbon new server devstree-owner/acme-production
```

Each project has a `type`, which says what runs it:

| Type | For | Needs |
| --- | --- | --- |
| `pm2` | Any Node.js app: NestJS, Express, Next.js | `start` to run it, `port` |
| `docker` | Anything with a Dockerfile or compose file | `start` (required), `port` |
| `static` | A frontend build served by nginx | `static_src` and `static_target`, no `start` |

```toml
[[repo]]
repo   = "devstree-owner/reports"
branch = "main"
path   = "/home/ubuntu/project/reports"
type   = "docker"
port   = 5000
start  = "docker compose up -d --build"
```

In the compose file, publish the port on localhost only (`"127.0.0.1:5000:5000"`): nginx is the way in.

### The same repo twice (dev and staging)

Add a block for each copy, with its own `name`, `path`, `port` and `domain`. `branch` can differ:

```toml
[[repo]]
name   = "api-dev"
repo   = "devstree-owner/api-server"
branch = "development"
path   = "/home/ubuntu/project/api-dev"
type   = "pm2"
port   = 4000
build  = "pnpm install --frozen-lockfile && pnpm run build"
start  = "pnpm run start:prod"
domain = "api-dev.example.com"

[[repo]]
name   = "api-staging"
repo   = "devstree-owner/api-server"
branch = "staging"
path   = "/home/ubuntu/project/api-staging"
type   = "pm2"
port   = 4001
build  = "pnpm install --frozen-lockfile && pnpm run build"
start  = "pnpm run start:prod"
domain = "api-staging.example.com"
```

carbon passes `PORT` and `CARBON_NAME` to `build` and `start`. The project has to use them instead of fixed values,
or the second copy replaces the first. In `ecosystem.config.cjs`:

```js
name: `${process.env.CARBON_NAME ?? 'api-server'}:${process.env.PORT ?? 4000}`,
env: { PORT: process.env.PORT ?? 4000 },
```

In a compose file, use `"127.0.0.1:${PORT}:5000"` and no `container_name`.

### Template

The template has three example projects:

| Project | Type | Port |
| --- | --- | --- |
| `admin-panel` | `static` | none, nginx serves the build |
| `web` | `pm2` | 3000 |
| `api-server` | `pm2` | 4000 |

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

Git, Node.js (previous LTS, through nvm), PM2, pnpm, Docker, nginx (with certbot) and PostgreSQL 18:

```bash
sudo carbon install all
```

To install only some of them, name them: `git`, `node`, `docker`, `nginx`, `postgres`.

Docker: the user who ran `sudo` may then use it without `sudo`, which is as good as root access. **Log out and back in
once** after installing, before `carbon clone`.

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