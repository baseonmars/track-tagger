package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

func plainRecording(t *testing.T, mode Mode) (*Engine, []string) {
	t.Helper()
	e, first := engineFixture(t, mode)
	second := filepath.Join(e.Source, "t02.flac")
	renameFixtureAudio(t, second, 2)
	notes := filepath.Join(e.Source, "notes.txt")
	if err := os.WriteFile(notes, []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\n01. First Song\n02. Second Song\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := (WebBackend{E: e}).SaveShowNotesSignature(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	return e, []string{first, second, notes}
}

func checkNoStages(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), catalog.ReservedFilePrefix) {
			t.Errorf("leftover temporary file %s", entry.Name())
		}
	}
}

func TestMetadataBatchRecoversApplyAndUndo(t *testing.T) {
	for _, mode := range []Mode{Write, Copy} {
		t.Run(string(mode), func(t *testing.T) {
			e, sources := plainRecording(t, mode)
			plan := fixturePlan(t, e)
			var targets []string
			original := make(map[string]string)
			for _, path := range sources {
				target, err := e.destination(path)
				if err != nil {
					t.Fatal(err)
				}
				targets = append(targets, target)
				original[path] = checkedHash(t, path)
			}
			// Refusing the journal must leave every output unpublished.
			if _, err := e.store.db.Exec("CREATE TRIGGER reject_batch BEFORE INSERT ON rename_batches BEGIN SELECT RAISE(FAIL, 'refused journal'); END"); err != nil {
				t.Fatal(err)
			}
			if jobs, err := e.Apply(plan); err == nil || !strings.Contains(err.Error(), "refused journal") || len(jobs) != 0 {
				t.Fatalf("apply before journaling: %v, %v", jobs, err)
			}
			for i, path := range sources {
				if checkedHash(t, path) != original[path] {
					t.Fatalf("source changed before journaling: %s", path)
				}
				if mode == Copy {
					requireAbsent(t, targets[i])
				}
			}
			checkNoStages(t, filepath.Dir(targets[0]))
			if history, err := e.store.History(); err != nil || len(history) != 0 {
				t.Fatalf("history after rejected journal: %+v, %v", history, err)
			}
			if _, err := e.store.db.Exec("DROP TRIGGER reject_batch"); err != nil {
				t.Fatal(err)
			}

			// Interrupt at the durable transition between evacuation and publication.
			const stop = "CREATE TRIGGER stop_batch BEFORE UPDATE OF plan ON rename_batches BEGIN SELECT RAISE(FAIL, 'interrupted'); END"
			if _, err := e.store.db.Exec(stop); err != nil {
				t.Fatal(err)
			}
			jobs, err := e.Apply(plan)
			if err == nil || !strings.Contains(err.Error(), "interrupted") || len(jobs) != 1 {
				t.Fatalf("interrupted apply: %v, %v", jobs, err)
			}
			for _, path := range targets {
				requireAbsent(t, path)
			}
			if mode == Copy {
				opts := e.Options
				opts.Mode, opts.Destination = Write, ""
				other, err := New(opts)
				if err != nil {
					t.Fatal(err)
				}
				defer other.Close()
				if ids, err := other.Apply(plan); err == nil || len(ids) != 0 || !strings.Contains(err.Error(), jobs[0]) {
					t.Fatalf("conflicting write while copy pending: %v, %v", ids, err)
				}
			}
			restart := func(e *Engine) *Engine {
				t.Helper()
				if _, err := e.store.db.Exec("DROP TRIGGER stop_batch"); err != nil {
					t.Fatal(err)
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := New(e.Options)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = reopened.Close() })
				if err := reopened.RecoverRenames(); err != nil {
					t.Fatal(err)
				}
				checkNoStages(t, filepath.Dir(targets[0]))
				return reopened
			}
			e = restart(e)
			for i, title := range []string{"First Song", "Second Song"} {
				info, err := media.Inspect(targets[i])
				if err != nil || info.Tags["TITLE"] != title {
					t.Fatalf("recovered track %d: %+v, %v", i+1, info.Tags, err)
				}
			}
			notes, err := os.ReadFile(targets[2])
			if err != nil || strings.Count(string(notes), notesSignature) != 1 {
				t.Fatalf("recovered notes: %s, %v", notes, err)
			}
			if _, err := e.store.db.Exec(stop); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Undo(jobs[0], true); err == nil || !strings.Contains(err.Error(), "interrupted") {
				t.Fatalf("interrupted undo: %v", err)
			}
			e = restart(e)
			for i, source := range sources {
				if checkedHash(t, source) != original[source] || checkedHash(t, targets[i]) != original[source] {
					t.Fatalf("original bytes missing for %s", source)
				}
			}
			if history, err := e.store.History(); err != nil || len(history) != 1 || history[0].Status != "undone" {
				t.Fatalf("history after undo: %+v, %v", history, err)
			}
		})
	}
}

