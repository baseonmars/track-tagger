#!/usr/bin/env python3
"""Custodian-only scoring. Outputs aggregate JSON and admits no private examples."""

import argparse
from collections import Counter, defaultdict
import json
import math
from pathlib import Path
import random
import re
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "personnel-corpus"))
from corpus import digest, map_identifiers
from verify import check_metadata, checked_span, labels, require, source_text, validate_label


ARMS = ("control", "rules", "model")
STATUSES = {"ok", "missing", "unreadable", "truncated", "cancelled", "budget", "no_output"}
KINDS = {"roster", "substitute", "guest"}
TYPES = ("all", "roster", "substitute", "guest", "unroled")
SOURCE_SEAL = "60965e5149b940fc4aab6c1a549f060b829270b26e942099965d4b57a8fb3119"


def in_type(credit, kind):
    if kind == "all":
        return True
    if kind == "unroled":
        return credit["role"] is None
    return credit["kind"] == kind


def by_span(credit):
    role = credit["role"]
    return tuple(credit["name"]), tuple(role) if role is not None else None


def tuple_key(credit):
    scope = credit["scope"]
    return (by_span(credit), credit["kind"], scope["kind"], scope["resolution"],
            tuple(sorted(set(scope["identifiers"]))))


def semantic_key(credit, text):
    return spelled_key(credit, text), *tuple_key(credit)[1:]


def source_inventory(note, show):
    return next((item for item in show["items_metadata"] if item["item"] == note["item"]), {})


def track_files(note, show, identifiers):
    inventory = source_inventory(note, show)
    files = inventory.get("audio_files", [])
    if not identifiers or map_identifiers(note, show, identifiers) is None:
        return None
    selected = set()
    for identifier in identifiers:
        canonical = identifier.casefold()
        direct = inventory.get("track_ids", {}).get(canonical, [])
        if len(direct) == 1:
            selected.update(direct)
            continue
        # Use the corpus' token rules to recover the unique matching filename.
        guesses = [file for file in files if map_identifiers(note, {"items_metadata": [
            {"item": note["item"], "audio_files": [file]}
        ]}, [identifier])]
        if len(guesses) != 1:
            return None
        selected.update(guesses)
    return selected


def file_scope(credit, note, show):
    scope = credit["scope"]
    if scope["resolution"] != "resolved" or not scope["evidence"]:
        return None
    inventory = source_inventory(note, show)
    files = inventory.get("audio_files", [])
    if scope["kind"] == "show" and not scope["identifiers"]:
        return set(files) or None
    if scope["kind"] == "track":
        return track_files(note, show, scope["identifiers"])
    if scope["kind"] == "set":
        # A disc label or track order alone cannot establish a musical set.
        identifiers = scope["identifiers"]
        if len(identifiers) != 1 or not identifiers[0].isdigit():
            return None
        selector = re.compile(rf"(?<![a-z0-9])s0*{int(identifiers[0])}t\d+(?![a-z0-9])", re.I)
        return {file for file in files if selector.search(Path(file).stem)} or None
    return None


def spelled_key(credit, text):
    name, role = by_span(credit)
    return text[slice(*name)], text[slice(*role)] if role is not None else None


def validate_credit(credit, text):
    require(credit["kind"] in KINDS, "candidate emitted a nonperformance credit")
    for span in [credit["name"], *([credit["role"]] if credit["role"] is not None else [])]:
        require(checked_span(span, text, "prediction").strip(), "blank prediction evidence")
    scope = credit["scope"]
    require(scope["kind"] in {"show", "set", "track", "unknown"}, "bad predicted scope")
    require(scope["resolution"] in {"resolved", "unknown", "disputed"}, "bad predicted resolution")
    require(all(isinstance(item, str) and item for item in scope["identifiers"]), "bad identifier")
    require(scope["evidence"], "prediction lacks scope evidence")
    for span in scope["evidence"] + scope["markers"]:
        checked_span(span, text, "prediction")


