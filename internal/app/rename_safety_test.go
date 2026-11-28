package app

import (
	"crypto/md5"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/media"
)

func TestDefaultRenameBlocksUncheckedFingerprintCompanion(t *testing.T) {
	e, original := engineFixture(t, Write)
	e.KeepFilenames = false
	name := filepath.Join(e.Source, "lineage.nfo")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("t01.flac:0123456789abcdef0123456789abcdef\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxCompanionBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := checkedHash(t, original)
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 {
		t.Fatalf("scan: %+v %v", p, err)
	}
	item := p.Recordings[0]
	if err := checkRenameManifests(item); err == nil || !strings.Contains(err.Error(), "cannot check lineage.nfo") {
		t.Fatalf("rename manifest guard should reject the unchecked companion: %v", err)
	}
	p.Recordings[0].Status = "ready"
	if _, err := e.Apply(p); err == nil {
		t.Fatal("apply should reject the unchecked companion")
	}
	if checkedHash(t, original) != before {
		t.Fatal("blocked rename changed the source")
	}
}

func TestUnreviewedRenameCopyPreservesOwnedMetadata(t *testing.T) {
	e, original := engineFixture(t, Copy)
	e.KeepFilenames = false
	originalBytes, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	coverPath := filepath.Join(t.TempDir(), "cover.png")
	cover, err := os.Create(coverPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(cover, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := cover.Close(); err != nil {
		t.Fatal(err)
	}
	alreadyTagged(t, original, map[string]string{"COMMENT": "Original annotation"}, coverPath)
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(e.Destination, "01 First Song.flac")
	before := checkedHash(t, target)

	// Change the source evidence while retaining the audio, with no conflict
	// in the proposed tags. The owned copy has its own artwork and comment.
	if err := os.WriteFile(original, originalBytes, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	info, err := media.Inspect(target)
	if err != nil || info.FileHash != before || !info.HasArtwork || info.Tags["COMMENT"] != "Original annotation" {
		t.Fatalf("owned copy metadata changed: %+v %v", info, err)
	}

	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. New Title\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err == nil || !strings.Contains(err.Error(), "existing TITLE conflicts") {
		t.Fatalf("conflicting prior tag should require review: %v", err)
	}
	if checkedHash(t, target) != before {
		t.Fatal("rejected rename changed the owned copy")
	}
	requireAbsent(t, filepath.Join(e.Destination, "01 New Title.flac"))
}

func TestRestoreOwnedCopyNamesWithManifest(t *testing.T) {
	e, original := engineFixture(t, Copy)
	e.KeepFilenames = false
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(fmt.Sprintf("%x  %s\n", md5.Sum(source), filepath.Base(original)))
	if err := os.WriteFile(filepath.Join(e.Source, "checksums.md5"), manifest, 0644); err != nil {
		t.Fatal(err)
	}
	withRename, err := e.Scan()
	if err != nil || len(withRename.Recordings) != 1 {
		t.Fatalf("scan with manifest: %+v %v", withRename, err)
	}
	withRename.Recordings[0].Status = "ready"
	withRename.Recordings[0].Reviewed = true
	withRename.Recordings[0].CleanupMD5 = true
	if _, err := e.Apply(withRename); err == nil || !strings.Contains(err.Error(), "apply the approved MD5 cleanup with Rename FLAC files unchecked first") {
		t.Fatalf("rename and cleanup should suggest cleaning up first: %v", err)
	}
	e.KeepFilenames = true
	cleanup := fixturePlan(t, e)
	cleanup.Recordings[0].Reviewed = true
	cleanup.Recordings[0].CleanupMD5 = true
	if _, err := e.Apply(cleanup); err == nil || !strings.Contains(err.Error(), "review MD5 cleanup separately") {
		t.Fatalf("filename restoration should require a separate cleanup: %v", err)
	}
	checkedHash(t, filepath.Join(e.Destination, "01 First Song.flac"))
	requireAbsent(t, filepath.Join(e.Destination, filepath.Base(original)))
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, filepath.Join(e.Destination, "01 First Song.flac"))
	preserved, err := os.ReadFile(filepath.Join(e.Destination, "checksums.md5"))
	if err != nil || string(preserved) != string(manifest) {
		t.Fatalf("manifest was not preserved: %q %v", preserved, err)
	}
	info, err := media.Inspect(filepath.Join(e.Destination, filepath.Base(original)))
	if err != nil || info.Tags["TITLE"] != "First Song" {
		t.Fatalf("restored filename lost metadata: %+v %v", info, err)
	}
}
