package preferences

import (
	"os"
	"testing"

	"track-tagger/internal/filenameformat"
)

func TestFilenameFormatPreference(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	if got := FilenameFormat(); got != filenameformat.Default {
		t.Fatalf("initial filename format = %q", got)
	}
	custom := "%n - %t (%a).%e"
	if err := SetFilenameFormat(custom); err != nil {
		t.Fatal(err)
	}
	if err := SetFilenameFormat("%n %q.%e"); err == nil {
		t.Fatal("saved a format with an unknown token")
	}
	if got := FilenameFormat(); got != custom {
		t.Fatalf("filename format = %q; want %q", got, custom)
	}
	if err := SetFilenameFormat(filenameformat.Default); err != nil {
		t.Fatal(err)
	}
	if got := FilenameFormat(); got != filenameformat.Default {
		t.Fatalf("reset filename format = %q", got)
	}
}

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
	path, err := preferencePath(keepFilenamesMarker)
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

func TestAutomaticChecksumsPreference(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	if err := SetRenameFiles(false); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false, true, true} {
		if i != 0 {
			if err := SetAutomaticChecksums(want); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := AutomaticChecksums(); err != nil || got != want {
			t.Fatalf("checksum preference = %v, %v; want %v", got, err, want)
		}
	}
	if got, err := RenameFiles(); err != nil || got {
		t.Fatalf("filename preference = %v, %v; want false", got, err)
	}
}

func TestAutoFFPPreference(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	// An installation with the earlier checksum preference disabled upgrades with FFP enabled.
	if err := SetAutomaticChecksums(false); err != nil {
		t.Fatal(err)
	}
	if got, err := AutoFFP(); err != nil || !got {
		t.Fatalf("automatic .ffp = %v, %v; want true", got, err)
	}
	for _, enabled := range []bool{false, false, true} {
		if err := SetAutoFFP(enabled); err != nil {
			t.Fatal(err)
		}
		if got, err := AutoFFP(); err != nil || got != enabled {
			t.Fatalf("automatic .ffp = %v, %v; want %v", got, err, enabled)
		}
		if got, err := AutomaticChecksums(); err != nil || got {
			t.Fatalf("automatic checksums = %v, %v; want false", got, err)
		}
	}
}
