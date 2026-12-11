package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
)

func TestCommittedRenameRetriesWhenBackupIsInUse(t *testing.T) {
	e, target := engineFixture(t, Write)
	backup := filepath.Join(e.Source, ".track-tagger-rename-backup-fixture")
	original := []byte("original content")
	if err := os.WriteFile(backup, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.OpenStorage(); err != nil {
		t.Fatal(err)
	}
	targetHash := checkedHash(t, target)
	batch := renameBatch{
		Key: "fixture", Job: "fixture", Phase: "committed",
		Source: e.Source, Destination: e.Destination, Mode: e.Mode,
		Outputs: []renameOutput{{
			Target: target, After: targetHash,
			Backup: backup, Before: checkedHash(t, backup),
		}},
	}
	if err := e.store.startRename(&batch); err != nil {
		t.Fatal(err)
	}

	watcher, err := fsnotify.NewBufferedWatcher(16)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	if err := watcher.Add(e.Source); err != nil {
		t.Fatal(err)
	}

	path, err := windows.UTF16PtrFromString(backup)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = e.RecoverRenames()
	if closeErr := windows.CloseHandle(handle); closeErr != nil {
		t.Fatal(closeErr)
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("cleanup should surface a sharing violation: %v", err)
	}
	if checkedHash(t, backup) != batch.Outputs[0].Before {
		t.Fatal("failed cleanup changed the journaled backup")
	}

	if err := e.RecoverRenames(); err != nil {
		t.Fatal(err)
	}
	pending, err := e.store.pendingRenames(e.Source, e.Destination, e.Mode, "")
	if err != nil || len(pending) != 0 {
		t.Fatalf("completed cleanup retained its recovery batch: %v, %v", pending, err)
	}
	matches, err := filepath.Glob(filepath.Join(e.Source, ".track-tagger-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("leftover stages or backups: %v, %v", matches, err)
	}
	requireNoRemovalTempFiles(t, watcher, e.Source)
	if checkedHash(t, target) != targetHash {
		t.Fatal("cleanup retry changed the committed target")
	}
}

// A marker written after cleanup lets the test inspect earlier directory
// changes, including temporary files created and removed between snapshots.
func requireNoRemovalTempFiles(t *testing.T, watcher *fsnotify.Watcher, dir string) {
	t.Helper()
	marker := filepath.Join(dir, "cleanup-finished")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				t.Fatal("directory watcher closed")
			}
			name := filepath.Base(event.Name)
			if strings.HasPrefix(name, ".track-tagger-removed-") {
				t.Fatalf("cleanup used an unjournaled temporary path: %s", event.Name)
			}
			if name == filepath.Base(marker) && event.Has(fsnotify.Create) {
				return
			}
		case err := <-watcher.Errors:
			t.Fatalf("directory watcher failed: %v", err)
		case <-timer.C:
			t.Fatal("directory watcher did not report the cleanup marker")
		}
	}
}
