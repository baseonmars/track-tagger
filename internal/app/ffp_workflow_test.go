package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"track-tagger/internal/media"
)

const toneFingerprint = "4486c1ce3fcbea73ee2293a29fb9e716"

func fingerprintRecording(t *testing.T, mode Mode) (*Engine, string, []byte) {
	t.Helper()
	e, audio := engineFixture(t, mode)
	tone, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", "tone.flac"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audio, tone, 0644); err != nil {
		t.Fatal(err)
	}
	e.DisableAutoFFP = false
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	return e, audio, tone
}

func TestArtistPrefixedTracksRenameWithFingerprints(t *testing.T) {
	e, audio, tone := fingerprintRecording(t, Write)
	e.KeepFilenames = false
	before, err := media.Inspect(audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(audio); err != nil {
		t.Fatal(err)
	}

	const trackCount = 18
	var notes, original, renamed strings.Builder
	notes.WriteString("Artist: Silver Fox\nDate: 1970-01-20\nVenue: Hall\nCity: London\n")
	for n := 1; n <= trackCount; n++ {
		name := fmt.Sprintf("silverfoxt%02d.flac", n)
		if err := os.WriteFile(filepath.Join(e.Source, name), tone, 0644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&notes, "%02d. Song %d\n", n, n)
		fmt.Fprintf(&original, "%s:%s\n", name, toneFingerprint)
		fmt.Fprintf(&renamed, "%02d Song %d.flac:%s\n", n, n, toneFingerprint)
	}
	manifest := filepath.Join(e.Source, "checksums.ffp")
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes.String()), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(original.String()), 0644); err != nil {
		t.Fatal(err)
	}

	plan, err := e.Scan()
	if err != nil || len(plan.Recordings) != 1 {
		t.Fatalf("scan: %d recordings, %v", len(plan.Recordings), err)
	}
	item := plan.Recordings[0]
	if item.Status != "ready" || len(item.Tracks) != trackCount {
		t.Fatalf("scan: %s, %d tracks, %v", item.Status, len(item.Tracks), item.ReviewReasons)
	}
	if jobs, err := e.Apply(plan); err != nil || len(jobs) != 1 {
		t.Fatalf("apply: %v, %v", jobs, err)
	}
	for n := 1; n <= trackCount; n++ {
		requireAbsent(t, filepath.Join(e.Source, fmt.Sprintf("silverfoxt%02d.flac", n)))
		path := filepath.Join(e.Source, fmt.Sprintf("%02d Song %d.flac", n, n))
		after, err := media.Inspect(path)
		if err != nil || after.AudioHash != before.AudioHash ||
			after.Tags["TRACKNUMBER"] != fmt.Sprint(n) || after.Tags["TITLE"] != fmt.Sprintf("Song %d", n) {
			t.Fatalf("track %d: %+v, %v", n, after, err)
		}
	}
	fresh, err := e.Scan()
	if err != nil || len(fresh.Recordings) != 1 || fresh.Recordings[0].Status != "completed" {
		t.Fatalf("repeat scan: %+v, %v", fresh, err)
	}
	checkNotesBytes(t, manifest, []byte(renamed.String()))
}

func TestFingerprintBackfillOfCompletedRecording(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, _ := fingerprintRecording(t, mode)
			e.DisableAutoFFP = true
			if _, err := e.Apply(fixturePlan(t, e)); err != nil {
				t.Fatal(err)
			}
			target, err := e.destination(audio)
			if err != nil {
				t.Fatal(err)
			}
			stamp, err := media.PreviewFileStamp(target)
			if err != nil {
				t.Fatal(err)
			}
			e.DisableAutoFFP = false
			plan := fixturePlan(t, e)
			it := plan.Recordings[0]
			if !it.FFPOnly || it.FFP == nil || it.FFP.Action != "Create" {
				t.Fatalf("missing backfill plan: %+v", it.FFP)
			}
			jobs, err := e.Apply(plan)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("backfill jobs = %v, %v", jobs, err)
			}
			checkNotesBytes(t, it.FFP.Target, []byte("t01.flac:"+toneFingerprint+"\n"))
			if after, err := media.PreviewFileStamp(target); err != nil || after != stamp {
				t.Fatalf("backfill changed a completed track: %+v vs %+v, %v", stamp, after, err)
			}
			p, err := e.Scan()
			if err != nil || p.Recordings[0].Status != "completed" {
				t.Fatalf("repeat scan: %+v, %v", p, err)
			}
			if mode == Copy {
				requireAbsent(t, it.FFP.Path)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, it.FFP.Target)
		})
	}
}