def overlaps(first, second):
    return max(first[0], second[0]) < min(first[1], second[1])


def wrong_scope(credit, reference, note, show):
    matching = [row for row in reference if overlaps(row["name"], credit["name"])]
    if any(tuple_key(credit)[2:] == tuple_key(row)[2:] for row in matching):
        return False, False
    scope = credit["scope"]
    proposed = file_scope(credit, note, show)
    expected = set().union(*(file_scope(row, note, show) or set() for row in matching))
    resolved = scope["resolution"] == "resolved"
    unsupported = resolved and (
        (matching and (proposed is None or not proposed <= expected))
        or (scope["kind"] in {"set", "track"} and (proposed is None or not proposed <= expected))
        or (not matching and bool(proposed))
    )
    return bool(matching), bool(unsupported)


def score_note(note, show, text, ref, prediction, counts):
    status = prediction["status"]
    require(status in STATUSES, "unknown candidate inference status")
    counts["status:" + status] += 1
    counts["notes"] += 1
    counts["nonblank_lines"] += sum(bool(line.strip()) for line in text.splitlines())
    counts["whole_note_ok"] += status == "ok"
    if status == "ok":
        counts["whole_note_ok_lines"] += sum(bool(line.strip()) for line in text.splitlines())
    credits = prediction["credits"]
    require(status == "ok" or not credits, "failed inference supplied proposals")
    for credit in credits:
        validate_credit(credit, text)
    counts["abstaining_notes"] += status == "ok" and not credits
    expected = [credit for credit in ref["credits"] if credit["kind"] in KINDS]
    crew = [credit["name"] for credit in ref["credits"] if credit["kind"] == "crew"]
    context = [credit["name"] for credit in ref["credits"] if credit["kind"] in {"support", "quoted"}]
    all_gold = set(map(tuple_key, expected))
    for kind in TYPES:
        metric = kind + ":"
        gold = {tuple_key(credit) for credit in expected if in_type(credit, kind)}
        emitted = [credit for credit in credits if in_type(credit, kind)]
        predicted = set(map(tuple_key, emitted))
        counts[metric + "reference"] += len(gold)
        counts[metric + "unresolved_reference"] += sum(key[3] != "resolved" for key in gold)
        counts[metric + "emitted"] += len(emitted)
        counts[metric + "correct"] += len(gold & predicted)
        semantic_gold = {semantic_key(credit, text) for credit in expected if in_type(credit, kind)}
        semantic_predicted = {semantic_key(credit, text) for credit in emitted}
        counts[metric + "semantic_reference"] += len(semantic_gold)
        counts[metric + "semantic_emitted"] += len(semantic_predicted)
        counts[metric + "semantic_correct"] += len(semantic_gold & semantic_predicted)
        counts[metric + "correct_resolved"] += sum(key[3] == "resolved" for key in gold & predicted)
        counts[metric + "duplicates"] += len(emitted) - len(predicted)
        for credit in emitted:
            crew_match = any(overlaps(credit["name"], span) for span in crew)
            context_match = any(overlaps(credit["name"], span) for span in context)
            counts[metric + "crew_confusions"] += crew_match and tuple_key(credit) not in all_gold
            counts[metric + "other_context_confusions"] += context_match and tuple_key(credit) not in all_gold
            wrong, unsafe = wrong_scope(credit, expected, note, show)
            counts[metric + "wrong_scope"] += wrong
            counts[metric + "wrong_track"] += unsafe

    return expected, credits