func TestCopyRejectsLaterAudioConflictBeforePublishingEarlierTrack(t *testing.T) {
	e, sources := plainRecording(t, Copy)
	if _, err := e.Apply(fixturePlan(t, e)); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(e.Destination, filepath.Base(sources[0]))
	before := checkedHash(t, first)
	renameFixtureAudio(t, sources[1], 3)
	item := fixturePlan(t, e).Recordings[0]
	item.Tracks[0].Title = "Changed Song"
	if err := e.SaveReview(item.ID, item); err != nil {
		t.Fatal(err)
	}
	if jobs, err := e.Apply(fixturePlan(t, e)); err == nil || !strings.Contains(err.Error(), "source audio differs") || len(jobs) != 0 {
		t.Fatalf("later track conflict: %v, %v", jobs, err)
	}
	if checkedHash(t, first) != before {
		t.Fatal("first track was published before the second track failed")
	}
	checkNoStages(t, e.Destination)
}

func TestPendingCopyGuardsSourceUndoAndRechecksNewOutputs(t *testing.T) {
	writer, source := engineFixture(t, Write)
	written, err := writer.Apply(fixturePlan(t, writer))
	if err != nil || len(written) != 1 {
		t.Fatalf("write: %v, %v", written, err)
	}
	tagged := checkedHash(t, source)
	opts := writer.Options
	opts.Mode, opts.Destination = Copy, t.TempDir()
	copier, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer copier.Close()
	if err := copier.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	if _, err := copier.store.db.Exec("CREATE TRIGGER stop_cleanup BEFORE DELETE ON rename_batches BEGIN SELECT RAISE(FAIL, 'pause cleanup'); END"); err != nil {
		t.Fatal(err)
	}
	copied, err := copier.Apply(fixturePlan(t, copier))
	if err == nil || !strings.Contains(err.Error(), "pause cleanup") || len(copied) != 1 {
		t.Fatalf("interrupted cleanup: %v, %v", copied, err)
	}
	if _, err := copier.store.db.Exec("DROP TRIGGER stop_cleanup"); err != nil {
		t.Fatal(err)
	}
	history, err := NewHistory(writer.State, Write)
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	if _, err := history.Undo(written[0], true); err == nil || !strings.Contains(err.Error(), copied[0]) {
		t.Fatalf("older undo during pending copy: %v", err)
	}
	if checkedHash(t, source) != tagged {
		t.Fatal("pending copy lost its original source")
	}
	target := filepath.Join(copier.Destination, filepath.Base(source))
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	external := []byte("external edit")
	if err := os.WriteFile(target, external, 0644); err != nil {
		t.Fatal(err)
	}
	if err := copier.RecoverRenames(); err == nil || !strings.Contains(err.Error(), copied[0]) {
		t.Fatalf("recovery accepted a changed new copy: %v", err)
	}
	checkNotesBytes(t, target, external)
	if err := os.WriteFile(target, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := copier.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
}
