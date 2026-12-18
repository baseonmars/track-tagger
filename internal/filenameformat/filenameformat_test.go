package filenameformat

import (
	"strings"
	"testing"
)

func TestExample(t *testing.T) {
	formats := map[string]string{
		"":                           "01 Morning Dew.flac",
		Default:                      "01 Morning Dew.flac",
		"%D %t.%e":                   "d1t01 Morning Dew.flac",
		"%s %t.%e":                   "s1t01 Morning Dew.flac",
		"%S %t.%e":                   "Early Show 01 Morning Dew.flac",
		"%d - %a - %n %t (100%%).%e": "1977-05-08 - Cornell - t01 Morning Dew (100%).flac",
	}
	for format, want := range formats {
		got, err := Example(format)
		if err != nil || got != want {
			t.Errorf("Example(%q) = %q, %v; want %q", format, got, err, want)
		}
	}
	for _, format := range []string{"%n %x.%e", "CON.%n %t.%e"} {
		if got, err := Example(format); err == nil || got != "" {
			t.Errorf("Example(%q) = %q, %v; want an error", format, got, err)
		}
	}
}

func TestShowNumberToken(t *testing.T) {
	const format = "%S %t.%e"
	if got := RenderShowTrack(format, "late", 2, 3, "Song with d9t99", "", ""); got != "Late Show Set 2 03 Song with d9t99.flac" {
		t.Fatalf("show filename = %q", got)
	}
	if got := RenderTrack(format, "d2t03.flac", 2, 3, "Song", "", "", true); got != "d2t03 Song.flac" {
		t.Fatalf("ordinary filename = %q", got)
	}
	for _, invalid := range []string{"%d %S %t.%e", "%S-%t.%e", "%S %n %t.%e"} {
		if err := Validate(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestFilenameFormat(t *testing.T) {
	for _, invalid := range []string{"%t.%e", "%n %n.%e", "%D %n.%e", "%s %D.%e", "%%s %t.%e", "%n %t.flac", "%n %e", "%n.%%e", "%n.%e.more", "%n %x.%e", "%n%", "../%n.%e", `folder\%n.%e`} {
		if Validate(invalid) == nil {
			t.Errorf("accepted invalid format %q", invalid)
		}
	}
	format := "%d - %n - %a - %t (100%%).%e"
	if err := Validate(format); err != nil {
		t.Fatal(err)
	}
	if got := Render(format, "d2t01", " A/B: C? ", " Déjà Vu ", "1970-01", "flac"); got != "1970-01 - d2t01 - Déjà Vu - A_B_ C_ (100%).flac" {
		t.Fatalf("rendered %q", got)
	}
	if got := Render(format, "01", "Song", "Album", "", "flac"); got != "" {
		t.Fatalf("missing date rendered as %q", got)
	}
	if got := Render("%%d %n %t.%e", "01", "Song", "", "", "flac"); got != "%d 01 Song.flac" {
		t.Fatalf("escaped date rendered as %q", got)
	}
	if got := Render(Default, "01", strings.Repeat("é", 130), "", "", "flac"); got != "01 "+strings.Repeat("é", 123)+".flac" {
		t.Fatalf("unexpected truncation: %q (%d bytes)", got, len(got))
	}
	if got := Render("CON.%n %t.%e", "01", "Song", "", "", "flac"); got != "" {
		t.Fatalf("reserved device name rendered as %q", got)
	}
}

func TestExampleRequiresRediscoverableTrackNumber(t *testing.T) {
	for _, format := range []string{"%a%n %t.%e", ".track-tagger-%n %t.%e"} {
		if name, err := Example(format); err == nil || name != "" {
			t.Errorf("Example(%q) = %q, %v, want an error", format, name, err)
		}
	}
	for format, want := range map[string]string{
		"":              "01 Morning Dew.flac",
		"%a - %n %t.%e": "Cornell - t01 Morning Dew.flac",
		"%n %t t02.%e":  "d1t01 Morning Dew t02.flac",
		"%d%n %t.%e":    "1977-05-08t01 Morning Dew.flac",
	} {
		if name, err := Example(format); err != nil || name != want {
			t.Errorf("Example(%q) = %q, %v, want %q", format, name, err, want)
		}
	}
}
