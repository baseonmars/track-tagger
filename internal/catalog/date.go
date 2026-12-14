package catalog

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var concertDate = regexp.MustCompile(`^[0-9]{4}(?:-[0-9]{2}(?:-[0-9]{2})?)?$`)
var reviewedPlaceholder = regexp.MustCompile(`(?i)^(?:[0-9]{3}x-xx|[0-9]{4}-(?:xx|0[1-9]|1[0-2]))-xx$`)
var unknownDayDate = regexp.MustCompile(`(?i)\b(\d{1,2})[/-]xx[/-](\d{4})\b`)
var abbreviatedMonthPeriod = regexp.MustCompile(`(?i)\b(` + shortMonth + `)\.`)
var tapeDateLabel = regexp.MustCompile(`(?i)(?:^|[.!?]\s+)\s*(the (?:first|second|third|fourth) (?:tape|cassette)(?:\s*\(?tracks?\s+\d+(?:\s*[-–]\s*\d+)?\)?)?(?:,\s*however,)?\s+(?:is|was)\s+(?:clearly\s+)?(?:marked|labeled|labelled)\s+)(\d{1,2}/\d{1,2}/(?:\d{4}|\d{2}))\b`)
var basenameISODate = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

type noteDateCandidate struct {
	text      string
	options   []string
	tapeLabel bool
	shortYear bool
}

// Keep alternatives until every notes file has been read. Filename evidence
// can select an interpretation, but never supplies a concert date by itself.
type noteDateCandidates []noteDateCandidate

func (c *noteDateCandidates) collect(line string) {
	add := func(text string, options ...string) {
		candidate := noteDateCandidate{text: text}
		for _, date := range options {
			if ValidateDate(date) == nil && (len(candidate.options) == 0 || candidate.options[0] != date) {
				candidate.options = append(candidate.options, date)
			}
		}
		*c = append(*c, candidate)
	}
	for _, m := range isoDate.FindAllStringSubmatch(line, -1) {
		y, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		add(m[0], fmt.Sprintf("%04d-%02d-%02d", y, month, day))
	}
	for _, m := range numericDate.FindAllStringSubmatch(line, -1) {
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		add(m[0], fmt.Sprintf("%04d-%02d-%02d", y, a, b), fmt.Sprintf("%04d-%02d-%02d", y, b, a))
	}
	for _, m := range unknownDayDate.FindAllStringSubmatch(line, -1) {
		month, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		add(m[0], fmt.Sprintf("%04d-%02d", y, month))
	}
	for _, text := range namedDate.FindAllString(line, -1) {
		v := abbreviatedMonthPeriod.ReplaceAllString(text, "$1")
		v = ordinalDay.ReplaceAllString(v, "${1}${2}")
		date := ""
		for _, layout := range []string{"2 January 2006", "2 Jan 2006", "January 2, 2006", "Jan 2, 2006", "January 2 2006", "Jan 2 2006"} {
			if t, err := time.Parse(layout, v); err == nil {
				date = t.Format("2006-01-02")
				break
			}
		}
		add(text, date)
	}
}

// Tape labels can contradict a concert header, but do not establish when
// the show took place. A two-digit year compares only to the header's suffix.
// Return the remaining text for ordinary concert-date collection.
func (c *noteDateCandidates) collectTapeLabels(line string) string {
	var rest strings.Builder
	last := 0
	for _, m := range tapeDateLabel.FindAllStringSubmatchIndex(line, -1) {
		rest.WriteString(line[last:m[2]])
		rest.WriteByte(' ')
		last = m[5]
		value := line[m[4]:m[5]]
		candidate := noteDateCandidate{text: line[m[2]:m[5]], tapeLabel: true}
		layouts := []string{"1/2/2006", "2/1/2006"}
		if len(value[strings.LastIndexByte(value, '/')+1:]) == 2 {
			candidate.shortYear = true
			layouts = []string{"1/2/06", "2/1/06"}
		}
		for _, layout := range layouts {
			if date, err := time.Parse(layout, value); err == nil {
				candidate.options = append(candidate.options, date.Format("2006-01-02"))
			}
		}
		if len(candidate.options) > 0 {
			*c = append(*c, candidate)
		}
	}
	if last == 0 {
		return line
	}
	rest.WriteString(line[last:])
	return rest.String()
}

