"""Group recognizable recording and taper/template relationships."""

import collections
import re

from corpus import canonical, decode, digest, read_json

TEMPLATE_LINE = re.compile(
    r"(?im)^\s*(?:taper|taped by|recorded by|transfer|transferred by|"
    r"recording by|recordist|seeded by|source|lineage|conversion|equipment)\s*[:=-]\s*(.{5,150})$"
)


def template_keys(text):
    return {
        "template:" + digest(value.encode())
        for match in TEMPLATE_LINE.finditer(text)
        if len((value := canonical(match[0]))) >= 12
    }


def metadata_keys(meta):
    keys = set()
    for field in ("uploader", "taper", "transferer"):
        value = canonical(meta.get(field))
        if value:
            keys.add(field + ":" + digest(value.encode()))
    return keys


def historical(cache_root, docs_dir):
    acts, shows, keys = set(), set(), set()
    for source in read_json(docs_dir.parent / "notes-corpus-sources.json"):
        act = canonical(source.get("artist"))
        date = source.get("show_date")
        if act and date:
            acts.add(act)
            shows.add(f"ia:{act}:{date}")
        keys.add("bytes:" + source["source_sha256"])
    if cache_root is None:
        return acts, shows, keys
    for directory in sorted((cache_root / "packages").iterdir()):
        meta_path = directory / "archive-metadata.json"
        if not meta_path.is_file():
            continue
        row = read_json(meta_path).get("metadata", {})
        act = canonical(row.get("creator"))
        date = str(row.get("date", ""))[:10]
        if act and date:
            acts.add(act)
            shows.add(f"ia:{act}:{date}")
        keys.update(metadata_keys(row))
    for path in sorted((cache_root / "packages").glob("*/notes/*")):
        if path.is_file():
            data = path.read_bytes()
            keys.add("bytes:" + digest(data))
            content, _ = decode(data)
            normalized = canonical(content)
            if normalized:
                keys.add("normalized:" + digest(normalized.encode()))
            keys.update(template_keys(content))
    return acts, shows, keys


def show_keys(show, root):
    keys = {key for item in show["items_metadata"] for key in item.get("family_keys", [])}
    for note in show["notes"]:
        if note["kind"] != "note":
            continue
        keys.add("bytes:" + note["sha256"])
        if note["normalized_sha256"]:
            keys.add("normalized:" + note["normalized_sha256"])
        keys.update(template_keys((root / note["path"]).read_bytes().decode(note["encoding"])))
    return keys


def components(shows, root):
    parents = {show["show_id"]: show["show_id"] for show in shows}
    owners = {}

    def find(key):
        while key != parents[key]:
            parents[key] = key = parents[parents[key]]
        return key

    for show in shows:
        identifier = show["show_id"]
        show["family_keys"] = sorted(show_keys(show, root))
        for key in show["family_keys"]:
            owner = owners.setdefault(key, identifier)
            first, second = sorted((find(owner), find(identifier)))
            parents[second] = first

    output = collections.defaultdict(list)
    for show in shows:
        output[find(show["show_id"])].append(show)
    return list(output.values())
