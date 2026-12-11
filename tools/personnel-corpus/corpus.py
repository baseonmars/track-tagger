#!/usr/bin/env python3
"""Acquire and verify an external, local-only Live Music Archive corpus."""

import argparse
import collections
import concurrent.futures
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import unicodedata
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen

BASE = "https://archive.org"
DOCS = Path(__file__).resolve().parents[2] / "docs/research/personnel-corpus"
LIMIT = 256 * 1024
NOTE_SUFFIXES = {".txt", ".md5", ".ffp", ".st5"}
SEED = "track-tagger-personnel-37-v1"
QUERY = "collection:etree AND addeddate:[2026-01-01 TO 2026-12-11]"
FIELD_NAMES = ["identifier", "creator", "date", "collection"]
SOURCE_LIMIT = 500
COMPANION = re.compile(r"ffp|md5|checksums?|shntool|fingerprints?|\.log\.txt$", re.I)
CHECKSUM_ROW = re.compile(
    r"^(?:.+[:=]\s*[a-f0-9]{32,64}|[a-f0-9]{32,64}\s+\*?.+|"
    r"(?:MD5|SHA1|SHA256)\s*\(.+\)\s*=\s*[a-f0-9]{32,64})$", re.I
)
REPORT_ROW = re.compile(r"^\s*\d+:\d{2}(?:\.\d+)?\s+\d+\s+.+$")
CHALLENGE = re.compile(
    r"(?im)^\s*(?:personnel|musicians|line[ -]?up|band members|with special guests?)\b"
    r"|^.{3,60}\s[-–—:]\s(?:vocals?|guitars?|bass|drums?|keys|keyboards?|fiddle|sax|piano|banjo)\b"
    r"|\b(?:on vocals|on guitar|on piano|on fiddle|on drums|on bass|special guest)\b"
)
AUDIO_ID = re.compile(
    r"(?:((?:d\d+|s\d+)t\d+)(?=[^a-z0-9]|$)"
    r"|(?<![a-z0-9])(tr?\d+)(?=[^a-z0-9]|$)|^(\d{1,3})(?=[^0-9]))", re.I
)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def write_json(path, value):
    data = (json.dumps(value, ensure_ascii=False, indent=2) + "\n").encode()
    path.write_bytes(data)
    return digest(data)


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def cache_url(path, url, limit):
    if path.exists():
        data = path.read_bytes()
    else:
        request = Request(url, headers={"User-Agent": "TrackTagger-personnel-research/1.0"})
        with urlopen(request, timeout=12) as response:
            data = response.read(limit + 1)
        if len(data) <= limit:
            path.write_bytes(data)
    if len(data) > limit:
        raise ValueError("response exceeds byte cap")
    return data


def canonical(value):
    if isinstance(value, list):
        value = " ".join(value)
    return " ".join(re.findall(r"\w+", unicodedata.normalize("NFKC", value or "").casefold()))


def decode(data):
    for encoding in (("utf-8-sig",) if data.startswith(b"\xef\xbb\xbf") else ()) + (
        "utf-8", "cp1252", "iso-8859-1"
    ):
        try:
            return data.decode(encoding), encoding
        except UnicodeDecodeError:
            pass
    raise AssertionError("ISO-8859-1 should decode every byte")


def archive_url(item, name):
    return f"{BASE}/download/{quote(item, safe='')}/{quote(name, safe='')}"


def note(root, item, name, expected=None, cache=None, legacy_technical_screen=False):
    if Path(name).suffix.casefold() not in NOTE_SUFFIXES:
        raise ValueError("source is not a recognized note or technical text file")
    url = archive_url(item, name)
    identifier = digest(f"{item}/{name}".encode())[:20]
    path = root / "note" / identifier
    if cache and not path.exists():
        data = cache.read_bytes()
        if len(data) <= LIMIT:
            path.write_bytes(data)
    data = cache_url(path, url, LIMIT)
    sha = digest(data)
    if expected and sha != expected:
        raise ValueError(f"source hash mismatch for {url}")
    decoded, encoding = decode(data)
    if "\x00" in decoded:
        raise ValueError("NUL in text file")
    return {
        "note_id": identifier, "item": item, "file": name, "url": url,
        "path": str(path.relative_to(root)), "sha256": sha, "bytes": len(data),
        "encoding": encoding, "codepoints": len(decoded), "kind": document_kind(name, decoded, legacy_technical_screen),
        "normalized_sha256": digest(canonical(decoded).encode()) if canonical(decoded) else None,
    }


