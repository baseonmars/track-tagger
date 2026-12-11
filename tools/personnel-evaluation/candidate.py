#!/usr/bin/env python3
"""Run three frozen research arms on intact source notes without network access."""

import argparse
from collections import Counter, defaultdict
from dataclasses import dataclass
import hashlib
import json
import math
from pathlib import Path
import re
import signal
import sys
import time
import unicodedata

HERE = Path(__file__).resolve().parent
BUDGET_FILE = HERE / "candidate-budget.json"
MODEL_FILE = HERE / "frozen-model.json"
CONFIG = json.loads(BUDGET_FILE.read_bytes())
sys.path.insert(0, str(HERE.parent / "personnel-corpus"))
from corpus import map_identifiers  # noqa: E402


# Keys are permitted source spellings. Values are auditable equivalents.
ROLES = {
    "acoustic bass": "acoustic bass", "acoustic guitar": "acoustic guitar",
    "acoustic guitars": "acoustic guitar", "acoustic": "acoustic guitar",
    "alto sax": "alto saxophone", "alto saxophone": "alto saxophone",
    "backing vocal": "backing vocals", "backing vocals": "backing vocals",
    "backup vocals": "backing vocals", "backup voocals": "backing vocals",
    "banjo": "banjo", "bass": "bass", "bass guitar": "bass", "bass vocals": "bass vocals",
    "cello": "cello", "clarinet": "clarinet", "congas": "congas",
    "dobro": "dobro", "double bass": "double bass", "drums": "drums", "drum": "drums",
    "electric bass": "electric bass", "electric bass guitar": "electric bass",
    "electric guitar": "electric guitar", "electric guitars": "electric guitar",
    "fiddle": "fiddle", "flute": "flute", "guitar": "guitar", "guitars": "guitar",
    "harmonica": "harmonica", "keyboard": "keyboards", "keyboards": "keyboards", "keys": "keyboards",
    "lead guitar": "lead guitar", "lead vocals": "lead vocals", "mandolin": "mandolin",
    "organ": "organ", "pedal steel": "pedal steel", "percussion": "percussion", "piano": "piano",
    "rhythm guitar": "rhythm guitar", "sax": "saxophone", "saxaphone": "saxophone",
    "saxophone": "saxophone", "steel guitar": "steel guitar", "suitcase": "suitcase",
    "synth": "synthesizer", "synthesizer": "synthesizer", "tenor sax": "tenor saxophone",
    "tenor saxophone": "tenor saxophone", "trombone": "trombone", "trumpet": "trumpet",
    "upright bass": "upright bass", "viola": "viola", "violin": "violin",
    "violon": "violin", "vocal": "vocals", "vocals": "vocals", "vox": "vocals",
    "woodwinds": "woodwinds",
}
PERFORMANCE = frozenset({"roster", "guest", "substitute"})
ROSTER = re.compile(r"^(?:the band|band(?: members| lineup)?|line[ -]?up|personnel|musicians|the players|performers)\s*(?:[:.]+\s*|$)", re.I)
GUEST_HEADING = re.compile(r"^(?:(?:with )?(?:special )?guests?|guest musicians)\s*[:.]*\s*$", re.I)
CONTEXT = re.compile(r"^(?:opening for|opener\b|support act\b|earlier show\b|histor(?:y|ical)\b|in tribute to|quoted\b|previous(?:ly| show)\b)", re.I)
MULTI_ACT = re.compile(r"\b(?:opening act|support act|double bill|co-headlin(?:er|ing)|set by)\b", re.I)
TECH = re.compile(r"^(?:source\b|record(?:ed|ing)\b|tap(?:ed|er|ing)\b|location\b|lineage\b|transfer(?:red|er)?\b|master(?:ed|ing)\b|mixed\b|engineer\b|tracked\b|mic(?:s| config)?\b|equip(?:ment)?\b|ffp\b|flac fingerprint\b|shntool\b|patch(?:ed|er)\b|(?:sound|audio) engineer\b)|@\S+\.\w+|https?://", re.I)
TECH_EDGE = re.compile(r"\b(?:transfer(?:red)?|master(?:ed|ing)|recorded|taped|tracked|produced|converted|mixed)\b.*\bby\b", re.I)
TRACK_HEADING = re.compile(r"^(?:disc|cd|set)\s*(?:[1-9]|one|two|three|i{1,3})\b|^(?:set\s*list|track\s*list|encore)\s*[:.!]?$", re.I)
TRACK = re.compile(r"^(?P<id>(?:[sd]\d{1,2})?t\d{1,3}|t-\d{2}|\d{1,3})(?:[.):][ \t]*|[ \t]+(?:-[ \t]+)?)(?=\S)", re.I)
MARKER = re.compile(r"\*{1,4}|[+^=$#%&@!~]")
LEGEND = re.compile(r"^(?P<marker>\*{1,4}|[+^=$#%&@!~])\s*(?P<rest>[^*+^=$#%&@!~].+)$")
SUFFIX = re.compile(r"[+^=$#%&@!~*]+\s*$")
AFFIRMS = re.compile(r"^(?:with|w/|featuring|feat\.?|guest(?:ing)?)\s*", re.I)
SUB = re.compile(r"^(?:[Tt]his show was played with\s+)?(?P<name>.+?)\s+(?:substituting|sitting in|filling in)\s+on\s+(?P<role>[^.;]+)\.?$")
DIRECT = re.compile(r"^(?P<name>.+?)\s+(?:on|plays|played)\s+(?P<role>[^.;]+)\.?$", re.I)
BARE = re.compile(r"^[^\W\d_][^\W\d_'.’\-]*(?:[.'’\-][^\W\d_]+)*\.?$", re.U)
ROLE_SEPARATOR = re.compile(r"\s*(?:[,/&]|\band\b)\s*", re.I)
ROW_SEPARATOR = re.compile(r"\s+[-–—:\t]\s*|[:–—]\s*|-(?=\s)|\s+/\s+")
BOUNDARY = re.compile(r"\r\n|[\r\n]")
PRIVATE_PARTICLES = {"de", "del", "da", "di", "du", "la", "le", "van", "von", "der", "den", "the"}
CANCELLED = False


