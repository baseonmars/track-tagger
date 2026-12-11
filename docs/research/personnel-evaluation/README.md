# Performer credit evaluation

**Defer roster, guest, substitute and unroled suggestions.** Neither candidate meets the frozen gates, and the original sample falls short of the verified negative-show floor.

The study compares no personnel suggestions, conservative rules, and the same rules plus a local span proposal model. The shipped application remains the no-suggestion control for performer credits. The [shipped parity report](parity.md) covers the separate scan and Check notes replay. The [aggregate results](aggregate.json) retain counts, rates and intervals by cohort, credit type and arm.

## Samples and gates

| Cohort | Selected shows | Adjudicated | Positive | Personnel-negative | Unavailable | Excluded |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Prevalence | 85 | 49 | 26 | 23 | 28 | 8 |
| Enriched challenge | 123 | 73 | 73 | 0 | 0 | 50 |
| Technical-context extension | 24 | 24 | 8 | 16 | 0 | 0 |

The original cohorts meet the 100-show and 30-positive minima with 122 adjudicated shows and 99 positives. Their 23 negatives fall short of the 30-negative floor. The later technical-context extension has 16 negatives and raises the total to 39. It is a separately selected stress sample. The original prevalence sample represents the finite Archive acquisition frame described in the [corpus report](../personnel-corpus/README.md).

The frozen type-level gate requires at least 95% observed exact tuple precision across 20 or more emitting shows and zero observed crew-as-performer or wrong-track proposals. The model must also improve exact tuple recall by at least five percentage points over eligible rules at the same precision and safety gates. Sparse slices remain unproven. The full original sample must pass its floors before integration advances.

## Scoring

- The primary tuple requires the exact decoded codepoint spans for the name and role, credit kind, scope kind, scope resolution and the same set of supplied identifiers. Each duplicate emission adds a precision error. The supplemental literal-string score compares the decoded spellings and the same kinds, scope and resolution, collapsing duplicate occurrences inside a note. Both compare evidence within the same document. Neither score canonicalizes aliases or substitutes an instrument from outside the note.
- An adjudicated performance credit with unresolved scope remains in the tuple recall denominator. Separate counts show unresolved reference tuples and correct resolved tuples. A proposal with an unresolved scope carries evidence for review and contributes no inferred file assignments.
- Wrong scope counts overlapping person spans whose scope differs. Wrong-track safety also counts an unsupported resolved target, including show-wide propagation by a name with no matching adjudicated performance and a guest scope expanded beyond verified files. Contextual confusion compares emitted person spans against adjudicated crew, support and quoted names. The negative-show rate uses verified negative shows, with failures also visible in coverage.
- File sets are unions of literal person and role strings within the same Archive recording item. The scorer verifies file inventory metadata against the sealed snapshots. A track ID must map uniquely in that item. Set scope requires explicit set-number tokens in filenames. Show scope applies to the item's files when the adjudications give show scope. An item flagged as multi-act or containing a performance without a resolvable reference file scope remains unresolved for exact-set scoring. Mixed-format inventories and items with no available reference document stay outside the strictly comparable files but remain in the broader original-file denominator. The aggregate counts false and missed assignments on resolved files and proposed assignments on unresolved files. Those assignments still require human scope resolution.
- File exact rates are reported over verified FLAC files with a resolved reference, the positive-file subset, and the broader original-file denominator. Missing inference prevents an exact file match even if both sets are empty. A selected show without a note remains in the acquisition coverage denominator. Family exclusions remain visible in selected show counts. Failed inference rows count toward note and line coverage and retain reference credit recall opportunities.
- Intervals use 2,000 percentile bootstrap draws with a fixed seed. Each draw resamples whole shows and retains all their notes and files. Model-minus-rules recall uses the same sampled shows for both arms. Draws with undefined rates are omitted and their usable counts are reported. A zero-width interval with no observed events describes this sample and supplies little evidence for a rare-event rate. Pooled original results are descriptive across the two selected cohorts.

## Exact tuple results

