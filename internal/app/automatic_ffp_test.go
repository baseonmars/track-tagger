package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
)

func ffpFixture(t *testing.T) (*Engine, Item, []byte) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "recording")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	audio, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", "tone.flac"))
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Options: Options{Source: dir, Mode: Write}}
	item := Item{Recording: catalog.Recording{Path: dir}, AutoFFP: true}
	return engine, item, audio
}

func ffpFixtureFile(t *testing.T, item *Item, relative string, data []byte) string {
	t.Helper()
	path := filepath.Join(item.Path, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	ev, err := catalog.Fingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	item.Evidence = append(item.Evidence, ev)
	return path
}

func TestAutomaticFFPPlanner(t *testing.T) {
	for _, tc := range []struct {
		name       string
		manifest   string
		rename     bool
		action     string
		content    string
		standalone string
	}{
		{name: "create without rename", action: "Create", standalone: "recording.ffp", content: "Set II/t01.flac:" + toneFingerprint + "\nSet II/t02.flac:" + toneFingerprint + "\n"},
		{name: "preserve current", manifest: "; comment\r\nSet II/t01.flac:" + toneFingerprint + "\r\nSet II/t02.flac:" + toneFingerprint + "\r\n"},
		{name: "rename without changing formatting", rename: true, manifest: "; comment\r\nSet II\\t01.flac : " + toneFingerprint + "\r\nSet II\\t02.flac : " + toneFingerprint, action: "Update filenames", standalone: "old.ffp", content: "; comment\r\nSet II\\01 First.flac : " + toneFingerprint + "\r\nSet II\\02 Second.flac : " + toneFingerprint},
		{name: "rebuild verified incomplete file", manifest: "Set II/t01.flac:" + toneFingerprint, action: "Rebuild", standalone: "old.ffp", content: "Set II/t01.flac:" + toneFingerprint + "\nSet II/t02.flac:" + toneFingerprint + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, item, audio := ffpFixture(t)
			item.Tracks = []catalog.Track{
				{Path: ffpFixtureFile(t, &item, "Set II/t01.flac", audio), Number: 1, Title: "First"},
				{Path: ffpFixtureFile(t, &item, "Set II/t02.flac", audio), Number: 2, Title: "Second"},
			}
			if tc.manifest != "" {
				ffpFixtureFile(t, &item, "old.ffp", []byte(tc.manifest))
			}
			item.RenameFiles = tc.rename
			for _, automaticChecksums := range []bool{false, true} {
				item.AutomaticChecksums = automaticChecksums
				preview, err := e.planFFP(item, nil, false, ffpBrowse)
				if err != nil {
					t.Fatal(err)
				}
				strict, err := e.planFFP(item, nil, false, ffpStrict)
				if err != nil {
					t.Fatal(err)
				}
				if err := validateFFPPlan(preview, strict); err != nil {
					t.Fatal(err)
				}
				if tc.action == "" {
					if strict != nil {
						t.Fatalf("current manifest received an action: %+v", strict)
					}
				} else if strict == nil || strict.Action != tc.action || filepath.Base(strict.Target) != tc.standalone || string(strict.Replacement) != tc.content {
					t.Fatalf("unexpected action or content: %+v", strict)
				}
			}
			e.DisableAutoFFP = true
			if plan, err := e.planFFP(item, nil, true, ffpStrict); plan != nil || err != nil {
				t.Fatalf("disabled planner returned %+v, %v", plan, err)
			}
		})
	}
}

func TestAutomaticFFPStrictAudioEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func([]byte)
		want string
	}{
		{name: "missing header checksum", edit: func(data []byte) { clear(data[26:42]) }},
		{name: "forged header checksum", edit: func(data []byte) { data[26] ^= 1 }, want: "differs from STREAMINFO"},
		{name: "unsupported 32-bit depth", edit: func(data []byte) { data[20] |= 1; data[21] |= 0xf0 }, want: "does not support 32-bit audio"},
		{name: "corrupt audio frame", edit: func(data []byte) { data[len(data)-1] ^= 1 }, want: "CRC-16"},
		{name: "changed after preview", want: "encoded FLAC changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, item, audio := ffpFixture(t)
			if tc.edit != nil {
				tc.edit(audio)
			}
			path := ffpFixtureFile(t, &item, "t01.flac", audio)
			item.Tracks = []catalog.Track{{Path: path}}
			preview, err := e.planFFP(item, nil, false, ffpBrowse)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "changed after preview" {
				// Alter a metadata byte outside STREAMINFO and outside the frames.
				audio[50] ^= 1
				if err := os.WriteFile(path, audio, 0644); err != nil {
					t.Fatal(err)
				}
			}
			actual, err := e.planFFP(item, nil, true, ffpStrict)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("strict verification returned %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := validateFFPPlan(preview, actual); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual.Replacement, []byte("t01.flac:"+toneFingerprint+"\n")) {
				t.Fatalf("incorrect verified fingerprint: %q", actual.Replacement)
			}
		})
	}
}

func TestAutomaticFFPTenAcceptedSetIITracks(t *testing.T) {
	e, item, audio := ffpFixture(t)
	item.RenameFiles = true
	for i := 1; i <= 11; i++ {
		path := ffpFixtureFile(t, &item, fmt.Sprintf("Set II/t%02d.flac", i), audio)
		item.Tracks = append(item.Tracks, catalog.Track{Path: path, Number: i, Disc: 2, Title: fmt.Sprintf("Revised %d", i)})
	}
	manifest := ffpFixtureFile(t, &item, "older.ffp", []byte("Set II/old02.flac:"+toneFingerprint+"\nSet II/t11.flac:"+toneFingerprint+"\n"))
	if plan, err := e.planFFP(item, nil, false, ffpBrowse); err == nil || plan == nil || !strings.Contains(err.Error(), "Set II/old02.flac") {
		t.Fatalf("unapproved old evidence did not block planning: %+v, %v", plan, err)
	}
	item.Tracks[10].Skip = true
	preview, err := e.planFFP(item, nil, true, ffpBrowse)
	if err != nil {
		t.Fatal(err)
	}
	strict, err := e.planFFP(item, nil, true, ffpStrict)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateFFPPlan(preview, strict); err != nil {
		t.Fatal(err)
	}
	if strict.Action != "Rebuild" || strict.Path != manifest || strict.Conflict == "" {
		t.Fatalf("unexpected approved rebuild: %+v", strict)
	}
	var want strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&want, "Set II/%02d Revised %d.flac:%s\n", i, i, toneFingerprint)
	}
	if string(strict.Replacement) != want.String() {
		t.Fatalf("unexpected Set II entries: %s", strict.Replacement)
	}
}

func TestAutomaticFFPCompetingFiles(t *testing.T) {
	e, item, audio := ffpFixture(t)
	item.Tracks = []catalog.Track{{Path: ffpFixtureFile(t, &item, "t01.flac", audio)}}
	first := ffpFixtureFile(t, &item, "first.ffp", []byte("t01.flac:"+toneFingerprint+"\n"))
	second := ffpFixtureFile(t, &item, "second.ffp", []byte("t01.flac:"+toneFingerprint+"\n"))
	if _, err := e.planFFP(item, nil, false, ffpBrowse); err == nil || !strings.Contains(err.Error(), "first.ffp, second.ffp") {
		t.Fatalf("competing manifests were not identified: %v", err)
	}
	plan, err := e.planFFP(item, nil, true, ffpStrict)
	if err != nil || plan == nil || plan.Action != "Rebuild" || filepath.Base(plan.Path) != "recording.ffp" || plan.Remove[first] == "" || plan.Remove[second] == "" {
		t.Fatalf("unexpected competing manifest resolution: %+v, %v", plan, err)
	}
}