class Halt(Exception):
    """The whole note must abstain after a cancellation or budget failure."""


@dataclass(frozen=True)
class Line:
    text: str
    start: int
    end: int

    @property
    def span(self):
        return [self.start, self.end]

    def sub(self, start, end):
        while start < end and self.text[start].isspace():
            start += 1
        while start < end and self.text[end - 1].isspace():
            end -= 1
        return Line(self.text[start:end], self.start + start, self.start + end)

    def match(self, match, group):
        return self.sub(*match.span(group))


@dataclass(frozen=True)
class Offer:
    name: Line
    role: object
    kind: str
    line: Line
    section: str
    form: str
    anchor: object = None
    marker: object = None
    explicit: bool = False
    roster_run: bool = False


def check(deadline):
    if CANCELLED:
        raise Halt("cancelled")
    if time.process_time() > deadline:
        raise Halt("budget")


def lines_for(text):
    start = 0
    lines = []
    for boundary in BOUNDARY.finditer(text):
        lines.append(Line(text[start:boundary.start()], start, boundary.start()))
        start = boundary.end()
    lines.append(Line(text[start:], start, len(text)))
    if (len(lines) > CONFIG["maximum_lines_per_note"]
            or any(len(line.text) > CONFIG["maximum_line_codepoints"] for line in lines)):
        raise Halt("truncated")
    return [line.sub(0, len(line.text)) for line in lines]


def person(text, single=False):
    words = text.replace(", Jr.", " Jr.").replace(", Sr.", " Sr.").split()
    if not (1 if single else 2) <= len(words) <= 6:
        return False
    return all(BARE.fullmatch(word) and (word[0].isupper() or word in PRIVATE_PARTICLES)
               for word in words)


def normalized(text):
    return " ".join(unicodedata.normalize("NFC", text).casefold().split())


def roles_for(line):
    parts = []
    start = 0
    for sep in ROLE_SEPARATOR.finditer(line.text):
        parts.append(line.sub(start, sep.start()))
        start = sep.end()
    parts.append(line.sub(start, len(line.text)))
    return parts if all(normalized(part.text) in ROLES for part in parts) else []


def row(line):
    # Test each delimiter because a preserved alias may itself contain one.
    for sep in ROW_SEPARATOR.finditer(line.text):
        left, right = line.sub(0, sep.start()), line.sub(sep.end(), len(line.text))
        for name, role, form in ((left, right, "name-first"), (right, left, "role-first")):
            roles = roles_for(role)
            if roles and person(name.text, single=True):
                return name, roles, form
    bracket = re.fullmatch(r"(?P<name>.+?)\s*\((?P<roles>[^()]+)\)", line.text)
    if bracket:
        name, role = line.match(bracket, "name"), line.match(bracket, "roles")
        roles = roles_for(role)
        if roles and person(name.text, single=True):
            return name, roles, "parenthetical"
    return None


