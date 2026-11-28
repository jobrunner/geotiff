#!/usr/bin/env python3
"""Summarise a ScanCode JSON result as Markdown.

Lists every file in which ScanCode detected a license expression other than
Apache-2.0. License texts under LICENSES/, NOTICE files and the files
registered as derived code in licensing_test.go are expected to name other
licenses and are listed separately. Usage:

    python3 -I scripts/scancode_report.py scancode.json
"""

import json
import re
import sys

EXPECTED = re.compile(r"^(LICENSES/[^/]+|NOTICE|lerc/NOTICE|sbom\.cdx\.json|go\.sum)$")


def registered_derived():
    """Return the file patterns from derivedFiles in licensing_test.go."""
    try:
        with open("licensing_test.go", encoding="utf-8") as f:
            src = f.read()
    except OSError:
        return []
    block = src.split("var derivedFiles", 1)[-1].split("\n}", 1)[0]
    return re.findall(r'^\s*"([^"]+)":', block, re.M)


def matches(path, pattern):
    """Match like filepath.Glob in licensing_test.go: "*" stays in one directory."""
    if pattern.endswith("*.go"):
        rest = path[len(pattern) - len("*.go"):]
        return path.startswith(pattern[: -len("*.go")]) and "/" not in rest and rest.endswith(".go")
    return path == pattern


def main():
    with open(sys.argv[1], encoding="utf-8") as f:
        result = json.load(f)
    derived = registered_derived()
    unexpected, expected = [], []
    for item in result.get("files", []):
        if item.get("type") != "file":
            continue
        path = item["path"]
        expr = item.get("detected_license_expression_spdx") or ""
        if not expr or expr == "Apache-2.0":
            continue
        row = f"| `{path}` | {expr} |"
        if EXPECTED.match(path) or any(matches(path, p) for p in derived):
            expected.append(row)
        else:
            unexpected.append(row)
    print("## ScanCode license scan\n")
    if unexpected:
        print(f"{len(unexpected)} file(s) with licenses other than Apache-2.0 that are not registered as third-party code. Check each one.\n")
        print("| File | Detected |\n|---|---|")
        print("\n".join(unexpected))
    else:
        print("No unregistered file contains a license other than Apache-2.0.")
    if expected:
        print(f"\n<details><summary>{len(expected)} registered third-party file(s)</summary>\n")
        print("| File | Detected |\n|---|---|")
        print("\n".join(expected))
        print("\n</details>")


if __name__ == "__main__":
    main()
