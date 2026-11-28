package preferences

import (
	"os"
	"testing"
)

func TestRenamePreference(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	for i, want := range []bool{true, false, false, true, true} {
		if i != 0 {
			if err := SetRenameFiles(want); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := RenameFiles(); err != nil || got != want {
			t.Fatalf("rename preference = %v, %v; want %v", got, err, want)
		}
	}
	path, err := keepFilenamesPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if enabled, err := RenameFiles(); err == nil || enabled {
		t.Fatalf("invalid preference = %v, %v", enabled, err)
	}
	if err := SetRenameFiles(true); err == nil {
		t.Fatal("removed a directory in place of the preference file")
	}
}
