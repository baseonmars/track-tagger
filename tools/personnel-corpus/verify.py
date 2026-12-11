#!/usr/bin/env python3
"""Verify private source bytes, grouped splits and adjudication coverage."""

import argparse
from collections import Counter
import json
from pathlib import Path

from corpus import canonical, decode, digest, inventory, map_identifiers, read_json
from grouping import components, show_keys

CREDIT_KINDS = {"roster", "substitute", "guest", "crew", "support", "quoted"}
PERFORMANCE_KINDS = {"roster", "substitute", "guest"}


def require(condition, message):
    if not condition:
        raise ValueError(message)


def labels(paths):
    result = {}
    for path in paths:
        for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            row = json.loads(line)
            key = row["note_id"]
            require(key not in result, f"{path.name}:{number}: repeated note label")
            result[key] = row
    return result


def source_text(root, note):
    name = note["path"]
    path = (root / name).resolve()
    require(path.is_relative_to(root.resolve()), "source path leaves corpus directory")
    data = path.read_bytes()
    require(digest(data) == note["sha256"], f"{note['note_id']}: source hash changed")
    text, encoding = decode(data)
    require(len(data) == note["bytes"] and len(text) == note["codepoints"], "source length changed")
    require(encoding == note["encoding"] and text.encode(encoding) == data, "encoding round trip failed")
    normalized = canonical(text)
    expected = digest(normalized.encode()) if normalized else None
    require(note["normalized_sha256"] == expected, "normalized source fingerprint changed")
    return text


def checked_span(span, text, key):
    require(
        isinstance(span, list) and len(span) == 2 and all(type(value) is int for value in span)
        and 0 <= span[0] < span[1] <= len(text),
        f"{key}: invalid decoded codepoint span",
    )
    return text[slice(*span)]


def validate_label(row, note, text, show=None):
    key = note["note_id"]
    for field in ("sha256", "encoding"):
        if field in row:
            require(row[field] == note[field], f"{key}: annotation {field} differs from source")
    for span in row["reviewed"]:
        checked_span(span, text, key)
    sections = bytearray(len(text))
    for section in row["sections"]:
        span = section["span"]
        checked_span(span, text, key)
        sections[span[0]:span[1]] = b"\x01" * (span[1] - span[0])
    for credit in row["credits"]:
        require(credit["kind"] in CREDIT_KINDS, f"{key}: bad credit kind")
        require(checked_span(credit["name"], text, key).strip(), f"{key}: blank name")
        if credit["role"] is not None:
            require(checked_span(credit["role"], text, key).strip(), f"{key}: blank role")
        scope = credit["scope"]
        require(scope["kind"] in {"show", "set", "track", "unknown"}, f"{key}: bad scope")
        require(scope["resolution"] in {"resolved", "unknown", "disputed"}, f"{key}: bad resolution")
        require(all(isinstance(identifier, str) and identifier for identifier in scope["identifiers"]),
                f"{key}: invalid identifiers")
        for span in scope["evidence"] + scope["markers"]:
            checked_span(span, text, key)
        if show is not None and scope["kind"] == "track" and scope["resolution"] == "resolved":
            require(scope["identifiers"] and scope["evidence"], f"{key}: resolved track lacks evidence or identifiers")
            require(map_identifiers(note, show, scope["identifiers"]) == scope["identifiers"],
                    f"{key}: resolved track IDs are absent, ambiguous or noncanonical in source inventory")
    intervals = sorted(row["reviewed"])
    end = 0
    for start, span_end in intervals:
        if start > end:
            break
        end = max(end, span_end)
    return end == len(text), sum(
        bool(line.strip()) and all(mark or not char.strip() for mark, char in zip(sections[start:start + len(line)], line))
        for start, line in line_offsets(text)
    )


def line_offsets(text):
    start = 0
    for line in text.splitlines(keepends=True):
        yield start, line
        start += len(line)


def check_metadata(root, shows):
    for show in shows:
        for snapshot in show["items_metadata"]:
            item = snapshot["item"]
            path = root / "metadata" / f"{digest(item.encode())}.json"
            raw = path.read_bytes()
            require(digest(raw) == snapshot["sha256"], "cached Archive metadata differs from the manifest")
            actual = inventory(item, snapshot["url"], snapshot["sha256"], json.loads(raw))
            for field in ("family_keys", "audio_files", "track_ids"):
                if field in snapshot:
                    require(snapshot[field] == actual[field], f"Archive inventory field {field} differs from metadata")