def setup(root):
    root = root.resolve()
    if any((ancestor / ".git").exists() for ancestor in (root, *root.parents)):
        raise ValueError("corpus data must live outside a Git tree")
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    for name in ("note", "metadata"):
        (root / name).mkdir(exist_ok=True)


def document_kind(name, text, legacy=False):
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    if legacy:
        fingerprints = sum(bool(re.search(r"(?i)\b[a-f0-9]{32,64}\b", line)) for line in lines)
        return "technical" if COMPANION.search(name) or (lines and fingerprints >= len(lines) / 2) else "note"
    if not lines:
        return "technical" if COMPANION.search(name) else "note"
    comments = [line for line in lines if line.startswith((";", "#"))]
    checksum_rows = [line for line in lines if not line.startswith((";", "#"))]
    if checksum_rows and all(CHECKSUM_ROW.fullmatch(line) for line in checksum_rows):
        # Generated comments do not add a track list. A personnel heading
        # or asserted role inside a comment remains evidence for a mixed note.
        return "note" if any(CHALLENGE.search(line.lstrip(";# ")) for line in comments) else "technical"
    header = next((index for index, line in enumerate(lines) if "expanded size" in line.casefold()), None)
    if header is not None and all(
        line.casefold().startswith(("shntool ", "copyright ")) for line in lines[:header]
    ) and all(REPORT_ROW.fullmatch(line) or re.fullmatch(r"[-\s]+", line) for line in lines[header + 1:]):
        return "technical"
    return "note"


def item_metadata(root, item):
    url = f"{BASE}/metadata/{quote(item, safe='')}"
    path = root / "metadata" / f"{digest(item.encode())}.json"
    raw = cache_url(path, url, 5 * 1024 * 1024)
    return url, digest(raw), json.loads(raw)


def development(root, cache_root):
    seeds = read_json(DOCS / "seeds.json")
    shows = []
    for item, filename, sha, act, date in seeds:
        cached = cache_root / "packages" / item / "notes" / filename if cache_root else None
        if cached and not cached.is_file():
            cached = None
        selected = note(root, item, filename, sha, cached)
        shows.append({"show_id": f"ia:{canonical(act)}:{date}", "act": act, "date": date,
                      "items": [item], "notes": [selected], "status": "available",
                      "items_metadata": [], "cohort": "development", "selection": "ticket-36-pinned"})
    write_json(root / "development.json", shows)


def inventory(item, url, metadata_sha, payload):
    from grouping import metadata_keys

    meta = payload.get("metadata", {})
    files = payload.get("files", [])
    tracks = sorted({file["name"] for file in files if file["name"].lower().endswith((".flac", ".shn"))
                     and (file.get("source") == "original" or not file.get("source"))})
    ids = {}
    for track in tracks:
        matches = [
            next(part for part in match.groups() if part)
            for match in AUDIO_ID.finditer(Path(track).stem)
        ]
        if len(matches) == 1:
            ids.setdefault(matches[0].casefold(), []).append(track)
    return {
        "item": item, "url": url, "sha256": metadata_sha,
        "license_url": meta.get("licenseurl"), "access": meta.get("access-restricted-item", "not indicated"),
        "track_ids": ids, "audio_files": tracks,
        "family_keys": sorted(metadata_keys(meta)),
    }


