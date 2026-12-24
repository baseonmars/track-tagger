package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

func TestOmitDiscTagsPlanAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, audio := engineFixture(t, mode)
			e.filenameFormat.Store("%D %t.%e")
			skipped := filepath.Join(e.Source, "t02.flac")
			renameFixtureAudio(t, skipped, 2)
			if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. First Song\n02. Second Song\n"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{audio, skipped} {
				alreadyTagged(t, path, map[string]string{"DISCNUMBER": "1", "DISCTOTAL": "1", "TOTALDISCS": "7", "CUSTOM": "keep"}, "")
			}
			before, err := media.Inspect(audio)
			if err != nil {
				t.Fatal(err)
			}
			skippedHash := checkedHash(t, skipped)
			p := fixturePlan(t, e)
			item := &p.Recordings[0]
			if item.OmitDiscTags || item.Tracks[0].Tags["DISCNUMBER"] != "1" || item.Tracks[0].Tags["DISCTOTAL"] != "1" {
				t.Fatal("expected numeric tags by default")
			}
			item.OmitDiscTags = true
			if _, err := e.Apply(p); err == nil || checkedHash(t, audio) != before.FileHash {
				t.Fatal("an unreviewed plan must not omit disc tags")
			}
			item.Tracks[1].Skip = true
			item.RenameFiles = true
			if err := e.SaveReview(item.ID, *item); err != nil {
				t.Fatal(err)
			}
			approved := fixturePlan(t, e)
			data, err := json.Marshal(approved)
			if err != nil {
				t.Fatal(err)
			}
			var plan Plan
			if err := json.Unmarshal(data, &plan); err != nil {
				t.Fatal(err)
			}
			saved := plan.Recordings[0]
			track := saved.Tracks[0]
			if !saved.Reviewed || !saved.OmitDiscTags || track.Disc != 1 || track.DiscTotal != 1 {
				t.Fatalf("saved review lost the disc mapping: %+v", track)
			}
			for _, tag := range []string{"DISCNUMBER", "DISCTOTAL"} {
				if _, present := track.Tags[tag]; present {
					t.Fatalf("plan still proposes %s", tag)
				}
			}
			jobs, err := e.Apply(plan)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("apply: %v %v", jobs, err)
			}
			root := e.Source
			if mode == Copy {
				root = e.Destination
				if checkedHash(t, audio) != before.FileHash {
					t.Fatal("Copy changed the source")
				}
			}
			after, err := media.Inspect(filepath.Join(root, "d1t01 First Song.flac"))
			if err != nil {
				t.Fatal(err)
			}
			for _, tag := range []string{"DISCNUMBER", "DISCTOTAL"} {
				if _, present := after.Tags[tag]; present {
					t.Fatalf("output still contains %s", tag)
				}
			}
			if after.AudioHash != before.AudioHash || after.Tags["TOTALDISCS"] != "7" || after.Tags["CUSTOM"] != "keep" ||
				after.Tags["TRACKNUMBER"] != "1" || after.Tags["TRACKTOTAL"] != "1" || checkedHash(t, filepath.Join(root, "t02.flac")) != skippedHash {
				t.Fatalf("unexpected output: %+v", after.Tags)
			}
			if _, err := e.Undo(jobs[0], true); err != nil {
				t.Fatal(err)
			}
			if checkedHash(t, audio) != before.FileHash || checkedHash(t, skipped) != skippedHash {
				t.Fatal("original bytes changed after undo")
			}
		})
	}
}

func TestOmitDiscTagsRejectsContinuousSets(t *testing.T) {
	e, _ := engineFixture(t, DryRun)
	renameFixtureAudio(t, filepath.Join(e.Source, "t02.flac"), 2)
	notes := "Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\nSet 1\n01. First Song\nSet 2\n02. Second Song\n"
	if err := os.WriteFile(filepath.Join(e.Source, "notes.txt"), []byte(notes), 0600); err != nil {
		t.Fatal(err)
	}
	item := fixturePlan(t, e).Recordings[0]
	if !item.ContinuousSetNumbering || webRecord(item).OfferOmitDiscTags {
		t.Fatal("verified sets with continuous numbering must keep their disc tags")
	}
	item.OmitDiscTags = true
	if err := e.SaveReview(item.ID, item); err == nil {
		t.Fatal("saved omission on a recording with verified sets")
	}
}

func TestOmitDiscTagsCompletedPreview(t *testing.T) {
	e, _ := engineFixture(t, Write)
	p := fixturePlan(t, e)
	if _, err := e.Apply(p); err != nil {
		t.Fatal(err)
	}
	item := p.Recordings[0]
	previewOpts := e.Options
	previewOpts.Mode = DryRun
	preview, err := New(previewOpts)
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if err := preview.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	for _, omit := range []bool{true, false} {
		p, err := preview.Scan()
		if err != nil {
			t.Fatal(err)
		}
		item = p.Recordings[0]
		item.OmitDiscTags = omit
		if err := preview.SaveReview(item.ID, item); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Apply(fixturePlan(t, e)); err != nil {
			t.Fatal(err)
		}
		awaitWebLibrary(t, e)
		state, ok := e.completedState(item.ID)
		if !ok {
			t.Fatal("completion missing")
		}
		raw := e.loadCompletedPreview(item.ID)
		cached, row, ok := e.cachedCompleted(catalog.Discovery{ID: item.ID, Path: item.Path, RelativePath: item.RelativePath}, state, raw)
		if !ok || !row.OfferOmitDiscTags || row.OmitDiscTags != omit || !cached.omitDiscTagsEligible || cached.OmitDiscTags != omit {
			t.Fatalf("unexpected completed preview: %+v", row)
		}
		info, err := media.Inspect(item.Tracks[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, tag := range []string{"DISCNUMBER", "DISCTOTAL"} {
			if value, present := info.Tags[tag]; present == omit || (!omit && value != "1") {
				t.Fatalf("unexpected %s after approval: %v", tag, info.Tags)
			}
		}
	}
}
