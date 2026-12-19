package catalog

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type showTrackID struct {
	show   string
	set    int
	number int
}

// ShowDiscLabel returns the textual disc number for a verified show or set track.
func (t Track) ShowDiscLabel() string {
	if t.Show == "" && t.ShowSet > 0 {
		return fmt.Sprintf("set %d", t.ShowSet)
	}
	if t.Show != "early" && t.Show != "late" {
		return ""
	}
	label := t.Show + " show"
	if t.ShowSet > 0 {
		label += fmt.Sprintf(" set %d", t.ShowSet)
	}
	return label
}

// verifiedSingleShowSets reuses the catalog's resolved track IDs. Only a
// complete listing of explicit sets and a one-to-one file match can supply labels.
func verifiedSingleShowSets(r Recording, listing noteTrackListing, titles map[string]string) []int {
	if listing.count != len(listing.titles) || len(titles) != len(r.Tracks) || len(titles) != listing.count {
		return nil
	}
	set, entries := 0, 0
	continuous := make(map[int]int)
	for _, line := range listing.numbering {
		switch line.kind {
		case noteSection:
			if !line.isSet || line.disc != set+1 || (set > 0 && entries == 0) {
				return nil
			}
			set, entries = line.disc, 0
		case noteEntry:
			if set == 0 || line.number < 1 {
				return nil
			}
			entries++
			if r.ContinuousSetNumbering {
				continuous[line.number] = set
			}
		default:
			return nil
		}
	}
	if set < 2 || entries == 0 {
		return nil
	}
	seen := make(map[[2]int]bool, len(r.Tracks))
	membership := make([]int, len(r.Tracks))
	for i, track := range r.Tracks {
		key := [2]int{track.Disc, track.Number}
		if seen[key] || track.Title == "" {
			return nil
		}
		seen[key] = true
		if r.ContinuousSetNumbering {
			membership[i] = continuous[track.Number]
		} else {
			_, _, explicit := fileNumberWithExplicitDisc(track.Path)
			parent := filepath.Dir(track.Path)
			if !explicit && (parent == r.Path || !discDir.MatchString(filepath.Base(parent))) {
				return nil
			}
			membership[i] = track.Disc
		}
		if membership[i] < 1 || membership[i] > set {
			return nil
		}
	}
	return membership
}

var showFilename = regexp.MustCompile(`(?i)^(early|late) show (?:set ([1-9][0-9]*) )?([0-9]{1,3})(?:[ \t].*|$)`)
var compactShowFilename = regexp.MustCompile(`(?i)^(?:[a-z]+(\d{4}-\d{2}-\d{2}))?(early|late)(?:t([0-9]{2,3})|s([1-9])([0-9]{2}))$`)

func showFileNumber(path string) (showTrackID, string) {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if m := compactShowFilename.FindStringSubmatch(stem); m != nil {
		date, show, track, set := m[1], strings.ToLower(m[2]), m[3], m[4]
		if set != "" {
			setNumber, _ := strconv.Atoi(set)
			number, _ := strconv.Atoi(m[5])
			return showTrackID{show: show, set: setNumber, number: number}, date
		}
		// Three-digit track IDs were already supported in dated filenames.
		if date != "" || len(track) == 2 {
			number, _ := strconv.Atoi(track)
			return showTrackID{show: show, number: number}, date
		}
	}
	return namedShowNumber(stem), ""
}

func namedShowNumber(stem string) showTrackID {
	m := showFilename.FindStringSubmatch(stem)
	if m == nil {
		return showTrackID{}
	}
	set, err := strconv.Atoi(m[2])
	if m[2] != "" && err != nil {
		return showTrackID{}
	}
	number, _ := strconv.Atoi(m[3])
	return showTrackID{show: strings.ToLower(m[1]), set: set, number: number}
}

// MatchesShowFileNumber verifies the leading show and track identifier in a
// generated basename without interpreting identifier-like words in its title.
func MatchesShowFileNumber(path, show string, set, number int) bool {
	base := filepath.Base(path)
	id := namedShowNumber(strings.TrimSuffix(base, filepath.Ext(base)))
	return show != "" && number > 0 && id == (showTrackID{show, set, number})
}

func (listing noteTrackListing) combinedShows() bool {
	return slices.ContainsFunc(listing.numbering, func(line noteLine) bool { return line.kind == noteShow })
}

// showSetCounts validates the grouping before matching any audio. Show
// track numbers stay local to their explicitly named show or set.
func showSetCounts(listing noteTrackListing) map[string]int {
	sets := make(map[string]int)
	var show string
	hasTracks := false
	for _, line := range listing.numbering {
		switch line.kind {
		case noteShow:
			if _, repeated := sets[line.show]; repeated || (show != "" && !hasTracks) {
				return nil
			}
			show, hasTracks = line.show, false
			sets[show] = 0
		case noteSection:
			if show == "" || !line.isSet || line.disc != sets[show]+1 || hasTracks != (line.disc > 1) {
				return nil
			}
			sets[show], hasTracks = line.disc, false
		case noteEntry:
			if show == "" || line.number < 1 {
				return nil
			}
			hasTracks = true
		default:
			return nil
		}
	}
	if !hasTracks {
		return nil
	}
	return sets
}

func reconcileCombinedShowTracks(r *Recording, files []string, listings []noteTrackListing) map[string]Track {
	if len(listings) != 1 {
		reason(r, "competing track listings in combined show notes")
		return nil
	}
	listing := listings[0]
	setCounts := showSetCounts(listing)
	if setCounts == nil {
		reason(r, "ambiguous show or set headings in combined show notes")
		return nil
	}

	listed := make(map[showTrackID]Track)
	for _, line := range listing.numbering {
		if line.kind != noteEntry {
			continue
		}
		set := line.showSet
		if setCounts[line.show] == 1 {
			set = 0
		}
		title := listing.titles[fmt.Sprintf("%d:%d", line.disc, line.number)]
		if showMissingMarker.MatchString(title) {
			reason(r, fmt.Sprintf("numbered track %d has a [MISSING] marker in the %s show", line.number, line.show))
			title = ""
		}
		id := showTrackID{line.show, set, line.number}
		listed[id] = Track{Disc: line.disc, Number: line.number, Show: line.show, ShowSet: set, Title: title}
	}
	seen := make(map[showTrackID]string)
	matched := make(map[string]Track)
	for _, path := range files {
		id, date := showFileNumber(path)
		if date != "" && date != r.Date {
			reason(r, "filename date needs to match the concert date in the combined show notes: "+filepath.Base(path))
			continue
		}
		if setCounts[id.show] == 1 && id.set == 1 {
			id.set = 0
		}
		track, ok := listed[id]
		switch {
		case !ok:
			reason(r, "unmatched audio file in combined shows: "+filepath.Base(path))
		case seen[id] != "":
			reason(r, "duplicate show track numbering: "+filepath.Base(seen[id])+" and "+filepath.Base(path))
			delete(matched, seen[id])
		case track.Title != "":
			matched[path] = track
			seen[id] = path
		}
	}
	for _, line := range listing.numbering {
		if line.kind != noteEntry {
			continue
		}
		set := line.showSet
		if setCounts[line.show] == 1 {
			set = 0
		}
		if seen[showTrackID{line.show, set, line.number}] == "" {
			group := line.show + " show"
			if set > 0 {
				group += fmt.Sprintf(" set %d", set)
			}
			reason(r, fmt.Sprintf("listed track has no matched audio file: %s track %d", group, line.number))
		}
	}
	return matched
}
