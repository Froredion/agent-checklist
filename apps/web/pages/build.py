#!/usr/bin/env python3
"""Builds the plain text pages (pricing, guides, comparisons) into ../public, plus sitemap.xml.

Each pages/<slug>.html starts with a header block, then the page body (HTML):

    title: Agent Ping pricing
    description: One line for search results and AI answers.
    updated: 2026-12-03
    ---
    <h1>...</h1>

Run: python3 apps/web/pages/build.py   (stdlib only). Then deploy apps/web as usual.
"""
import html, pathlib

HERE = pathlib.Path(__file__).resolve().parent
PUBLIC = HERE.parent / "public"
SITE = "https://agent-ping.com"

TEMPLATE = """<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{title}</title>
<meta name="description" content="{description}">
<link rel="canonical" href="{url}">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="/page.css">
<meta property="og:type" content="article">
<meta property="og:site_name" content="Agent Ping">
<meta property="og:url" content="{url}">
<meta property="og:title" content="{title}">
<meta property="og:description" content="{description}">
<meta property="og:image" content="{site}/og.png">
<meta name="twitter:card" content="summary_large_image">
<!-- Built by apps/web/pages/build.py from pages/{slug}.html. Edit that file, not this one. -->
</head>
<body>
<header class="site">
  <a class="brand" href="/"><img src="/app-icon.png" alt="">Agent Ping</a>
  <nav><a href="/pricing">Pricing</a><a href="/compare">Compare</a><a href="https://docs.agent-ping.com">Docs</a><a href="https://github.com/Froredion/agent-ping">GitHub</a></nav>
</header>
<main>
{body}
<p class="updated">Last updated {updated}.</p>
</main>
<footer class="site">
  <a href="/">Agent Ping</a><a href="/pricing">Pricing</a><a href="/claude-code-notifications">Claude Code notifications</a><a href="/codex-notifications">Codex notifications</a><a href="/compare">Compare tools</a><a href="/team-agent-alerts">Teams</a><a href="/claude-code-notifications-windows">Windows</a><a href="https://docs.agent-ping.com">Docs</a><a href="/privacy">Privacy</a>
</footer>
</body>
</html>
"""

def main():
    urls = [(SITE + "/", None)]
    for src in sorted(HERE.glob("*.html")):
        head, body = src.read_text().split("\n---\n", 1)
        meta = dict(line.split(": ", 1) for line in head.strip().splitlines())
        slug = src.stem
        url = f"{SITE}/{slug}"
        out = TEMPLATE.format(title=html.escape(meta["title"]), description=html.escape(meta["description"]),
                              updated=meta["updated"], url=url, site=SITE, slug=slug, body=body.strip())
        (PUBLIC / f"{slug}.html").write_text(out)
        urls.append((url, meta["updated"]))
        print("built", slug)
    lines = ['<?xml version="1.0" encoding="UTF-8"?>', '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">']
    for url, updated in urls:
        lines.append(f"  <url><loc>{url}</loc>" + (f"<lastmod>{updated}</lastmod>" if updated else "") + "</url>")
    lines.append("</urlset>")
    (PUBLIC / "sitemap.xml").write_text("\n".join(lines) + "\n")
    print("wrote sitemap.xml with", len(urls), "urls")

if __name__ == "__main__":
    main()