def map_identifiers(note, show, values):
    """Confirm checked note IDs with unique original-name tokens in the same item."""
    inv = next((i for i in show['items_metadata'] if i['item'] == note['item']), {})
    normalized = []
    for value in values:
        value = value.casefold()
        direct = inv.get('track_ids', {}).get(value, [])
        if len(direct) == 1:
            normalized.append(value)
            continue
        files = inv.get('audio_files', [])
        if len(value) == 2 and value.isdigit():
            matches = [file for file in files if re.search(rf'(?:-|t){value}\.flac$', file, re.I)]
            if len(matches) == 1:
                normalized.append(value)
                continue
        elif re.fullmatch(r't-\d{2}', value):
            matches = [file for file in files if re.search(rf'(?<![a-z0-9]){value}\.flac$', file, re.I)]
            if len(matches) == 1:
                normalized.append(value)
                continue
        elif re.fullmatch(r'[sd]\d+t\d+|t\d+', value):
            token = re.fullmatch(r'(?:([sd])(\d+))?t(\d+)', value)
            part = '' if token[1] is None else f'{token[1]}0*{int(token[2])}'
            regex = re.compile(rf'{part}t0*{int(token[3])}(?![a-z0-9])', re.I)
            matches = [file for file in files if regex.search(file)]
            if len(matches) == 1:
                normalized.append(regex.search(matches[0]).group().casefold())
                continue
        elif re.fullmatch(r"(?:set|disc)\d+[a-z_-]+\d+", value):
            token = re.compile(rf"(?<![a-z0-9]){re.escape(value)}(?![a-z0-9])", re.I)
            if sum(bool(token.search(file)) for file in files) == 1:
                normalized.append(value)
                continue
        return None
    return normalized

def acquire_item(root, row, legacy_technical_screen=False):
    item = row["identifier"]
    show_key = row["show_id"]
    result = {"show_id": show_key, "act": row.get("creator"), "date": row.get("date", "")[:10],
              "items": [item], "items_metadata": [], "notes": [], "failures": []}
    try:
        url, metadata_sha, payload = item_metadata(root, item)
        meta = payload.get("metadata", {})
        files = payload.get("files", [])
        result["items_metadata"] = [inventory(item, url, metadata_sha, payload)]
        if str(meta.get("access-restricted-item", "")).lower() in {"true", "1"}:
            raise ValueError("restricted item")
        for file in sorted(files, key=lambda record: record["name"]):
            name = file["name"]
            if Path(name).suffix.casefold() not in NOTE_SUFFIXES:
                continue
            if str(file.get("private", "")).lower() in {"true", "1"}:
                result["failures"].append({"file": name, "error": "restricted file"})
                continue
            try:
                record = note(root, item, name, legacy_technical_screen=legacy_technical_screen)
                result["notes"].append(record)
            except (OSError, ValueError) as error:
                result["failures"].append({"file": name, "error": str(error)})
    except (OSError, ValueError) as error:
        result["failures"].append({"file": None, "error": str(error)})
    return result


def frame(root, page):
    query = QUERY if page < 3 else QUERY + (
        ' AND (description:(personnel OR lineup OR "special guest" OR "on vocals" OR "on guitar")'
        ' OR notes:(personnel OR lineup OR "special guest" OR "on vocals" OR "on guitar"))'
    )
    url = f"{BASE}/advancedsearch.php?" + urlencode({
        "q": query, "fl[]": FIELD_NAMES, "output": "json", "rows": SOURCE_LIMIT,
        "sort[]": ["addeddate desc", "identifier asc"], "page": min(page, 2) if page < 3 else page - 2,
    }, doseq=True)
    raw = cache_url(root / ("frame.json" if page == 1 else f"frame-{page}.json"), url, 5 * 1024 * 1024)
    search = json.loads(raw)
    if search["responseHeader"]["status"]:
        raise ValueError("Archive search did not complete")
    return url, digest(raw), search["response"]


def normalize_row(row):
    act = canonical(row.get("creator"))
    date = row.get("date", "")[:10]
    if not act or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", date):
        return None
    return {**row, "show_id": f"ia:{act}:{date}"}


def group_items(records):
    result = {key: records[0][key] for key in ("show_id", "act", "date")}
    for key in ("items", "items_metadata", "notes", "failures"):
        result[key] = [value for record in records for value in record[key]]
    result["status"] = ("partial" if result["failures"] else "available") if any(
        note["kind"] == "note" for note in result["notes"]
    ) else "unavailable"
    return result


