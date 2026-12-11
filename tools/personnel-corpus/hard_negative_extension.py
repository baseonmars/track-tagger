#!/usr/bin/env python3
"""Preserve the original source seal and add a separately ranked challenge cohort."""

import argparse
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import re
from urllib.parse import urlencode

from corpus import (
    BASE, CHALLENGE, DOCS, FIELD_NAMES, QUERY, SEED, acquire_item, cache_url, canonical, digest,
    group_items, normalize_row, read_json, setup, write_json,
)
from development_pool import TECHNICAL_CREDIT
from grouping import components, historical, show_keys

CREW = re.compile(
    r"(?im)\b(?:taper|recorded by|taped by|edited by|transfer(?:red)?|source|lineage|soundboard|seeded by)\b"
)
TARGETED_QUERY = QUERY + (
    " AND (description:(recorded OR transferred OR source OR lineage)"
    " OR notes:(taper OR lineage OR soundboard))"
    ' AND NOT (description:(personnel OR lineup OR "special guest")'
    ' OR notes:(personnel OR lineup OR "special guest"))'
)


def screened(show, root):
    notes = [
        (root / row["path"]).read_bytes().decode(row["encoding"])
        for row in show["notes"] if row["kind"] == "note"
    ]
    return bool(notes) and any(TECHNICAL_CREDIT.search(text) or CREW.search(text) for text in notes) and not any(
        CHALLENGE.search(text) for text in notes
    )


def extend(root, cache, legacy_technical_screen=False):
    setup(root)
    first = read_json(root / "fresh-final.json")
    dev = read_json(root / "development-grouped.json") + read_json(root / "development-hard-negative-candidates.json")
    existing_shows = {show["show_id"] for show in first + dev}
    existing_eligible_keys = {
        key for show in first if show["status"] == "available" for key in show["family_keys"]
    }
    existing_eligible_keys.update(key for show in dev for key in show_keys(show, root))
    historical_acts, historical_shows, historical_keys = historical(cache, DOCS)
    cache_items = {path.name for path in (cache / "packages").iterdir()}

    url = f"{BASE}/advancedsearch.php?" + urlencode({
        "q": TARGETED_QUERY, "fl[]": FIELD_NAMES, "output": "json", "rows": 500,
        "sort[]": ["addeddate desc", "identifier asc"], "page": 1,
    }, doseq=True)
    snapshot = root / "hard-negative-frame.json"
    data = cache_url(snapshot, url, 5 * 1024 * 1024)
    search = read_json(snapshot)["response"]
    frames = defaultdict(list)
    for raw in search["docs"]:
        row = normalize_row(raw)
        if row:
            frames[row["show_id"]].append(row)
    eligible = {
        key: found for key, found in frames.items()
        if key not in existing_shows and key not in historical_shows
        and all(row["identifier"] not in cache_items for row in found)
    }
    ordered = sorted(eligible, key=lambda key: digest(f"{SEED}:negative-extension:{key}".encode()))[:130]
    chosen = [row for key in ordered for row in eligible[key]]
    with ThreadPoolExecutor(max_workers=10) as executor:
        results = list(executor.map(lambda row: acquire_item(root, row, legacy_technical_screen), chosen))
    grouped = defaultdict(list)
    for row in results:
        grouped[row["show_id"]].append(row)

    candidates = []
    for key in ordered:
        show = group_items(grouped[key])
        show.update(cohort="challenge-negative", selection="seeded-technical-context-screen")
        keys = show_keys(show, root)
        if show["status"] == "available":
            if any(key.startswith(("bytes:", "normalized:")) for key in keys & historical_keys):
                show["status"] = "prior-show-or-copy"
            elif keys & existing_eligible_keys:
                show["status"] = "shared-existing-family"
            elif not screened(show, root):
                show["status"] = "screen-out"
        candidates.append(show)

    selected_ids = {show["show_id"] for show in candidates if show["status"] == "available"}
    # Include all the audit rows. Connect families over both the old and
    # added selections, then retain compatible new rows without changing v1.
    across = components(first + candidates, root)
    for family in across:
        old_owners = {show["cohort"] for show in family if show["show_id"] in existing_shows
                      and show["status"] == "available"}
        family_id = min(show["show_id"] for show in family)
        known = any(set(show["family_keys"]) & historical_keys for show in family)
        for show in family:
            show["family_id"] = family_id
            if show["show_id"] not in selected_ids:
                continue
            if old_owners:
                show["status"] = "shared-existing-family"
            show["generalization_slice"] = (
                "unseen-act-and-template" if not known and canonical(show["act"])
                not in historical_acts else "prior-act-or-template"
            )

    # Rejected screening rows remain in the acquisition audit. They cannot
    # bridge two pre-existing cohort selections in the revised source seal.
    selected = [show for show in candidates if show["status"] == "available"][:24]
    for family in components(first + selected, root):
        family_id = min(show["show_id"] for show in family)
        for show in family:
            show["family_id"] = family_id
    write_json(root / "hard-negative-frame-audit.json", {
        "frame_url": url, "frame_sha256": digest(data), "search_matches": search["numFound"],
        "ranked_audit_shows": candidates, "selected_count": len(selected),
    })
    write_json(root / "challenge-negative.json", selected)
    seal = write_json(root / "fresh-extended.json", first + selected)
    return {"source_sha256": seal, "selected": len(selected),
            "audit_statuses": dict(Counter(row["status"] for row in candidates))}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("cache", type=Path)
    parser.add_argument("--legacy-technical-screen", action="store_true")
    options = parser.parse_args()
    os.umask(0o077)
    print(extend(options.root, options.cache, options.legacy_technical_screen))
