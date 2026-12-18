package catalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type noteKind uint8

const (
	noteText noteKind = iota
	noteBlank
	noteSection
	noteTracklist
	noteTechnicalSection
	noteTechnicalRow
	noteEntry
	noteExplicitEntry
	noteEncore
	noteAmbiguousSection
	noteHeading
	noteShow
)

type noteLine struct {
	text         string
	line, indent int
	kind         noteKind
	disc, number int
	title        string
	isSet        bool
	show         string
	showSet      int
}

var notesSection = regexp.MustCompile(`(?i)^-*(disc|disk|cd|set)\s*(\d+|one|two|three|four|five|six|seven|eight|nine|ten|I|II|III|IV|V|VI|VII|VIII|IX|X)\s*(?:[:.-]|\(\d+:\d{2}\)|-\s*\d+:\d{2})?\s*-*$`)
var notesSectionStart = regexp.MustCompile(`(?i)^-*(?:disc|disk|cd|set)\b`)
var notesChecksum = regexp.MustCompile(`(?i)^(?:.+\.[a-z0-9]{1,8}:\s*(?:[a-f0-9]{32}|[a-f0-9]{40}|[a-f0-9]{64})|(?:[a-f0-9]{32}|[a-f0-9]{40}|[a-f0-9]{64})\s+\*?.+\.[a-z0-9]{1,8}|.+\.[a-z0-9]{1,8}\s+[a-f0-9]{8})$`)

var explicitCityRegion = regexp.MustCompile(`^.+,\s*[A-Z]{2}$`)

const noteDuration = `(?:[0-9]+:[0-5][0-9]|[0-9]+):[0-5][0-9](?:\.[0-9]+)?`

var noteDurationSuffix = regexp.MustCompile(`([ \t]+)(?:\[` + noteDuration + `\]|\(` + noteDuration + `\)|` + noteDuration + `)$`)
var locationUncertainty = regexp.MustCompile(`(?i)\b(?:probably|possibly|perhaps|unsure|uncertain)\b|\bmay(?:\s+be|\s+have\s+been)\b`)
var titleUncertainty = regexp.MustCompile(`(?i)[(\[][^)\]]*\b(?:unsure (?:on|of|about) (?:the )?title|uncertain (?:on|of|about) (?:the )?title|unknown title|title unknown|working title|provisional title)[^)\]]*[)\]]`)

var spacedDash = regexp.MustCompile(`\s+[-–—]\s+`)

var noteShowHeading = regexp.MustCompile(`(?i)^(early|late) show(?:[ \t]+\(partial\))?:?$`)
var showMissingMarker = regexp.MustCompile(`(?i)^\[missing\](?:[ \t]+title not known)?$`)

// Combined tracklists start with a show heading and name both shows.
// A show annotation inside an ordinary disc list keeps the existing grammar.
func classifyCombinedShowHeadings(lines []noteLine) {
	var firstShow bool
	var trackStructure bool
	shows := make(map[string]bool)
	for _, line := range lines {
		if match := noteShowHeading.FindStringSubmatch(line.text); match != nil {
			if !trackStructure {
				firstShow = true
			}
			trackStructure = true
			shows[strings.ToLower(match[1])] = true
			continue
		}
		switch line.kind {
		case noteSection, noteExplicitEntry, noteAmbiguousSection:
			trackStructure = true
		case noteEntry:
			trackStructure = trackStructure || !standaloneNoteDate(line.text)
		}
	}
	if !firstShow || len(shows) < 2 {
		return
	}
	for i := range lines {
		if match := noteShowHeading.FindStringSubmatch(lines[i].text); match != nil {
			lines[i].kind = noteShow
			lines[i].show = strings.ToLower(match[1])
		}
	}
}

