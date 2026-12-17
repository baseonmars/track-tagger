package e2e

import (
	"bytes"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/app"
	"track-tagger/internal/media"
	"track-tagger/internal/preferences"
)

func TestUnattendedVerifiedChecksums(t *testing.T) {
	for _, mode := range []app.Mode{app.Write, app.Copy} {
		t.Run(string(mode), func(t *testing.T) {
			f := setup(t)
			source := filepath.Join(f.source, "show")
			audio := filepath.Join(source, "t01.flac")
			const pcm = "0123456789abcdef0123456789abcdef"
			fingerprint, err := hex.DecodeString(pcm)
			if err != nil {
				t.Fatal(err)
			}
			original := checksumTestRead(t, audio)
			copy(original[26:42], fingerprint)
			write(t, audio, original)

			const ffpFormat = "\ufeff; fingerprint\r\n\t./%s : " + pcm + "\t\r\n"
			const md5Format = "; whole-file checksums\r\n%x *./%s\r\n%x  notes.txt\r\n%x *checksums.ffp\r\n"
			const title = "Opening [intro] / Reprise#@"
			notesPath := filepath.Join(source, "notes.txt")
			notes := bytes.ReplaceAll(checksumTestRead(t, notesPath), []byte("Opening [intro]"), []byte(title))
			write(t, notesPath, notes)
			const report = "length expanded size cdr WAVE problems fmt ratio filename\n" +
				" 1:02.34 11016812 B --- -- ---xx flac 0.5123 t01.flac\n" +
				" 1:02.34 11016812 B --- -- ---xx flac 0.5123 t02.flac\n"
			write(t, filepath.Join(source, "shntool_len.txt"), []byte(report))
			notesHash := md5.Sum(notes)
			beforeFFP := []byte(fmt.Sprintf(ffpFormat, "t01.flac"))
			write(t, filepath.Join(source, "checksums.ffp"), beforeFFP)
			write(t, filepath.Join(source, "checksums.md5"), []byte(fmt.Sprintf(md5Format, md5.Sum(original), "t01.flac", notesHash, md5.Sum(beforeFFP))))
			before := snapshot(t, f.source)
			initial, err := media.Inspect(audio)
			if err != nil {
				t.Fatal(err)
			}

			saved := filepath.Join(t.TempDir(), "plan.json")
			out := run(t, true, "scan", f.source, "--json", "--plan", saved, "--state", f.state, "--settle", "0s")
			var plan app.Plan
			if err := json.Unmarshal(out, &plan); err != nil {
				t.Fatal(err)
			}
			if len(plan.Recordings) != 1 || plan.Recordings[0].Status != "ready" || plan.Recordings[0].Reviewed {
				t.Fatalf("verified checksums should be ready without review: %+v", plan.Recordings)
			}
			unchanged(t, f.source, before)

			root := f.source
			if mode == app.Copy {
				run(t, true, "scan", f.source, "--copy", f.dest, "--state", f.state, "--settle", "0s")
				root = f.dest
				unchanged(t, f.source, before)
			} else {
				if err := preferences.SetAutomaticChecksums(false); err != nil {
					t.Fatal(err)
				}
				run(t, false, "apply", saved, "--write", "--state", f.state, "--settle", "0s")
				unchanged(t, f.source, before)
				run(t, true, "apply", saved, "--write", "--state", f.state, "--settle", "0s", "--update-checksums=true")
			}
			show := filepath.Join(root, "show")
			const newName = "01 Opening [intro] and Reprise.flac"
			target := filepath.Join(show, newName)
			applied, err := media.Inspect(target)
			if err != nil || applied.AudioHash != initial.AudioHash || applied.Tags["TITLE"] != title || initial.FileHash == applied.FileHash {
				t.Fatalf("unexpected tagged output: %+v %v", applied, err)
			}
			missing(t, filepath.Join(show, "t01.flac"))
			wantReport := strings.NewReplacer("t01.flac", newName, "t02.flac", "02 Finale } Encore.flac").Replace(report)
			if got := string(checksumTestRead(t, filepath.Join(show, "shntool_len.txt"))); got != wantReport {
				t.Fatalf("shntool bytes = %q, want %q", got, wantReport)
			}
			if got := checksumTestRead(t, filepath.Join(show, "notes.txt")); !bytes.Equal(got, notes) {
				t.Fatalf("show notes changed: %q", got)
			}
			afterFFP := checksumTestRead(t, filepath.Join(show, "checksums.ffp"))
			if want := fmt.Sprintf(ffpFormat, newName); string(afterFFP) != want {
				t.Fatalf("FFP bytes = %q, want %q", afterFFP, want)
			}
			if got, want := string(checksumTestRead(t, filepath.Join(show, "checksums.md5"))), fmt.Sprintf(md5Format, md5.Sum(checksumTestRead(t, target)), newName, notesHash, md5.Sum(afterFFP)); got != want {
				t.Fatalf("MD5 bytes = %q, want %q", got, want)
			}
			history := jobs(t, f.state)
			if len(history) != 1 {
				t.Fatalf("expected a single job for audio and manifests: %+v", history)
			}
			run(t, true, "undo", history[0].ID, "--write", "--state", f.state)
			unchanged(t, f.source, before)
			if mode == app.Copy {
				missing(t, target)
				missing(t, filepath.Join(show, "checksums.ffp"))
				missing(t, filepath.Join(show, "checksums.md5"))
			}
		})
	}
}

func checksumTestRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestChecksumPreferenceAndCLIOverride(t *testing.T) {
	f := setup(t)
	show := filepath.Join(f.source, "show")
	original := checksumTestRead(t, filepath.Join(show, "t01.flac"))
	write(t, filepath.Join(show, "checksums.md5"), []byte(fmt.Sprintf("%x *t01.flac\n", md5.Sum(original))))
	if err := preferences.SetAutomaticChecksums(false); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, f.source)
	for _, tc := range []struct {
		flag, status string
	}{
		{status: "needs-review"},
		{flag: "--update-checksums=true", status: "ready"},
	} {
		args := []string{"scan", f.source, "--json", "--state", f.state, "--settle", "0s"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		var plan app.Plan
		if err := json.Unmarshal(run(t, true, args...), &plan); err != nil {
			t.Fatal(err)
		}
		if len(plan.Recordings) != 1 || plan.Recordings[0].Status != tc.status {
			t.Fatalf("flag %q: wanted %q, got %+v", tc.flag, tc.status, plan.Recordings)
		}
		unchanged(t, f.source, before)
	}
}

func TestUnattendedRepairOfStaleMD5RequiresDecodedFingerprint(t *testing.T) {
	// 64 synthetic mono PCM samples, signed 16-bit at 8 kHz, with values -32 through 31.
	const encoded = "ZkxhQwAAACIAQABAAAAqAAAqAfQA8AAAAEB5GwgwSdclzzoddH+JACiMhAAALAwAAABMYXZmNjMuMS4xMDIBAAAAFAAAAGVuY29kZXI9TGF2ZjYzLjEuMTAy//hkCAA/XkT/4P/h/+LmLHOtRjN8AP///JJJJJJJJJJJJJJJJJJJIOf1"
	const pcm = "791b083049d725cf3a1d747f8900288c"
	for _, tc := range []struct {
		name                      string
		ffp, corrupt, replacedPCM bool
		mode                      app.Mode
		status                    string
	}{
		{name: "verified write", ffp: true, mode: app.Write, status: "ready"},
		{name: "verified copy", ffp: true, mode: app.Copy, status: "ready"},
		{name: "corrupt frames", ffp: true, corrupt: true, mode: app.Write, status: "needs-review"},
		{name: "valid frame with different PCM", ffp: true, replacedPCM: true, mode: app.Write, status: "needs-review"},
		{name: "no independent FFP", mode: app.Write, status: "needs-review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			source := filepath.Join(f.source, "show")
			audio := filepath.Join(source, "t01.flac")
			original, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
			untaggedHash := md5.Sum(original)
			// Change whole-file metadata without changing the PCM fingerprint.
			tagged := filepath.Join(t.TempDir(), "tagged.flac")
			write(t, audio, original)
			if _, err := media.Stage(audio, tagged, map[string]string{"COMMENT": "test metadata"}, "", false); err != nil {
				t.Fatal(err)
			}
			changed := checksumTestRead(t, tagged)
			if tc.corrupt {
				// Alter an audio frame footer and leave the stored fingerprint untouched.
				changed[len(changed)-1] ^= 1
			}
			if tc.replacedPCM {
				// This valid frame contains samples -31 through 32. The original
				// STREAMINFO fingerprint and independent FFP still match each other.
				const alternateFrame = "//hkCAA/XkT/4f/i/+PmLHOtRjN8AP//+SSSSSSSSSSSSSSSSSSSSPN9"
				frame, err := base64.StdEncoding.DecodeString(alternateFrame)
				if err != nil {
					t.Fatal(err)
				}
				copy(changed[len(changed)-len(frame):], frame)
			}
			write(t, audio, changed)
			md5Path := filepath.Join(source, "checksums.md5")
			write(t, md5Path, []byte(fmt.Sprintf("%x *t01.flac\r\n", untaggedHash)))
			ffp := filepath.Join(source, "checksums.ffp")
			if tc.ffp {
				write(t, ffp, []byte("t01.flac:"+pcm+"\r\n"))
			}
			before := snapshot(t, f.source)
			args := []string{"--state", f.state, "--settle", "0s"}
			preview := append([]string{"scan", f.source, "--json"}, args...)
			var plan app.Plan
			if err := json.Unmarshal(run(t, true, preview...), &plan); err != nil {
				t.Fatal(err)
			}
			if len(plan.Recordings) != 1 || plan.Recordings[0].Status != tc.status || plan.Recordings[0].Reviewed {
				t.Fatalf("want %q, got %+v", tc.status, plan.Recordings)
			}
			unchanged(t, f.source, before)
			command := []string{"scan", f.source, "--write"}
			output := source
			if tc.mode == app.Copy {
				command = []string{"scan", f.source, "--copy", f.dest}
				output = filepath.Join(f.dest, "show")
			}
			run(t, true, append(command, args...)...)
			history := jobs(t, f.state)
			if tc.status != "ready" {
				unchanged(t, f.source, before)
				if len(history) != 0 {
					t.Fatalf("unexpected tagging job: %+v", history)
				}
				return
			}
			const name = "01 Opening [intro].flac"
			outputAudio := checksumTestRead(t, filepath.Join(output, name))
			if got, want := string(checksumTestRead(t, filepath.Join(output, "checksums.md5"))), fmt.Sprintf("%x *%s\r\n", md5.Sum(outputAudio), name); got != want {
				t.Fatalf("repaired MD5 = %q, want %q", got, want)
			}
			if got, want := string(checksumTestRead(t, filepath.Join(output, "checksums.ffp"))), name+":"+pcm+"\r\n"; got != want {
				t.Fatalf("updated FFP = %q, want %q", got, want)
			}
			if tc.mode == app.Copy {
				unchanged(t, f.source, before)
			}
			if len(history) != 1 {
				t.Fatalf("expected a single tagging job: %+v", history)
			}
			run(t, true, "undo", history[0].ID, "--write", "--state", f.state)
			unchanged(t, f.source, before)
		})
	}
}

