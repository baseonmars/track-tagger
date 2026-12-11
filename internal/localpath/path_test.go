package localpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRequiresDirectoriesOnlyForExistingAncestors(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "ordinary.flac")
	if err := os.WriteFile(file, []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, root, path, want string
	}{
		{name: "regular leaf", root: root, path: file},
		{name: "regular root as leaf", root: file, path: file},
		{name: "missing descendants", root: root, path: filepath.Join(root, "future", "track.flac")},
		{name: "non-directory ancestor", root: root, path: filepath.Join(file, "track.flac"), want: "path ancestor is not a directory"},
		{name: "non-directory root", root: file, path: filepath.Join(file, "track.flac"), want: "path ancestor is not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.root, tc.path)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Check(%q, %q) = %v, want %q", tc.root, tc.path, err, tc.want)
			}
		})
	}
}
