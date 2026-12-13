#!/usr/bin/env python3
"""Renders web/whitepaper/whitepaper.md into web/site/whitepaper.html.

The paper is written in the project's Claude Doc; export it as Markdown,
drop the byline and the editor's notes, save it as whitepaper.md, and run
this. The preface is skipped: it goes with the post that publishes the URL. Needs pandoc. Formulas become MathML, which browsers draw natively.
"""
import pathlib, re, subprocess

root = pathlib.Path(__file__).resolve().parents[1]
md = (root / "whitepaper" / "whitepaper.md").read_text()
# The preface belongs to the announcement, not the site.
md = re.sub(r"^## Preface\n.*?(?=^## )", "", md, count=1, flags=re.S | re.M)
# ```latex blocks are display formulas.
md = re.sub(r"```latex\n(.*?)\n```", lambda m: "$$" + m.group(1).strip() + "$$", md, flags=re.S)
body = subprocess.run(
    ["pandoc", "-f", "markdown-implicit_figures", "-t", "html5", "--mathml", "--wrap=none"],
    input=md, capture_output=True, text=True, check=True).stdout
# The title is the page's own; keep the rest.
title = re.search(r"<h1[^>]*>(.*?)</h1>", body, re.S).group(1)
body = re.sub(r"<h1[^>]*>.*?</h1>\s*", "", body, count=1, flags=re.S)
# Contents, from the second-level headings.
toc = "".join(f'<li><a href="#{i}">{t}</a></li>' for i, t in re.findall(r'<h2 id="([^"]+)">(.*?)</h2>', body))
body = re.sub(r"<table>", '<div class="scroll"><table>', body).replace("</table>", "</table></div>")
tpl = (root / "tools" / "whitepaper.tpl.html").read_text()
out = tpl.replace("{{title}}", title).replace("{{toc}}", toc).replace("{{body}}", body)
(root / "site" / "whitepaper.html").write_text(out)
print("wrote site/whitepaper.html")
