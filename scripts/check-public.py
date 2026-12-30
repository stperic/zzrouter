"""Check the public tree with Python and Git, without private Go dependencies."""

import posixpath
import re
import subprocess
from pathlib import Path
from urllib.parse import unquote, urlsplit


def tracked(*flags):
    return set(subprocess.check_output(["git", "ls-files", "-z", *flags], text=True).split("\0")) - {""}


def markdown_lines(path):
    fence = None
    for number, line in enumerate(Path(path).read_text(encoding="utf-8").splitlines(), 1):
        marker = re.match(r"^ {0,3}(`{3,}|~{3,})", line)
        if marker:
            if not fence:
                fence = marker[1]
            elif marker[1].startswith(fence):
                fence = None
        elif not fence:
            yield number, line


def anchors(path):
    result = set()
    for _, line in markdown_lines(path):
        heading = re.match(r"^#{1,6}\s+(.+)$", line)
        if heading:
            slug = re.sub(r"[^\w\s-]", "", heading[1].lower().strip()).replace(" ", "-")
            name, index = slug, 0
            while name in result:
                index += 1
                name = f"{slug}-{index}"
            result.add(name)
    return result


def main():
    files = tracked()
    errors = [f"Tracked file matches ignore rules: {name}" for name in sorted(tracked("-c", "-i", "--exclude-per-directory=.gitignore"))]
    docs = {path: anchors(path) for path in sorted(files) if path.endswith(".md")}
    count = 0
    for path in docs:
        for number, line in markdown_lines(path):
            line = re.sub(r"`[^`]+`", "", line)
            for link in re.findall(r'(?:\]\(|(?:src|srcset)=")([^\s)"]+)', line):
                url = urlsplit(link)
                if url.scheme or url.netloc or url.path.startswith("/"):
                    continue
                count += 1
                target = posixpath.normpath(posixpath.join(posixpath.dirname(path), unquote(url.path))) if url.path else path
                if target not in files and not any(name.startswith(target + "/") for name in files):
                    errors.append(f"{path}:{number}: missing target {link}")
                elif url.fragment and target in docs and unquote(url.fragment) not in docs[target]:
                    errors.append(f"{path}:{number}: missing heading {link}")
    print(f"Checked {len(files)} tracked files and {count} local links across {len(docs)} Markdown files.")
    if errors:
        raise SystemExit("\n".join(errors))


if __name__ == "__main__":
    main()
