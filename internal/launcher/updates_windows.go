package launcher

import (
	"context"
	"errors"
	"fmt"

	"track-tagger/internal/updater"
)

type nativeUpdateBackend struct{}

const updateInstallationLabel = 62

func (nativeUpdateBackend) Check(ctx context.Context, v string) (*updateRelease, error) {
	r, e := updater.Check(ctx, v)
	if errors.Is(e, updater.ErrDevelopmentBuild) {
		return nil, errDevelopmentUpdate
	}
	if e != nil {
		return nil, e
	}
	if r == nil {
		return nil, nil
	}
	return &updateRelease{Version: r.Version, PageURL: r.PageURL, data: r}, nil
}
func (nativeUpdateBackend) Download(ctx context.Context, r *updateRelease) (updateDownload, error) {
	d, e := updater.Download(ctx, r.data.(*updater.Release), nil)
	if e != nil {
		return nil, e
	}
	return d, nil
}
func (nativeUpdateBackend) Install(d updateDownload, resumeServer bool) error {
	return updater.Install(d.(*updater.Staged), resumeServer)
}
func (nativeUpdateBackend) Installed() (bool, error) { return updater.Installed() }

func initializeUpdates() {
	go func() { _ = updater.CleanupStale() }()
	updates = &updateController{backend: nativeUpdateBackend{}, dispatch: post, changed: refresh, version: appVersion, stop: func(done func(bool)) {
		if session == nil {
			done(false)
			return
		}
		s := session
		resumeServer := resumeAtSafeStop(s.Done(), busy)
		busy = true
		status = "Stopping"
		refresh()
		go func() { s.Stop(); post(func() { done(resumeServer) }) }()
	}, exit: func() { call(user, "DestroyWindow", win) }}
	updates.verifyInstallation()
	refreshUpdates()
}
func refreshUpdates() {
	if updates == nil {
		return
	}
	installation := updates.installationStatus()
	if !updates.installed {
		installation += " Quit Track Tagger and open it from the Start menu, or use Release notes for a manual update."
	}
	set(updateInstallationLabel, installation)
	set(43, updates.message)
	for _, id := range []int{41, 42, 44, 45} {
		enabled := !updates.busy
		if id == 44 {
			enabled = !updates.installing
		}
		if id == 45 {
			enabled = enabled && updates.release != nil && updates.installed && !busy
		}
		v := 0
		if enabled {
			v = 1
		}
		call(user, "EnableWindow", controls[id], v)
	}
}
func openReleaseNotes() {
	url := updater.ReleasesURL
	if updates != nil && updates.release != nil {
		url = updates.release.PageURL
	}
	if call(shell, "ShellExecuteW", win, "open", url, 0, 0, 1) <= 32 {
		set(43, "Could not open release notes: "+url)
	}
}
func confirmInstallUpdate() {
	if updates == nil || updates.busy || updates.release == nil || busy {
		return
	}
	updates.verifyInstallation()
	if !updates.installed {
		refreshUpdates()
		return
	}
	prompt := fmt.Sprintf("Download and install Track Tagger %s?\n\nTrack Tagger will finish active work and stop safely. Processing that is still running at the update stop will resume in the visible launcher with your saved settings. No browser tab will open; use Open browser to return to the review page. Stopped processing will stay stopped. Your preferences, history, and music will be preserved.", updates.release.Version)
	if call(user, "MessageBoxW", win, prompt, "Install Track Tagger update", 0x124) != 6 {
		return
	}
	if session == nil {
		readSettings()
	}
	if e := Save(directory, config); e != nil {
		set(43, "Cannot save preferences before update: "+e.Error())
		return
	}
	updates.BeginInstall()
	refresh()
}
