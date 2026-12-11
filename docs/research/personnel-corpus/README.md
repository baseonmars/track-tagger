# Concert personnel corpus

The corpus supports a local, blind study of performer credits in Live Music Archive show notes. It includes technical companions, context that can be confused with performance, and track or set associations backed by the source. The [labeling guide](../../../tools/personnel-corpus/labeling.md) defines the reference format and both independent review passes.

## Development

[Development source manifest](development-sources.json) identifies the six pinned notes and their technical companion coverage. [Adjudicated references](development-reference.jsonl) contain zero-based decoded Unicode codepoint spans with exclusive end offsets. The source bytes and independent input records remain outside the repository. Five notes have affirmative performance evidence and one has none. Both reviewers read all six notes. The adjudicated sections cover all 229 nonblank lines. A follow-up review covered all nine available technical companions. The combined inventory has 15 adjudicated documents and 445 covered nonblank lines. [Pinned sources with technical companions](development-with-companions.json) · [Companion references](development-companion-reference.jsonl)

[Historical roster candidates](development-candidates.json) and [technical-context candidates](development-hard-negative-candidates.json) were selected from the external research cache. They contain six heading-screened examples, six name/dash/role-screened examples, and eight technical-credit/context hits without either roster screen. Independent review found affirmative performance evidence in all 12 roster-enriched shows and three technical-context shows. The other five technical-context shows are personnel-negative. Historical exact-file scope can remain unresolved when its inventory cannot establish unique file IDs. Technical-context candidates have no family keys in common with eligible fresh sources. [Roster-enriched references](development-enriched-reference.jsonl) · [Technical-context references](development-hard-negative-reference.jsonl)

## Fresh split

The Archive search frame is finite. The prevalence cohort is the first 85 show keys by seeded SHA-256 rank from the first 500 search results for the 2026 Archive-added-date interval. The search sorts by added date descending and item identifier ascending. A show key combines normalized creator and performance date. All items for the same show key in a frame are inspected together. A selected prevalence show stays in the sample if its note is missing or its family is excluded. The cohort estimates prevalence in this acquisition frame and does not extrapolate to the entire Archive.

The challenge cohort comes from disjoint ranked reserves. The first two pools use the basic query. Two supplements use Archive metadata terms for personnel, lineups, guest appearances, and common instruments. A whole-note structural screen selects challenge candidates for independent annotation. Combined prevalence and challenge counts describe acquisition. Prevalence and challenge results should be reported separately.

Prior inspected show keys and exact or normalized copied notes remain outside the eligible fresh split. Grouping links recognizable uploader, taper and transfer metadata, distinctive recording and transfer lines, and exact or normalized notes. Connected family components stay in one cohort. The development split has priority. Prevalence has priority when a family also appears among challenge candidates. The unseen slice requires a creator and recognized template outside the historical manifests and cache. These checks rely on recorded metadata and source patterns. Alternate items outside the search frames and template families without a recognizable shared key may remain undiscovered.

The final source seal contains 208 selected shows across both cohorts with 122 eligible for review. Of the 85 prevalence shows, 49 are eligible, 28 have no available show note, and 8 share a development family. Of the 123 challenge shows, 73 are eligible, 15 share a development family, 33 share a prevalence family, and 2 match a prior show or copied note. The eligible unseen-act-and-template slice contains 43 shows. These counts describe sourcing eligibility. Whole-show adjudication, positive and negative counts, and study readiness require an adjudicated reference deposit.

The private source manifest SHA-256 is `28eeb258b91899fc84f5a09f1ab7ab63faa0e8a9274e6f988917b9dddedcbeaf`. Fresh manifests and labels are accessible to the corpus custodians. Model developers receive aggregate results after candidate freeze. Scan each selected note in full, retain source acquisition failures, and use the beginning-of-study floors of 100 independently adjudicated fresh shows with at least 30 positive and 30 personnel-negative.

### Technical-context extension

The original prevalence and enriched challenge samples offered too few personnel-negative shows in early adjudication. Before model scoring, a separately frozen extension selected 24 more shows with recording or lineage credits and no match for the positive challenge screen. The selection ranked 130 candidates from a distinct metadata query, checked source availability, and excluded known old shows and shared families. It retains all source discovery and screen dispositions in the private audit. The extension may contain some performers and has its own annotation and denominators. Report it as a separate stress sample and retain the original sampling interpretation.

