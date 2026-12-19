package app

import (
	"track-tagger/internal/catalog"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/preferences"
)

// Derive show and set IDs from discovered files, never from submitted track data.
// A manual numbering override can keep the original basename.
func (item *Item) setShowIdentity(base catalog.Recording) {
	item.CombinedShows = base.CombinedShows
	discovered := make(map[string]catalog.Track)
	for _, track := range base.Tracks {
		if track.Show != "" || track.ShowSet > 0 {
			discovered[track.Path] = track
		}
	}
	for i := range item.Tracks {
		track := &item.Tracks[i]
		track.Show, track.ShowSet = "", 0
		if match, ok := discovered[track.Path]; ok && match.Disc == track.Disc && match.Number == track.Number {
			track.Show, track.ShowSet = match.Show, match.ShowSet
		}
	}
}

// Missing formats in older reviews and plans select the original naming policy.
func effectiveFilenameFormat(format string) string {
	if format == "" {
		return filenameformat.Default
	}
	return format
}

func (e *Engine) FilenameFormat() string {
	if format, ok := e.filenameFormat.Load().(string); ok {
		return format
	}
	return filenameformat.Default
}

func (e *Engine) SetFilenameFormat(format string) error {
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	format = effectiveFilenameFormat(format)
	if err := preferences.SetFilenameFormat(format); err != nil {
		return err
	}
	if format != e.FilenameFormat() {
		e.filenameFormat.Store(format)
		e.invalidateLibrary()
	}
	return nil
}

func (w WebBackend) FilenameFormat() string {
	return w.E.FilenameFormat()
}

func (w WebBackend) SetFilenameFormat(format string) error {
	return w.E.SetFilenameFormat(format)
}
