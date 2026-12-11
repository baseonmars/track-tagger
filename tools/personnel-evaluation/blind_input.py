#!/usr/bin/env python3
"""Expose only eligible source documents and file inventories to offline inference."""

import argparse
from hashlib import sha256
import json
from pathlib import Path


def select(row, fields):
    return {field: row[field] for field in fields}


def blind_input(shows):
    return [
        {
            "notes": [
                select(note, ("note_id", "path", "sha256", "encoding", "codepoints", "item"))
                for note in show["notes"]
            ],
            "items_metadata": [
                select(item, ("item", "audio_files", "track_ids"))
                for item in show["items_metadata"]
            ],
        }
        for show in shows if show["status"] == "available"
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("manifest", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--sha256", required=True)
    args = parser.parse_args()
    content = args.manifest.read_bytes()
    if sha256(content).hexdigest() != args.sha256:
        parser.error("source seal mismatch")
    args.output.write_text(json.dumps(blind_input(json.loads(content)), ensure_ascii=False,
                                     sort_keys=True, separators=(",", ":")) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