The private extended manifest SHA-256 is `60965e5149b940fc4aab6c1a549f060b829270b26e942099965d4b57a8fb3119`. Verify it with the same command and `fresh-extended.json`.

### Adjudication results

| Cohort | Independently adjudicated shows | Positive | Personnel-negative | Whole documents | Notes with credit disagreements |
| --- | ---: | ---: | ---: | ---: | ---: |
| Prevalence | 49 | 26 | 23 | 115 | 52 |
| Enriched challenge | 73 | 73 | 0 | 151 | 77 |
| Technical-context extension | 24 | 8 | 16 | 52 | 26 |

The original cohorts contain 122 adjudicated fresh shows and 23 verified negatives, below the minimum of 30. The complete reference includes 146 distinct adjudicated shows with 107 positives and 39 negatives. Keep the extension results separate when scoring candidates. All 318 eligible documents were read independently twice. Adjudicated section boundaries cover all 9,241 nonblank lines in those documents. The final references retain 134 performance credits with unresolved or disputed scope. An independent credit auditor reviewed 51 cases and an independent section reviewer revised 25 records. The private ledger retains per-record provenance, the two input interpretations, disagreements, and evidence-backed outcomes.

## Reproduce and verify

Scripts require Python 3.9 or later. Choose a data directory outside Git. The Archive endpoints supply item metadata and text files. The recordings themselves are never downloaded. Access indicators and any item-license URL are recorded from Archive metadata. A missing license field supplies no redistribution permission. Replay checks immutable source hashes and reports changed or missing files.

```sh
ROOT=/path/outside/git/personnel-corpus
DEV=docs/research/personnel-corpus
TOOLS=tools/personnel-corpus
python3 "$TOOLS/corpus.py" replay "$ROOT" --manifest "$DEV/development-sources.json"
python3 "$TOOLS/verify.py" "$ROOT" "$DEV/development-sources.json"
```

For a custodian with the existing private data, rerun the seal check. To add coverage verification, pass distinct independent JSONL paths with `--a` and `--b`, resolved records with `--adjudicated`, and the decision ledger with `--ledger`. The verifier checks original bytes, encoding round trips for CP1252 and UTF-8 with CRLF, span bounds, nonblank section coverage, whole-note review ranges, copied notes, and group disjointness.

```sh
python3 "$TOOLS/verify.py" "$ROOT" "$ROOT/fresh-final.json" --fresh \
  --seal-sha256 28eeb258b91899fc84f5a09f1ab7ab63faa0e8a9274e6f988917b9dddedcbeaf
```

Replay the sealed manifests to reproduce exact memberships and source bytes. The original candidate-selection snapshots also preserve the intermediate private frozen inventory. The archived intermediate selection manifests reproduce the exact source seal when supplied to the final grouping step. A full acquisition regeneration with the legacy technical classifier kept all 208 selected show IDs and their note IDs on the cached inputs. One already excluded show moved between exclusion reasons because the original interim inventory used older family fields. The current default keeps mixed checksum and show notes eligible as notes. On the sealed inputs it left all selected document kinds unchanged but exposed five additional mixed notes among the enriched reserves. Rerunning selection with a new classifier or a new Archive response can produce different membership.

```sh
CACHE=/path/outside/git/track-tagger-experiment-data
python3 "$TOOLS/corpus.py" development "$ROOT" --cache "$CACHE"
python3 "$TOOLS/development_pool.py" "$ROOT" "$CACHE"
for page in 1 2 3 4; do
  python3 "$TOOLS/corpus.py" fresh "$ROOT" --page "$page" --cache "$CACHE" --legacy-technical-screen
done
python3 "$TOOLS/freeze.py" "$ROOT" "$CACHE"
python3 "$TOOLS/supplement.py" "$ROOT" "$CACHE"
python3 "$TOOLS/development_pool.py" "$ROOT" "$CACHE" --hard-negatives --exclude-fresh "$ROOT/fresh-final.json"
python3 "$TOOLS/hard_negative_extension.py" "$ROOT" "$CACHE" --legacy-technical-screen
```