def segments(line, separator):
    start = 0
    for sep in separator.finditer(line.text):
        yield line.sub(start, sep.start())
        start = sep.end()
    yield line.sub(start, len(line.text))


def inspect(lines, deadline):
    """Read the whole note. These features are source structure, never identity."""
    offers = []
    activations = defaultdict(list)
    occurrences = Counter()
    legends = Counter()
    section = "other"
    anchor = None
    multi_act = False
    rows = [() if TECH.search(line.text) else tuple(
        parsed for part in segments(line, re.compile(";")) if (parsed := row(part))
    ) for line in lines]
    index = 0
    while index < len(lines):
        check(deadline)
        line = lines[index]
        index += 1
        if not line.text:
            if section != "other":
                section, anchor = "other", None
            continue
        multi_act |= bool(MULTI_ACT.search(line.text))
        if TECH.search(line.text) or TECH_EDGE.search(line.text):
            section, anchor = "technical", line
            continue
        heading = ROSTER.match(line.text)
        if heading:
            section, anchor = "roster", line.sub(0, heading.end())
            line = line.sub(heading.end(), len(line.text))
            if not line.text:
                continue
        elif GUEST_HEADING.fullmatch(line.text):
            section, anchor = "guest", line
            continue
        elif CONTEXT.search(line.text):
            section, anchor = "context", line
            continue
        elif TRACK_HEADING.search(line.text):
            section, anchor = "tracklist", line
            continue

        track = TRACK.match(line.text)
        suffix = SUFFIX.search(line.text)
        legend = LEGEND.match(line.text)
        if track:
            identifier = line.match(track, "id")
            occurrences[identifier.text.casefold().lstrip("0")] += 1
            section, anchor = "tracklist", line
        if suffix and not legend and section != "technical":
            for match in MARKER.finditer(line.text, suffix.start(), suffix.end()):
                activations[match.group()].append((line, line.match(match, 0),
                                                  line.match(track, "id") if track else None))
        if track or section == "context":
            continue

        part = line
        marker = None
        if legend:
            marker = line.match(legend, "marker")
            legends[marker.text] += 1
            part = line.match(legend, "rest")
            if part.text.startswith("="):
                part = part.sub(1, len(part.text))
        affirmation = AFFIRMS.match(part.text)
        if affirmation:
            part = part.sub(affirmation.end(), len(part.text))
        kind = "guest" if marker or affirmation or section == "guest" else "roster"
        if section == "technical" and not marker and not affirmation:
            continue
        substitute = SUB.fullmatch(part.text)
        if substitute and not marker:
            name = part.match(substitute, "name")
            roles = roles_for(part.match(substitute, "role"))
            if person(name.text):
                offers.extend(Offer(name, role, "substitute", line, section, "substitute",
                                    anchor, explicit=True) for role in roles)
            continue

        if part == lines[index - 1]:
            parsed_rows = rows[index - 1]
        else:
            parsed_rows = tuple(parsed for segment in segments(part, re.compile(";"))
                                if (parsed := row(segment)))
        if parsed_rows:
            run = len(parsed_rows) >= 2 or any(
                0 <= neighbor < len(lines) and bool(rows[neighbor])
                for neighbor in (index - 2, index))
            for name, roles, form in parsed_rows:
                offers.extend(Offer(name, role, kind, line, section, form, anchor,
                                    marker, bool(affirmation), run) for role in roles)
            continue

        direct = DIRECT.fullmatch(part.text)
        roles = roles_for(part.match(direct, "role")) if direct else []
        named = part.match(direct, "name") if roles else part
        names = list(segments(named, re.compile(r"(?i)\s*(?:,|&|\band\b)\s*")))
        if marker and affirmation and names[-1].text == "" and index < len(lines):
            continuation = lines[index]
            if person(continuation.text):
                names[-1] = continuation
                index += 1
        if marker or affirmation or section in ("roster", "guest") or roles:
            for name in names:
                if person(name.text, single=bool(roles)):
                    offers.extend(Offer(name, role, kind, line, section, "direct" if role else "unroled",
                                        anchor, marker, bool(affirmation)) for role in roles or [None])
        elif part == line and section == "other":
            # Shape-only negative examples for the trained classifier.
            if person(part.text):
                offers.append(Offer(part, None, "roster", line, section, "unroled"))
    return offers, activations, occurrences, legends, multi_act


