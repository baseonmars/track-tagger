// Package preferences stores user settings shared by the desktop launchers and CLI.
package preferences

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"track-tagger/internal/filenameformat"
)

const (
	keepFilenamesMarker    = "keep-original-filenames"
	disableChecksumsMarker = "disable-automatic-checksums"
	disableAutoFFPMarker   = "disable-automatic-ffp"
	filenameFormatFile     = "filename-format"
	maxFilenameFormatBytes = 4096
)

func FilenameFormat() string {
	path, err := preferencePath(filenameFormatFile)
	if err != nil {
		return filenameformat.Default
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return filenameformat.Default
	}
	f, err := os.Open(path)
	if err != nil {
		return filenameformat.Default
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFilenameFormatBytes+1))
	format := string(raw)
	if err != nil || format == "" || validateFilenameFormat(format) != nil {
		return filenameformat.Default
	}
	return format
}

func SetFilenameFormat(format string) error {
	if format == "" {
		format = filenameformat.Default
	}
	if err := validateFilenameFormat(format); err != nil {
		return err
	}
	path, err := preferencePath(filenameFormatFile)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".filename-format-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(format)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func validateFilenameFormat(format string) error {
	if len(format) > maxFilenameFormatBytes || !utf8.ValidString(format) || strings.ContainsRune(format, 0) {
		return errors.New("filename format must be valid text up to 4096 bytes")
	}
	return filenameformat.Validate(format)
}

func RenameFiles() (bool, error)        { return defaultOnPreference(keepFilenamesMarker) }
func SetRenameFiles(enabled bool) error { return setDefaultOnPreference(keepFilenamesMarker, enabled) }

func AutomaticChecksums() (bool, error) { return defaultOnPreference(disableChecksumsMarker) }
func SetAutomaticChecksums(enabled bool) error {
	return setDefaultOnPreference(disableChecksumsMarker, enabled)
}

func AutoFFP() (bool, error) { return defaultOnPreference(disableAutoFFPMarker) }
func SetAutoFFP(enabled bool) error {
	return setDefaultOnPreference(disableAutoFFPMarker, enabled)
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
