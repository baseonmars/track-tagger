package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"track-tagger/internal/catalog"

	"track-tagger/internal/media"
)

func (w WebBackend) ReadArtwork(ctx context.Context, recording, fingerprint string, candidate int) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	e := w.E
	_, items := e.librarySnapshot()
	index := slices.IndexFunc(items, func(item Item) bool {
		return item.ID == recording && item.Fingerprint == fingerprint
	})
	if index < 0 || fingerprint == "" || candidate < 0 || candidate >= len(items[index].ArtworkCandidates) {
		return nil, "", os.ErrNotExist
	}
	item := items[index]
	path := item.ArtworkCandidates[candidate]
	evidence := slices.IndexFunc(item.Evidence, func(ev catalog.Evidence) bool { return ev.Path == path })
	if evidence < 0 {
		return nil, "", os.ErrNotExist
	}
	if err := safePath(e.Source, path); err != nil {
		return nil, "", err
	}
	if err := media.CheckLocal(path); err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(e.Source, path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(e.Source)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	file, err := root.Open(rel)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !stat.Mode().IsRegular() || stat.Size() != item.Evidence[evidence].Size {
		return nil, "", os.ErrNotExist
	}
	data, contentType, _, err := media.ReadArtwork(file)
	if err != nil {
		return nil, "", err
	}
	if hashBytes(data) != item.Evidence[evidence].SHA256 {
		return nil, "", os.ErrNotExist
	}
	return data, contentType, ctx.Err()
}
