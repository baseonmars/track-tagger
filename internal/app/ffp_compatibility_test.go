package app

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/webui"
)

func TestStandaloneFFPRebuildUpdatesMixedMD5WithoutRetagging(t *testing.T) {
	e, audio, _ := fingerprintRecording(t, Write)
	e.DisableAutoFFP = true
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	audioBefore := checkedHash(t, audio)
	name := filepath.Join(e.Source, "old.ffp")
	before := []byte("t01.flac:00000000000000000000000000000001\n")
	if err := os.WriteFile(name, before, 0644); err != nil {
		t.Fatal(err)
	}
	md5Path := filepath.Join(e.Source, "mixed.md5")
	if err := os.WriteFile(md5Path, []byte(fmt.Sprintf("%x *old.ffp\n", md5.Sum(before))), 0644); err != nil {
		t.Fatal(err)
	}
	e.DisableAutoFFP = false
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	item := p.Recordings[0]
	item.Reviewed = true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	after := []byte("t01.flac:" + toneFingerprint + "\n")
	checkNotesBytes(t, name, after)
	checkNotesBytes(t, md5Path, []byte(fmt.Sprintf("%x *old.ffp\n", md5.Sum(after))))
	if got := checkedHash(t, audio); got != audioBefore {
		t.Fatal("FFP-only change modified the audio file")
	}
}

func TestFingerprintRebuildBlocksRemovingMD5Dependency(t *testing.T) {
	e, audio, _ := fingerprintRecording(t, Write)
	e.DisableAutoFFP = true
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	audioBefore := checkedHash(t, audio)
	first := filepath.Join(e.Source, "first.ffp")
	second := filepath.Join(e.Source, "second.ffp")
	before := []byte("t01.flac:" + toneFingerprint + "\n")
	md5Path := filepath.Join(e.Source, "mixed.md5")
	md5Before := []byte(fmt.Sprintf("%x *first.ffp\n", md5.Sum(before)))
	for path, data := range map[string][]byte{first: before, second: before, md5Path: md5Before} {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	e.DisableAutoFFP = false
	p, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	item := p.Recordings[0]
	item.Reviewed = true
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	p, err = e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	item = p.Recordings[0]
	if item.Status != "needs-review" || !strings.Contains(strings.Join(item.ReviewReasons, "\n"), "first.ffp, which the fingerprint rebuild would remove") {
		t.Fatalf("preview did not report the MD5 dependency: %v", item.ReviewReasons)
	}
	item.Status = "ready"
	p.Recordings[0] = item
	if _, err := e.Apply(p); err == nil || !strings.Contains(err.Error(), "first.ffp, which the fingerprint rebuild would remove") {
		t.Fatalf("apply did not reject removal of the dependency: %v", err)
	}
	checkNotesBytes(t, first, before)
	checkNotesBytes(t, second, before)
	checkNotesBytes(t, md5Path, md5Before)
	if got := checkedHash(t, audio); got != audioBefore {
		t.Fatal("blocked rebuild modified the audio file")
	}
}

func TestWebFingerprintPreviewForNewApproval(t *testing.T) {
	for _, oldReview := range []bool{true, false} {
		t.Run(fmt.Sprintf("old review %v", oldReview), func(t *testing.T) {
			e, _, _ := fingerprintRecording(t, Write)
			if oldReview {
				e.DisableAutoFFP = true
				item := fixturePlan(t, e).Recordings[0]
				item.Reviewed = true
				if err := e.store.saveReview(item.ID, evidence(item.Recording), item); err != nil {
					t.Fatal(err)
				}
				e.DisableAutoFFP = false
			} else if err := os.Remove(filepath.Join(e.Source, "notes.txt")); err != nil {
				t.Fatal(err)
			}
			s := realWeb(t, e, true)
			_, page := s.recordingPage()
			if !strings.Contains(page, `data-auto-ffp-on-approval="true"`) || !strings.Contains(page, `id="checksum-preview"`) {
				t.Fatal("new-approval companion preview is missing")
			}
			form := renderedForm(t, page, "/apply")
			if !oldReview {
				form.Set("artist", "Band")
				form.Set("album", "Concert")
				form.Set("date", "1970")
				form.Set("track_title", "Song")
			}
			preview := func() webui.ChecksumPreview {
				t.Helper()
				var result webui.ChecksumPreview
				data := s.request(http.MethodPost, "/preview-checksums", form, http.StatusOK)
				if err := json.Unmarshal([]byte(data), &result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			if p := preview(); p.Blocker != "" || strings.Contains(p.Changes, "Create ") {
				t.Fatalf("unapproved preview changed fingerprint scope: %+v", p)
			}
			form.Set("approve", "yes")
			target := filepath.Join(e.Source, filepath.Base(e.Source)+".ffp")
			if p := preview(); p.Blocker != "" || !strings.Contains(p.Changes, "Create "+target) {
				t.Fatalf("new approval did not preview creation: %+v", p)
			}
			requireAbsent(t, target)
			if oldReview {
				form.Del("approve")
				s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
				requireAbsent(t, target)
			} else {
				s.request(http.MethodPost, "/apply", form, http.StatusSeeOther)
				checkNotesBytes(t, target, []byte("t01.flac:"+toneFingerprint+"\n"))
			}
		})
	}
}
