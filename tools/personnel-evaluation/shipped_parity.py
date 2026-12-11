#!/usr/bin/env python3
"""Compare the shipped preview CLI and loopback review on synthetic audio and notes."""

import argparse
import hashlib
from html.parser import HTMLParser
import json
import math
import os
from pathlib import Path
import re
import shutil
import signal
import statistics
import subprocess
import sys
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


HTTP = build_opener(ProxyHandler({}), NoRedirect())


class ReviewForm(HTMLParser):
    def __init__(self, page):
        super().__init__()
        self.inside = False
        self.fields = {}
        self.feed(page)

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag == "form":
            self.inside = attrs.get("id") == "review-form"
        if not self.inside or tag != "input" or "name" not in attrs:
            return
        if attrs.get("type") == "checkbox" and "checked" not in attrs:
            return
        self.fields[attrs["name"]] = attrs.get("value", "")

    def handle_endtag(self, tag):
        if tag == "form":
            self.inside = False


def request(base, path, fields=None, expected=200):
    payload = None if fields is None else urlencode(fields).encode()
    req = Request(base + path, data=payload, headers={"Origin": base})
    try:
        response = HTTP.open(req, timeout=15)
    except HTTPError as error:
        response = error
    with response:
        body = response.read().decode()
        if response.code != expected:
            raise RuntimeError(f"{path}: expected {expected}, got {response.code}\n{body[:1000]}")
        return body


def snapshot(source):
    return {
        str(path.relative_to(source)): hashlib.sha256(path.read_bytes()).hexdigest()
        for path in sorted(source.rglob("*")) if path.is_file()
    }


def validated_page(base):
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        status = json.loads(request(base, "/status"))
        for entry in status["recordings"]:
            if entry["ready"] and entry["statusCode"] == "needs-review":
                return request(base, "/recording?" + urlencode({"id": entry["id"]}))
        time.sleep(0.03)
    raise RuntimeError(f"never reached a validated needs-review page: {status}")


def scan(binary, source, state, flags):
    return json.loads(subprocess.check_output(
        [binary, "scan", source, "--json", "--state", state, *flags], text=True, timeout=30,
    ))


def stop_service(process):
    try:
        os.kill(process.pid, signal.SIGINT)
    except ProcessLookupError:
        pass
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline:
        # wait4 collects CPU and resident memory for the service alone.
        pid, exit_status, usage = os.wait4(process.pid, os.WNOHANG)
        if pid:
            process.returncode = os.waitstatus_to_exitcode(exit_status)
            return usage
        time.sleep(0.005)
    process.kill()
    process.wait()
    raise RuntimeError("preview service did not stop in five seconds")