def rule(offer, activations):
    if offer.kind == "substitute":
        return True
    if offer.marker:
        return offer.marker.text in activations and (offer.role is not None or offer.explicit
                                                     or offer.section == "guest")
    if offer.kind == "guest":
        return (offer.explicit or offer.section == "guest") and (
            offer.role is not None or person(offer.name.text))
    return offer.role is not None and (offer.section == "roster"
                                       or offer.section == "other" and offer.roster_run)


def features(offer, linked):
    """A span-pair classifier without person names or recording IDs as features."""
    count = len(offer.name.text.split())
    keys = ["bias", f"kind:{offer.kind}", f"section:{offer.section}", f"form:{offer.form}",
            f"name_words:{count}", f"explicit:{offer.explicit}", f"linked:{linked}",
            f"run:{offer.roster_run}", f"marker:{offer.marker is not None}",
            f"section_form:{offer.section}:{offer.form}", f"kind_form:{offer.kind}:{offer.form}"]
    if offer.role is not None:
        keys += ["role_present", "role:" + ROLES[normalized(offer.role.text)]]
    return keys


def probability(weights, keys):
    logit = sum(weights.get(key, 0) for key in keys)
    return 1 / (1 + math.exp(-max(-80, min(80, logit))))


def allowed_model(offer, linked):
    if offer.marker:
        return linked and (offer.role is not None or offer.explicit or offer.section == "guest")
    if offer.section in ("technical", "context"):
        return False
    if offer.kind == "roster":
        return offer.section == "roster" or (offer.role is not None and offer.section == "other")
    return offer.explicit or offer.section == "guest"


def deduplicate(items):
    return list(dict.fromkeys(tuple(item) for item in items))


def resolve(offer, observations, note, show):
    _, activations, occurrences, legends, multi_act = observations
    linked = activations.get(offer.marker.text, []) if offer.marker else []
    scope = {"kind": "unknown", "resolution": "unknown", "evidence": [], "markers": [], "identifiers": []}
    if offer.anchor is not None and (offer.section in ("roster", "guest") or offer.anchor != offer.line):
        scope["evidence"].append(offer.anchor.span)
    if offer.marker:
        scope["markers"] = [offer.marker.span] + [marker.span for _, marker, _ in linked]
        scope["evidence"] += [line.span for line, _, _ in linked]
        if linked:
            scope["kind"] = "track"
            identifiers = [identifier for _, _, identifier in linked]
            scope["evidence"] += [identifier.span for identifier in identifiers if identifier is not None]
            if legends[offer.marker.text] > 1 or multi_act:
                scope["resolution"] = "disputed"
            elif all(identifier is not None for identifier in identifiers):
                values = [identifier.text.casefold() for identifier in identifiers]
                # A bare number can identify a file only if it occurs once in the
                # full note, even across repeated disc or set headings.
                if all(occurrences[value.lstrip("0")] == 1 for value in values):
                    mapped = map_identifiers(note, show, values)
                    if mapped and len(set(mapped)) == len(values):
                        scope["identifiers"] = mapped
                        scope["resolution"] = "resolved"
    elif offer.kind in ("roster", "substitute") and not multi_act:
        scope["kind"], scope["resolution"] = "show", "resolved"
    scope["evidence"] = [list(span) for span in deduplicate(scope["evidence"] + [offer.line.span])]
    result = {"name": offer.name.span, "role": offer.role.span if offer.role else None,
              "kind": offer.kind, "scope": scope}
    if offer.role:
        result["normalized_role"] = ROLES[normalized(offer.role.text)]
    return result


def infer_note(arm, model, text, note, show, deadline):
    lines = lines_for(text)
    check(deadline)
    if arm == "control":
        return []
    observations = inspect(lines, deadline)
    offers, activations, _, _, _ = observations
    if arm == "model" and len(offers) > CONFIG["maximum_model_windows_per_note"]:
        raise Halt("truncated")
    result = []
    seen = set()
    for offer in offers:
        check(deadline)
        accepted = rule(offer, activations)
        linked = offer.marker is not None and offer.marker.text in activations
        if not accepted and arm == "model" and allowed_model(offer, linked):
            accepted = probability(model, features(offer, linked)) >= CONFIG["model_minimum_probability"]
        if accepted:
            key = (offer.name.start, offer.name.end, offer.role.start if offer.role else None,
                   offer.role.end if offer.role else None, offer.kind)
            if key not in seen:
                result.append(resolve(offer, observations, note, show))
                seen.add(key)
    check(deadline)
    return result