| Sample | Arm | Precision, 95% interval | Recall, 95% interval | Emitting shows |
| --- | --- | --- | --- | ---: |
| Prevalence | Rules | 85/97 (87.6%, 75.0–97.8%) | 85/143 (59.4%, 40.2–74.6%) | 16 |
| Prevalence | Model | 86/98 (87.8%, 75.2–97.8%) | 86/143 (60.1%, 41.2–75.0%) | 17 |
| Enriched challenge | Rules | 353/393 (89.8%, 80.7–96.8%) | 353/692 (51.0%, 38.1–65.0%) | 54 |
| Enriched challenge | Model | 359/401 (89.5%, 80.6–96.4%) | 359/692 (51.9%, 39.2–65.6%) | 56 |
| Technical-context extension | Rules | 23/26 (88.5%, 0.0–100%) | 23/54 (42.6%, 0.0–87.5%) | 5 |
| Technical-context extension | Model | 23/26 (88.5%, 0.0–100%) | 23/54 (42.6%, 0.0–87.5%) | 5 |
| Original cohorts | Rules | 438/490 (89.4%, 81.3–95.4%) | 438/835 (52.5%, 41.2–63.5%) | 70 |
| Original cohorts | Model | 445/499 (89.2%, 81.3–95.0%) | 445/835 (53.3%, 42.2–64.2%) | 73 |
| Original unseen act and template | Rules | 208/225 (92.4%, 82.2–99.5%) | 208/301 (69.1%, 54.8–81.6%) | 30 |
| Original unseen act and template | Model | 210/227 (92.5%, 82.3–99.5%) | 210/301 (69.8%, 55.7–81.9%) | 30 |

The control emitted zero tuples and recovered zero reference credits in each cohort. Its precision is undefined. Each arm processed all 318 eligible documents and all 9,241 nonblank lines with zero inference failures. The 28 unavailable prevalence shows leave 49/77 end-to-end show coverage after family exclusions. The rules abstained on 52 of 122 original eligible shows and the model on 49. Both abstained on 19 of 24 extension shows. Neither emitted on any of the 23 original or 16 extension personnel-negative shows. Those zero counts have limited support.

The paired increase for the model was **0.84 percentage points** across original cohorts (95% interval +0.11 to +1.84), +0.70 in prevalence (0.00 to +2.41), +0.87 in enriched challenge (0.00 to +2.08), +0.66 in the original unseen slice (0.00 to +2.07) and zero in the extension. The seven added correct tuples in the original cohorts were all rosters. Literal-string scoring gave 438/487 precision and 438/818 recall for rules, and 445/496 precision and 445/818 recall for the model. The original reference included 131 unresolved or disputed tuples and the extension included three.

| Type | Reference tuples / shows | Rules correct / emitted / shows | Model correct / emitted / shows | Paired recall increase, 95% interval | Decision |
| --- | ---: | ---: | ---: | --- | --- |
| Roster | 653 / 83 | 427 / 456 / 59 | 434 / 465 / 62 | +1.07 pp (+0.14 to +2.33) | Defer |
| Guest | 175 / 45 | 11 / 34 / 19 | 11 / 34 / 19 | 0 pp (0 to 0) | Defer |
| Substitute | 7 / 4 | 0 / 0 / 0 | 0 / 0 / 0 | 0 pp (0 to 0) | Defer |
| Unroled | 65 / 20 | 2 / 6 / 5 | 2 / 6 / 5 | 0 pp (0 to 0) | Defer |

Unroled includes roster, guest and substitute entries with no stated role. Original roster precision was 93.6% for rules and 93.3% with the model. Both missed the precision and scope safety gates. Guest and unroled proposals missed the required support and precision, and neither arm emitted substitutes. Both arms had zero observed crew-as-performer errors across the three cohorts. The primary wrong-track metric counted four rules and six model proposals in the original cohorts, all roster. Both arms also made one unsupported guest assignment in the extension.

## Per-file results

| Sample | Control exact / comparable | Rules exact / comparable | Model exact / comparable | Positive comparable files | All original files |
| --- | ---: | ---: | ---: | ---: | ---: |
| Prevalence | 451/460 | 452/460 | 452/460 | 9 | 858 |
| Enriched challenge | 122/209 | 130/209 | 130/209 | 87 | 1,447 |
| Technical-context extension | 405/416 | 405/416 | 405/416 | 11 | 561 |
| Original cohorts | 573/669 | 582/669 | 582/669 | 96 | 2,305 |

