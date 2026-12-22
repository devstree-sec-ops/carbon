#!/usr/bin/env python3
"""Repo rules for the nginx config. Runs on every pull request; exit code 1 on any error.

    python3 ci/lint.py            (from the repo root)

What it checks, and why:
  - sites-enabled holds only links named <domain>.conf to ../sites-available/<project>/<same name>
    (nginx loads only *.conf there; a dangling link fails nginx -t on the server)
  - sites-available/<project>/<domain>.conf: the file is named after its first server_name (wildcard: wildcard.<rest>)
  - no domain is served by two enabled files
  - every port-80 block keeps the Let's Encrypt challenge path, or certificates stop renewing
  - every port-443 block has its own certificate: /etc/letsencrypt/live/<one of its names>/
  - only if ci/legacy-domains.txt exists: a devstree.in name is <app>.dev1.devstree.in, or listed in that file
  - no root under /home (nginx cannot read there; and a repo folder as web root publishes .env and .git)
  - every domain in carbon.toml has a site file (carbon nginx creates it)
  - no path from the old layout (/etc/nginx/base, /etc/nginx/projects)
Warnings (do not fail): an upstream port used by two enabled files; a port or folder that differs from carbon.toml.
"""
import os
import re
import sys
import tomllib

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "deploy"))
import sites  # noqa: E402

NG = os.path.join(ROOT, "nginx")
AV = os.path.join(NG, "sites-available")
DEV1 = re.compile(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?\.dev1\.devstree\.in$")
errors, warnings = [], []


def rel(p):
    return os.path.relpath(p, ROOT)


def err(where, msg):
    errors.append(f"{where}: {msg}")


def legacy():
    p = os.path.join(ROOT, "ci", "legacy-domains.txt")
    return {l.strip() for l in open(p) if l.strip() and not l.startswith("#")} if os.path.exists(p) else None


LEGACY = legacy()


def check_file(path):
    where = rel(path)
    text = open(path, encoding="utf-8", errors="replace").read()
    if re.search(r"/etc/nginx/(base|projects)/", sites.strip_comments(text)):
        err(where, "uses an old path (/etc/nginx/base or /etc/nginx/projects); use /etc/nginx/snippets/...")
    blocks = sites.parse(path)
    if not blocks:
        return err(where, "no server { } block")
    first = blocks[0]["names"][0] if blocks[0]["names"] else None
    want = (first.replace("*.", "wildcard.", 1) + ".conf") if first else None
    if want and os.path.basename(path) != want:
        err(where, f"file must be named {want} (after its first server_name)")
    for b in blocks:
        names = b["names"]
        if not names:
            err(where, "a server block has no server_name")
            continue
        for n in names if LEGACY is not None else []:
            if n.endswith(".dev1.devstree.in"):
                if not DEV1.match(n):
                    err(where, f"{n}: dev1 names are one level only (<app>.dev1.devstree.in, letters, digits, -)")
            elif re.search(r"(^|\.)devstree\.in$", n) and n not in LEGACY:
                err(where, f"{n}: new devstree.in names must be <app>.dev1.devstree.in")
        if b["http"] and not any(i.endswith("/snippets/acme-challenge.conf") for i in b["includes"]):
            err(where, f"{names[0]}: the port-80 block must include /etc/nginx/snippets/acme-challenge.conf")
        if b["https"]:
            if not b["certs"]:
                err(where, f"{names[0]}: listen 443 without a certificate")
            for c in b["certs"]:
                m = sites.LIVE.match(c)
                if not m or m.group(1) not in names:
                    err(where, f"{c}: must be /etc/letsencrypt/live/<one of this block's names>/fullchain.pem|privkey.pem")
        for r in b["roots"]:
            if r.startswith("/home"):
                err(where, f"root {r}: nginx cannot read /home; publish the build to /var/www/html/<folder>")


def check_carbon(files):
    """Compare carbon.toml with the site files. files: file name -> path."""
    p = os.path.join(ROOT, "carbon.toml")
    if not os.path.exists(p):
        return
    try:
        repos = tomllib.load(open(p, "rb")).get("repo", [])
    except tomllib.TOMLDecodeError as e:
        return err("carbon.toml", str(e))
    for r in repos:
        d = r.get("domain")
        if not d or r.get("archived"):
            continue
        path = files.get(d + ".conf")
        if not path:
            err("carbon.toml", f"{d} has no site file: run carbon nginx and commit the result")
            continue
        blocks = sites.parse(path)
        if r.get("type") == "static":
            what, want = "static_target", r.get("static_target")
            have = {x.strip("\"'") for b in blocks for x in b["roots"]}
        else:
            what, want = "port", str(r.get("port"))
            found = (re.match(r"^https?://(?:127\.0\.0\.1|localhost):(\d+)", x) for b in blocks for x in b["proxies"])
            have = {m.group(1) for m in found if m}
        if have and want not in have:
            warnings.append(f"{d}: carbon.toml says {what} {want}, {rel(path)} uses {', '.join(sorted(have))}")


def main():
    # sites-available layout; a file name can be enabled only once, so it must be unique across projects
    names_seen = {}
    for project in sorted(os.listdir(AV)) if os.path.isdir(AV) else []:
        pdir = os.path.join(AV, project)
        if not os.path.isdir(pdir) or not re.match(r"^[a-z0-9-]+$", project):
            err(rel(pdir), "sites-available holds only project folders named a-z, 0-9, -")
            continue
        for f in sorted(os.listdir(pdir)):
            p = os.path.join(pdir, f)
            if f.endswith(".md"):
                continue
            if not f.endswith(".conf") or not os.path.isfile(p) or os.path.islink(p):
                err(rel(p), "only <domain>.conf files (and .md notes) belong in a project folder")
                continue
            if f in names_seen:
                err(rel(p), f"{rel(names_seen[f])} has the same file name; a domain belongs to one project")
            names_seen.setdefault(f, p)
            check_file(p)
    check_carbon(names_seen)

    # sites-enabled: links only, no domain twice
    seen, ports = {}, {}
    for name, path in sites.enabled(NG):
        where = f"nginx/sites-enabled/{name}"
        if not name.endswith(".conf"):
            err(where, "nginx loads only *.conf here; name the link <domain>.conf")
            continue
        if path is None:
            err(where, "must be a link to ../sites-available/<project>/<domain>.conf")
            continue
        if not path.startswith(AV + os.sep) or os.path.basename(path) != name:
            err(where, f"must point to ../sites-available/<project>/{name}")
            continue
        if not os.path.isfile(path):
            err(where, f"points to a missing file ({rel(path)})")
            continue
        for b in sites.parse(path):
            for n in b["names"]:
                if n in seen and seen[n] != path:
                    err(where, f"{n} is also served by {rel(seen[n])}")
                seen.setdefault(n, path)
            for p in b["proxies"]:
                m = re.match(r"^https?://(127\.0\.0\.1|localhost):(\d+)", p)
                if m:
                    ports.setdefault(m.group(2), set()).add(rel(path))
    for port, files in sorted(ports.items()):
        if len(files) > 1:
            warnings.append(f"port {port} is used by {len(files)} enabled files: {', '.join(sorted(files))}")

    gh = os.environ.get("GITHUB_ACTIONS") == "true"
    for w in warnings:
        print(f"::warning::{w}" if gh else f"WARN   {w}")
    for e in errors:
        print(f"::error::{e}" if gh else f"ERROR  {e}")
    print(f"{len(seen)} enabled names, {len(errors)} errors, {len(warnings)} warnings")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
