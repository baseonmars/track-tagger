package app

import (
	"context"
	"crypto/md5"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutomaticChecksumsRequireVerifiedManifestEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, ext, contents string
		optOut, keepNames   bool
	}{
		{name: "mismatched FFP", ext: ".ffp", contents: "t01.flac:fedcba9876543210fedcba9876543210\n"},
		{name: "stale MD5", ext: ".md5", contents: "fedcba9876543210fedcba9876543210 *t01.flac\n"},
		{name: "unsupported MD5", ext: ".md5", contents: "unrecognized checksum syntax\n"},
		{name: "unsupported MD5 with tags only", ext: ".md5", contents: "unrecognized checksum syntax\n", keepNames: true},
		{name: "automatic checksums disabled", ext: ".md5", optOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, source := engineFixture(t, Write)
			e.KeepFilenames = tc.keepNames
			e.DisableAutomaticChecksums = tc.optOut
			ffp := writeFFPFixture(t, source, "t01.flac:"+fixtureFFPChecksum+"\n")
			if tc.ext != ".ffp" {
				if err := os.Remove(ffp); err != nil {
					t.Fatal(err)
				}
			}
			audio, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			data := []byte(tc.contents)
			if tc.optOut {
				data = []byte(fmt.Sprintf("%x *t01.flac\n", md5.Sum(audio)))
			}
			manifest := filepath.Join(e.Source, "checksums"+tc.ext)
			if err := os.WriteFile(manifest, data, 0644); err != nil {
				t.Fatal(err)
			}
			p, err := e.Scan()
			if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Status != "needs-review" {
				t.Fatalf("scan should require review: %+v, %v", p, err)
			}
			if jobs, err := e.Apply(p); err != nil || len(jobs) != 0 {
				t.Fatalf("apply should skip the blocked recording: %v, %v", jobs, err)
			}
			// Apply must still verify the evidence if given a plan that says ready.
			p.Recordings[0].Status = "ready"
			if jobs, err := e.Apply(p); err == nil || len(jobs) != 0 {
				t.Fatalf("apply accepted an unverified plan: %v, %v", jobs, err)
			}
			checkNotesBytes(t, source, audio)
			checkNotesBytes(t, manifest, data)
			requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
		})
	}
}

func TestAutomaticChecksumsAllowFreshCopyWithoutByteChanges(t *testing.T) {
	e, audio := engineFixture(t, Copy)
	proposal := fixturePlan(t, e).Recordings[0]
	alreadyTagged(t, audio, proposal.Tracks[0].Tags, proposal.Artwork)

	manifest := filepath.Join(e.Source, "checksums.md5")
	manifestData := []byte("unrecognized checksum syntax\r\n")
	if err := os.WriteFile(manifest, manifestData, 0644); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	if jobs, err := e.Apply(fixturePlan(t, e)); err != nil || len(jobs) != 1 {
		t.Fatalf("expected a byte-for-byte copy job: %v, %v", jobs, err)
	}
	checkNotesBytes(t, filepath.Join(e.Destination, filepath.Base(audio)), original)
	checkNotesBytes(t, filepath.Join(e.Destination, filepath.Base(manifest)), manifestData)
	checkNotesBytes(t, audio, original)
	checkNotesBytes(t, manifest, manifestData)

	// Recheck after a source revision, when the destination is no longer new.
	notes := filepath.Join(e.Source, "notes.txt")
	data, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notes, append(data, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
	p, err := e.Scan()
	if err != nil || len(p.Recordings) != 1 || p.Recordings[0].Status != "needs-review" {
		t.Fatalf("expected checksum review for existing copy: %+v, %v", p, err)
	}
}

func TestWatchAutomaticallyUpdatesVerifiedFingerprints(t *testing.T) {
	e, source := engineFixture(t, Write)
	e.KeepFilenames = false
	manifest := writeFFPFixture(t, source, "./t01.flac:"+fixtureFFPChecksum+"\r\n")
	before := checkedHash(t, source)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var messages []string
	err := e.Watch(ctx, true, time.Hour, func(message string) {
		messages = append(messages, message)
		if strings.HasPrefix(message, "completed: ") {
			cancel()
		}
	})
	if err != nil || len(messages) == 0 || !strings.HasPrefix(messages[len(messages)-1], "completed: ") {
		t.Fatalf("watch did not complete the verified change: %v, %v", messages, err)
	}
	checkNotesBytes(t, manifest, []byte("./01 First Song.flac:"+fixtureFFPChecksum+"\r\n"))
	requireAbsent(t, source)
	history, err := e.store.History()
	if err != nil || len(history) != 1 {
		t.Fatalf("expected one completed watcher job: %+v, %v", history, err)
	}
	if _, err := e.Undo(history[0].ID, true); err != nil {
		t.Fatal(err)
	}
	checkNotesBytes(t, manifest, []byte("./t01.flac:"+fixtureFFPChecksum+"\r\n"))
	if checkedHash(t, source) != before {
		t.Fatal("Undo did not restore original FLAC")
	}
	requireAbsent(t, filepath.Join(e.Source, "01 First Song.flac"))
}