def check_disjoint(root, development, fresh):
    development_keys = set()
    development_shows = set()
    selected = {}
    for show in development:
        development_shows.add(show["show_id"])
        development_keys.update(show_keys(show, root))
    if (root / "development-hard-negative-candidates.json").exists():
        for show in read_json(root / "development-hard-negative-candidates.json"):
            development_shows.add(show["show_id"])
            development_keys.update(show_keys(show, root))
    item_owner = {}
    copies = {}
    family_cohort = {}
    rebuilt = {
        show["show_id"]: sorted(show_keys(show, root)) for show in fresh
    }
    for show in fresh:
        key = show["show_id"]
        require(key not in selected, "show selected twice")
        selected[key] = show
        for item in show["items"]:
            require(item_owner.setdefault(item, key) == key, "Archive item assigned to multiple shows")
        require(rebuilt[key] == show["family_keys"], "family fingerprints differ from source")
        if show["status"] == "available":
            for fingerprint in rebuilt[key]:
                if fingerprint.startswith(("bytes:", "normalized:")):
                    require(copies.setdefault(fingerprint, key) == key, "copied note occurs in two eligible shows")
            require(key not in development_shows, "eligible show overlaps development")
            require(not (set(show["family_keys"]) & development_keys), "eligible family overlaps development")
            family = show["family_id"]
            cohort = show["cohort"]
            require(family_cohort.setdefault(family, cohort) == cohort, "eligible family crosses cohorts")
    known_ids = {show["show_id"]: show["family_id"] for show in fresh}
    for family in components(fresh, root):
        family_id = min(show["show_id"] for show in family)
        require(all(known_ids[show["show_id"]] == family_id for show in family),
                "family components differ from frozen split")


def annotation_hash(row):
    return digest(json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode())


def check_sources(root, manifest, independent_a, independent_b, adjudicated, require_decisions=False):
    cohorts = {}
    seen_notes = set()
    for show in manifest:
        counts = cohorts.setdefault(show["cohort"], Counter())
        counts["selected_shows"] += 1
        counts["status_" + show["status"]] += 1
        if show["status"] == "available":
            counts["eligible_" + show.get("generalization_slice", "development")] += 1
        whole_show = bool(show["notes"]) and show["status"] == "available"
        performances = []
        disputed = []
        contextual_kinds = set()

        for note in show["notes"]:
            key = note["note_id"]
            require(key not in seen_notes, f"{key}: source listed twice in a manifest")
            seen_notes.add(key)
            text = source_text(root, note)
            counts["source_notes"] += 1
            counts["technical_companions"] += note["kind"] == "technical"
            counts["nonblank_source_lines"] += sum(bool(line.strip()) for line in text.splitlines())

            notes_covered = []
            final = adjudicated.get(key)
            for field, evidence in (("a", independent_a.get(key)), ("b", independent_b.get(key)), ("final", final)):
                if evidence is None:
                    notes_covered.append(False)
                    continue
                complete, covered_lines = validate_label(evidence, note, text, show=show if field == "final" else None)
                counts[f"labeled_notes_{field}"] += 1
                counts[f"whole_notes_{field}"] += complete
                counts[f"nonblank_section_lines_{field}"] += covered_lines
                notes_covered.append(complete)
            if not all(notes_covered):
                whole_show = False
            if final:
                performances.extend(
                    credit for credit in final["credits"]
                    if credit["kind"] in PERFORMANCE_KINDS and credit["scope"]["resolution"] != "disputed"
                )
                disputed.extend(
                    credit for credit in final["credits"]
                    if credit["kind"] in PERFORMANCE_KINDS and credit["scope"]["resolution"] == "disputed"
                )
                contextual_kinds.update(credit["kind"] for credit in final["credits"])
            if final and require_decisions:
                decisions = final.get("adjudication_decisions")
                require(isinstance(decisions, list) and decisions and all(
                    isinstance(decision, str) and decision.strip() for decision in decisions
                ), f"{key}: adjudication record missing complete decision text")
                require(key in independent_a and key in independent_b, f"{key}: missing independent inputs")
                a, b = independent_a[key], independent_b[key]
                require(final.get("source_input_record_sha256") == [annotation_hash(a), annotation_hash(b)],
                        f"{key}: independent annotation lineage does not match final record")
                counts["adjudicated_notes_exact_credit_agreement"] += a["credits"] == b["credits"]
                counts["adjudicated_notes_credit_disagreement"] += a["credits"] != b["credits"]
                counts["adjudicated_notes_section_disagreement"] += a["sections"] != b["sections"]
                counts["adjudicated_notes_changed_from_a"] += final["credits"] != a["credits"]
                counts["adjudicated_notes_changed_from_b"] += final["credits"] != b["credits"]
                counts["adjudicated_credits_unresolved"] += sum(
                    credit["scope"]["resolution"] != "resolved" for credit in final["credits"]
                    if credit["kind"] in PERFORMANCE_KINDS
                )
        for field, evidence in (("a", independent_a), ("b", independent_b)):
            if show["status"] == "available" and show["notes"] and all(
                note["note_id"] in evidence for note in show["notes"]
            ):
                counts[f"all_documents_labeled_shows_{field}"] += 1
        if whole_show:
            counts["independently_adjudicated_shows"] += 1
            polarity = "positive" if performances else "indeterminate" if disputed else "negative"
            counts[f"{polarity}_shows"] += 1
            slice_name = show.get("generalization_slice", "development")
            counts[f"adjudicated_{slice_name}_{polarity}"] += 1
            counts["shows_with_disputed_performance"] += bool(disputed)
            for scope in ("show", "set", "track", "unknown"):
                counts[f"shows_with_{scope}_performance_scope"] += any(
                    credit["scope"]["kind"] == scope for credit in performances
                )
            for kind in CREDIT_KINDS:
                counts[f"shows_with_{kind}"] += kind in contextual_kinds
            counts["unroled_shows"] += any(credit["role"] is None for credit in performances)
            counts["unresolved_scope_shows"] += any(
                credit["scope"]["resolution"] == "unknown" for credit in performances
            )
    for name, evidence in (("a", independent_a), ("b", independent_b), ("final", adjudicated)):
        require(not evidence.keys() - seen_notes, f"{name}: file refers to notes absent from manifest")
    return cohorts


