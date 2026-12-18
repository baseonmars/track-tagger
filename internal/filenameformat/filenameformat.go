package filenameformat

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"track-tagger/internal/catalog"
)

const Default = "%n %t.%e"

func Validate(format string) error {
	_, err := parse(format)
	return err
}

// Example previews the format with an illustrative single-disc track.
func Example(format string) (string, error) {
	if format == "" {
		format = Default
	}
	if err := Validate(format); err != nil {
		return "", err
	}
	name := ""
	if UsesShowNumber(format) {
		name = RenderShowTrack(format, "early", 0, 1, "Morning Dew", "Cornell", "1977-05-08")
	} else {
		name = RenderTrack(format, "example.flac", 1, 1, "Morning Dew", "Cornell", "1977-05-08", false)
	}
	if name == "" {
		return "", errors.New("the example does not produce a usable filename")
	}
	return name, nil
}

// RenderTrack returns a custom FLAC basename that discovery can match to its
// intended disc and track in the destination directory.
func RenderTrack(format, path string, disc, track int, title, album, date string, includeDisc bool) string {
	if format == "" {
		format = Default
	}
	parsed, err := parse(format)
	if err != nil {
		return ""
	}
	number := fmt.Sprintf("%02d", track)
	prefix := "d"
	if parsed.number == 's' {
		prefix = "s"
	}
	discNumber := fmt.Sprintf("%s%dt%s", prefix, disc, number)
	if parsed.number == 'D' || parsed.number == 's' || includeDisc || disc != catalog.FilenameDirectoryDisc(path) {
		number = discNumber
	} else if !strings.HasPrefix(format, "%n") && parsed.number != 'S' {
		number = "t" + number
	}
	render := func(number string) string {
		name := renderFilename(format, number, title, album, date, "flac", parsed.date)
		if name == "" || strings.HasPrefix(strings.ToLower(name), catalog.ReservedFilePrefix) ||
			!catalog.MatchesFileNumber(filepath.Join(filepath.Dir(path), name), disc, track) {
			return ""
		}
		return name
	}
	name := render(number)
	if name == "" && number != discNumber {
		return render(discNumber)
	}
	return name
}

// RenderShowTrack keeps the show and set identifiers at the start of the
// filename so a later scan can rediscover the mapping from the notes.
func RenderShowTrack(format, show string, set, track int, title, album, date string) string {
	parsed, err := parse(format)
	if err != nil || parsed.number != 'S' {
		return ""
	}
	var prefix string
	switch show {
	case "early":
		prefix = "Early Show"
	case "late":
		prefix = "Late Show"
	default:
		return ""
	}
	if set > 0 {
		prefix += fmt.Sprintf(" Set %d", set)
	}
	number := fmt.Sprintf("%s %02d", prefix, track)
	name := renderFilename(format, number, title, album, date, "flac", parsed.date)
	if !catalog.MatchesShowFileNumber(name, show, set, track) {
		return ""
	}
	return name
}

// UsesDate reports whether a valid format includes a concert date.
func UsesDate(format string) bool {
	parsed, _ := parse(format)
	return parsed.date
}

// UsesExplicitNumber reports whether a valid format requests a disc or set identifier.
func UsesExplicitNumber(format string) bool {
	parsed, _ := parse(format)
	return parsed.number == 'D' || parsed.number == 's'
}

// UsesShowNumber reports whether a valid format requests a show identifier.
func UsesShowNumber(format string) bool {
	parsed, _ := parse(format)
	return parsed.number == 'S'
}

type tokens struct {
	number byte
	date   bool
}

func parse(format string) (tokens, error) {
	if format == "" {
		format = Default
	}
	if strings.ContainsAny(format, "/\\") {
		return tokens{}, errors.New("filename format cannot contain directory separators")
	}
	var parsed tokens
	var hasExtension bool
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i == len(format) {
			return tokens{}, errors.New("use %% for a literal percent in the filename format")
		}
		switch format[i] {
		case 'n', 'D', 's', 'S':
			if parsed.number != 0 {
				return tokens{}, errors.New("filename format must contain exactly one of %n, %D, %s, or %S")
			}
			parsed.number = format[i]
		case 'd':
			parsed.date = true
		case 't', 'a', '%':
		case 'e':
			if i != len(format)-1 || i < 2 || format[i-2] != '.' {
				return tokens{}, errors.New("filename format must end with .%e")
			}
			hasExtension = true
		default:
			return tokens{}, fmt.Errorf("unknown filename format token %%%c", format[i])
		}
	}
	if parsed.number == 0 {
		return tokens{}, errors.New("filename format must contain exactly one of %n, %D, %s, or %S")
	}
	if !hasExtension {
		return tokens{}, errors.New("filename format must end with .%e")
	}
	if parsed.number == 'S' && format != "%S.%e" && !strings.HasPrefix(format, "%S ") {
		return tokens{}, errors.New("place %S first and add a space before the rest of the filename")
	}
	return parsed, nil
}

// Render substitutes metadata in a validated format and returns a portable
// filename. The supplied number may include a disc and track identifier.
func Render(format, number, title, album, date, extension string) string {
	if format == "" {
		format = Default
	}
	parsed, err := parse(format)
	if err != nil {
		return ""
	}
	return renderFilename(format, number, title, album, date, extension, parsed.date)
}

func renderFilename(format, number, title, album, date, extension string, needsDate bool) string {
	if needsDate && strings.TrimSpace(date) == "" {
		return ""
	}
	var stem strings.Builder
	// Validation guarantees a final literal dot followed by the extension token.
	format = format[:len(format)-3]
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			stem.WriteByte(format[i])
			continue
		}
		i++
		switch format[i] {
		case 'n', 'D', 's', 'S':
			stem.WriteString(number)
		case 't':
			stem.WriteString(strings.TrimSpace(title))
		case 'a':
			stem.WriteString(strings.TrimSpace(album))
		case 'd':
			stem.WriteString(strings.TrimSpace(date))
		case '%':
			stem.WriteByte('%')
		}
	}
	name := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, stem.String())
	extension = "." + extension
	maxStem := 255 - len(extension)
	if maxStem <= 0 {
		return ""
	}
	if len(name) > maxStem {
		for !utf8.RuneStart(name[maxStem]) {
			maxStem--
		}
		name = name[:maxStem]
	}
	// Windows treats device names as reserved even with an extension.
	first, _, _ := strings.Cut(name, ".")
	switch strings.ToUpper(strings.TrimRight(first, " ")) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
		"COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³", "CONIN$", "CONOUT$":
		return ""
	}
	return name + extension
}
