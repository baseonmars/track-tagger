package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const helperFlag = "--track-tagger-update-helper"
const resumeFlag = "--track-tagger-update-resume"

// ErrUnrecognizedInstallation identifies a mismatch with the Windows installer registration.
var ErrUnrecognizedInstallation = errors.New("unrecognized Windows installation")

// ResumeRequested accepts only the internal argument supplied after a successful
// in-app update. Normal launches remain stopped.
func ResumeRequested(args []string) bool { return len(args) == 1 && args[0] == resumeFlag }

type handoff struct {
	ParentPID     uint32
	InstallDir    string
	InstallerHash string
	HelperHash    string
	ReadyEvent    uint64
	ResumeServer  bool
}

func helperArguments(args []string) (uintptr, string, error) {
	if len(args) != 3 || args[0] != helperFlag {
		return 0, "", errors.New("invalid internal update helper arguments")
	}
	n, err := strconv.ParseUint(args[1], 10, strconv.IntSize)
	if err != nil || n == 0 || !filepath.IsAbs(args[2]) || filepath.Base(args[2]) != "handoff.json" {
		return 0, "", errors.New("invalid update parent handle or handoff path")
	}
	return uintptr(n), filepath.Clean(args[2]), nil
}

func validHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == strings.ToLower(s)
}

func readHandoff(path string) (handoff, error) {
	var h handoff
	if err := regularStageFile(path); err != nil {
		return h, err
	}
	f, err := os.Open(path)
	if err != nil {
		return h, err
	}
	defer f.Close()
	b, err := boundedRead(f, 16<<10)
	if err != nil {
		return h, err
	}
	if err = json.Unmarshal(b, &h); err != nil {
		return h, err
	}
	if h.ParentPID == 0 || h.ReadyEvent == 0 || !filepath.IsAbs(h.InstallDir) || !validHash(h.InstallerHash) || !validHash(h.HelperHash) {
		return h, errors.New("invalid update handoff metadata")
	}
	return h, nil
}

func regularStageFile(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() {
		return errors.New("update file is not a regular file")
	}
	parent, e := resolvePath(filepath.Dir(path))
	if e != nil {
		return e
	}
	resolved, e := resolvePath(path)
	if e != nil {
		return e
	}
	// System-managed ancestors may be aliases (macOS /var, Windows runner
	// temporary paths). Only the file itself must remain unredirected; stage
	// containment is checked independently against the canonical cache root.
	if !samePath(resolved, filepath.Join(parent, filepath.Base(path))) {
		return errors.New("update file contains a redirected path")
	}
	return nil
}

func fileHash(path string, max int64) (string, error) {
	if err := regularStageFile(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readerHash(f, max)
}

func readerHash(r io.Reader, max int64) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, max+1))
	if err != nil {
		return "", err
	}
	if n > max {
		return "", errors.New("update file exceeds size limit")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// safeStage requires an immediate random child of the private update root and
// rejects junctions/symlinks before reading or removing any handoff files.
func safeStage(dir, root string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	if !samePath(filepath.Dir(dir), root) || !strings.HasPrefix(filepath.Base(dir), "update-") {
		return errors.New("update staging directory is outside application cache")
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("update staging child is not an unredirected directory")
	}
	canonicalRoot, err := resolvePath(root)
	if err != nil {
		return err
	}
	resolved, err := resolvePath(dir)
	if err != nil {
		return err
	}
	// Resolve the trusted root's ancestor aliases on both sides. A redirect
	// introduced by the owned child itself must still fail containment.
	if !samePath(resolved, filepath.Join(canonicalRoot, filepath.Base(dir))) {
		return errors.New("update staging directory contains a redirected path")
	}
	return nil
}

// finishHandoff keeps the ordering testable without executing installers in tests.
// A failed wait must never run an installer or start a duplicate parent process.
func finishHandoff(wait, install func() error, restart func(bool) error, resumeServer bool) error {
	if err := wait(); err != nil {
		return fmt.Errorf("wait for Track Tagger to exit: %w", err)
	}
	installErr := install()
	restartErr := restart(installErr == nil && resumeServer)
	if installErr != nil {
		installErr = fmt.Errorf("installation failed: %w", installErr)
	}
	if restartErr != nil {
		restartErr = fmt.Errorf("reopen Track Tagger: %w", restartErr)
	}
	return errors.Join(installErr, restartErr)
}

// cleanupStages only reclaims completed helper stages. Active downloads have no
// completion marker, and an active helper keeps its exclusive guard unavailable.
func cleanupStages(root string, lock func(string) (io.Closer, error)) error {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if safeStage(dir, root) != nil {
			continue
		}
		h, e := readHandoff(filepath.Join(dir, "cleanup.json"))
		if e != nil {
			continue
		}
		files, e := os.ReadDir(dir)
		if e != nil {
			continue
		}
		valid := true
		for _, f := range files {
			switch f.Name() {
			case "cleanup.json", "update-helper.exe", "active.lock":
			default:
				valid = false
			}
			if regularStageFile(filepath.Join(dir, f.Name())) != nil {
				valid = false
			}
		}
		if !valid {
			continue
		}
		hash, e := fileHash(filepath.Join(dir, "update-helper.exe"), maxInstaller)
		if e != nil || hash != h.HelperHash {
			continue
		}
		guard, e := lock(dir)
		if e != nil {
			continue
		}
		// Remove known files individually. Never recursively delete a cache tree.
		e = os.Remove(filepath.Join(dir, "update-helper.exe"))
		if e == nil {
			e = os.Remove(filepath.Join(dir, "cleanup.json"))
		}
		_ = guard.Close()
		if e == nil {
			_ = os.Remove(filepath.Join(dir, "active.lock"))
			_ = os.Remove(dir)
		}
	}
	return nil
}