def read_note(root, note, remaining):
    path = root / note["path"]
    if not path.resolve().is_relative_to(root.resolve()):
        raise Halt("unreadable")
    limit = min(CONFIG["maximum_bytes_per_note"], remaining)
    try:
        with path.open("rb") as stream:
            content = stream.read(limit + 1)
    except FileNotFoundError as exc:
        raise Halt("missing") from exc
    except OSError as exc:
        raise Halt("unreadable") from exc
    if len(content) > limit:
        raise Halt("truncated")
    if hashlib.sha256(content).hexdigest() != note["sha256"]:
        raise Halt("unreadable")
    try:
        text = content.decode(note["encoding"])
    except (LookupError, UnicodeError) as exc:
        raise Halt("unreadable") from exc
    if "\x00" in text or len(text) != note.get("codepoints", len(text)):
        raise Halt("unreadable")
    return text, len(content)


def bounded_inventory(show, note):
    for item in show.get("items_metadata", []):
        if item["item"] == note["item"]:
            if (len(item.get("audio_files", [])) > CONFIG["maximum_audio_files_per_item"]
                    or len(item.get("track_ids", {})) > CONFIG["maximum_audio_files_per_item"]):
                raise Halt("truncated")
            return {"items_metadata": [item]}
    return {"items_metadata": []}


def related_conflicts(rows):
    """Withhold resolved scope for competing rosters in the same item and arm."""
    for note_rows in rows.values():
        rosters = {key: {identity for row in values for identity in row.pop("_roster", [])}
                   for key, values in note_rows.items()}
        populated = [roster for roster in rosters.values() if roster]
        for key, values in note_rows.items():
            roster = rosters[key]
            if not roster or all(roster <= other or other <= roster for other in populated):
                continue
            agreed = set.intersection(*populated)
            for row in values:
                for credit in row["credits"]:
                    identity = credit.pop("_identity", None)
                    if identity is not None and identity not in agreed:
                        scope = credit["scope"]
                        scope.update(kind="unknown", resolution="disputed", identifiers=[])
                row["diagnostic"] = "same-item roster disagreement"
        for values in note_rows.values():
            for row in values:
                for credit in row["credits"]:
                    credit.pop("_identity", None)


def run(model, root, manifest, output):
    for show in manifest:
        remaining = CONFIG["maximum_bytes_per_show"]
        remaining_cpu = dict.fromkeys(CONFIG["arms"], CONFIG["maximum_show_arm_cpu_ms"] / 1000)
        result = []
        by_item_arm = defaultdict(lambda: defaultdict(list))
        for index, note in enumerate(show["notes"]):
            load_cpu = time.process_time()
            load_wall = time.perf_counter()
            load_status = "ok"
            try:
                check(math.inf)
                if index >= CONFIG["maximum_notes_per_show"]:
                    raise Halt("truncated")
                text, used = read_note(root, note, remaining)
                remaining -= used
                source_show = bounded_inventory(show, note)
            except Halt as failure:
                load_status = str(failure)
            load_cpu = time.process_time() - load_cpu
            load_wall = time.perf_counter() - load_wall
            for arm in CONFIG["arms"]:
                start_cpu = time.process_time()
                start_wall = time.perf_counter()
                status, credits = load_status, []
                if status == "ok":
                    try:
                        credits = infer_note(arm, model, text, note, source_show,
                                             start_cpu + remaining_cpu[arm] - load_cpu)
                    except Halt as failure:
                        status = str(failure)
                elapsed = time.process_time() - start_cpu + load_cpu
                remaining_cpu[arm] -= elapsed
                row = {"note_id": note["note_id"], "arm": arm, "status": status,
                       "diagnostic": None if status == "ok" else status,
                       "credits": credits, "cpu_ms": elapsed * 1000,
                       "wall_ms": (time.perf_counter() - start_wall + load_wall) * 1000}
                roster = []
                for credit in credits:
                    if credit["kind"] == "roster" and credit["scope"]["kind"] == "show":
                        a, b = credit["name"]
                        identity = (normalized(text[a:b]), credit.get("normalized_role"))
                        credit["_identity"] = identity
                        roster.append(identity)
                row["_roster"] = roster
                by_item_arm[(note["item"], arm)][note["note_id"]].append(row)
                result.append(row)
        related_conflicts(by_item_arm)
        for row in result:
            print(json.dumps(row, ensure_ascii=False), file=output)