def fresh(root, cache_root, page, legacy_technical_screen=False):
    url, frame_sha, response = frame(root, page)
    rows = collections.defaultdict(list)
    for raw in response["docs"]:
        row = normalize_row(raw)
        if row:
            rows[row["show_id"]].append(row)
    seen = {row[0] for row in read_json(DOCS / "seeds.json")}
    if cache_root:
        seen.update(path.name for path in (cache_root / "packages").iterdir())
    dev_acts = {canonical(row[3]) for row in read_json(DOCS / "seeds.json")}
    prior_shows = set()
    if page > 1:
        for previous in range(1, page):
            file = "fresh-provisional.json" if previous == 1 else f"fresh-provisional-{previous}.json"
            if (root / file).exists():
                prior_shows.update(show["show_id"] for show in read_json(root / file))
    eligible = {
        key: found for key, found in rows.items()
        if key not in prior_shows and all(row["identifier"] not in seen and canonical(row.get("creator")) not in dev_acts for row in found)
    }
    order = sorted(eligible, key=lambda key: digest(f"{SEED}:{key}".encode()))
    prevalence = order[:85] if page == 1 else []
    enrichment_pool = order[85:205] if page == 1 else order[:140] if page == 2 else order[:100]
    chosen = [row for key in prevalence + enrichment_pool for row in eligible[key]]
    with concurrent.futures.ThreadPoolExecutor(max_workers=10) as executor:
        results = list(executor.map(lambda row: acquire_item(root, row, legacy_technical_screen), chosen))
    grouped = collections.defaultdict(list)
    for row in results:
        grouped[row["show_id"]].append(row)

    # Select challenge candidates from the disjoint, independently ranked reserve.
    # The screen is a selection device, never an annotation.
    challenge = []
    for key in enrichment_pool:
        group = group_items(grouped[key])
        if any(CHALLENGE.search((root / source["path"]).read_bytes().decode(source["encoding"]))
               for source in group["notes"] if source["kind"] == "note"):
            challenge.append(key)

    selected = []
    for cohort, keys in (("prevalence", prevalence), ("challenge", challenge[:45])):
        for key in keys:
            group = group_items(grouped[key])
            group.update(cohort=cohort, selection="seeded-show-rank" if cohort == "prevalence" else
                         "ranked-reserve-personnel-screen")
            selected.append(group)
    audit_name = "frame-audit.json" if page == 1 else f"frame-audit-{page}.json"
    write_json(root / audit_name, {
        "frame_url": url, "frame_sha256": frame_sha, "seed": SEED,
        "frame_total": response["numFound"], "frame_rows": len(response["docs"]),
        "frame_show_keys": len(rows), "eligible_show_keys": len(eligible), "excluded_items": sorted(seen),
        "screened": [group_items(grouped[key]) for key in enrichment_pool], "screen_positive_ids": challenge,
        "access_date": datetime.datetime.now(datetime.timezone.utc).date().isoformat(),
    })
    selected_name = "fresh-provisional.json" if page == 1 else f"fresh-provisional-{page}.json"
    write_json(root / selected_name, selected)


def replay(root, manifest):
    def fetch(expected):
        error = None
        for _ in range(3):
            try:
                actual = note(root, expected["item"], expected["file"], expected["sha256"])
            except OSError as failure:
                error = failure
                continue
            if actual["note_id"] != expected["note_id"] or actual["encoding"] != expected["encoding"]:
                raise ValueError(f"manifest source identity or encoding mismatch: {expected['note_id']}")
            return
        raise ValueError(f"could not replay Archive note {expected['note_id']}") from error

    notes = {row["note_id"]: row for show in read_json(manifest) for row in show["notes"]}
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as executor:
        list(executor.map(fetch, notes.values()))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("development", "fresh", "replay"))
    parser.add_argument("root", type=Path)
    parser.add_argument("--cache", type=Path)
    parser.add_argument("--page", type=int, default=1)
    parser.add_argument("--manifest", type=Path)
    parser.add_argument("--legacy-technical-screen", action="store_true")
    args = parser.parse_args()
    root = args.root.resolve()
    os.umask(0o077)
    setup(root)
    if args.mode == "development":
        development(root, args.cache)
    elif args.mode == "fresh":
        fresh(root, args.cache, args.page, args.legacy_technical_screen)
    elif args.manifest:
        replay(root, args.manifest)
    else:
        parser.error("--manifest is required with replay")


if __name__ == "__main__":
    main()