func (candidate noteDateCandidate) matchesTapeDate(date string) bool {
	for _, option := range candidate.options {
		if candidate.shortYear {
			if strings.HasPrefix(option[2:], date[2:]) {
				return true
			}
		} else if strings.HasPrefix(option, date) {
			return true
		}
	}
	return false
}

// DatePolicy controls numeric concert dates left ambiguous by the recording evidence.
type DatePolicy uint8

const (
	AssumeUS DatePolicy = iota
	ReviewAmbiguous
)

func (policy DatePolicy) resolve(c noteDateCandidates, r *Recording, dates, filenames map[string]bool) bool {
	resolved := true
	for _, candidate := range c {
		if candidate.tapeLabel {
			continue
		}
		switch len(candidate.options) {
		case 0:
			reason(r, "invalid concert date: "+candidate.text)
			resolved = false
		case 1:
			dates[candidate.options[0]] = true
		default:
			match := ""
			matches := 0
			for _, date := range candidate.options {
				if filenames[date] {
					match = date
					matches++
				}
			}
			if matches == 1 {
				dates[match] = true
				if len(filenames) > 1 {
					reason(r, "conflicting filename evidence for concert date")
				}
				continue
			}
			// Use month-first when both calendar readings remain possible.
			dates[candidate.options[0]] = true
			if policy == ReviewAmbiguous || len(filenames) > 0 {
				reason(r, "ambiguous numeric concert date: "+candidate.text)
			}
			if len(filenames) > 0 {
				reason(r, "conflicting filename evidence for concert date")
			}
		}
	}
	for _, candidate := range c {
		if candidate.tapeLabel && len(dates) == 1 {
			for date := range dates {
				if !candidate.matchesTapeDate(date) {
					reason(r, "conflicting concert dates in tape labels: "+candidate.text)
				}
			}
		}
	}
	return resolved
}

func filenameDates(dir string, notes, audio []string) map[string]bool {
	dates := map[string]bool{}
	names := []string{filepath.Base(dir)}
	for _, paths := range [][]string{notes, audio} {
		for _, path := range paths {
			names = append(names, filepath.Base(path))
		}
	}
	for _, name := range names {
		for _, date := range basenameDates(name) {
			dates[date] = true
		}
	}
	return dates
}

func basenameDates(name string) []string {
	var dates []string
	for _, span := range basenameISODate.FindAllStringIndex(name, -1) {
		// Taper names often join the artist/date/track identifier without
		// punctuation. Only adjacent digits invalidate an ISO date token.
		prev := span[0] > 0 && name[span[0]-1] >= '0' && name[span[0]-1] <= '9'
		next := span[1] < len(name) && name[span[1]] >= '0' && name[span[1]] <= '9'
		if prev || next {
			continue
		}
		date := name[span[0]:span[1]]
		if ValidateDate(date) == nil {
			dates = append(dates, date)
		}
	}
	return dates
}

// FilenameContainsDate reports whether a path's basename supplies valid ISO date evidence.
func FilenameContainsDate(path, date string) bool {
	for _, candidate := range basenameDates(filepath.Base(path)) {
		if candidate == date {
			return true
		}
	}
	return false
}

// ValidateDate accepts a concert date without inventing missing months or days.
func ValidateDate(date string) error {
	if !concertDate.MatchString(date) || strings.HasPrefix(date, "0000") {
		return errors.New("date must be YYYY, YYYY-MM, or YYYY-MM-DD (year 0001–9999)")
	}
	layout := map[int]string{4: "2006", 7: "2006-01", 10: "2006-01-02"}[len(date)]
	if _, err := time.Parse(layout, date); err != nil {
		return errors.New("date must be a valid YYYY, YYYY-MM, or YYYY-MM-DD")
	}
	return nil
}

// IsPlaceholderDate identifies literal review dates with unknown components.
func IsPlaceholderDate(date string) bool {
	return reviewedPlaceholder.MatchString(date) && !strings.HasPrefix(date, "0000")
}

// ValidateReviewDate also accepts literal placeholders entered by a reviewer.
// Discovery still requires calendar dates for automatic date evidence.
func ValidateReviewDate(date string) error {
	if IsPlaceholderDate(date) {
		return nil
	}
	if err := ValidateDate(date); err != nil {
		return errors.New("enter a valid concert date as YYYY, YYYY-MM, YYYY-MM-DD, or a partial date like 198x-xx-xx, 1985-xx-xx or 1985-04-xx")
	}
	return nil
}
