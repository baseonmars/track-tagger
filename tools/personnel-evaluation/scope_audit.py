#!/usr/bin/env python3
"""Replay a conservative file-evidence audit without changing the frozen study."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import re

import score


MULTI_ACT = re.compile(r"multi[- ]act|different act|double bill", re.I)
SOURCE_ENDPOINT_STATUSES = {"available", "unavailable", "partial"}


def proposal_evidence(note, show, reference, proposal, multi_act=False):
    """Classify resolved proposals by exact source spans and file support."""
    proposed = score.file_scope(proposal, note, show)
    if proposed is None:
        return "unmappable", 0
    if show.get("failures") or multi_act:
        return "reference_uncertain", len(proposed)
    matches = [row for row in reference["credits"]
               if row["kind"] == proposal["kind"] and score.by_span(row) == score.by_span(proposal)]
    if not matches:
        return "no_exact_credit", len(proposed)
    permitted = [score.file_scope(row, note, show) for row in matches]
    uncovered = proposed - set().union(*(files for files in permitted if files is not None))
    if not uncovered:
        return "supported", len(proposed)
    if any(files is None for files in permitted):
        return "reference_uncertain", len(uncovered)
    return "outside_reference", len(uncovered)


def audit_show(show, documents, predictions, arm):
    counts = Counter(shows=1)
    status = show["status"]
    if status not in SOURCE_ENDPOINT_STATUSES:
        counts["design_excluded_shows"] += 1
        return counts
    inventories = [item["audio_files"] for item in show["items_metadata"]]
    counts["source_endpoint_shows"] += 1
    counts["known_inventory_files"] += sum(map(len, inventories))
    counts["source_endpoint_shows_without_audio_inventory"] += not any(inventories)
    if status != "available":
        counts["source_unavailable_shows"] += 1
        counts["known_inventory_files_on_unavailable_shows"] += sum(map(len, inventories))
        return counts
    primary = score.score_show(show, documents, predictions, arm)
    counts["primary_wrong_track_proposals"] += primary["all:wrong_track"]
    counts["primary_exact_files"] += primary["file_exact"]
    if show.get("failures"):
        counts["source_discovery_failure_shows"] += 1
    else:
        counts["complete_shows"] += primary["whole_show_ok"]
        counts["exact_files_with_complete_discovery"] += primary["file_exact"]
    multi_act_items = {note["item"] for note, _, reference in documents
                       if any(MULTI_ACT.search(issue) for issue in reference["issues"])}
    for note, _, reference in documents:
        prediction = predictions.get((note["note_id"], arm), {"credits": []})
        for proposal in prediction["credits"]:
            if proposal["scope"]["resolution"] != "resolved":
                continue
            status, files = proposal_evidence(note, show, reference, proposal, note["item"] in multi_act_items)
            counts["resolved_proposals"] += 1
            counts[f"proposals:{status}"] += 1
            counts[f"assignments:{status}"] += files
    return counts


def run(args):
    raw_manifest = args.manifest.read_bytes()
    score.require(score.digest(raw_manifest) == score.SOURCE_SEAL, "source seal mismatch")
    manifest = json.loads(raw_manifest)
    score.check_metadata(args.root, [show for show in manifest if show["status"] in SOURCE_ENDPOINT_STATUSES])
    references = score.labels(args.reference)
    raw_predictions = args.predictions.read_bytes()
    primary = json.loads(args.primary.read_bytes())
    reference_hashes = sorted(score.digest(path.read_bytes()) for path in args.reference)
    score.require(primary["reference_sha256"] == reference_hashes, "primary reference changed")
    score.require(primary["source_seal"] == score.SOURCE_SEAL, "primary source changed")
    score.require(primary["scorer_sha256"] == score.digest(Path(score.__file__).read_bytes()),
                  "primary scorer changed")
    predictions = {}
    for line in raw_predictions.splitlines():
        row = json.loads(line)
        key = row["note_id"], row["arm"]
        score.require(key[0] in references and key[1] in score.ARMS and key not in predictions,
                      "unexpected prediction row")
        predictions[key] = row
    prediction_content = score.digest(json.dumps([
        {key: predictions[row_id][key] for key in ("note_id", "arm", "status", "credits")}
        for row_id in sorted(predictions)
    ], sort_keys=True, separators=(",", ":")).encode("utf-8"))
    score.require(primary["prediction_content_sha256"] == prediction_content, "primary prediction content changed")
    cohorts = defaultdict(lambda: {arm: Counter() for arm in score.ARMS})
    for show in manifest:
        documents = []
        if show["status"] == "available":
            for note in show["notes"]:
                text = score.source_text(args.root, note)
                reference = references.pop(note["note_id"])
                complete, covered = score.validate_label(reference, note, text, show)
                score.require(complete and covered == sum(bool(line.strip()) for line in text.splitlines()),
                              "reference does not cover whole note")
                documents.append((note, text, reference))
        names = [show["cohort"]]
        if show["cohort"] != "challenge-negative":
            names.append("original")
        if show["status"] == "available" and show["generalization_slice"] == "unseen-act-and-template":
            names.extend(f"{name}_unseen" for name in tuple(names))
        for arm in score.ARMS:
            counts = audit_show(show, documents, predictions, arm)
            for name in names:
                cohorts[name][arm].update(counts)
    score.require(not references, "reference includes notes outside available shows")
    return {"source_seal": score.SOURCE_SEAL, "reference_sha256": reference_hashes,
            "prediction_content_sha256": prediction_content,
            "scorer_sha256": primary["scorer_sha256"], "cohorts": cohorts}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("manifest", type=Path)
    parser.add_argument("predictions", type=Path)
    parser.add_argument("primary", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--reference", nargs="+", required=True, type=Path)
    args = parser.parse_args()
    args.output.write_text(json.dumps(run(args), indent=2, sort_keys=True) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