func TestPreFeatureApprovalKeepsItsFingerprintScope(t *testing.T) {
	for _, saved := range []bool{false, true} {
		t.Run(fmt.Sprintf("saved review %v", saved), func(t *testing.T) {
			e, _, _ := fingerprintRecording(t, Write)
			e.DisableAutoFFP = true
			plan := fixturePlan(t, e)
			if saved {
				item := plan.Recordings[0]
				item.Reviewed = true
				if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
					t.Fatal(err)
				}
			}
			e.DisableAutoFFP = false
			if saved {
				plan = fixturePlan(t, e)
			}
			if _, err := e.Apply(plan); err != nil {
				t.Fatal(err)
			}
			requireAbsent(t, filepath.Join(e.Source, filepath.Base(e.Source)+".ffp"))
		})
	}
}

func TestWatchCreatesMissingFingerprint(t *testing.T) {
	e, _, _ := fingerprintRecording(t, Write)
	e.DisableAutomaticChecksums = true
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := e.Watch(ctx, true, time.Hour, func(message string) {
		if strings.HasPrefix(message, "completed:") {
			cancel()
		}
	}); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, filepath.Join(e.Source, filepath.Base(e.Source)+".ffp"), []byte("t01.flac:"+toneFingerprint+"\n"))
}

func TestReviewedRevisionRebuildsTenSetTwoFingerprints(t *testing.T) {
	e, original, tone := fingerprintRecording(t, Write)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	e.KeepFilenames = false
	var notes strings.Builder
	notes.WriteString("Artist: Example Band\nDate: 1985-05-04\nVenue: Hall\nCity: London\nSet I\n01. Opening\nSet II\n")
	for i := 1; i <= 11; i++ {
		if err := os.WriteFile(filepath.Join(e.Source, fmt.Sprintf("set 2%02d.flac", i)), tone, 0644); err != nil {
			t.Fatal(err)
		}
		if i <= 10 {
			fmt.Fprintf(&notes, "%02d. Revised song %d\n", i+1, i)
		}
	}
	if err := os.WriteFile(filepath.Join(e.Source, "set 101.flac"), tone, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes.String()), 0644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(e.Source, "older.ffp")
	if err := os.WriteFile(manifest, []byte("previous title.flac:"+toneFingerprint+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("initial scan: %v, %v", p, err)
	}
	item := p.Recordings[0]
	reasons := strings.Join(item.ReviewReasons, "\n")
	if item.Status != "needs-review" || !strings.Contains(reasons, "10 listed titles, 11 audio files") || !strings.Contains(reasons, "previous title.flac") {
		t.Fatalf("review reasons: %s", reasons)
	}
	item.Reviewed = true
	for i := range item.Tracks {
		track := &item.Tracks[i]
		if track.Disc == 2 {
			track.Skip = track.Number == 11
			track.Title = fmt.Sprintf("Revised song %d", track.Number)
		}
	}
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	p = fixturePlan(t, e)
	if jobs, err := e.Apply(p); err != nil || len(jobs) != 1 {
		t.Fatalf("revision apply: %v, %v", jobs, err)
	}
	var expected strings.Builder
	for _, track := range item.Tracks {
		if !track.Skip {
			fmt.Fprintf(&expected, "%s:%s\n", filepath.Base(item.renameDestination(track.Path, track)), toneFingerprint)
		}
	}
	checkNotesBytes(t, manifest, []byte(expected.String()))
	checkNotesBytes(t, filepath.Join(e.Source, "set 211.flac"), tone)
}

func TestBrowseKeepsApprovedMismatchWhenFLACHeaderChecksumIsAbsent(t *testing.T) {
	e, path, tone := fingerprintRecording(t, Write)
	clear(tone[26:42])
	if err := os.WriteFile(path, tone, 0644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(e.Source, "old.ffp")
	if err := os.WriteFile(manifest, []byte("t01.flac:"+strings.Repeat("1", 32)+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	item := p.Recordings[0]
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	p, err = e.browse()
	if err != nil || p.Recordings[0].Status != "ready" || p.Recordings[0].FFP == nil {
		t.Fatalf("approved repair should be ready in the watcher: %+v, %v", p.Recordings[0].ReviewReasons, err)
	}
	if _, err := e.Apply(p); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, manifest, []byte("t01.flac:"+toneFingerprint+"\n"))
}

func TestFingerprintCreateRefusesReservedRecordingNameBeforeWrite(t *testing.T) {
	e, audio, _ := fingerprintRecording(t, Write)
	show := filepath.Join(e.Source, ".track-tagger-show")
	if err := os.Mkdir(show, 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{audio, filepath.Join(e.Source, "notes.txt")} {
		if err := os.Rename(path, filepath.Join(show, filepath.Base(path))); err != nil {
			t.Fatal(err)
		}
	}
	track := filepath.Join(show, filepath.Base(audio))
	before := checkedHash(t, track)
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("scan: %v, %v", p, err)
	}
	item := &p.Recordings[0]
	if item.Status != "needs-review" || !strings.Contains(strings.Join(item.ReviewReasons, "\n"), "reserved for recovery") {
		t.Fatalf("missing reserved-name reason: %s %v", item.Status, item.ReviewReasons)
	}
	item.Status = "ready"
	if jobs, err := e.Apply(p); err == nil || len(jobs) != 0 {
		t.Fatalf("reserved file apply: %v, %v", jobs, err)
	}
	requireAbsent(t, filepath.Join(show, ".track-tagger-show.ffp"))
	if checkedHash(t, track) != before {
		t.Fatal("track changed before the reserved target was rejected")
	}
}

func TestCurrentFingerprintRefusesDamagedAudio(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio, tone := fingerprintRecording(t, mode)
			manifest := filepath.Join(e.Source, "current.ffp")
			ffp := []byte("t01.flac:" + toneFingerprint + "\n")
			if err := os.WriteFile(manifest, ffp, 0644); err != nil {
				t.Fatal(err)
			}
			notes := filepath.Join(e.Source, "notes.txt")
			notesBefore := checkedHash(t, notes)

			s := realWeb(t, e, true)
			_, page := s.recordingPage()
			form := renderedForm(t, page, "/review")
			if body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK); !strings.Contains(body, "No checksum manifest changes are planned.") {
				t.Fatalf("healthy current fingerprint should need no changes: %s", body)
			}

			// Damage the frame CRC without changing STREAMINFO. A successful
			// verification of the earlier bytes cannot approve this revision.
			tone[len(tone)-1] ^= 1
			if err := os.WriteFile(audio, tone, 0644); err != nil {
				t.Fatal(err)
			}
			e.invalidateLibrary()

			// Ordinary scans can still propose tags using metadata and file evidence.
			plan := fixturePlan(t, e)
			if plan.Recordings[0].FFP != nil {
				t.Fatal("scan scheduled a change to the current manifest")
			}
			_, page = s.recordingPage()
			form = renderedForm(t, page, "/review")
			if body := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK); !strings.Contains(body, "CRC-16") {
				t.Errorf("explicit companion check accepted damaged audio: %s", body)
			}
			if body := s.request(http.MethodPost, "/review", form, http.StatusConflict); !strings.Contains(body, "CRC-16") {
				t.Errorf("saved review did not reject damaged audio: %s", body)
			}
			if jobs, err := e.Apply(plan); len(jobs) != 0 || err == nil || !strings.Contains(err.Error(), "CRC-16") {
				t.Errorf("apply did not reject damaged audio before starting a job: %v, %v", jobs, err)
			}
			checkNotesBytes(t, audio, tone)
			checkNotesBytes(t, manifest, ffp)
			if checkedHash(t, notes) != notesBefore {
				t.Fatal("refusals changed the show notes")
			}
			if mode == Copy {
				requireAbsent(t, filepath.Join(e.Destination, filepath.Base(audio)))
				requireAbsent(t, filepath.Join(e.Destination, filepath.Base(manifest)))
				requireAbsent(t, filepath.Join(e.Destination, filepath.Base(notes)))
			}
		})
	}
}
