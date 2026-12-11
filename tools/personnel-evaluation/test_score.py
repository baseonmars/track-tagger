"""Fictional cases for exact spans, source association and failure denominators."""

import unittest
from collections import Counter

import score


NOTE = {"note_id": "fictional", "item": "fixture"}
FILES = ["band-s1t01.flac", "band-s1t02.flac", "band-s2t01.flac"]
SHOW = {"status": "available", "notes": [NOTE], "items_metadata": [
    {"item": "fixture", "audio_files": FILES, "track_ids": {"s1t01": [FILES[0]], "s1t02": [FILES[1]]}},
]}
TEXT = "Rae Lee – drums\r\nJo Patel – transfer"


def credit(kind="guest", span=(0, 7), role=(10, 15), scope="track", identifiers=("s1t01",),
           resolution="resolved"):
    return {"kind": kind, "name": list(span), "role": list(role) if role is not None else None,
            "scope": {"kind": scope, "identifiers": list(identifiers), "resolution": resolution,
                      "evidence": [list(span)], "markers": []}}


def row(credits, status="ok"):
    return {"status": status, "credits": credits}


class ScoreTests(unittest.TestCase):
    def test_wrong_track_and_crew_confusion(self):
        reference = {"credits": [credit(), credit("crew", (17, 25), (28, 36), "show", ())]}
        proposals = [credit(identifiers=("s1t02",)), credit("roster", (17, 25), None, "show", ())]
        counts = Counter()
        score.score_note(NOTE, SHOW, TEXT, reference, row(proposals), counts)
        self.assertEqual(counts["guest:wrong_scope"], 1)
        self.assertEqual(counts["guest:wrong_track"], 1)
        self.assertEqual(counts["roster:crew_confusions"], 1)
        self.assertEqual(counts["roster:wrong_track"], 1)
        self.assertEqual(counts["unroled:crew_confusions"], 1)
        self.assertEqual(counts["all:correct"], 0)

    def test_missing_output_and_unmapped_scope(self):
        unknown = credit(identifiers=(), resolution="unknown")
        ref = {"credits": [unknown], "issues": []}
        counts = score.score_show(SHOW, [(NOTE, TEXT, ref)], {}, "rules")
        self.assertEqual(counts["all:reference"], 1)
        self.assertEqual(counts["all:unresolved_reference"], 1)
        self.assertEqual(counts["status:no_output"], 1)
        self.assertEqual(counts["whole_show_ok"], 0)
        self.assertEqual(counts["file_reference_unresolved"], len(FILES))

    def test_verified_per_file_sets(self):
        ref = {"credits": [credit()], "issues": []}
        rows = {("fictional", "rules"): row([credit()])}
        counts = score.score_show(SHOW, [(NOTE, TEXT, ref)], rows, "rules")
        self.assertEqual(counts["all:correct"], 1)
        self.assertEqual(counts["file_exact"], 3)
        self.assertEqual(counts["file_exact_nonempty"], 1)

    def test_false_showwide_assignments(self):
        ref = {"credits": [], "issues": []}
        proposal = credit(scope="show", identifiers=())
        rows = {("fictional", "rules"): row([proposal])}
        counts = score.score_show(SHOW, [(NOTE, TEXT, ref)], rows, "rules")
        self.assertEqual(counts["file_false_assignments"], 3)
        self.assertEqual(counts["all:wrong_track"], 1)
        self.assertEqual(counts["negative_shows_with_predictions"], 1)

    def test_unavailable_show_in_end_to_end_coverage(self):
        unavailable = {"status": "unavailable"}
        counts = score.score_show(unavailable, [], {}, "control")
        self.assertEqual(counts["acquisition:unavailable"], 1)
        self.assertEqual(score.metrics(counts)["whole_show_after_acquisition"], 0.0)

    def test_explicit_set_tokens_and_alias_safety(self):
        set_credit = credit(scope="set", identifiers=("1",))
        self.assertEqual(score.file_scope(set_credit, NOTE, SHOW), set(FILES[:2]))
        self.assertIsNone(score.track_files(NOTE, SHOW, ["01"]))


if __name__ == "__main__":
    unittest.main()
