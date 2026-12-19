package launcher

import (
	"os"
	"path/filepath"
	"testing"

	"track-tagger/internal/app"
)

func TestPreferences(t *testing.T) {
	d := t.TempDir()
	s, e := Load(d)
	if e != nil || s.Mode != app.DryRun {
		t.Fatalf("defaults: %+v %v", s, e)
	}
	if s.QuitOnClose {
		t.Fatal("new installations should close to the tray")
	}
	if !s.USDates {
		t.Fatal("US date preference should default on")
	}
	if !s.AutoCheckUpdates {
		t.Fatal("startup checks should default on")
	}
	if s.KeepBrowserClosedOnStart {
		t.Fatal("new installations should open the browser when processing starts")
	}
	s.Source = `\\server\music`
	if !s.UsePolling() {
		t.Fatal("UNC should poll")
	}
	s.PollOverride = true
	if s.UsePolling() {
		t.Fatal("override ignored")
	}
	s.Mode = app.Copy
	if s.Validate() == nil {
		t.Fatal("missing copy destination accepted")
	}
	s.Destination = "copies"
	if e = Save(d, s); e != nil {
		t.Fatal(e)
	}
	s.QuitOnClose = true
	s.Mode = app.Write
	s.AutoCheckUpdates = false
	s.USDates = false
	s.KeepBrowserClosedOnStart = true
	if e = Save(d, s); e != nil {
		t.Fatal(e)
	}
	got, e := Load(d)
	if e != nil || got.Mode != app.Write || !got.QuitOnClose || !got.KeepBrowserClosedOnStart {
		t.Fatalf("roundtrip: %+v %v", got, e)
	}
	if got.USDates {
		t.Fatal("disabled US date preference was not saved")
	}
	if got.AutoCheckUpdates {
		t.Fatal("disabled startup checks were not saved")
	}
	if e := os.WriteFile(filepath.Join(d, "launcher.json"), []byte(`{"mode":"dry-run"}`), 0600); e != nil {
		t.Fatal(e)
	}
	got, e = Load(d)
	if e != nil || got.QuitOnClose || !got.AutoCheckUpdates || !got.USDates || got.KeepBrowserClosedOnStart {
		t.Fatalf("old settings should default startup checks on: %+v %v", got, e)
	}
}