def measure_files(show, documents, counts):
    """Compare per-file unions within each verified original recording item."""
    for item in show["items_metadata"]:
        relevant = [(note, text, ref, gold, proposed, ok) for note, text, ref, gold, proposed, ok in documents
                    if note["item"] == item["item"]]
        files = item.get("audio_files", [])
        flac = {file for file in files if file.lower().endswith(".flac")}
        counts["original_files"] += len(files)
        if not files or set(files) != flac or not relevant:
            counts["files_outside_comparison"] += len(files)
            counts["items_outside_comparison"] += 1
            continue
        counts["flac_files"] += len(flac)
        gold_sets, proposed_sets = defaultdict(set), defaultdict(set)
        reference_known = not any(
            re.search(r"multi[- ]act|different act|double bill", issue, re.I)
            for _, _, ref, _, _, _ in relevant for issue in ref["issues"]
        )
        for note, text, _, gold, proposed, _ in relevant:
            for rows, credit_sets in ((gold, gold_sets), (proposed, proposed_sets)):
                for credit in rows:
                    selected = file_scope(credit, note, show)
                    if rows is gold and selected is None:
                        reference_known = False
                    for file in selected or ():
                        credit_sets[file].add(spelled_key(credit, text))
        complete = all(ok for _, _, _, _, _, ok in relevant)
        if reference_known:
            counts["file_reference_known"] += len(flac)
        else:
            counts["file_reference_unresolved"] += len(flac)
        for file in flac:
            if not reference_known:
                counts["file_proposed_assignments_unverified"] += len(proposed_sets[file])
                continue
            counts["file_reference_assignments"] += len(gold_sets[file])
            counts["file_proposed_assignments"] += len(proposed_sets[file])
            counts["file_false_assignments"] += len(proposed_sets[file] - gold_sets[file])
            counts["file_missed_assignments"] += len(gold_sets[file] - proposed_sets[file])
            counts["file_reference_nonempty"] += bool(gold_sets[file])
            counts["file_emitted_nonempty"] += bool(proposed_sets[file])
            counts["file_exact"] += complete and gold_sets[file] == proposed_sets[file]
            counts["file_exact_nonempty"] += complete and bool(gold_sets[file]) and gold_sets[file] == proposed_sets[file]


def score_show(show, source_rows, rows, arm):
    counts = Counter(shows=1)
    if show["status"] != "available":
        counts["unadjudicated_shows"] += 1
        counts[("acquisition:" if show["status"] == "unavailable" else "exclusion:") + show["status"]] += 1
        return counts
    is_positive = any(credit["kind"] in KINDS for _, _, ref in source_rows for credit in ref["credits"])
    counts["positive_shows"] = int(is_positive)
    counts["negative_shows"] = int(not is_positive)
    counts["source_discovery_failures"] = len(show.get("failures", []))
    documents = []
    for note, text, ref in source_rows:
        prediction = rows.get((note["note_id"], arm), {"status": "no_output", "credits": []})
        expected, credits = score_note(note, show, text, ref, prediction, counts)
        documents.append((note, text, ref, expected, credits, prediction["status"] == "ok"))
    measure_files(show, documents, counts)
    counts["whole_show_ok"] = int(bool(source_rows) and counts["whole_note_ok"] == len(source_rows))
    counts["negative_shows_with_predictions"] = int(not is_positive and counts["all:emitted"] > 0)
    counts["whole_show_abstained"] = int(counts["whole_show_ok"] and counts["all:emitted"] == 0)
    for kind in TYPES:
        for key in ("reference", "emitted"):
            counts[f"{kind}:{key}_shows"] = int(counts[f"{kind}:{key}"] > 0)
    return counts


def ratio(num, denom):
    return num / denom if denom else None


