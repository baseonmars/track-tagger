#!/usr/bin/env python3
"""Freeze private splits without exposing held-out sources or references."""

import argparse
import collections
import os
from pathlib import Path

from corpus import DOCS, canonical, read_json, write_json
from grouping import components, historical


def freeze(root, cache):
    prior_acts, prior_shows, prior_keys = historical(cache, DOCS)
    development = read_json(root / "development.json")
    provisional = read_json(root / "fresh-provisional.json")
    from grouping import show_keys
    for show in development:
        prior_acts.add(canonical(show["act"]))
        prior_shows.add(show["show_id"])
        prior_keys.update(show_keys(show, root))

    # Keep the prevalence denominator intact, even for known duplicate sources.
    # Prior show or copied-note matches become explicitly unavailable for fresh scoring.
    excluded = collections.Counter()
    for show in provisional:
        keys = show_keys(show, root)
        prior_copy = any(key.startswith(("bytes:", "normalized:")) for key in keys & prior_keys)
        if show["show_id"] in prior_shows or prior_copy:
            show["status"] = "prior-show-or-copy"
            excluded[show["cohort"]] += 1

    for family in components(provisional, root):
        family_id = min(show["show_id"] for show in family)
        in_prevalence = any(show["cohort"] == "prevalence" for show in family)
        for show in family:
            show["family_id"] = family_id
            unseen = not any(
                canonical(member["act"]) in prior_acts or set(member["family_keys"]) & prior_keys
                for member in family
            )
            show["generalization_slice"] = "unseen-act-and-template" if unseen else "prior-act-or-template"
            if in_prevalence and show["cohort"] == "challenge":
                show["status"] = "shared-prevalence-family"
                excluded["challenge-family"] += 1

    batches = {}
    targets = {"prevalence": [], "challenge": []}
    for show in provisional:
        targets[show["cohort"]].append(show)
    for cohort, rows in targets.items():
        source_sha = write_json(root / f"{cohort}.json", rows)
        batches[cohort] = {
            "manifest_sha256": source_sha, "shows": len(rows),
            "statuses": dict(collections.Counter(row["status"] for row in rows)),
            "slices": dict(collections.Counter(row["generalization_slice"] for row in rows)),
        }
    write_json(root / "split-summary.json", {"cohorts": batches, "excluded": excluded})
    return batches


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("cache", type=Path)
    options = parser.parse_args()
    os.umask(0o077)
    print(freeze(options.root, options.cache))