def service_run(binary, source, scratch, pack, samples):
    state = scratch / "state"
    if state.exists():
        shutil.rmtree(state)
    flags = ["--dry-run", "--settle", "0s", "--rename-files=true",
             "--update-checksums=false", "--auto-ffp=false"]
    before_scan = scan(binary, source, state, flags)
    if before_scan["Recordings"][0]["status"] != "needs-review":
        raise RuntimeError("the synthetic input must require a track mapping review")
    before_files = snapshot(source)
    serve = [binary, "serve", source, "--state", state, "--addr", "127.0.0.1:0", *flags]
    if pack:
        serve.extend(["--note-suggestions", pack])
    log = scratch / "service.log"
    started = time.perf_counter()
    with log.open("wb") as output:
        process = subprocess.Popen(serve, stdout=output, stderr=output)
    duration = []
    try:
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            match = re.search(r"web interface (http://127\.0\.0\.1:[0-9]+) mode: dry-run",
                              log.read_text())
            if match:
                break
            time.sleep(0.005)
        if not match:
            raise RuntimeError(f"preview service failed to start:\n{log.read_text()}")
        ready_ms = (time.perf_counter() - started) * 1000
        base = match[1]
        page = validated_page(base)
        form = ReviewForm(page).fields
        identity = {key: form[key] for key in ("id", "csrf", "fingerprint")}
        page_path = "/recording?" + urlencode({"id": identity["id"]})
        has_control = 'id="find-note-suggestions"' in page
        if has_control != bool(pack):
            raise RuntimeError("Check notes control did not follow model opt-in")

        draft_album = "2004-03-26 - The Blue Vault"
        if pack:
            result = None
            for index in range(samples + 1):
                start = time.perf_counter()
                response = json.loads(request(base, "/note-suggestions", identity))
                elapsed = (time.perf_counter() - start) * 1000
                if index:
                    duration.append(elapsed)
                    if response != result:
                        raise RuntimeError("repeated Check notes requests returned different evidence")
                else:
                    result = response
                    first_ms = elapsed
            if [(row["field"], row["quote"]) for row in result] != [
                ("CITY", "Moonside, RI"), ("VENUE", "The Blue Vault"),
            ]:
                raise RuntimeError(f"expected two specific agreement spans, got {result}")
            lines = (source / "notes.txt").read_text(encoding="utf8").splitlines()
            for row in result:
                if row["note"] != "notes.txt" or lines[row["line"]][row["start"]:row["end"]] != row["quote"]:
                    raise RuntimeError(f"Check notes did not quote the expected source: {row}")
            draft_album = result[1]["album"]
            stale = request(base, "/note-suggestions", dict(identity, fingerprint="stale"), 409)
        else:
            result = None
            stale = request(base, "/note-suggestions", identity, 404)

        page_after = request(base, page_path)
        if page_after != page or scan(binary, source, state, flags) != before_scan:
            raise RuntimeError("Check notes changed the page or dry-run plan before approval")

        # Submit a complete draft only after verifying the suggestion request was read-only.
        review = dict(form, artist="Cloudglass Trio", album=draft_album,
                      date="2004-03-26", track_title="Instrumental Sketch",
                      track_disc="1", track_number="1")
        review.pop("date_unknown", None)
        unapproved = request(base, "/review", review, 409)
        request(base, "/review", dict(review, approve="yes"), 303)
        after_scan = scan(binary, source, state, flags)
        item = after_scan["Recordings"][0]
        if not item["Reviewed"] or item["album"] != draft_album or snapshot(source) != before_files:
            raise RuntimeError("approved review did not update the plan without changing source files")

        # CSRF is random per service process. Source paths and bytes are identical in every run.
        outputs = {
            "plan_before": before_scan,
            "plan_after_review": after_scan,
            "review_page": page.replace(identity["csrf"], "<CSRF>"),
            "review_script_sha256": hashlib.sha256(request(base, "/review.js").encode()).hexdigest(),
            "unapproved_review": unapproved,
            "note_suggestions": result,
            "stale_or_disabled_response": stale,
            "source_hashes": before_files,
        }
    finally:
        usage = stop_service(process)
    if process.returncode:
        raise RuntimeError(f"preview service exited with {process.returncode}:\n{log.read_text()}")

    metrics = {
        "service_start_to_listening_ms": round(ready_ms, 3),
        "service_peak_rss_bytes": usage.ru_maxrss * (1 if sys.platform == "darwin" else 1024),
        "service_total_cpu_ms": round((usage.ru_utime + usage.ru_stime) * 1000, 3),
    }
    if duration:
        metrics.update(
            first_request_ms=round(first_ms, 3),
            warm_requests=len(duration),
            warm_p50_ms=round(statistics.median(duration), 3),
            warm_p95_ms=round(sorted(duration)[math.ceil(.95 * len(duration)) - 1], 3),
            pack_bytes=pack.stat().st_size,
            pack_sha256=hashlib.sha256(pack.read_bytes()).hexdigest(),
            returned_spans=len(result),
        )
    return outputs, metrics


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("--pack", type=Path, default=Path("internal/notesmodel/assets/bert-agreement.bin.gz"))
    parser.add_argument("--samples", type=int, default=100)
    parser.add_argument("--snapshot-dir", type=Path)
    args = parser.parse_args()
    if args.samples < 1:
        parser.error("--samples must be positive")
    with tempfile.TemporaryDirectory(prefix="track-tagger-shipped-parity-") as tmp:
        scratch = Path(tmp).resolve()
        source = scratch / "source"
        source.mkdir()
        subprocess.run([
            "ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi",
            "-i", "anullsrc=r=8000:cl=mono", "-t", "0.1", source / "t01.flac",
        ], check=True, timeout=30)
        (source / "notes.txt").write_text(
            "Cloudglass Trio\n2004-03-26\nThe Blue Vault, Moonside, RI\n\n"
            "02. Instrumental Sketch\n\nPersonnel:\n"
            "Avery Vale – guitar\nJordan Finch – drums\n", encoding="utf8",
        )
        measured = {}
        outputs = {}
        for label, pack in (("enabled", args.pack.resolve()), ("disabled", None)):
            runs = {}
            for version, binary in (("baseline", args.baseline), ("candidate", args.candidate)):
                output, metrics = service_run(binary.resolve(), source, scratch, pack, args.samples)
                measured[f"{version}_{label}"] = metrics
                runs[version] = output
                outputs[version, label] = output
                if args.snapshot_dir:
                    args.snapshot_dir.mkdir(parents=True, exist_ok=True)
                    path = args.snapshot_dir / f"{version}_{label}.json"
                    path.write_text(json.dumps(output, indent=2) + "\n", encoding="utf8")
            differing = [key for key in runs["baseline"] if runs["baseline"][key] != runs["candidate"][key]]
            if differing:
                raise RuntimeError(f"{label} output differs in: {', '.join(differing)}")
        for version in ("baseline", "candidate"):
            for key in ("plan_before", "plan_after_review"):
                if outputs[version, "enabled"][key] != outputs[version, "disabled"][key]:
                    raise RuntimeError(f"{version}: enabling Check notes changed {key}")
        print(json.dumps({"parity": "matched enabled and disabled outputs", "metrics": measured}, indent=2))


if __name__ == "__main__":
    main()
