package app

import (
	"context"
	"errors"

	"track-tagger/internal/catalog"
)

const defaultDiscLabelsSetting = "default_show_disc_numbers"
const defaultDiscLabelsReview = "review the proposed show or set labels, or clear the option and approve numeric disc tags"

func canDefaultDiscLabels(r catalog.Recording) bool {
	if r.PlaybackOnly || len(r.Tracks) == 0 {
		return false
	}
	for _, track := range r.Tracks {
		if track.ShowDiscLabel() == "" {
			return false
		}
	}
	return true
}

func (e *Engine) defaultDiscLabels() (bool, error) {
	if e.store == nil {
		return false, nil
	}
	return e.store.setting(defaultDiscLabelsSetting)
}

func (e *Engine) checkDiscLabelDefault(r catalog.Recording, saved bool, submitted *bool) error {
	if !saved && canDefaultDiscLabels(r) {
		enabled, err := e.defaultDiscLabels()
		if err != nil {
			return err
		}
		if (submitted == nil && !enabled) || (submitted != nil && *submitted == enabled) {
			return nil
		}
	} else if submitted == nil {
		return nil
	}
	return errors.New("the show or set label default changed, or this recording has a saved review. Refresh the recording before reviewing")
}

func (w WebBackend) DefaultDiscLabels(ctx context.Context) (bool, error) {
	w.E.mu.Lock()
	defer w.E.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := w.E.OpenStorage(); err != nil {
		return false, err
	}
	return w.E.defaultDiscLabels()
}

func (w WebBackend) SaveDefaultDiscLabels(ctx context.Context, enabled bool) error {
	e := w.E
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.OpenStorage(); err != nil {
		return err
	}
	unlock, err := e.store.acquire()
	if err != nil {
		return err
	}
	defer unlock()
	if err := e.store.saveSetting(defaultDiscLabelsSetting, enabled); err != nil {
		return err
	}
	e.invalidateLibrary()
	return nil
}
