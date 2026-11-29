// Package preferences stores user settings shared by the desktop launchers and CLI.
package preferences

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	keepFilenamesMarker    = "keep-original-filenames"
	disableChecksumsMarker = "disable-automatic-checksums"
)

func RenameFiles() (bool, error)        { return defaultOnPreference(keepFilenamesMarker) }
func SetRenameFiles(enabled bool) error { return setDefaultOnPreference(keepFilenamesMarker, enabled) }

func AutomaticChecksums() (bool, error) { return defaultOnPreference(disableChecksumsMarker) }
func SetAutomaticChecksums(enabled bool) error {
	return setDefaultOnPreference(disableChecksumsMarker, enabled)
}

func preferencePath(marker string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "track-tagger", marker), nil
}

// The presence of a regular marker file opts the user out of the default.
func defaultOnPreference(marker string) (bool, error) {
	path, err := preferencePath(marker)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("expected a regular preference file at %s", path)
	}
	return false, nil
}

func setDefaultOnPreference(marker string, enabled bool) error {
	path, err := preferencePath(marker)
	if err != nil {
		return err
	}
	if enabled {
		// Remove only an existing preference file.
		on, err := defaultOnPreference(marker)
		if err != nil || on {
			return err
		}
		err = os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		_, err = defaultOnPreference(marker)
		return err
	}
	if err != nil {
		return err
	}
	return f.Close()
}
