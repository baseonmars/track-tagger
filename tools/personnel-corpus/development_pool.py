#!/usr/bin/env python3
"""Inventory historical note seeds without exposing the fresh holdout."""

import argparse
from collections import Counter
import os
from pathlib import Path
import re

from corpus import COMPANION, canonical, decode, digest, note, read_json, setup, write_json
from grouping import metadata_keys, show_keys

HEADING = re.compile(r"(?im)^\s*(?:personnel|musicians|line[ -]?up|band members)\s*[:=-]?\s*$")
ROLE = re.compile(
    r"(?im)^.{3,60}\s[-–—]\s(?:vocals?|guitars?|bass|drums?|keys|keyboards?|fiddle|sax|piano|banjo)\b"
)


TECHNICAL_CREDIT = re.compile(
    r"(?im)\b(?:taped by|recorded by|transfer(?:red)? by|flac by|mastered by)\b"
)
CONTEXT_MENTION = re.compile(r"(?im)\b(?:thanks|soundcheck|tribute|opener|opened for|crew|lineage)\b")


def build(root, cache, hard_negatives=False, exclude=None):
    fresh_keys = set()
    if exclude:
        fresh_keys = {key for show in read_json(exclude) if show["status"] == "available"
                      for key in show["family_keys"]}
    counts = Counter()
    candidates = []
    for directory in sorted((cache / "packages").iterdir()):
        paths = sorted(path for path in (directory / "notes").glob("*") if path.is_file())
        counts["files"] += len(paths)
        counts["item_directories"] += bool(paths)
        metadata_path = directory / "archive-metadata.json"
        if not paths or not metadata_path.is_file():
            continue
        payload = read_json(metadata_path)
        meta = payload.get("metadata", {})
        found = set()
        technical = contextual = False
        for path in paths:
            if COMPANION.search(path.name):
                continue
            decoded, _ = decode(path.read_bytes())
            if HEADING.search(decoded):
                found.add("heading")
            if ROLE.search(decoded):
                found.add("name-dash-role")
            technical |= bool(TECHNICAL_CREDIT.search(decoded))
            contextual |= bool(CONTEXT_MENTION.search(decoded))
        if technical and contextual and not found:
            found.add("technical-context-screen")
        for reason in found:
            counts[reason] += 1
        if found:
            candidates.append((directory.name, found, paths, meta, digest(metadata_path.read_bytes())))

    acts = set()
    chosen = []
    reasons = ("technical-context-screen",) if hard_negatives else ("heading", "name-dash-role")
    for reason in reasons:
        selected = 0
        for item, found, paths, meta, metadata_sha in candidates:
            act = canonical(meta.get("creator"))
            date = str(meta.get("date", ""))[:10]
            if reason not in found or not act or not date or act in acts:
                continue
            row = {
                "show_id": f"ia:{act}:{date}", "act": meta.get("creator"), "date": date,
                "cohort": "development-candidates", "selection": reason, "items": [item], "notes": [],
                "status": "available", "items_metadata": [{
                    "item": item, "url": f"https://archive.org/metadata/{item}",
                    "sha256": metadata_sha, "license_url": meta.get("licenseurl"),
                    "family_keys": sorted(metadata_keys(meta)),
                    "access": meta.get("access-restricted-item", "not indicated"),
                }],
            }
            for path in paths:
                source = note(root, item, path.name, cache=path)
                row["notes"].append(source)
            if show_keys(row, root) & fresh_keys:
                continue
            acts.add(act)
            chosen.append(row)
            selected += 1
            if selected == (8 if hard_negatives else 6):
                break
    destination = "development-hard-negative-candidates.json" if hard_negatives else "development-candidates.json"
    write_json(root / destination, chosen)
    return counts, chosen


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("cache", type=Path)
    parser.add_argument("--hard-negatives", action="store_true")
    parser.add_argument("--exclude-fresh", type=Path)
    options = parser.parse_args()
    os.umask(0o077)
    setup(options.root)
    totals, rows = build(options.root, options.cache, options.hard_negatives, options.exclude_fresh)
    print(dict(totals), len(rows))
