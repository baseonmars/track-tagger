package app

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"track-tagger/internal/catalog"
)

const testShntoolHeader = "    length     expanded size    cdr  WAVE problems  fmt   ratio  filename"
const testShntoolTrack1 = "     0:20.47        3638588 B   ---   --   ---xx   flac  0.5659  "
const testShntoolTrack2 = "     0:38.053       7306284 B   cxx   --   ---xx   flac  0.4895  "
const testShntoolTotal = "     0:58.68       10944872 B                            0.5202  (2 files)"

func reportFixture(t *testing.T) (Item, []renameOutput, string) {
	t.Helper()
	root := t.TempDir()
	tracks := []catalog.Track{
		{Path: filepath.Join(root, "set 101.flac"), Disc: 1, Number: 1, Title: "First Song"},
		{Path: filepath.Join(root, "set 102.flac"), Disc: 1, Number: 2, Title: "Last Song"},
	}
	item := Item{Recording: catalog.Recording{Path: root, Tracks: tracks, RenameFiles: true}}
	dest := t.TempDir()
	outputs := []renameOutput{
		{Source: tracks[0].Path, Target: filepath.Join(dest, "01 First Song.flac"), Prior: filepath.Join(dest, "Introduction.flac")},
		{Source: tracks[1].Path, Target: filepath.Join(dest, "02 Last Song.flac")},
	}
	return item, outputs, filepath.Join(root, "shntool_len.txt")
}

func TestShntoolKeepsRowMeasurementsAndLineEndings(t *testing.T) {
	item, outputs, path := reportFixture(t)
	for _, ending := range []string{"\r\n", "\n", "\r"} {
		input := strings.Join([]string{"\uFEFF" + testShntoolHeader, testShntoolTrack2 + "tl1985-05-04s1t02.flac\t", testShntoolTrack1 + "./set 101.flac", testShntoolTotal}, ending)
		want := strings.NewReplacer("tl1985-05-04s1t02.flac", "02 Last Song.flac", "set 101.flac", "01 First Song.flac").Replace(input)
		for _, mapping := range [][]renameOutput{nil, outputs} {
			got, err := rewriteShntoolReport([]byte(input), path, item, mapping)
			if err != nil || string(got) != want {
				t.Fatalf("rendered %q, want %q: %v", got, want, err)
			}
			again, err := rewriteShntoolReport(got, path, item, mapping)
			if err != nil || !bytes.Equal(got, again) {
				t.Fatalf("second pass changed report: %q, %v", again, err)
			}
		}
	}
}

func TestShntoolPreservesNotesAndChecksEmbeddedFingerprints(t *testing.T) {
	item, outputs, path := reportFixture(t)
	notes := filepath.Join(item.Path, "show.txt")
	ffpPath := filepath.Join(item.Path, "show.ffp")
	first := "01 First Song.flac:" + strings.Repeat("a", 32)
	last := "02 Last Song.flac:" + strings.Repeat("b", 32)
	ffp := []byte(last + "\n" + first + "\n")
	report := strings.Join([]string{testShntoolHeader, testShntoolTrack1 + "Introduction.flac", testShntoolTrack2 + "set 102.flac", testShntoolTotal}, "\r\n")
	data := "Caf\xe9\r\nshntool tool output:\r\n\r\n" + report + "\r\n\r\nflac fingerprints:\r\n\r\n" + first + "\r\n" + last + "\r\n\r\nSee set 102.flac in original transfer.\r\n"
	wantReport := strings.NewReplacer("Introduction.flac", "01 First Song.flac", "set 102.flac", "02 Last Song.flac").Replace(report)
	got, err := syncEmbeddedReports([]byte(data), notes, item, outputs, []byte(wantReport), ffp, ffpPath, path)
	if err != nil || string(got) != strings.Replace(data, report, wantReport, 1) {
		t.Fatalf("embedded report: %q, %v", got, err)
	}
	for _, invalid := range []string{first, first + "\n" + first, first + "\n" + strings.ReplaceAll(last, "bb", "cc")} {
		if got, err := syncEmbeddedReports([]byte(data), notes, item, outputs, nil, []byte(invalid), ffpPath, path); err == nil || got != nil {
			t.Fatalf("accepted inconsistent fingerprint list %q", invalid)
		}
	}
}

