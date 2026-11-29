//go:build darwin || linux || windows

package media

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPreviewFileStampDistinguishesReplacementWithSameSizeAndModTime(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "track.flac")
	replacement := filepath.Join(root, "replacement.flac")
	mtime := time.Now().Truncate(time.Second)
	for candidate, content := range map[string]string{path: "first bytes", replacement: "other bytes"} {
		if err := os.WriteFile(candidate, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(candidate, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	before, err := PreviewFileStamp(path)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := PreviewFileStamp(path)
	if err != nil {
		t.Fatal(err)
	}
	if repeated != before {
		t.Fatal("stamp changed without an intervening file edit")
	}
	if err := Replace(replacement, path); err != nil {
		t.Fatal(err)
	}
	after, err := PreviewFileStamp(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size != after.Size || before.ModTime != after.ModTime {
		t.Fatalf("test did not preserve file size and modification time: before %+v, after %+v", before, after)
	}
	if before.Volume != after.Volume || before.FileID == after.FileID {
		t.Fatalf("replacement identity mismatch: before %+v, after %+v", before, after)
	}
}
