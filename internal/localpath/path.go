package localpath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// Check rejects paths outside root, symlinks, and existing ancestors that are
// not directories. Callers may use it before creating files that do not exist yet.
func Check(root, p string) error {
	if !Inside(root, p) {
		return fmt.Errorf("path escapes root: %s", p)
	}
	return check(root, p, false)
}

func check(root, p string, ancestor bool) error {
	if p != root {
		parent := filepath.Dir(p)
		if parent == p {
			return fmt.Errorf("invalid root")
		}
		if err := check(root, parent, true); err != nil {
			return err
		}
	}
	st, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink refused: %s", p)
	}
	if ancestor && !st.IsDir() {
		return fmt.Errorf("path ancestor is not a directory: %s", p)
	}
	return nil
}

// FFPReference resolves a manifest filename. Managed FFPs may use leading
// parent components to reach another set within the recording.
func FFPReference(recording, manifest, reference string, managed bool) (string, bool) {
	name := strings.ReplaceAll(reference, "\\", "/")
	relative := filepath.FromSlash(name)
	path := filepath.Join(filepath.Dir(manifest), relative)
	local := filepath.IsLocal(relative) && !strings.Contains("/"+name+"/", "/../")
	if managed && !local {
		tail := name
		for strings.HasPrefix(tail, "../") {
			tail = strings.TrimPrefix(tail, "../")
		}
		local = tail != name && filepath.IsLocal(filepath.FromSlash(tail)) &&
			!strings.Contains("/"+tail+"/", "/../") && Inside(recording, path)
	}
	return path, local && !strings.ContainsAny(reference, ":\x00\r\n")
}