func TestShntoolRejectsPartialOrAmbiguousReports(t *testing.T) {
	item, outputs, path := reportFixture(t)
	valid := strings.Join([]string{testShntoolHeader, testShntoolTrack1 + "set 101.flac", testShntoolTrack2 + "set 102.flac", testShntoolTotal}, "\n")
	for _, bad := range []string{
		strings.Replace(valid, "set 102.flac", "set 101.flac", 1),
		strings.Replace(valid, "set 102.flac", "../set 102.flac", 1),
		strings.Replace(valid, "set 102.flac", "unknown.flac", 1),
		strings.Replace(valid, "set 102.flac", "set 103.flac", 1),
		strings.Replace(valid, "2 files", "3 files", 1),
		testShntoolHeader + "\n" + testShntoolTrack1 + "set 101.flac",
		valid + "\n" + valid,
		valid + "\n" + testShntoolTrack1 + "set 103.flac",
	} {
		if got, err := rewriteShntoolReport([]byte(bad), path, item, outputs); err == nil || got != nil {
			t.Errorf("accepted bad report: %s", bad)
		}
	}
	for _, historical := range []string{"shntool output:\n  1:02.34 1234 t01.flac", "SHNTOOL OUTPUT:\nlength filename\n1:02.333 sample.wav"} {
		if got, err := rewriteShntoolReport([]byte(historical), path, item, outputs); err != nil || got != nil {
			t.Errorf("edited historical text: %q %v", got, err)
		}
	}
	outputs[1].Prior = outputs[0].Prior
	if _, err := matchReportTrack(item, outputs, path, "Introduction.flac"); err == nil {
		t.Error("accepted ambiguous prior filename")
	}
}

func TestEmbeddedShntoolUsesStandaloneMeasurementsByTrack(t *testing.T) {
	item, outputs, _ := reportFixture(t)
	disc := filepath.Join(item.Path, "Disc 1")
	for i := range item.Tracks {
		item.Tracks[i].Path = filepath.Join(disc, filepath.Base(item.Tracks[i].Path))
		outputs[i].Source = item.Tracks[i].Path
	}
	reportPath := filepath.Join(disc, "shntool_len.txt")
	notesPath := filepath.Join(item.Path, "notes.txt")
	standalone := strings.Join([]string{
		testShntoolHeader,
		testShntoolTrack1 + "01 First Song.flac",
		testShntoolTrack2 + "02 Last Song.flac",
		testShntoolTotal,
	}, "\n")
	header := "Caf\xe9\r\nshntool tool output:\r\n\r\n" + testShntoolHeader + "\r\n"
	tail := "\r\n\r\nKeep this prose about set 102.flac exactly as written."
	old := header + testShntoolTrack1 + `Disc 1\tl1985-05-04s1t02.flac` + "\r\n" +
		testShntoolTrack2 + "Disc 1/set 101.flac\r\n" + strings.Replace(testShntoolTotal, "0:58.68", "1:12.53", 1) + tail
	want := header + testShntoolTrack2 + `Disc 1\02 Last Song.flac` + "\r\n" +
		testShntoolTrack1 + "Disc 1/01 First Song.flac\r\n" + testShntoolTotal + tail
	got, err := syncEmbeddedReports([]byte(old), notesPath, item, outputs, []byte(standalone), nil, "", reportPath)
	if err != nil || string(got) != want {
		t.Fatalf("synced notes = %q, want %q: %v", got, want, err)
	}
	if got, err := syncEmbeddedReports([]byte(old), notesPath, item, outputs, []byte(strings.TrimSuffix(standalone, testShntoolTotal)), nil, "", reportPath); err == nil || got != nil {
		t.Fatal("kept a stale total without a matching standalone total")
	}
}
