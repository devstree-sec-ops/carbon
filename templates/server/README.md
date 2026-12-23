# __SERVER__

Everything about the server **__SERVER__**: `carbon.toml` lists its projects, and `nginx/` holds its nginx config.
Every push to `main` goes live on the server. Created with [carbon](https://github.com/tejus-devstree/carbon).
Keep this repo private.

## Add a project

1. Point the domain's DNS (A record) at the server.
2. Add a `[[repo]]` block to `carbon.toml` and push it to `main`.

GitHub Actions then creates the nginx config, commits it here, gets the certificate and turns the site on.
If DNS isn't ready, that site stays off and the run fails with the reason; the other sites go live. Fix DNS and re-run it.

Until the project's own deploys are set up, two steps are done by hand:

- AWS CloudShell, with the new `carbon.toml`: `carbon aws setup`
- On the server, in this repo: `git pull && carbon clone`, which also builds and starts it

## Change nginx by hand

Edit the site's file in `nginx/sites-available/` and push. carbon never overwrites an existing file.
A site made by hand works too: add its file there, and a link to it in `nginx/sites-enabled/`.
To turn a site off, delete its link. Never edit `/etc/nginx` on the server: the next deploy refuses until it is undone.

Check your changes before pushing with `carbon check`.

## Set up the server (once)

1. Fill in `carbon.toml`: the server, the AWS account and your projects. Remove the examples you don't need.
2. Create a **private** GitHub repo and push this folder to it. The first run fails until step 3 is done.
3. In AWS CloudShell, get `carbon.toml` and run `carbon aws setup --dry-run`, then `carbon aws setup`
   (commands in carbon's README).
4. On the server: install carbon, run `sudo carbon install all`, clone this repo and run `carbon clone` in it.
   To put the sites live without GitHub, run `sudo carbon deploy` in it.
5. Re-run the deploy in GitHub Actions.
