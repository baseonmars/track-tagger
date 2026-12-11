#!/usr/bin/env python3
"""Admit additional challenge groups and preserve the original split release."""

import argparse
import collections
import os
from pathlib import Path

from corpus import DOCS, canonical, digest, inventory, read_json, write_json
from grouping import components, historical, show_keys


def refresh_inventory(root, show):
    inventories = []
    for item in show["items"]:
        path = root / "metadata" / f"{digest(item.encode())}.json"
        if path.is_file():
            raw = path.read_bytes()
            inventories.append(inventory(item, f"https://archive.org/metadata/{item}", digest(raw), read_json(path)))
    if inventories:
        show["items_metadata"] = inventories


def extend(root, cache):
    prior_acts, prior_shows, prior_keys = historical(cache, DOCS)
    development_keys = set()
    development = read_json(root / "development.json") + read_json(root / "development-candidates.json")
    for show in development:
        refresh_inventory(root, show)
        development_keys.update(show_keys(show, root))
    write_json(root / "development-grouped.json", development)
    first = read_json(root / "prevalence.json") + read_json(root / "challenge.json")
    supplement = [
        show for page in (2, 3, 4) for show in read_json(root / f"fresh-provisional-{page}.json")
    ]
    for show in first + supplement:
        refresh_inventory(root, show)
        keys = show_keys(show, root)
        if show["show_id"] in prior_shows or any(
            key.startswith(("bytes:", "normalized:")) for key in keys & prior_keys
        ):
            show["status"] = "prior-show-or-copy"
        if keys & development_keys:
            show["status"] = "shared-development-family"

    # Use the first frozen prevalence cohort as the preferred owner of
    # family components connected through later discoveries.
    for family in components(first + supplement, root):
        family_id = min(show["show_id"] for show in family)
        known_family = any(set(member["family_keys"]) & prior_keys for member in family)
        mixed_cohorts = any(show["cohort"] == "prevalence" for show in family)
        overlap = any(show["status"] == "shared-development-family" for show in family)
        for show in family:
            show["family_id"] = family_id
            unseen = not known_family and canonical(show["act"]) not in prior_acts
            show["generalization_slice"] = "unseen-act-and-template" if unseen else "prior-act-or-template"
            if overlap and show["status"] == "available":
                show["status"] = "shared-development-family"
            if mixed_cohorts and show["cohort"] == "challenge" and show["status"] == "available":
                show["status"] = "shared-prevalence-family"

    sha = write_json(root / "fresh-final.json", first + supplement)
    write_json(root / "challenge-supplement.json", supplement)
    totals = {
        cohort: dict(collections.Counter(show["status"] for show in first + supplement if show["cohort"] == cohort))
        for cohort in ("prevalence", "challenge")
    }
    data = {"manifest_sha256": sha, "statuses": totals, "supplement_shows": len(supplement)}
    write_json(root / "fresh-final-summary.json", data)
    return data


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("cache", type=Path)
    options = parser.parse_args()
    os.umask(0o077)
    print(extend(options.root, options.cache))
