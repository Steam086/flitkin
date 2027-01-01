#!/usr/bin/env python3
"""Check Git-tracked paths, common private artifacts and relative Markdown links."""
import io
from pathlib import Path
import posixpath
import re
import subprocess
import sys
import tokenize
from urllib.parse import unquote, urlsplit

han = re.compile(r"[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\U00020000-\U000323af]")
quoted = r""""(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'"""
c_tokens = re.compile(r'""".*?"""|`[^`]*`|' + quoted + r'|(?P<comment>//[^\n]*|/\*.*?\*/)', re.S)
hash_tokens = re.compile(quoted + r'|(?P<comment>(?<!\S)#[^\n]*|<#.*?#>)', re.S)
xml_comments = re.compile(r"<!\[CDATA\[.*?\]\]>|(?P<comment><!--.*?-->)", re.S)


def chinese_comments(file, data):
    if file.suffix == ".py":
        for token in tokenize.tokenize(io.BytesIO(data).readline):
            if token.type == tokenize.COMMENT and han.search(token.string):
                yield token.start[0]
        return
    if file.suffix in (".go", ".swift", ".kt", ".kts", ".gradle", ".java", ".c", ".h", ".strings"):
        pattern = c_tokens
    elif file.suffix in (".sh", ".ps1", ".yml", ".yaml", ".toml") or file.name.startswith("Dockerfile"):
        pattern = hash_tokens
    elif file.suffix in (".xml", ".plist"):
        pattern = xml_comments
    else:
        return
    text = data.decode("utf-8")
    if not han.search(text):
        return
    for token in pattern.finditer(text):
        comment = token.group("comment")
        if comment and han.search(comment):
            first = text.count("\n", 0, token.start()) + 1
            for number, line in enumerate(comment.splitlines(), first):
                if han.search(line):
                    yield number


root = Path(__file__).resolve().parents[1]
paths = set(subprocess.check_output(
    ["git", "ls-files", "-z"], cwd=root
).decode().strip("\0").split("\0"))
errors = []
private = re.compile(
    r"(^|/)(dist|build|\.flitkin|\.gradle|\.kotlin|\.pro-handoff|\.idea)(/|$)"
    r"|(^|/)mapping\.(?:txt(?:\.gz)?|prt)$"
    r"|(^|/)(local\.properties|\.env(?:\..*)?|FlitKin-diagnostics.*\.jsonl)$"
    r"|\.(?:apk|aab|jks|keystore|key|pass|der|pem|crt|p8|p12|pfx|mobileprovision)$", re.I
)
secrets = re.compile(
    rb"-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----|(?:gh[pousr]_|github_pat_)[a-zA-Z0-9_]{30,}"
    rb"|AKIA[0-9A-Z]{16}|/Users/(?!example/)[a-zA-Z0-9_.-]+/"
    rb"|(?<![\w./-])/home/(?!example/)[a-zA-Z0-9_.-]+/"
)
local_config = re.compile(
    rb"(?<![\w.])\.flitkin[/\\]|FlitKin Local Signing|lanlink-build|[a-z]:[/\\]+Users[/\\]"
    rb"|(?:\.local/share|Library/Caches)/flitkin-build|\.config/flitkin-build/personal\b", re.I
)
directories = {str(parent) for name in paths for parent in Path(name).parents}
repo_links = {
    "../../releases",
    "../../releases?q=tag%3Adesktop-v+prerelease%3Afalse+draft%3Afalse",
    "../../releases?q=tag%3Aandroid-v+prerelease%3Afalse+draft%3Afalse",
    "../../issues",
    "../../security/advisories/new",
}
for name in sorted(paths):
    if private.search(name):
        errors.append(f"{name}: private or generated path")
        continue
    file = root / name
    data = file.read_bytes()
    if secrets.search(data):
        errors.append(f"{name}: potential credential or home directory")
    for line in chinese_comments(file, data):
        errors.append(f"{name}:{line}: non-English comment")
    if file.suffix != ".md":
        continue
    if local_config.search(data):
        errors.append(f"{name}: local configuration reference")
    for href in re.findall(r"\]\(([^)\s]+)\)", data.decode()):
        if name in ("README.md", "README.zh-CN.md") and href in repo_links:
            continue
        url = urlsplit(href)
        if url.scheme or url.netloc or not url.path:
            continue
        path = unquote(url.path)
        if name == ".github/PULL_REQUEST_TEMPLATE.md" and path.startswith("../blob/main/"):
            target = posixpath.normpath(path.removeprefix("../blob/main/"))
        else:
            target = posixpath.normpath(posixpath.join(posixpath.dirname(name), path))
        if target not in paths and target not in directories:
            errors.append(f"{name}: untracked or missing link {href}")
if errors:
    sys.exit("\n".join(errors))
print(f"Checked {len(paths)} tracked paths and local Markdown links.")