Among the 96 positive comparable files in the original cohorts, either candidate recovered the exact credit set on nine. Among the 11 in the extension, neither recovered an exact positive set. Each candidate missed 121 known person–role file assignments in the original cohorts and 11 in the extension. The primary scorer counted zero false assignments on comparable files. It could not verify 7,447 rules and 7,635 model assignment projections on unresolved original file sets, plus 482 for each arm in the extension. Empty reference sets account for most exact file matches. The volume of unverified projections limits the usefulness of the comparable-file result for rollout decisions.

### Supplemental scope audit

A post-freeze audit used the same predictions and required an exact name span, role span and credit kind before counting a mapped proposal as supported. The primary wrong-track result uses person-span overlap and considers the declared scope. The audit also withholds support when item-level scope is unresolved and accounts for known inventories from unavailable shows. The primary frozen results remain the basis for the prespecified gates. [Supplemental aggregate](scope-audit.json)

| Original resolved proposals | Rules | Model |
| --- | ---: | ---: |
| Supported by matching source credit and file mapping | 7 | 7 |
| Item or source scope uncertain | 396 | 403 |
| Proposal identifiers could not be mapped | 32 | 32 |
| No exact name, role and kind in the reference | 6 | 7 |
| Mapped outside known files for a matching credit | 0 | 1 |
| Total | 441 | 450 |

The model's proposal outside known reference files maps to eight files. The audit also counted 110 rules and 130 model proposal–file pairs with no exact source credit, plus 7,389 rules and 7,546 model pairs whose scope was uncertain. These are proposal–file pairs. A separate proposal within the same item can contribute again. Both arms' 23 resolved proposals in the technical-context extension were reference-uncertain under the conservative audit.

The 44 known files from unavailable shows raise the original known-inventory denominator to 2,349, giving 582/2,349 exact sets for each candidate. Among the 150 original endpoint shows after exclusions, 28 have no known audio inventory. The full-population file denominator therefore remains unknown. Requiring complete discovery changes no exact-file numerators on these inputs. Both the supported-file audit and the original tuple results favor deferral.

## Resource use

The sealed evaluation ran with Python 3.9.6 on the Apple M2 Max, macOS arm64 (Darwin 27.2.0). The model pack was 3,236 bytes as measured by the on-disk JSON file size. The new process took 0.124 ms to read, decode and validate that pack. The timing starts after interpreter startup and budget parsing. The pack was already available through the local filesystem cache. The entire three-arm inference took 0.69 seconds wall and peaked at 24,248,320 bytes RSS. The frozen budgets were 2 MiB pack size, 1 second for model load, 256 MiB peak RSS and 500 ms p95 CPU per show. All measured values fit.

| Arm | Original show CPU p50 / p95, ms | Original show wall p50 / p95, ms | Extension show CPU p50 / p95, ms |
| --- | ---: | ---: | ---: |
| Control | 0.36 / 1.10 | 0.37 / 1.21 | 0.33 / 1.07 |
| Rules | 1.58 / 4.76 | 1.59 / 4.78 | 1.37 / 3.99 |
| Model | 1.55 / 4.74 | 1.58 / 4.76 | 1.36 / 4.03 |

Per-show times sum the runner's per-note read and inference timers. The full-process time includes startup, checks, cross-note conflict handling and output. The small timing differences between extraction arms do not establish a speed advantage. The existing Check notes service used a 7,569,156-byte pack and took 5.02–5.32 ms for a first request and 6.27–8.20 ms p95 for warm requests in the research build. Those are loopback endpoints on a single fictional fixture with request validation. The extraction timings use full fresh notes outside the service. [Shipped parity and resource measurements](parity.md)

## Public development replay

The frozen logistic span-pair model used 46 public development notes and reports 204 candidate span pairs, including 140 exact labeled positive pairs. Its 69 weights use structural features for local proposal filtering. The deterministic resolver remains responsible for file scope. The candidate developer had access to only development inputs. The replay below fetches note text and verifies pinned bytes. It downloads no recordings. It can reuse a local cache with the same pinned note files.

