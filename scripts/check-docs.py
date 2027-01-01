#!/usr/bin/env python3
"""Check the bilingual guides, local heading links and Linux offline copies."""
from collections import Counter
from pathlib import Path
import posixpath
import re
import subprocess
import sys
import tempfile
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
errors = []


def read_page(path):
    text = path.read_text(encoding="utf-8")
    blocks = re.findall(r"^```([^\n]*)\n(.*?)^```[ \t]*$", text, re.M | re.S)
    prose = re.sub(r"^```[^\n]*\n.*?^```[ \t]*$", "", text, flags=re.M | re.S)
    if re.search(r"^```", prose, re.M):
        errors.append(f"{path}: unclosed code block")
    headings = re.findall(r"^(#{1,6}) +(.+)$", prose, re.M)
    anchors = set()
    for _, heading in headings:
        base = re.sub(r"[^\w -]", "", heading.lower()).replace(" ", "-")
        slug = base
        n = 0
        while slug in anchors:
            n += 1
            slug = f"{base}-{n}"
        anchors.add(slug)
    code = Counter(re.findall(r"`([^`\n]+)`", prose))
    links = re.findall(r"\]\(([^)\s]+)\)", prose)
    return {
        "title": text.partition("\n")[0], "sections": [level for level, _ in headings],
        "examples": blocks, "inline code": code, "links": links, "anchors": anchors,
    }


def check_links(pages, offline=False):
    for name, page in pages.items():
        for href in page["links"]:
            url = urlsplit(href)
            if url.scheme or url.netloc:
                continue
            path = unquote(url.path)
            if name == ".github/PULL_REQUEST_TEMPLATE.md" and path.startswith("../blob/main/"):
                dest = posixpath.normpath(path.removeprefix("../blob/main/"))
            elif path:
                dest = posixpath.normpath(posixpath.join(posixpath.dirname(name), path))
            else:
                dest = name
            if dest not in pages:
                if offline or dest.endswith(".md"):
                    errors.append(f"{name}: missing link target {href}")
            elif url.fragment and unquote(url.fragment) not in pages[dest]["anchors"]:
                errors.append(f"{name}: missing heading {href}")


def check_pair(pages, en, zh):
    for name, other in ((en, zh), (zh, en)):
        if name not in pages:
            errors.append(f"missing translation: {name}")
            return
        if posixpath.relpath(other, posixpath.dirname(name) or ".") not in pages[name]["links"]:
            errors.append(f"{name}: missing language link to {other}")
    for field in ("sections", "examples", "inline code"):
        if pages[en][field] != pages[zh][field]:
            errors.append(f"{en} and {zh}: different {field}")


def check_package():
    with tempfile.TemporaryDirectory() as out:
        subprocess.run([ROOT / "desktop/linux/package-docs.sh", out], check=True, cwd=ROOT)
        pages = {p.name: read_page(p) for p in Path(out).glob("*.md")}
        check_links(pages, offline=True)
        for name in ("INSTALL", "CLI"):
            check_pair(pages, f"{name}.md", f"{name}.zh-CN.md")
            guide = "linux" if name == "INSTALL" else "cli"
            for lang, suffix in (("en", ".md"), ("zh-CN", ".zh-CN.md")):
                source = ROOT / "docs" / lang / f"{guide}.md"
                copy = pages.get(name + suffix)
                if copy and copy["title"] != source.read_text(encoding="utf-8").partition("\n")[0]:
                    errors.append(f"offline {name + suffix}: expected {lang} guide")
        for suffix in (".md", ".zh-CN.md"):
            for name, other in (("INSTALL", "CLI"), ("CLI", "INSTALL")):
                if other + suffix not in pages.get(name + suffix, {}).get("links", []):
                    errors.append(f"offline {name + suffix}: missing link to {other + suffix}")


def check_cli():
    source = (ROOT / "desktop/internal/cli/cli.go").read_text(encoding="utf-8")
    dispatch = source.partition("switch a[0] {")[2].partition("\n\tdefault:")[0]
    commands = {"version"}
    for case in re.findall(r"^\tcase (.+):$", dispatch, re.M):
        commands.update(re.findall(r'"([a-z-]+)"', case))

    # Each help line starts with a command; subgroup alternatives repeat the verb.
    groups = r"alias|clipboard|folder|inbox|job|pair|remote|share"
    forms = set()
    flags = set()
    for locale in ("en", "zh_cn"):
        catalog = (ROOT / f"desktop/internal/i18n/{locale}.go").read_text(encoding="utf-8")
        help_text = catalog.partition('"cli.help":')[2].partition("`")[2].partition("`")[0]
        pair_help = catalog.partition('"cli.pairHelp":')[2].partition("`")[2].partition("`")[0]
        listed = set(re.findall(r"^  ([a-z-]+)(?= |$)", help_text, re.M))
        if listed != commands:
            errors.append(f"{locale} CLI help vs dispatcher: {sorted(listed ^ commands)}")
        variants = set(re.findall(rf"(?:^  | \| )((?:{groups}) (?:favorite )?[a-z-]+|history delete)\b", help_text, re.M))
        variants.update(re.findall(r"^flitkin (pair (?:join )?--[a-z-]+)", pair_help, re.M))
        options = set(re.findall(r"--[a-z-]+", help_text))
        if locale == "en":
            forms, flags = variants, options
        elif forms != variants or flags != options:
            errors.append(f"CLI help differs by locale: {sorted((forms ^ variants) | (flags ^ options))}")

    skill = ".agents/skills/flitkin-cli/SKILL.md"
    for name in (skill, "docs/en/cli.md", "docs/zh-CN/cli.md"):
        text = (ROOT / name).read_text(encoding="utf-8")
        if name == skill:
            reference = (ROOT / skill).parent / "references/commands.md"
            text += "\n" + reference.read_text(encoding="utf-8")
        for form in sorted(commands | forms):
            if not re.search(r'(?:\bflitkin|"\$cli") ' + re.escape(form) + r'(?![a-z-])', text):
                errors.append(f"{name}: missing CLI example for {form}")
        for option in sorted(flags - set(re.findall(r"--[a-z-]+", text))):
            errors.append(f"{name}: missing CLI option {option}")


def main():
    raw = subprocess.check_output(["git", "ls-files", "-z", "--", "*.md"], cwd=ROOT)
    pages = {name: read_page(ROOT / name) for name in raw.decode().split("\0") if name}
    check_links(pages)
    guides = {name.split("/", 2)[2] for name in pages
              if name.startswith(("docs/en/", "docs/zh-CN/"))}
    for guide in sorted(guides):
        check_pair(pages, "docs/en/" + guide, "docs/zh-CN/" + guide)
    for name in ("README", "CONTRIBUTING", "SECURITY"):
        check_pair(pages, f"{name}.md", f"{name}.zh-CN.md")
    check_cli()
    check_package()
    if errors:
        sys.exit("\n".join(errors))
    print(f"Checked {len(pages)} Markdown files, {len(guides) + 3} language pairs, "
          "CLI references and the Linux offline guides.")


if __name__ == "__main__":
    main()
