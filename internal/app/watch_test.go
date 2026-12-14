package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"track-tagger/internal/catalog"
)

func TestWatchScheduleUsesObservedStability(t *testing.T) {
	now := time.Unix(100, 0)
	s := watchSchedule{}
	item := Item{Recording: catalog.Recording{ID: "one", Path: "/music/show", Fingerprint: "a"}}
	entry := s.observe(item, now)
	if entry.ready(now.Add(119*time.Second), 2*time.Minute) {
		t.Fatal("premature processing")
	}
	if !entry.ready(now.Add(120*time.Second), 2*time.Minute) {
		t.Fatal("stable recording not ready")
	}
	entry.done = true
	if entry.ready(now.Add(time.Hour), 2*time.Minute) {
		t.Fatal("duplicate processing")
	}
	item.Fingerprint = "b"
	entry = s.observe(item, now.Add(time.Hour))
	if entry.ready(now.Add(time.Hour), 2*time.Minute) {
		t.Fatal("changed inputs must settle")
	}
	item.Reviewed = true
	if got := s.observe(item, now.Add(2*time.Hour)); got == entry {
		t.Fatal("review change did not invalidate observation")
	}
}
func TestWatchEventsResetOnlyContainingRecording(t *testing.T) {
	now := time.Unix(100, 0)
	s := watchSchedule{}
	a := s.observe(Item{Recording: catalog.Recording{ID: "a", Path: "/music/show", Fingerprint: "a"}}, now)
	b := s.observe(Item{Recording: catalog.Recording{ID: "b", Path: "/music/show-other", Fingerprint: "b"}}, now)
	s.changed("/music/show/disc 1/cover.jpg", now.Add(time.Minute))
	if !a.since.Equal(now.Add(time.Minute)) || !b.since.Equal(now) {
		t.Fatal("incorrect recording debounce")
	}
}
func TestWatchManualCorrectionChangesIdentity(t *testing.T) {
	now := time.Unix(100, 0)
	s := watchSchedule{}
	item := Item{Recording: catalog.Recording{ID: "one", Fingerprint: "a", Artist: "First"}, Reviewed: true}
	first := s.observe(item, now)
	item.Artist = "Corrected"
	if first == s.observe(item, now) {
		t.Fatal("manual metadata update was deduplicated")
	}
}
func TestWatchCancellation(t *testing.T) {
	e, err := New(Options{Source: t.TempDir(), State: t.TempDir(), Mode: DryRun})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = e.Watch(ctx, true, time.Hour, func(s string) { t.Errorf("canceled watcher performed work: %s", s) }); err != nil {
		t.Fatal(err)
	}
}

func TestWatchScheduleObservesDateUnknownChange(t *testing.T) {
	now := time.Unix(100, 0)
	s := watchSchedule{}
	item := Item{Recording: catalog.Recording{ID: "one", Path: "/music/show"}}
	first := s.observe(item, now)
	first.done = true
	item.DateUnknown = true
	next := s.observe(item, now.Add(time.Second))
	if next == first || next.done || !next.since.Equal(now.Add(time.Second)) {
		t.Fatal("unknown acknowledgment did not reset observation")
	}
}

func TestWatchFailureRetriesAfterObservationInterval(t *testing.T) {
	now := time.Unix(100, 0)
	s := watchSchedule{}
	item := Item{Recording: catalog.Recording{ID: "one", Path: "/music/show", Fingerprint: "same"}}
	entry := s.observe(item, now)
	entry.retryAfter = now.Add(15 * time.Second)
	if entry.ready(now.Add(time.Second), 0) {
		t.Fatal("failed operation retried on the next tick")
	}
	if got := s.observe(item, now.Add(15*time.Second)); got != entry || !got.ready(now.Add(15*time.Second), 0) {
		t.Fatal("unchanged recording did not retry after the observation interval")
	}
	entry.done = true
	if entry.ready(now.Add(time.Minute), 0) {
		t.Fatal("successful operation was retried")
	}
}