func classifyNoteLine(raw string, number int) noteLine {
	line := noteLine{line: number}
	raw = strings.TrimPrefix(raw, "\ufeff")
	line.indent = len(raw) - len(strings.TrimLeft(raw, " \t"))
	line.text = strings.TrimSpace(raw)
	lower := strings.ToLower(line.text)
	switch {
	case line.text == "":
		line.kind = noteBlank
	case notesSection.MatchString(line.text):
		line.kind = noteSection
		match := notesSection.FindStringSubmatch(line.text)
		line.isSet = strings.EqualFold(match[1], "set")
		token := match[2]
		line.disc, _ = strconv.Atoi(token)
		if line.disc == 0 {
			line.disc = noteDiscToken(token)
		}
	case notesChecksum.MatchString(line.text):
		line.kind = noteTechnicalRow
	case notesSectionStart.MatchString(line.text):
		line.kind = noteAmbiguousSection
	case lower == "tracklist" || lower == "tracklist:" || lower == "track list:" || lower == "setlist:" || lower == "setlist":
		line.kind = noteTracklist
	case lower == "encore" || lower == "encore:":
		line.kind = noteEncore
	case technicalSection(lower):
		line.kind = noteTechnicalSection
	case technical(lower) || reportDuration.MatchString(line.text):
		line.kind = noteTechnicalRow
	case strings.HasPrefix(lower, "artist:") || strings.HasPrefix(lower, "performer:") || strings.HasPrefix(lower, "band:") || strings.HasPrefix(lower, "venue:") || strings.HasPrefix(lower, "city:") || strings.HasPrefix(lower, "date:") || strings.HasPrefix(lower, "concert date:"):
		line.kind = noteHeading
	default:
		if m := noteDT.FindStringSubmatch(line.text); m != nil {
			line.kind = noteExplicitEntry
			line.disc, _ = strconv.Atoi(m[1])
			line.number, _ = strconv.Atoi(m[2])
			line.title = m[3]
			return line
		}
		m := noteT.FindStringSubmatch(line.text)
		if m == nil {
			m = noteSpaceT.FindStringSubmatch(line.text)
		}
		if m != nil {
			line.kind = noteEntry
			line.number, _ = strconv.Atoi(m[1])
			line.title = m[2]
		} else if strings.HasSuffix(lower, ":") {
			line.kind = noteHeading
		}
	}
	return line
}

// noteDiscToken maps word and Roman-numeral disc labels such as "three" or
// "IV" to their ordinal. Zero means the label is not recognized.
func noteDiscToken(token string) int {
	for i, v := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"} {
		if strings.EqualFold(token, v) {
			return i + 1
		}
	}
	for i, v := range []string{"I", "II", "III", "IV", "V", "VI", "VII", "VIII", "IX", "X"} {
		if strings.EqualFold(token, v) {
			return i + 1
		}
	}
	return 0
}

func technicalSection(s string) bool {
	s = strings.TrimSpace(strings.TrimSuffix(s, ":"))
	if s != "" && labelledTransfer.FindString(s) == s {
		return true
	}
	for _, heading := range []string{"source", "transfer", "recording info", "transfer info", "transfer notes", "production notes", "mastering notes", "editing notes", "lineage", "recording lineage", "checksums", "checksum", "md5", "ffp", "sha1", "sha-1", "sha256", "sha-256", "sfv", "flac fingerprints", "shntool output", "shntool", "duration report", "durations", "track durations"} {
		if s == heading {
			return true
		}
	}
	return strings.HasPrefix(s, "length expanded size") || strings.HasPrefix(s, "length     expanded size")
}

// technicalNotesReport recognizes standalone checksum and duration reports.
func technicalNotesReport(text string) bool {
	hasReportRow := false
	for raw := range strings.SplitSeq(text, "\n") {
		line := classifyNoteLine(strings.Join(strings.Fields(raw), " "), 0)
		switch line.kind {
		case noteBlank, noteTechnicalSection:
		case noteTechnicalRow:
			hasReportRow = hasReportRow || reportDuration.MatchString(line.text) || notesChecksum.MatchString(line.text)
		default:
			return false
		}
	}
	return hasReportRow
}

func noteTitleWithoutDuration(title string, singleSpaceColumn bool) string {
	match := noteDurationSuffix.FindStringSubmatchIndex(title)
	if match == nil || match[0] == 0 {
		return title
	}
	separator := title[match[2]:match[3]]
	if separator == " " && title[match[3]] != '[' && title[match[3]] != '(' && !singleSpaceColumn {
		return title
	}
	return title[:match[0]]
}

func noteSegue(s string) bool {
	s = noteTitleWithoutDuration(s, true)
	return strings.HasSuffix(s, ">") || strings.HasSuffix(s, "→")
}

