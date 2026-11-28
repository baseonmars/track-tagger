// Package preferences stores user settings shared by the desktop launchers and CLI.
package preferences

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The presence of this marker opts the user out of automatic track renaming.
func keepFilenamesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "track-tagger", "keep-original-filenames"), nil
}

func RenameFiles() (bool, error) {
	path, err := keepFilenamesPath()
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

func SetRenameFiles(enabled bool) error {
	path, err := keepFilenamesPath()
	if err != nil {
		return err
	}
	if enabled {
		// Remove only an existing preference file.
		on, err := RenameFiles()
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
		_, err = RenameFiles()
		return err
	}
	if err != nil {
		return err
	}
	return f.Close()
}