func TestWatchLetsSlowValidationFinishBeforeApplyingOrRefreshing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		poll      bool
		reconcile time.Duration
	}{
		{name: "periodic reconciliation", poll: true, reconcile: 100 * time.Millisecond},
		{name: "filesystem change", reconcile: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, audio := engineFixture(t, Copy)
			for _, dir := range []string{"first", "second"} {
				if err := os.Mkdir(filepath.Join(e.Source, dir), 0755); err != nil {
					t.Fatal(err)
				}
			}
			for _, original := range []string{audio, filepath.Join(e.Source, "notes.txt")} {
				data, err := os.ReadFile(original)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(e.Source, "second", filepath.Base(original)), data, 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(original, filepath.Join(e.Source, "first", filepath.Base(original))); err != nil {
					t.Fatal(err)
				}
			}
			e.Settle = 0
			blocked, release, interrupted := make(chan struct{}), make(chan struct{}), make(chan struct{})
			held := false
			e.library.validate = func(ctx context.Context, d catalog.Discovery) (catalog.Recording, error) {
				if d.RelativePath == "second" && !held {
					held = true
					close(blocked)
					select {
					case <-release:
					case <-ctx.Done():
						close(interrupted)
						return catalog.Recording{}, ctx.Err()
					}
				}
				return e.DatePolicy().Validate(e.Source, d, catalog.Fingerprint)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			watchDone := make(chan error, 1)
			completed := make(chan string, 2)
			go func() {
				watchDone <- e.Watch(ctx, tc.poll, tc.reconcile, func(line string) {
					if strings.HasPrefix(line, "completed: ") || strings.HasPrefix(line, "failed: ") {
						completed <- line
					}
				})
			}()
			defer func() {
				cancel()
				if err := <-watchDone; err != nil {
					t.Error(err)
				}
			}()
			select {
			case <-blocked:
			case <-ctx.Done():
				t.Fatal("the worker did not start validating the second recording")
			}
			status, _ := e.librarySnapshot()
			if status.Phase != "validating" || status.Scanned != 1 || status.Total != 2 {
				t.Fatalf("expected one published recording: %+v", status)
			}
			if !tc.poll {
				notes := filepath.Join(e.Source, "first", "notes.txt")
				if err := os.WriteFile(notes, []byte("Artist: Band\nDate: 1970-01-20\nVenue: Hall\nCity: London\n01. Updated Song\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-interrupted:
				t.Fatal("the watcher interrupted an incomplete validation")
			case line := <-completed:
				t.Fatalf("the watcher acted before validation finished: %s", line)
			case <-time.After(2200 * time.Millisecond):
			}
			close(release)
			for range 2 {
				select {
				case line := <-completed:
					if !strings.HasPrefix(line, "completed: ") {
						t.Fatalf("auto-apply did not use current evidence: %s", line)
					}
				case <-ctx.Done():
					t.Fatal("the watcher did not apply both recordings after validation")
				}
			}
		})
	}
}

func TestWatchRechecksOnlySettledRecordings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, ds := libraryFixture(t, 4)
		e.Settle = 3 * time.Second
		start := time.Now()
		e.library.validate = func(ctx context.Context, d catalog.Discovery) (catalog.Recording, error) {
			r := libraryRecording(d, "initial")
			if time.Now().After(start) {
				r.Fingerprint = "refreshed"
			}
			latest := start
			switch d.ID {
			case ds[2].ID:
				latest = start.Add(time.Minute)
			case ds[3].ID:
				r.Status = "waiting" // Requires more than elapsed time.
			}
			r.Evidence = []catalog.Evidence{{ModTime: start.Add(-time.Second).UnixNano()}, {ModTime: latest.UnixNano()}}
			return r, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			if err := e.Watch(ctx, true, time.Hour, nil); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		status, items := e.librarySnapshot()
		for _, item := range items {
			if item.Fingerprint != "initial" || item.Status != "waiting" {
				t.Fatalf("rechecked before the newest input settled: %+v", item)
			}
		}
		time.Sleep(time.Second)
		synctest.Wait()
		after, items := e.librarySnapshot()
		for i, item := range items {
			if i < 2 && (item.Fingerprint != "refreshed" || item.Status == "waiting") ||
				i >= 2 && (item.Fingerprint != "initial" || item.Status != "waiting") {
				t.Fatalf("unexpected recheck for item %d (%s, %s)", i, item.Status, item.Fingerprint)
			}
		}
		if after.Phase != "ready" || after.Generation == status.Generation {
			t.Fatalf("no completed refresh: %+v", after)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if next, _ := e.librarySnapshot(); next.Generation != after.Generation {
			t.Fatal("repeated refresh before another deadline")
		}
	})
}