def metrics(total):
    result = {}
    for kind in TYPES:
        get = lambda field: total[f"{kind}:{field}"]
        result[f"{kind}:precision"] = ratio(get("correct"), get("emitted"))
        result[f"{kind}:recall"] = ratio(get("correct"), get("reference"))
        result[f"{kind}:semantic_precision"] = ratio(get("semantic_correct"), get("semantic_emitted"))
        result[f"{kind}:semantic_recall"] = ratio(get("semantic_correct"), get("semantic_reference"))
        result[f"{kind}:wrong_scope_rate"] = ratio(get("wrong_scope"), get("emitted"))
    result.update({
        "negative_show_fp": ratio(total["negative_shows_with_predictions"], total["negative_shows"]),
        "whole_show_after_acquisition": ratio(total["whole_show_ok"], total["shows"] -
                                             sum(v for k, v in total.items() if k.startswith("exclusion:"))),
        "whole_note_coverage": ratio(total["whole_note_ok"], total["notes"]),
        "line_coverage": ratio(total["whole_note_ok_lines"], total["nonblank_lines"]),
        "whole_file_exact_resolvable": ratio(total["file_exact"], total["file_reference_known"]),
        "whole_file_exact_end_to_end": ratio(total["file_exact"], total["original_files"]),
        "positive_file_exact_resolvable": ratio(total["file_exact_nonempty"], total["file_reference_nonempty"]),
        "whole_show_abstention": ratio(total["whole_show_abstained"], total["positive_shows"] + total["negative_shows"]),
    })
    return result


def bootstrap(data, samples):
    rng = random.Random(380036)
    draws = {arm: defaultdict(list) for arm in (*ARMS, "model_minus_rules")}
    for _ in range(samples):
        indexes = rng.choices(range(len(data["control"])), k=len(data["control"]))
        all_rates = {}
        for arm in ARMS:
            total = Counter()
            for index in indexes:
                total.update(data[arm][index])
            rates = metrics(total)
            all_rates[arm] = rates
            for metric, value in rates.items():
                if value is not None:
                    draws[arm][metric].append(value)
        for kind in TYPES:
            metric = f"{kind}:recall"
            model, rules = (all_rates[arm][metric] for arm in ("model", "rules"))
            if model is not None and rules is not None:
                draws["model_minus_rules"][metric].append(model - rules)
    return {arm: {key: percentile_interval(values) for key, values in arm_draws.items()}
            for arm, arm_draws in draws.items()}


def percentile_interval(values):
    values = sorted(values)
    return {"low": values[math.floor(.025 * (len(values) - 1))],
            "high": values[math.ceil(.975 * (len(values) - 1))],
            "defined_draws": len(values)}


def summarize(shows, counts, rows, samples):
    show_ids = [show["show_id"] for show in shows]
    output = {}
    data = {arm: [counts[arm][show_id] for show_id in show_ids] for arm in ARMS}
    intervals = bootstrap(data, samples)
    for arm, per_show in data.items():
        total = Counter()
        for count in per_show:
            total.update(count)
        cpu_samples, wall_samples = [], []
        for show in shows:
            predicted = [rows.get((note["note_id"], arm), {}) for note in show["notes"]]
            if show["status"] == "available" and predicted:
                for field, destination in (("cpu_ms", cpu_samples), ("wall_ms", wall_samples)):
                    if all(isinstance(row.get(field), (int, float)) for row in predicted):
                        destination.append(sum(row[field] for row in predicted))
        output[arm] = {"counts": total, "rates": metrics(total), "intervals": intervals[arm],
                       "show_cpu_ms": latency(cpu_samples), "show_wall_ms": latency(wall_samples)}
    output["model_minus_rules"] = {
        "recall": {kind: difference(output, kind) for kind in TYPES},
        "intervals": intervals["model_minus_rules"],
    }
    return output


def difference(output, kind):
    metric = f"{kind}:recall"
    model, rules = (output[arm]["rates"][metric] for arm in ("model", "rules"))
    return model - rules if model is not None and rules is not None else None


def latency(values):
    if not values:
        return None
    values = sorted(values)
    return {"shows": len(values), "p50": values[math.ceil(.5 * len(values)) - 1],
            "p95": values[math.ceil(.95 * len(values)) - 1], "max": values[-1]}