func TestUnattendedMD5ForTagsOnly(t *testing.T) {
	for _, tc := range []struct {
		mode      app.Mode
		automatic bool
	}{
		{mode: app.Write, automatic: true},
		{mode: app.Copy, automatic: true},
		{mode: app.Write, automatic: false},
		{mode: app.Copy, automatic: false},
	} {
		t.Run(fmt.Sprintf("%s/automatic=%t", tc.mode, tc.automatic), func(t *testing.T) {
			f := setup(t)
			show := filepath.Join(f.source, "show")
			audio := filepath.Join(show, "t01.flac")
			beforeAudio := checksumTestRead(t, audio)
			beforeMD5 := fmt.Sprintf("%x *t01.flac\r\n", md5.Sum(beforeAudio))
			write(t, filepath.Join(show, "checksums.md5"), []byte(beforeMD5))
			before := snapshot(t, f.source)

			out := show
			flags := []string{"--write"}
			if tc.mode == app.Copy {
				flags = []string{"--copy", f.dest}
				out = filepath.Join(f.dest, "show")
			}
			args := []string{"scan", f.source, "--state", f.state, "--settle", "0s", "--rename-files=false"}
			if !tc.automatic {
				args = append(args, "--update-checksums=false")
			}
			run(t, true, append(args, flags...)...)
			target := filepath.Join(out, "t01.flac")
			afterAudio := checksumTestRead(t, target)
			if bytes.Equal(afterAudio, beforeAudio) {
				t.Fatal("tagging did not change the FLAC file")
			}
			want := beforeMD5
			if tc.automatic {
				want = fmt.Sprintf("%x *t01.flac\r\n", md5.Sum(afterAudio))
			}
			if got := string(checksumTestRead(t, filepath.Join(out, "checksums.md5"))); got != want {
				t.Fatalf("MD5 bytes = %q, want %q", got, want)
			}
			missing(t, filepath.Join(out, "01 Opening [intro].flac"))
			applied := snapshot(t, out)
			run(t, true, append(args, flags...)...)
			unchanged(t, out, applied)
			if tc.mode == app.Copy {
				unchanged(t, f.source, before)
			}
			history := jobs(t, f.state)
			if len(history) != 1 {
				t.Fatalf("expected a single tag and manifest job: %+v", history)
			}
			run(t, true, "undo", history[0].ID, "--write", "--state", f.state)
			unchanged(t, f.source, before)
			if tc.mode == app.Copy {
				if tc.automatic {
					missing(t, target)
					missing(t, filepath.Join(out, "checksums.md5"))
				} else {
					unchanged(t, f.dest, before)
				}
			}
		})
	}
}

