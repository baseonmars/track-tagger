"""Fictional examples for the conservative file-evidence audit."""

import unittest

from scope_audit import audit_show, proposal_evidence
from test_score import FILES, NOTE, SHOW, TEXT, credit, row


class ScopeAuditTests(unittest.TestCase):
    def test_same_name_with_wrong_role_has_no_exact_credit(self):
        reference = {"issues": [], "credits": [credit()]}
        proposal = credit(role=None)
        self.assertEqual(proposal_evidence(NOTE, SHOW, reference, proposal), ("no_exact_credit", 1))

    def test_exact_scope_cannot_clear_multi_act_uncertainty(self):
        proposal = credit(scope="show", identifiers=())
        companion = {**NOTE, "note_id": "companion"}
        documents = [(NOTE, TEXT, {"issues": [], "credits": [proposal]}),
                     (companion, TEXT, {"issues": ["Multi-act recording"], "credits": []})]
        counts = audit_show(SHOW, documents, {("fictional", "rules"): row([proposal])}, "rules")
        self.assertEqual(counts["proposals:reference_uncertain"], 1)
        self.assertEqual(counts["assignments:reference_uncertain"], len(FILES))

    def test_missing_scope_stays_unverified(self):
        proposal = credit(scope="show", identifiers=())
        for resolution in ("unknown", "disputed"):
            reference = {"issues": [], "credits": [credit(resolution=resolution)]}
            self.assertEqual(proposal_evidence(NOTE, SHOW, reference, proposal),
                             ("reference_uncertain", len(FILES)))

    def test_verified_files_exclude_other_tracks(self):
        reference = {"issues": [], "credits": [credit()]}
        proposal = credit(identifiers=("s1t01", "s1t02"))
        self.assertEqual(proposal_evidence(NOTE, SHOW, reference, proposal), ("outside_reference", 1))

    def test_discovery_failure_retains_inventory_and_prevents_exact_credit(self):
        show = {**SHOW, "failures": [{"error": "fictional unavailable companion"}]}
        reference = {"issues": [], "credits": [credit()]}
        counts = audit_show(show, [(NOTE, TEXT, reference)], {("fictional", "rules"): row([credit()])}, "rules")
        self.assertEqual(counts["known_inventory_files"], len(FILES))
        self.assertEqual(counts["primary_exact_files"], len(FILES))
        self.assertEqual(counts["exact_files_with_complete_discovery"], 0)
        self.assertEqual(counts["complete_shows"], 0)

    def test_unavailable_show_with_verified_inventory_keeps_endpoint_denominator(self):
        show = {**SHOW, "status": "unavailable"}
        counts = audit_show(show, [], {}, "rules")
        self.assertEqual(counts["known_inventory_files_on_unavailable_shows"], len(FILES))
        self.assertEqual(counts["complete_shows"], 0)


if __name__ == "__main__":
    unittest.main()