func TestAutomaticFFPRebuildRetainsNestedManifestLocation(t *testing.T) {
	e, item, audio := ffpFixture(t)
	item.Tracks = []catalog.Track{
		{Path: ffpFixtureFile(t, &item, "Set I/t01.flac", audio)},
		{Path: ffpFixtureFile(t, &item, "Set II/t01.flac", audio)},
	}
	manifest := ffpFixtureFile(t, &item, "Set I/show.ffp", []byte("t01.flac:"+toneFingerprint+"\n"))
	plan, err := e.planFFP(item, nil, false, ffpStrict)
	want := "t01.flac:" + toneFingerprint + "\n../Set II/t01.flac:" + toneFingerprint + "\n"
	if err != nil || plan == nil || plan.Conflict != "" || plan.Action != "Rebuild" || plan.Path != manifest || string(plan.Replacement) != want {
		t.Fatalf("nested manifest plan: %+v, %v", plan, err)
	}
	item.Evidence = item.Evidence[:len(item.Evidence)-1]
	ffpFixtureFile(t, &item, "Set I/show.ffp", plan.Replacement)
	if current, err := e.planFFP(item, nil, false, ffpStrict); current != nil || err != nil {
		t.Fatalf("rebuilt nested manifest should be current: %+v, %v", current, err)
	}
}

func TestAutomaticFFPMismatchAndCorruptionRequireDifferentResolution(t *testing.T) {
	e, item, audio := ffpFixture(t)
	track := ffpFixtureFile(t, &item, "t01.flac", audio)
	item.Tracks = []catalog.Track{{Path: track}}
	ffpFixtureFile(t, &item, "old.ffp", []byte("t01.flac:9486c1ce3fcbea73ee2293a29fb9e716\n"))
	if plan, err := e.planFFP(item, nil, false, ffpStrict); plan == nil || err == nil || !strings.Contains(err.Error(), `old.ffp: the fingerprint on line 1 does not match the PCM checksum in "t01.flac"`) {
		t.Fatalf("old mismatch was not flagged: %+v, %v", plan, err)
	}
	approved, err := e.planFFP(item, nil, true, ffpStrict)
	if err != nil || approved == nil || approved.Action != "Rebuild" || string(approved.Replacement) != "t01.flac:"+toneFingerprint+"\n" {
		t.Fatalf("approved mismatch was not rebuilt: %+v, %v", approved, err)
	}
	audio[len(audio)-1] ^= 1
	item.Evidence = item.Evidence[1:]
	ffpFixtureFile(t, &item, "t01.flac", audio)
	if plan, err := e.planFFP(item, nil, true, ffpStrict); plan != nil || err == nil || !strings.Contains(err.Error(), "CRC-16") {
		t.Fatalf("approval bypassed audio corruption: %+v, %v", plan, err)
	}
}

func TestAutomaticFFPCopyPreservesOwnedCurrentDestination(t *testing.T) {
	e, item, audio := ffpFixture(t)
	root := t.TempDir()
	e.Mode, e.Destination, e.State = Copy, filepath.Join(root, "output"), filepath.Join(root, "state")
	if err := os.Mkdir(e.Destination, 0755); err != nil {
		t.Fatal(err)
	}
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	item.Tracks = []catalog.Track{
		{Path: ffpFixtureFile(t, &item, "t01.flac", audio)},
		{Path: ffpFixtureFile(t, &item, "t02.flac", audio)},
	}
	ffpFixtureFile(t, &item, "old.ffp", []byte("t01.flac:"+toneFingerprint+"\n"))
	owned := []byte("t01.flac:" + toneFingerprint + "\nt02.flac:" + toneFingerprint + "\n")
	target := filepath.Join(e.Destination, "old.ffp")
	if err := os.WriteFile(target, owned, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.Exec("INSERT INTO outputs VALUES (?, ?)", target, hashBytes(owned)); err != nil {
		t.Fatal(err)
	}
	plan, err := e.planFFP(item, nil, false, ffpStrict)
	if err != nil || plan == nil || plan.Action != "Keep" || plan.Before != hashBytes(owned) || !bytes.Equal(plan.Replacement, owned) {
		t.Fatalf("owned manifest was not preserved through managed staging: %+v, %v", plan, err)
	}
}

func TestCurrentFingerprintRefusesUnverifiableStreamInfo(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func([]byte)
		want string
	}{
		{name: "unsupported 32-bit depth", edit: func(data []byte) { data[20] |= 1; data[21] |= 0xf0 }, want: "does not support 32-bit audio"},
		{name: "unknown sample count", edit: func(data []byte) { data[21] &= 0xf0; clear(data[22:26]) }, want: "incomplete FLAC STREAMINFO parameters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, path, audio := fingerprintRecording(t, Write)
			if err := os.WriteFile(filepath.Join(e.Source, "current.ffp"), []byte("t01.flac:"+toneFingerprint+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			awaitWebLibrary(t, e)
			backend := WebBackend{E: e}
			if rows, err := backend.List(context.Background()); err != nil || len(rows) != 1 || rows[0].Status != "ready" {
				t.Fatalf("healthy library: %+v, %v", rows, err)
			}
			tc.edit(audio)
			if err := os.WriteFile(path, audio, 0644); err != nil {
				t.Fatal(err)
			}
			e.invalidateLibrary()
			awaitWebLibrary(t, e)
			rows, err := backend.List(context.Background())
			if err != nil || len(rows) != 1 || rows[0].Status != "needs-review" {
				t.Fatalf("library after header revision: %+v, %v", rows, err)
			}
			detail, err := backend.Get(context.Background(), rows[0].ID)
			if err != nil || detail.Status != "needs-review" || !strings.Contains(strings.Join(detail.Reasons, "\n"), tc.want) {
				t.Fatalf("recording detail after header revision: %s, %v, %v", detail.Status, detail.Reasons, err)
			}
			plan, err := e.Scan()
			if err != nil || len(plan.Recordings) != 1 {
				t.Fatalf("ordinary scan: %+v, %v", plan, err)
			}
			item := plan.Recordings[0]
			if item.Status != "needs-review" || item.FFP != nil || !strings.Contains(strings.Join(item.ReviewReasons, "\n"), tc.want) {
				t.Fatalf("ordinary scan accepted an unverifiable header: %s, %+v, %v", item.Status, item.FFP, item.ReviewReasons)
			}
			if plan, err := e.planFFP(item, nil, true, ffpStrict); plan != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("strict verification returned %+v, %v, want %q", plan, err, tc.want)
			}
		})
	}
}

