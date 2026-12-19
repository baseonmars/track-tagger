package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"track-tagger/internal/catalog"
)

const discLabelModeSetting = "disc_label_mode"
const legacyDiscLabelsSetting = "default_show_disc_numbers"
const discLabelModeSQL = `COALESCE((SELECT value FROM settings WHERE name = ?), (SELECT value FROM settings WHERE name = ?), 0)`
const defaultDiscLabelsReview = "review the proposed show or set labels, or clear the option and approve numeric disc tags"
const incompatibleDiscLabelsReview = "the disc label preference is for a different recording type. Review the available labels or approve numeric disc tags"

// The first two values preserve the older numeric/automatic checkbox.
var discLabelModes = [...]string{"disc", "auto", "show", "set"}

func discLabelModeFromCode(code int) (string, error) {
	if code < 0 || code >= len(discLabelModes) {
		return "", fmt.Errorf("invalid stored disc label mode %d", code)
	}
	return discLabelModes[code], nil
}

func readDiscLabelMode(db *sql.DB) (string, error) {
	var code int
	err := db.QueryRow("SELECT "+discLabelModeSQL, discLabelModeSetting, legacyDiscLabelsSetting).Scan(&code)
	if err != nil {
		return "", err
	}
	return discLabelModeFromCode(code)
}

// LoadDiscLabelMode reads the preference from the state directory. A missing
// database uses numeric disc numbers and leaves the directory uncreated.
func LoadDiscLabelMode(state string) (string, error) {
	if strings.TrimSpace(state) == "" {
		return "", errors.New("state directory is required to load disc labels")
	}
	path, err := filepath.Abs(filepath.Join(state, "history.sqlite"))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "disc", nil
	} else if err != nil {
		return "", err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", err
	}
	defer db.Close()
	return readDiscLabelMode(db)
}

// SaveDiscLabelMode stores an explicit default without opening any recording.
func SaveDiscLabelMode(state, mode string) error {
	if strings.TrimSpace(state) == "" {
		return errors.New("state directory is required to save disc labels")
	}
	code, err := discLabelModeCode(mode)
	if err != nil {
		return err
	}
	s, err := OpenStore(state)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.saveDiscLabelMode(code)
}

func discLabelModeCode(mode string) (int, error) {
	for code, value := range discLabelModes {
		if mode == value {
			return code, nil
		}
	}
	return 0, fmt.Errorf("invalid disc label mode %q", mode)
}

func (s *Store) saveDiscLabelMode(code int) error {
	unlock, err := s.acquire()
	if err != nil {
		return err
	}
	defer unlock()
	_, err = s.db.Exec("INSERT INTO settings VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", discLabelModeSetting, code)
	return err
}

func verifiedDiscLabelMode(r catalog.Recording) string {
	if r.PlaybackOnly || len(r.Tracks) == 0 {
		return ""
	}
	for _, track := range r.Tracks {
		if track.ShowDiscLabel() == "" {
			return ""
		}
	}
	if r.CombinedShows {
		return "show"
	}
	return "set"
}

func suggestsDiscLabels(preference, verifiedMode string) bool {
	return verifiedMode != "" && (preference == "auto" || preference == verifiedMode)
}

func discLabelReviewReason(preference, verifiedMode string) string {
	if preference == "disc" || verifiedMode == "" {
		return ""
	}
	if suggestsDiscLabels(preference, verifiedMode) {
		return defaultDiscLabelsReview
	}
	return incompatibleDiscLabelsReview
}

func (e *Engine) defaultDiscLabelMode() (string, error) {
	if e.store == nil {
		return "disc", nil
	}
	return readDiscLabelMode(e.store.db)
}

func (e *Engine) checkDiscLabelDefault(r catalog.Recording, saved bool, submitted *string) error {
	if !saved && verifiedDiscLabelMode(r) != "" {
		current, err := e.defaultDiscLabelMode()
		if err != nil {
			return err
		}
		if (submitted == nil && current == "disc") || (submitted != nil && *submitted == current) {
			return nil
		}
	} else if submitted == nil {
		return nil
	}
	return errors.New("the disc label default changed, or this recording has a saved review. Refresh the recording before reviewing")
}

func (w WebBackend) DiscLabelMode(ctx context.Context) (string, error) {
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := w.E.OpenStorage(); err != nil {
		return "", err
	}
	return w.E.defaultDiscLabelMode()
}

func (w WebBackend) SaveDiscLabelMode(ctx context.Context, mode string) error {
	e := w.E
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	code, err := discLabelModeCode(mode)
	if err != nil {
		return err
	}
	if err := e.OpenStorage(); err != nil {
		return err
	}
	if err := e.store.saveDiscLabelMode(code); err != nil {
		return err
	}
	e.invalidateLibrary()
	return nil
}