def train(root, docs):
    sources = {}
    for path in sorted(docs.glob("development*.json")):
        for show in json.loads(path.read_bytes()):
            sources.update({note["note_id"]: note for note in show["notes"]})
    examples = []
    digests = {}
    notes_used = set()
    for path in sorted(docs.glob("development*reference.jsonl")):
        digests[path.name] = hashlib.sha256(path.read_bytes()).hexdigest()
        with path.open(encoding="utf-8") as reader:
            for raw in reader:
                record = json.loads(raw)
                note_id = record["note_id"]
                if note_id in notes_used or not record["cohort"].startswith("development"):
                    raise ValueError("training requires unique development-note references")
                note = sources[note_id]
                if note["sha256"] != record["sha256"]:
                    raise ValueError(f"source hash mismatch for {note_id}")
                text, _ = read_note(root, note, CONFIG["maximum_bytes_per_note"])
                notes_used.add(note_id)
                targets = {(tuple(credit["name"]), tuple(credit["role"]) if credit["role"] else None,
                            credit["kind"]) for credit in record["credits"]}
                offers, links, _, _, _ = inspect(lines_for(text), math.inf)
                for offer in offers:
                    linked = offer.marker is not None and offer.marker.text in links
                    label = (tuple(offer.name.span), tuple(offer.role.span) if offer.role else None,
                             offer.kind) in targets
                    examples.append((features(offer, linked), label))
    if not examples or not any(label for _, label in examples) or all(label for _, label in examples):
        raise ValueError("training requires positive and negative span pairs")
    counts = Counter(feature for keys, _ in examples for feature in keys)
    vocabulary = set(sorted(counts, key=lambda key: (-counts[key], key))[:CONFIG["maximum_model_features"]])
    weights = dict.fromkeys(sorted(vocabulary), 0.0)
    for _ in range(CONFIG["model_iterations"]):
        for keys, label in examples:
            error = int(label) - probability(weights, keys)
            for key in keys:
                if key in weights:
                    gradient = error - CONFIG["model_l2"] * weights[key]
                    weights[key] += CONFIG["model_learning_rate"] * gradient
    return {"algorithm": "l2-logistic-span-pair-sgd-v1", "training_notes": len(notes_used),
            "training_pairs": len(examples), "training_positive_pairs": sum(label for _, label in examples),
            "reference_sha256": digests, "budget_sha256": hashlib.sha256(BUDGET_FILE.read_bytes()).hexdigest(),
            "weights": {key: round(value, 8) for key, value in weights.items()}}


def load_model(path):
    start = time.perf_counter()
    with path.open("rb") as stream:
        content = stream.read(CONFIG["maximum_model_bytes"] + 1)
    if len(content) > CONFIG["maximum_model_bytes"]:
        raise ValueError("model pack exceeds its size budget")
    model = json.loads(content)
    if model["budget_sha256"] != hashlib.sha256(BUDGET_FILE.read_bytes()).hexdigest():
        raise ValueError("model pack and budget are from different freezes")
    weights = model["weights"]
    if len(weights) > CONFIG["maximum_model_features"] or not all(
        math.isfinite(weight) for weight in weights.values()
    ):
        raise ValueError("model pack has invalid weights")
    elapsed = (time.perf_counter() - start) * 1000
    if elapsed > CONFIG["maximum_cold_load_ms"]:
        raise ValueError("model pack exceeds its load budget")
    return weights, elapsed


def cancel(_signum, _frame):
    global CANCELLED
    CANCELLED = True


def main():
    command = argparse.ArgumentParser(description=__doc__)
    commands = command.add_subparsers(dest="mode", required=True)
    training = commands.add_parser("train")
    training.add_argument("root", type=Path)
    training.add_argument("docs", type=Path)
    training.add_argument("output", type=Path)
    inference = commands.add_parser("infer")
    inference.add_argument("root", type=Path)
    inference.add_argument("manifest", type=Path)
    inference.add_argument("output", type=Path)
    args = command.parse_args()
    if args.mode == "train":
        model = train(args.root, args.docs)
        args.output.write_text(json.dumps(model, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        return
    signal.signal(signal.SIGINT, cancel)
    signal.signal(signal.SIGTERM, cancel)
    weights, load_ms = load_model(MODEL_FILE)
    print(json.dumps({"model_load_ms": load_ms, "model_bytes": MODEL_FILE.stat().st_size}), file=sys.stderr)
    manifest = json.loads(args.manifest.read_bytes())
    with args.output.open("w", encoding="utf-8") as output:
        run(weights, args.root, manifest, output)


if __name__ == "__main__":
    main()
