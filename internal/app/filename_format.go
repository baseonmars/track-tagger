package app

import (
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/preferences"
)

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
