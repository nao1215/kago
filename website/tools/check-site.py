#!/usr/bin/env python3
"""Check that the built site shows every entry of the files it is generated from.

Run after `hugo` from the repository root, or pass the repository root and the
built site directory:

    python3 website/tools/check-site.py [REPO_ROOT [PUBLIC_DIR]]

Each generated page must contain, in its rendered HTML:

  /reference/     every key of schema/vocabulary.txt under every scope listing it
  /diagnostics/   every code, summary and fix of schema/diagnostics.json
  /atago/         every key of schema/atago-alignment.txt
  /applications/  every spec under e2e/thirdparty and e2e/rosier, and every
                  scenario name in them

The check reads the sources with the standard library only, so it needs no
YAML package: scenario names are taken from `- name:` lines at the indentation
of the scenarios list.
"""

import glob
import html
import json
import os
import re
import sys


def page_text(public, page):
    path = os.path.join(public, page, "index.html")
    with open(path, encoding="utf-8") as f:
        return html.unescape(f.read())


def sections(text):
    """Split rendered HTML into {heading id: section HTML} at each h2."""
    out = {}
    parts = re.split(r'<h2 id="?([^" >]+)"?', text)
    for i in range(1, len(parts) - 1, 2):
        out[parts[i]] = parts[i + 1]
    return out


def check_reference(root, public):
    errors = []
    text = page_text(public, "reference")
    found = sections(text)
    with open(os.path.join(root, "schema", "vocabulary.txt"), encoding="utf-8") as f:
        lines = [line for line in f.read().splitlines() if line.strip() and not line.startswith("#")]
    if not lines:
        errors.append("schema/vocabulary.txt has no keys")
    for line in lines:
        fields = line.split(" | ")
        if len(fields) != 6:
            errors.append(f"schema/vocabulary.txt: want 6 fields: {line}")
            continue
        key, scopes = fields[0], fields[1].split(", ")
        for scope in scopes:
            body = found.get(scope.lower())
            if body is None:
                errors.append(f"/reference/: no section for scope {scope}")
            elif f"<code>{key}</code>" not in body:
                errors.append(f"/reference/: key {key} missing under {scope}")
    if "<table>" not in text:
        errors.append("/reference/: no table rendered")
    return errors


def check_diagnostics(root, public):
    errors = []
    text = page_text(public, "diagnostics")
    with open(os.path.join(root, "schema", "diagnostics.json"), encoding="utf-8") as f:
        entries = json.load(f)
    if not entries:
        errors.append("schema/diagnostics.json lists no diagnostics")
    found = sections(text)
    for entry in entries:
        body = found.get(entry["code"].lower())
        if body is None:
            errors.append(f"/diagnostics/: no section for {entry['code']}")
            continue
        for field in ("summary", "fix"):
            if entry[field] not in body:
                errors.append(f"/diagnostics/: {entry['code']} {field} missing")
    return errors


def check_atago(root, public):
    errors = []
    text = page_text(public, "atago")
    with open(os.path.join(root, "schema", "atago-alignment.txt"), encoding="utf-8") as f:
        keys = [line.split(" | ")[0] for line in f.read().splitlines() if line.strip() and not line.startswith("#")]
    if not keys:
        errors.append("schema/atago-alignment.txt has no keys")
    for key in keys:
        if f"<td><code>{key}</code></td>" not in text:
            errors.append(f"/atago/: key {key} missing")
    return errors


def scenario_names(path):
    with open(path, encoding="utf-8") as f:
        lines = f.read().splitlines()
    names, inside, indent = [], False, None
    for line in lines:
        if line.startswith("scenarios:"):
            inside = True
            continue
        if not inside:
            continue
        if line and not line[0].isspace() and not line.startswith("-") and not line.startswith("#"):
            break
        m = re.match(r"^(\s*)- name:\s*'?\"?([^'\"#]+?)'?\"?\s*$", line)
        if m and indent is None:
            indent = m.group(1)
        if m and m.group(1) == indent:
            names.append(m.group(2))
    return names


def check_applications(root, public):
    errors = []
    text = page_text(public, "applications")
    for folder in ("thirdparty", "rosier"):
        specs = sorted(glob.glob(os.path.join(root, "e2e", folder, "*.kago.yaml")))
        if not specs:
            errors.append(f"e2e/{folder} has no specs")
        for spec in specs:
            base = os.path.basename(spec)
            if f"e2e/{folder}/{base}" not in text:
                errors.append(f"/applications/: spec {folder}/{base} missing")
            names = scenario_names(spec)
            if not names:
                errors.append(f"e2e/{folder}/{base}: no scenario names found")
            for name in names:
                if f"<code>{name}</code>" not in text:
                    errors.append(f"/applications/: scenario {name} of {folder}/{base} missing")
    return errors


def main(argv):
    root = argv[1] if len(argv) > 1 else "."
    public = argv[2] if len(argv) > 2 else os.path.join(root, "website", "public")
    errors = []
    for check in (check_reference, check_diagnostics, check_atago, check_applications):
        errors.extend(check(root, public))
    for e in errors:
        print(e, file=sys.stderr)
    if errors:
        print(f"{len(errors)} generated entries missing from the built site", file=sys.stderr)
        return 1
    print("every generated entry is on the built site")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