```sh
DEV=$(mktemp -d)
DOCS=docs/research/personnel-corpus
TOOLS=tools/personnel-evaluation
for manifest in development-sources development-with-companions development-candidates development-hard-negative-candidates; do
  python3 tools/personnel-corpus/corpus.py replay "$DEV" --manifest "$DOCS/$manifest.json"
done
python3 "$TOOLS/candidate.py" train "$DEV" "$DOCS" "$DEV/retrained-model.json"
cmp "$DEV/retrained-model.json" "$TOOLS/frozen-model.json"
shasum -a 256 -c "$TOOLS/candidate-freeze.sha256"
```

Training against the verified local development cache reproduced the frozen model byte for byte. Its SHA-256 is `178defe99835ad22e07147370bb77e34fcf033ff87ff7ef812a4506bf4a8a72e`.

## Custodian replay

Use the private corpus deposit and both independent label inputs to run the corpus verifier, including the adjudication ledger. The corpus root contains `fresh-final.json`, `fresh-extended.json`, the three `final-reference-*.jsonl` files, `disagreement-ledger.jsonl`, the development grouping manifests, and the pinned `note/` and `metadata/` caches. The independent input directories contain the first reader's `f*.jsonl` and `e*.jsonl` files and the second reader's `prevalence-*.jsonl`, `challenge-*.jsonl` and `negative*.jsonl` files. Give these to the verifier as `--a` and `--b`, the three final references as `--adjudicated`, and the decisions ledger as `--ledger`, together with `--fresh` and the extended seal. The extended source seal is `60965e5149b940fc4aab6c1a549f060b829270b26e942099965d4b57a8fb3119`. The original seal remains `28eeb258b91899fc84f5a09f1ab7ab63faa0e8a9274e6f988917b9dddedcbeaf`. The verifier reproduced the previously deposited cohort aggregate byte-for-byte. The extended manifest keeps the original 208 show records intact.

The candidate freeze manifest SHA-256 is `4eca0674f25bc98c334bbddfd7f464d2798165cb75977dfb4246c861917a6475`. The scorer SHA-256 is `40cdad8e96aaa27cddef0697f0c2d927aa074c03c6cb4cea52e1c2ce3e432f9c`. It superseded the initial prerelease scorer hash `4cf6a70b466f9fdb34c96f64cc71b05b67837c3ce3a9ec67a6edc7b5fbeb3748` before any sealed predictions to add literal-string tuples, per-file false and missed assignment counts, and the show-wide propagation safety check. The sealed predictions were generated once. The scorer did not send private examples or output rows to the candidate developer. Candidate inference received only the eligible source notes and associated file inventory fields. It received no labels, slice fields or cohort fields. Private predictions stay with the custodian.

```sh
CORPUS=/path/to/private/corpus
RUN=$(mktemp -d)
TOOLS=tools/personnel-evaluation
SOURCE_SEAL=60965e5149b940fc4aab6c1a549f060b829270b26e942099965d4b57a8fb3119
shasum -a 256 -c "$TOOLS/candidate-freeze.sha256"
python3 -m unittest discover -s "$TOOLS" -p 'test_score.py'
python3 "$TOOLS/blind_input.py" "$CORPUS/fresh-extended.json" "$RUN/input.json" --sha256 "$SOURCE_SEAL"
/usr/bin/time -l python3 "$TOOLS/candidate.py" infer "$CORPUS" "$RUN/input.json" "$RUN/predictions.jsonl" \
  2> "$RUN/runtime.txt"
python3 "$TOOLS/score.py" "$CORPUS" "$CORPUS/fresh-extended.json" "$RUN/predictions.jsonl" \
  "$RUN/aggregate.json" --reference "$CORPUS"/final-reference-*.jsonl
python3 "$TOOLS/scope_audit.py" "$CORPUS" "$CORPUS/fresh-extended.json" "$RUN/predictions.jsonl" \
  "$RUN/aggregate.json" "$RUN/scope-audit.json" --reference "$CORPUS"/final-reference-*.jsonl
```

The command uses the macOS `time` flags for resident memory. The blind input SHA-256 is `c6deb41bb825798b49c0f7c1d972bd6eb2a33111a3900ba462ea47650b8c18a7`. Replayed timing and prediction-file hashes can vary with timing fields. The aggregate supplies a separate prediction-content hash over note IDs, arm names, outcomes and credit evidence.