func parseNotes(r *Recording, s string, titles map[string]string, dates, artists map[string]bool) int {
	var candidates noteDateCandidates
	count := parseNotesCandidates(r, s, titles, &candidates, artists, nil)
	AssumeUS.resolve(candidates, r, dates, nil)
	return count
}

func parseNotesCandidates(r *Recording, s string, titles map[string]string, dates *noteDateCandidates, artists map[string]bool, numbering *[]noteLine) int {
	// Preserve line boundaries and indentation; header inference looks at
	// the first five nonempty lines of this same classified representation.
	lines := make([]noteLine, 0, strings.Count(s, "\n")+1)
	for number, raw := range strings.Split(s, "\n") {
		lines = append(lines, classifyNoteLine(raw, number+1))
	}
	classifyCombinedShowHeadings(lines)
	parseUnlabelledHeader(r, lines, artists)
	parseDashHeader(r, lines, artists)
	disc, count := 1, 0
	show, showSet, groupDisc := "", 0, 0
	newGroup := false
	header, blocked := true, false
	continuationReview, sectionReview := false, false
	generalNotes := false
	var pending *noteLine
	var parts []string
	recordNumbering := func(line noteLine) {
		if numbering != nil {
			*numbering = append(*numbering, line)
		}
	}
	flush := func() {
		if pending != nil {
			count++
			addTitle(r, titles, pending.disc, pending.number, strings.Join(parts, " "))
			pending = nil
			parts = nil
		}
	}
	for i := range lines {
		line := &lines[i]
		lower := strings.ToLower(line.text)
		if lower == "notes" || lower == "notes:" {
			generalNotes = true
		}
		dateText := line.text
		if (generalNotes || !blocked) && (line.kind == noteText || line.kind == noteHeading) {
			dateText = dates.collectTapeLabels(line.text)
		}
		// Date-only lines can resemble whitespace-numbered tracks. After the
		// opening header, require another track block so trailing production
		// dates cannot become concert metadata. Numbered song titles never qualify.
		if !blocked && standaloneNoteDate(line.text) {
			flush()
			if header || concertTracksFollow(lines[i+1:]) {
				dates.collect(dateText)
			}
			continue
		}
		switch line.kind {
		case noteBlank:
			flush()
			continue
		case noteShow:
			flush()
			recordNumbering(*line)
			show, showSet, newGroup = line.show, 0, true
			header, blocked = false, false
			continue
		case noteSection:
			flush()
			recordNumbering(*line)
			if show == "" {
				disc = line.disc
			} else {
				showSet, newGroup = line.disc, true
			}
			header = false
			blocked = false
			continue
		case noteTracklist:
			flush()
			header = false
			blocked = false
			continue
		case noteTechnicalSection:
			generalNotes = false
			flush()
			blocked = true
			continue
		case noteTechnicalRow:
			flush()
			continue
		case noteEncore:
			flush()
			continue
		case noteAmbiguousSection:
			flush()
			recordNumbering(*line)
			if !sectionReview {
				reason(r, fmt.Sprintf("ambiguous notes section at line %d: %s", line.line, line.text))
				sectionReview = true
			}
			continue
		case noteHeading:
			flush()
		case noteExplicitEntry:
			blocked = false
			disc = line.disc
		case noteEntry:
			if blocked {
				continue
			}
		}
		if line.kind == noteEntry || line.kind == noteExplicitEntry {
			flush()
			copy := *line
			if show != "" {
				if newGroup {
					groupDisc++
					newGroup = false
				}
				disc = groupDisc
				copy.show, copy.showSet, copy.disc = show, showSet, disc
				recordNumbering(copy)
			} else {
				recordNumbering(*line)
			}
			copy.disc = disc
			pending = &copy
			parts = []string{noteTitleWithoutDuration(line.title, false)}
			header = false
			continue
		}
		if show != "" && !blocked && showMissingMarker.MatchString(line.text) {
			flush()
			continue
		}
		if !blocked && pending != nil && line.indent > 0 {
			if line.indent > pending.indent && noteSegue(parts[len(parts)-1]) {
				parts = append(parts, noteTitleWithoutDuration(line.text, false))
				continue
			}
			if !continuationReview {
				reason(r, fmt.Sprintf("ambiguous title continuation at line %d: %s", line.line, line.text))
				continuationReview = true
			}
		}
		flush()
		if blocked {
			continue
		}
		for _, label := range []string{"artist:", "performer:", "band:"} {
			if strings.HasPrefix(lower, label) {
				a := strings.TrimSpace(line.text[len(label):])
				if a != "" {
					artists[a] = true
				}
			}
		}
		if strings.HasPrefix(lower, "venue:") {
			setLocation(r, "venue", &r.Venue, strings.TrimSpace(line.text[6:]))
		}
		if strings.HasPrefix(lower, "city:") {
			setLocation(r, "city", &r.City, strings.TrimSpace(line.text[5:]))
		}
		if header || strings.HasPrefix(lower, "date:") || strings.HasPrefix(lower, "concert date:") {
			dates.collect(dateText)
		}
	}
	flush()
	return count
}

