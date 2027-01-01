"""Select client checks from the complete pull request merge diff."""
import os
from pathlib import Path
import subprocess


def classify(paths):
    if not paths:
        return "full"
    clients = set()
    for path in paths:
        directory, nested, _ = path.partition("/")
        if nested and directory in ("android", "desktop"):
            clients.add(directory)
        elif path.endswith(".md") and (not nested or directory == "docs"):
            continue
        elif path.startswith("docs/assets/") and path.endswith((".png", ".jpg")):
            continue
        else:
            return "full"
    if len(clients) == 2:
        return "full"
    return clients.pop() if clients else "docs"


def pr_scope(root, base, head):
    try:
        parents = subprocess.check_output(
            ["git", "show", "-s", "--format=%P", "HEAD"], cwd=root, text=True,
        ).split()
        if parents != [base, head]:
            print("::warning::Unexpected PR merge parents. Running all checks.")
            return "full"
        # A move between clients must count as a deletion and an addition.
        paths = subprocess.check_output(
            ["git", "diff", "--no-renames", "--name-only", "-z", "HEAD^1", "HEAD", "--"], cwd=root,
        )
    except (OSError, subprocess.CalledProcessError):
        print("::warning::Cannot read PR changes. Running all checks.")
        return "full"
    return classify(os.fsdecode(paths).split("\0")[:-1])


if __name__ == "__main__":
    scope = pr_scope(Path.cwd(), os.environ["PR_BASE"], os.environ["PR_HEAD"])
    print(f"PR check scope: {scope}")
    with open(os.environ["GITHUB_OUTPUT"], "a") as output:
        print(f"scope={scope}", file=output)