func TestPreviewFingerprintPlanAppliesToNewCopy(t *testing.T) {
	f := setupWithChecksumOptOut(t)
	if err := preferences.SetAutoFFP(true); err != nil {
		t.Fatal(err)
	}
	show := filepath.Join(f.source, "show")
	if err := os.Remove(filepath.Join(show, "checksums.md5")); err != nil {
		t.Fatal(err)
	}
	tone := checksumTestRead(t, filepath.Join("..", "testdata", "tone.flac"))
	for _, name := range []string{"t01.flac", "t02.flac"} {
		write(t, filepath.Join(show, name), tone)
	}
	before := snapshot(t, f.source)
	plan := filepath.Join(t.TempDir(), "plan.json")
	run(t, true, "scan", f.source, "--dry-run", "--plan", plan, "--state", f.state, "--settle", "0s")
	unchanged(t, f.source, before)
	run(t, true, "apply", plan, "--copy", f.dest, "--state", f.state, "--settle", "0s")
	unchanged(t, f.source, before)
	fp := checksumTestRead(t, filepath.Join(f.dest, "show", "show.ffp"))
	const digest = ":4486c1ce3fcbea73ee2293a29fb9e716\n"
	if want := "01 Opening [intro].flac" + digest + "02 Finale } Encore.flac" + digest; string(fp) != want {
		t.Fatalf("generated Copy fingerprint = %q, want %q", fp, want)
	}
}
