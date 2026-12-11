# Shipped parser and Check notes parity

The personnel evaluation keeps the shipped application as its control. Three runs on the research worktree matched baseline `4a1cec141e3cce2fdfa5f139d9c0f140ce2d584f` with Check notes enabled and disabled. Both binaries scanned the same disposable synthetic FLAC and notes. The fixture includes a combined venue and city line, two personnel entries, and a mismatch between the track number in the notes and the audio filename to exercise the review path.

- The complete dry-run scan plans matched, including readiness, review reasons, evidence fingerprints, proposed tags and track mappings. Opting in to Check notes produced identical scan plans at each stage.
- The needs-review HTML matched after replacing the randomized CSRF token. Both builds served the same review JavaScript. With the shipped pack enabled, both returned the exact source quotes `The Blue Vault` and `Moonside, RI` and identical spans and proposed values. A stale fingerprint returned HTTP 409. With the pack disabled, the button was absent and the endpoint returned HTTP 404.
- Checking notes left the page and plan unchanged. The explicit review path rejected the unapproved form, saved the approved form, and generated identical updated preview plans. The music and notes files retained their original SHA-256 hashes. The existing Node review tests also cover copying a suggestion into the draft without approving it.

## Shipped CPU control

Apple M2 Max, macOS arm64, Go 1.27.2, local loopback. Ranges show the minimum and maximum across three fresh service launches per configuration. Each enabled run issued one first request and 100 sequential warm requests including HTTP and validation. Process CPU and resident memory cover the full service session, including startup and review.

| Measurement | Baseline enabled | Research worktree enabled | Baseline disabled |
| --- | ---: | ---: | ---: |
| Startup to listener, ms | 93.03–151.04 | 94.22–100.12 | 12.39–21.43 |
| First Check notes request, ms | 5.07–5.13 | 5.02–5.32 | — |
| Warm request p50, ms | 4.96–5.04 | 4.96–5.08 | — |
| Warm request p95, ms | 6.53–9.74 | 6.27–8.20 | — |
| Service CPU, ms | 585.67–588.70 | 572.69–596.48 | 16.47–18.67 |
| Peak RSS, MiB | 61.00–99.59 | 60.31–77.80 | 21.39–22.98 |

The shipped pack was 7,569,156 bytes, SHA-256 `222c8047fa59c2ba98649e127f685405f124cf363d37b81274b96d4b50f36bd9`. The enabled and disabled services performed different numbers of requests. The RSS and CPU ranges describe the measurement sessions. The single short fixture checks integration and gives a workload-specific reference for the existing feature. The personnel evaluation measures candidate extraction separately.

## Replay

Run from the research checkout on macOS or Linux with Go, Python 3 and FFmpeg. The script starts preview-only services on ephemeral loopback ports and keeps the fixture and application state in temporary directories.

```sh
parity_tmp=$(mktemp -d)
mkdir "$parity_tmp/main"
git archive 4a1cec1 | tar -xf - -C "$parity_tmp/main"
(cd "$parity_tmp/main" && go build -trimpath -o "$parity_tmp/baseline" ./cmd/track-tagger)
go build -trimpath -o "$parity_tmp/candidate" ./cmd/track-tagger
cmp "$parity_tmp/main/internal/notesmodel/assets/bert-agreement.bin.gz" \
  internal/notesmodel/assets/bert-agreement.bin.gz
python3 tools/personnel-evaluation/shipped_parity.py \
  "$parity_tmp/baseline" "$parity_tmp/candidate" --samples 100
node --test internal/webui/testdata/review.test.cjs
```

Pass `--snapshot-dir "$parity_tmp/snapshots"` to retain the compared plans, pages and endpoint responses for inspection.