def check_fictional_round_trip():
    fictional = "Header\r\nZoë Bernès – violon\r\n"
    for encoding in ("cp1252", "utf-8", "utf-8-sig"):
        data = fictional.encode(encoding)
        text, observed = decode(data)
        require(observed == encoding and text == fictional and text.encode(observed) == data,
                "fixture encoding round trip failed")
        require(checked_span([8, 18], text, "fictional") == "Zoë Bernès", "decoded name changed")
        require(checked_span([21, 27], text, "fictional") == "violon", "decoded role changed")


def check_annotation_inputs(a, b):
    first = {path.resolve() for path in a}
    second = {path.resolve() for path in b}
    require(not first.intersection(second), "independent annotations use the same file")
    first_hashes = {digest(path.read_bytes()) for path in first}
    second_hashes = {digest(path.read_bytes()) for path in second}
    require(not first_hashes.intersection(second_hashes), "independent annotation files contain identical bytes")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("manifest", type=Path)
    parser.add_argument("--a", type=Path, nargs="*", default=[])
    parser.add_argument("--b", type=Path, nargs="*", default=[])
    parser.add_argument("--adjudicated", type=Path, nargs="*", default=[])
    parser.add_argument("--seal-sha256")
    parser.add_argument("--ledger", type=Path)
    parser.add_argument("--fresh", action="store_true")
    options = parser.parse_args()
    check_fictional_round_trip()
    check_annotation_inputs(options.a, options.b)
    manifest = read_json(options.manifest)
    if options.seal_sha256:
        require(digest(options.manifest.read_bytes()) == options.seal_sha256, "manifest seal mismatch")
    if options.fresh:
        development = read_json(options.root / "development-grouped.json")
        check_disjoint(options.root, development, manifest)
        check_metadata(options.root, development + manifest)
    final = labels(options.adjudicated)
    if options.ledger:
        ledger = labels([options.ledger])
        require(ledger.keys() == final.keys(), "ledger and adjudicated reference note sets differ")
        for identifier, row in ledger.items():
            require(row["reference_record_sha256"] == annotation_hash(final[identifier]),
                    "ledger reference hash does not match adjudicated row")
            require(row["adjudication_decisions"] == final[identifier]["adjudication_decisions"],
                    "ledger omits or alters adjudication decisions")
    totals = check_sources(
        options.root, manifest, labels(options.a), labels(options.b), final,
        require_decisions=bool(options.adjudicated),
    )
    print(json.dumps(totals, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
