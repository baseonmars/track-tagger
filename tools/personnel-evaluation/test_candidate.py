import hashlib
import io
import json
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

import candidate


class CandidateTest(unittest.TestCase):
    def predict(self, text, files=(), arm="rules", weights=None):
        note = {"item": "fictional"}
        show = {"items_metadata": [{"item": "fictional", "audio_files": list(files)}]}
        return candidate.infer_note(arm, weights or {}, text, note, show, time.process_time() + 2)

    def test_codepoint_role_and_crew_context(self):
        text = ("Taped by Zoe Crew\r\n\r\nPersonnel:\r\nZoë Bernès – violon, vocals\r\n"
                "Piano: Imani Knox\r\n\r\n01. Jones - Guitar\r\n")
        proposals = self.predict(text)
        spans = [
            (text[slice(*credit["name"])], text[slice(*credit["role"])], credit["normalized_role"])
            for credit in proposals
        ]
        self.assertEqual(spans, [("Zoë Bernès", "violon", "violin"), ("Zoë Bernès", "vocals", "vocals"),
                                 ("Imani Knox", "Piano", "piano")])
        self.assertEqual(self.predict(text, arm="control"), [])

    def test_independent_markers_on_same_track(self):
        text = "01. Maple*\n02. Lantern*+\n03. Evening+\n\n* Ada Moss – piano\n+ Lee Yan – drums\n"
        files = ["recording-01.flac", "recording-02.flac", "recording-03.flac"]
        first, second = self.predict(text, files)
        self.assertEqual(first["scope"]["identifiers"], ["01", "02"])
        self.assertEqual(second["scope"]["identifiers"], ["02", "03"])
        self.assertEqual([text[slice(*span)] for span in second["scope"]["markers"]], ["+", "+", "+"])

    def test_repeated_number_and_wrapped_unknown_scope(self):
        text = "Set 1\n01. Lantern*\nSet 2\n01. Evening\n\n*with Ada Moss and\nLee Yan\n"
        proposals = self.predict(text, ["recording-01.flac"])
        self.assertEqual([text[slice(*c["name"])] for c in proposals], ["Ada Moss", "Lee Yan"])
        self.assertTrue(all(c["scope"]["kind"] == "track" and c["scope"]["resolution"] == "unknown"
                            and not c["scope"]["identifiers"] for c in proposals))

    def test_unmarked_guest_never_expands(self):
        text = "Guest:\nAda Moss – piano\n\n01. Lantern\n"
        proposal, = self.predict(text, ["recording-01.flac"])
        self.assertEqual(proposal["scope"]["kind"], "unknown")
        self.assertEqual(proposal["scope"]["identifiers"], [])

    def test_bare_cover_attribution_does_not_propose(self):
        text = "01. Lantern*\n\n* The Moon Band\n"
        self.assertEqual(self.predict(text, ["recording-01.flac"]), [])

    def test_model_additions_use_same_resolver_and_crew_boundary(self):
        weights = {"bias": 8}
        text = "Personnel:\nZoë Bernès\n\nTaper: Imani Knox\n"
        self.assertEqual(self.predict(text), [])
        proposal, = self.predict(text, arm="model", weights=weights)
        self.assertEqual(text[slice(*proposal["name"])], "Zoë Bernès")
        self.assertIsNone(proposal["role"])
        self.assertEqual(proposal["scope"]["kind"], "show")

    def test_show_disagreement_preserves_person_without_scope(self):
        first = "Personnel:\nAda Moss – guitar\n"
        second = "Personnel:\nLee Yan – guitar\n"
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            notes = []
            for number, text in enumerate((first, second)):
                name = str(number)
                data = text.encode()
                (root / name).write_bytes(data)
                notes.append({"item": "fictional", "note_id": name, "path": name, "encoding": "utf-8",
                              "sha256": hashlib.sha256(data).hexdigest()})
            out = io.StringIO()
            candidate.run({}, root, [{"notes": notes}], out)
        rows = list(map(json.loads, out.getvalue().splitlines()))
        for row in rows:
            if row["arm"] != "control":
                proposal, = row["credits"]
                self.assertEqual(proposal["scope"]["resolution"], "disputed")
                self.assertEqual(proposal["scope"]["kind"], "unknown")

    def test_budget_and_cancellation_produce_whole_note_abstention(self):
        for text, cancellation, expected in (("x" * 1025, False, "truncated"),
                                             ("Personnel:\nAda Moss – guitar", True, "cancelled")):
            with self.subTest(expected=expected), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                data = text.encode()
                (root / "note").write_bytes(data)
                note = {"item": "fictional", "note_id": "note", "path": "note", "encoding": "utf-8",
                        "sha256": hashlib.sha256(data).hexdigest()}
                out = io.StringIO()
                with patch.object(candidate, "CANCELLED", cancellation):
                    candidate.run({}, root, [{"notes": [note]}], out)
                self.assertEqual([(r["status"], r["credits"]) for r in map(json.loads, out.getvalue().splitlines())],
                                 [(expected, [])] * 3)


if __name__ == "__main__":
    unittest.main()