func TestAutomaticFFPReusesOnlyFreshlyMatchedAudio(t *testing.T) {
	e, item, audio := ffpFixture(t)
	clear(audio[26:42]) // A missing STREAMINFO fingerprint is allowed for creation.
	path := ffpFixtureFile(t, &item, "t01.flac", audio)
	item.Tracks = []catalog.Track{{Path: path}}
	sha := item.Evidence[0].SHA256
	if _, err := e.planFFP(item, nil, true, ffpBrowse); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.pcmProofs.lookup(sha); ok {
		t.Fatal("browse seeded a decoded checksum")
	}
	for _, mode := range []ffpValidation{ffpScan, ffpStrict} {
		plan, err := e.planFFP(item, nil, true, mode)
		if err != nil || plan == nil || string(plan.Replacement) != "t01.flac:"+toneFingerprint+"\n" {
			t.Fatalf("plan %v, error %v", plan, err)
		}
		proof, ok := e.pcmProofs.lookup(sha)
		if !ok || fmt.Sprintf("%x", proof.pcmMD5) != toneFingerprint {
			t.Fatalf("missing decoded checksum for %s", sha)
		}
	}
	proof, _ := e.pcmProofs.lookup(sha)
	proof.requireHeaderChecksum = true
	if err := e.pcmProofs.verify(path, proof); err == nil {
		t.Fatal("creation proof satisfied a mandatory header check")
	}
	wrong := proof.pcmMD5
	wrong[0] ^= 1
	if _, err := e.pcmProofs.checksum(path, sha, &wrong); err == nil {
		t.Fatal("ignored a conflicting independent fingerprint")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	audio[len(audio)-1] ^= 1
	if err := os.WriteFile(path, audio, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.planFFP(item, nil, true, ffpStrict); err == nil || !strings.Contains(err.Error(), "encoded FLAC changed") {
		t.Fatalf("stale scan evidence after same-size, same-time edit: %v", err)
	}
	current, err := catalog.Fingerprint(path)
	if err != nil {
		t.Fatal(err)
	}
	item.Evidence[0] = current
	if _, err := e.planFFP(item, nil, true, ffpStrict); err == nil || !strings.Contains(err.Error(), "CRC-16") {
		t.Fatalf("corrupt frame on fresh scan: %v", err)
	}
	if _, ok := e.pcmProofs.lookup(current.SHA256); ok {
		t.Fatal("cached failed verification")
	}
}