// A common taper opening combines artist/date and venue/city on two lines.
// Require a complete date suffix and a city with a region to avoid treating
// punctuation inside an artist or venue name as a separator.
func parseDashHeader(r *Recording, lines []noteLine, artists map[string]bool) {
	var opening []noteLine
	for _, line := range lines {
		if line.text != "" {
			opening = append(opening, line)
			if len(opening) == 2 {
				break
			}
		}
	}
	if len(opening) != 2 || opening[0].kind != noteText || opening[1].kind != noteText || strings.ContainsAny(opening[0].text, ":@>") {
		return
	}
	artist, _, ok := artistDateSuffix(opening[0].text)
	if !ok {
		return
	}
	parts := spacedDash.FindAllStringIndex(opening[1].text, -1)
	if len(parts) != 1 {
		return
	}
	venue := strings.TrimSpace(opening[1].text[:parts[0][0]])
	city := strings.TrimSpace(opening[1].text[parts[0][1]:])
	if venue == "" || city == "" || !strings.Contains(city, ",") || strings.ContainsAny(venue+city, ":@>") {
		return
	}
	artists[artist] = true
	setLocation(r, "venue", &r.Venue, venue)
	setLocation(r, "city", &r.City, city)
}

func artistDateSuffix(text string) (string, string, bool) {
	for _, separator := range spacedDash.FindAllStringIndex(text, -1) {
		artist := strings.TrimSpace(text[:separator[0]])
		date := strings.TrimSpace(text[separator[1]:])
		if artist != "" && !containsNoteDate(artist) && standaloneNoteDate(date) {
			return artist, date, true
		}
	}
	return "", "", false
}

func firstLineArtist(s string) string {
	for i, raw := range strings.Split(s, "\n") {
		line := classifyNoteLine(raw, i+1)
		if line.kind == noteBlank {
			continue
		}
		if line.kind != noteText || strings.ContainsAny(line.text, ":@>") || standaloneNoteDate(line.text) {
			return ""
		}
		if artist, _, ok := artistDateSuffix(line.text); ok {
			return artist
		}
		if containsNoteDate(line.text) {
			return ""
		}
		return line.text
	}
	return ""
}

func containsNoteDate(text string) bool {
	for _, pattern := range []*regexp.Regexp{isoDate, numericDate, namedDate, unknownDayDate} {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

func standaloneNoteDate(text string) bool {
	text = weekdayPrefix.ReplaceAllString(text, "")
	for _, pattern := range []*regexp.Regexp{isoDate, numericDate, namedDate, unknownDayDate} {
		date := pattern.FindString(text)
		if date != "" && strings.HasPrefix(text, date) && (date == text || weekdaySuffix.MatchString(strings.TrimPrefix(text, date))) {
			return true
		}
	}
	return false
}

func concertTracksFollow(lines []noteLine) bool {
	for _, line := range lines {
		switch line.kind {
		case noteBlank:
			continue
		case noteSection, noteTracklist, noteEncore, noteShow:
			continue
		case noteEntry, noteExplicitEntry:
			return !standaloneNoteDate(line.text)
		default:
			// Decorative separators do not turn production prose into a header.
			if strings.Trim(line.text, "-=*_ ") == "" {
				continue
			}
			return false
		}
	}
	return false
}