def decision(original):
    rules, model = (original[arm] for arm in ("rules", "model"))
    total = rules["counts"]
    quality = total["positive_shows"] + total["negative_shows"] >= 100 and (
        min(total["positive_shows"], total["negative_shows"]) >= 30
    )
    result = {}
    for kind in TYPES:
        valid = {}
        for arm, data in (("rules", rules), ("model", model)):
            counts, rates = data["counts"], data["rates"]
            valid[arm] = {
                "precision": (rates[f"{kind}:precision"] or 0) >= .95,
                "emitting_shows": counts.get(f"{kind}:emitted_shows", 0) >= 20,
                "zero_crew": counts.get(f"{kind}:crew_confusions", 0) == 0,
                "zero_wrong_track": counts.get(f"{kind}:wrong_track", 0) == 0,
            }
        delta = original["model_minus_rules"]["recall"][kind]
        model_gain = delta is not None and delta >= .05
        result[kind] = {"original_sample_floor": quality, "type_gates": valid,
                        "model_gain": model_gain, "decision": "defer"}
        rules_pass = all(valid["rules"].values())
        if quality and rules_pass:
            result[kind]["decision"] = (
                "model-assisted" if all(valid["model"].values()) and model_gain else "rules-only"
            )
    return result


def run(args):
    raw_manifest = args.manifest.read_bytes()
    require(args.source_seal == digest(raw_manifest), "source seal mismatch")
    manifest = json.loads(raw_manifest)
    selected = [show for show in manifest if show["status"] == "available"]
    check_metadata(args.root, selected)
    refs = labels(args.reference)
    rows = {}
    for line in args.predictions.read_text(encoding="utf-8").splitlines():
        row = json.loads(line)
        key = row["note_id"], row["arm"]
        require(key[0] in refs and key[1] in ARMS and key not in rows, "unexpected prediction row")
        rows[key] = row
    all_counts = {arm: {} for arm in ARMS}
    remaining = set(refs)
    for show in manifest:
        source_rows = []
        if show["status"] == "available":
            for note in show["notes"]:
                note_id = note["note_id"]
                remaining.remove(note_id)
                text = source_text(args.root, note)
                ref = refs[note_id]
                complete, covered = validate_label(ref, note, text, show)
                require(complete and covered == sum(bool(line.strip()) for line in text.splitlines()),
                        "reference does not cover whole note")
                source_rows.append((note, text, ref))
        for arm in ARMS:
            all_counts[arm][show["show_id"]] = score_show(show, source_rows, rows, arm)
    require(not remaining, "reference includes notes outside available shows")
    slices = defaultdict(list)
    for show in manifest:
        cohort = show["cohort"]
        slices[cohort].append(show)
        if cohort != "challenge-negative":
            slices["original"].append(show)
        if show["status"] == "available" and show["generalization_slice"] == "unseen-act-and-template":
            slices[f"{cohort}_unseen"].append(show)
            if cohort != "challenge-negative":
                slices["original_unseen"].append(show)
    result = {key: summarize(shows, all_counts, rows, args.draws) for key, shows in slices.items()}
    return {
        "source_seal": args.source_seal,
        "reference_sha256": sorted(digest(path.read_bytes()) for path in args.reference),
        "predictions_sha256": digest(args.predictions.read_bytes()),
        "prediction_content_sha256": digest(json.dumps([
            {key: rows[row_id][key] for key in ("note_id", "arm", "status", "credits")}
            for row_id in sorted(rows)
        ], sort_keys=True, separators=(",", ":")).encode("utf-8")),
        "scorer_sha256": digest(Path(__file__).read_bytes()),
        "bootstrap_draws": args.draws,
        "cohorts": result,
        "decisions": decision(result["original"]),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("manifest", type=Path)
    parser.add_argument("predictions", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--reference", nargs="+", required=True, type=Path)
    parser.add_argument("--source-seal", default=SOURCE_SEAL)
    parser.add_argument("--draws", type=int, default=2000)
    args = parser.parse_args()
    args.output.write_text(json.dumps(run(args), indent=2, sort_keys=True) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
