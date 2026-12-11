package app

import (
	"fmt"
	"os"
	"path/filepath"

	"track-tagger/internal/localpath"
)

// canonical resolves existing ancestors as well as a not-yet-created leaf.
func canonical(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(p)
	if err == nil {
		return real, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", err
	}
	real, err = canonical(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(real, filepath.Base(p)), nil
}
func inside(root, path string) bool {
	return localpath.Inside(root, path)
}
func rejectOverlap(a, b string) error {
	if inside(a, b) || inside(b, a) || sameDirectoryOrAncestor(a, b) || sameDirectoryOrAncestor(b, a) {
		return fmt.Errorf("paths must not overlap: %s and %s", a, b)
	}
	return nil
}

// Compare existing directory identities, including on case-insensitive volumes
// where two different path strings can refer to the same directory.
func sameDirectoryOrAncestor(root, path string) bool {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for {
		if info, err := os.Stat(path); err == nil && os.SameFile(rootInfo, info) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}
func safePath(root, p string) error {
	return localpath.Check(root, p)
}
