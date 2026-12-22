#!/usr/bin/env python3
"""Read the site files of this repo (or of /etc/nginx on the server). Used by ci/lint.py and deploy/deploy.sh.

    sites.py certs <nginx-dir>   certificate names the enabled sites use (/etc/letsencrypt/live/<name>/), one per line
    sites.py cert-sites <nginx-dir>   "<certificate name> <sites-enabled entry>", one per line
    sites.py smoke <nginx-dir>   one line per enabled domain: <domain> <http|https> <proxy|static>

<nginx-dir> is the repo's nginx/ folder, or /etc/nginx. Only the standard library is used.
"""
import os
import re
import sys

LIVE = re.compile(r"^/etc/letsencrypt/live/([^/]+)/(fullchain|privkey)\.pem$")


def strip_comments(text):
    out = []
    for line in text.splitlines():
        quote = None
        for i, ch in enumerate(line):
            if quote:
                if ch == quote:
                    quote = None
            elif ch in "\"'":
                quote = ch
            elif ch == "#":
                line = line[:i]
                break
        out.append(line)
    return "\n".join(out)


def server_blocks(text):
    """Top-level `server { ... }` blocks, comments removed. Returns the inner text of each."""
    text = strip_comments(text)
    blocks, i = [], 0
    for m in re.finditer(r"(?m)^\s*server\s*\{", text):
        if m.start() < i:
            continue
        depth, j = 0, m.end() - 1
        while j < len(text):
            if text[j] == "{":
                depth += 1
            elif text[j] == "}":
                depth -= 1
                if depth == 0:
                    break
            j += 1
        blocks.append(text[m.end():j])
        i = j
    return blocks


def directives(block, name):
    """Arguments of every `name ...;` in a block (any depth), as strings."""
    return [m.group(1).strip() for m in re.finditer(r"(?m)(?:^|[;{}])\s*" + name + r"\s+([^;{}]*);", block)]


def parse(path):
    """One dict per server block of the file."""
    out = []
    for b in server_blocks(open(path, encoding="utf-8", errors="replace").read()):
        listens = directives(b, "listen")
        out.append(dict(
            names=[n for d in directives(b, "server_name") for n in d.split()],
            http=any(re.match(r"^(\[::\]:)?80(\s|$)", l) for l in listens),
            https=any(re.match(r"^(\[::\]:)?443(\s|$)", l) for l in listens),
            includes=directives(b, "include"),
            certs=directives(b, "ssl_certificate") + directives(b, "ssl_certificate_key"),
            roots=directives(b, "root"),
            proxies=directives(b, "proxy_pass"),
            text=b,
        ))
    return out


def link_target(entry):
    """Where a sites-enabled entry points. A link checked out as a plain file (git on Windows) holds the path as text."""
    if os.path.islink(entry):
        return os.readlink(entry)
    if os.path.isfile(entry) and os.path.getsize(entry) < 512:
        t = open(entry, encoding="utf-8", errors="replace").read().strip()
        if t.startswith("../sites-available/") and "\n" not in t:
            return t
    return None


def enabled(nginx_dir):
    """(entry name, resolved file path or None) for every entry in sites-enabled, sorted."""
    en = os.path.join(nginx_dir, "sites-enabled")
    out = []
    for name in sorted(os.listdir(en)) if os.path.isdir(en) else []:
        t = link_target(os.path.join(en, name))
        out.append((name, os.path.normpath(os.path.join(en, t)) if t else None))
    return out


def cert_sites(nginx_dir):
    """(certificate name, sites-enabled entry) pairs."""
    pairs = set()
    for entry, path in enabled(nginx_dir):
        if path and os.path.isfile(path):
            for b in parse(path):
                for c in b["certs"]:
                    m = LIVE.match(c)
                    if m:
                        pairs.add((m.group(1), entry))
    return sorted(pairs)


def cert_names(nginx_dir):
    return sorted({c for c, _ in cert_sites(nginx_dir)})


def smoke_list(nginx_dir):
    rows = {}
    for _, path in enabled(nginx_dir):
        if not (path and os.path.isfile(path)):
            continue
        for b in parse(path):
            kind = "static" if b["roots"] else "proxy"
            for n in b["names"]:
                if "*" in n or n == "_":
                    continue
                prev = rows.get(n)
                if b["https"]:
                    rows[n] = ("https", kind)
                elif prev is None:
                    rows[n] = ("http", kind)
    return [f"{d} {s} {k}" for d, (s, k) in sorted(rows.items())]


if __name__ == "__main__":
    if len(sys.argv) != 3 or sys.argv[1] not in ("certs", "cert-sites", "smoke"):
        sys.exit(__doc__)
    if sys.argv[1] == "certs":
        lines = cert_names(sys.argv[2])
    elif sys.argv[1] == "cert-sites":
        lines = [f"{c} {e}" for c, e in cert_sites(sys.argv[2])]
    else:
        lines = smoke_list(sys.argv[2])
    if lines:
        print("\n".join(lines))
