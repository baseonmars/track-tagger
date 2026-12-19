package webui

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Format display paths portably; form submissions retain the original paths.
func displayBase(p string) string {
	return path.Base(strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/"))
}
func recordingTitle(r Recording) string {
	artist, album := r.Metadata["ARTIST"], r.Metadata["ALBUM"]
	if artist != "" && album != "" {
		return artist + " · " + album
	}
	if album != "" {
		return album
	}
	if artist != "" && r.Metadata["DATE"] != "" {
		return artist + " · " + r.Metadata["DATE"]
	}
	return displayBase(r.Path)
}

// googleSearchURL includes only bounded descriptive metadata. The recording
// path is reduced to its basename and used only when artist and album are both
// absent; no request is made unless the user follows the returned link.
func googleSearchURL(r Recording) string {
	artist := searchTerm(r.Metadata["ARTIST"])
	album := searchTerm(r.Metadata["ALBUM"])
	query := strings.TrimSpace(strings.Join([]string{artist, album}, " "))
	if query == "" {
		query = searchTerm(displayBase(r.Path))
	}
	query = truncateRunes(query, 240)
	if query == "" {
		return ""
	}
	return "https://www.google.com/search?q=" + url.QueryEscape(query)
}

func searchTerm(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return ' '
		}
		return r
	}, value)
	return strings.Join(strings.Fields(value), " ")
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func statusLabel(s string) string {
	switch s {
	case "needs-review":
		return "Needs review"
	case "ready":
		return "Ready"
	case "waiting":
		return "Waiting for files"
	case "recovery-pending":
		return "Recovery pending"
	case "loading", "validating":
		return "Checking files"
	case "completed":
		return "Completed"
	case "failed":
		return "Could not finish"
	case "playback-only":
		return "Playback only"
	}
	return s
}

func (r Recording) settling() bool {
	return r.Status == "waiting" && !r.SettlingUntil.IsZero()
}

// Keep the underlying waiting status so the review form never offers Apply
// during the quiet interval.
func (r Recording) StatusLabel() string {
	if r.settling() {
		if r.PreviewOnly {
			return "Review available"
		}
		return "Waiting to apply"
	}
	return statusLabel(r.Status)
}

func (r Recording) SettlingMessage() string {
	if !r.settling() {
		return ""
	}
	const review = "Files changed recently. You can review the tracks and save corrections now."
	if r.PreviewOnly {
		return review + " Only writing needs to wait for files to settle."
	}
	if time.Until(r.SettlingUntil) <= 0 {
		return review + " Refresh after the next file check to see whether you can apply."
	}
	// Round up for display so the indicated time never precedes the deadline.
	end := r.SettlingUntil.Add(time.Second - time.Nanosecond).Truncate(time.Second)
	return review + " If nothing changes, the quiet period ends at " + end.Format("15:04:05 MST on 2 Jan") + ". Refresh after the next file check before applying."
}

// A failed write can still have a valid preview and an editable review.
func (r Recording) ValidationFailed() bool {
	return r.Status == "failed" && r.Fingerprint == ""
}

// A normal settling recording still has a preview that can be reviewed.
func (r Recording) WaitingForScan() bool {
	return r.Status == "waiting" && r.Fingerprint == "" && r.PendingRecovery == ""
}

func recordingAction(r Recording) string {
	if r.Status == "recovery-pending" {
		return "View recovery details"
	}
	if r.WaitingForScan() {
		return "View details"
	}
	if r.ValidationFailed() {
		return "View error"
	}
	if r.PlaybackOnly {
		return "Listen to recording"
	}
	if r.settling() || r.Status == "needs-review" || r.Status == "failed" {
		return "Review recording"
	}
	return "View preview"
}

// Summarize known actionable categories, deduplicating overlapping diagnostics
// for the same file. Raw evidence remains available on the recording page.
func issueSummary(r Recording) []string {
	if r.Status == "recovery-pending" {
		return []string{"A previous file update needs recovery. Open the recording for details."}
	}
	if r.WaitingForScan() {
		return []string{"A file changed during the scan. Wait for copying or syncing to finish."}
	}
	if r.ValidationFailed() {
		return []string{"Open the recording to see why the check failed."}
	}
	if r.Status == "completed" {
		return nil
	}
	if r.PlaybackOnly {
		return []string{"Listening available. Tag editing currently supports FLAC recordings only."}
	}
	var out []string
	unmatched := map[string]bool{}
	others := map[string]bool{}
	unmatchedPrefixes := []string{"unmatched file without explicit track number: ", "unmatched audio file: "}
	for _, reason := range r.Reasons {
		found := false
		for _, prefix := range unmatchedPrefixes {
			if strings.HasPrefix(reason, prefix) {
				unmatched[strings.TrimPrefix(reason, prefix)] = true
				found = true
				break
			}
		}
		if found {
			continue
		}
		var label string
		switch {
		case strings.HasPrefix(reason, "file is not locally available: "), strings.HasPrefix(reason, "incomplete transfer or cloud placeholder: "), strings.HasPrefix(reason, "empty file: "):
			label = "Wait for copying or syncing to finish and make sure all files are available offline."
		case strings.HasPrefix(reason, "possible other performer in track "):
			identifier, _, _ := strings.Cut(strings.TrimPrefix(reason, "possible other performer in track "), ": ")
			disc, track, ok := strings.Cut(identifier, ":")
			if ok {
				label = "Track " + track + " (disc " + disc + "): check the performer; enter a track artist if different."
			} else {
				label = "Check the performer on track " + identifier + "; enter a track artist if different."
			}
		case strings.HasSuffix(reason, " unresolved filename reference"), strings.HasSuffix(reason, " unresolved filename references"):
			label = reason
		case strings.Contains(reason, "mixed performers"):
			label = "Check performers against the notes; enter a track artist where different."
		case reason == "artist is missing":
			label = "Add the artist name."
		case reason == "venue is missing":
			label = "Check the venue and album name."
		case strings.HasPrefix(reason, "ambiguous numeric concert date: "):
			if r.Metadata["DATE"] != "" {
				label = "The proposed concert date uses month/day order. Check the notes and correct the date if needed."
			} else {
				label = "The numeric concert date could use month/day or day/month order. Check the notes and enter the date."
			}
		case strings.HasPrefix(reason, "conflicting concert dates in tape labels: "):
			label = "A tape label gives a different date. Check whether all tracks belong to the proposed concert."
		case reason == "conflicting filename evidence for concert date":
			if r.Metadata["DATE"] != "" {
				label = "Filename dates disagree. Check the proposed concert date against the notes and audio filenames."
			} else {
				label = "Filename dates disagree. Check the notes and audio filenames, then enter the concert date."
			}
		case strings.HasPrefix(reason, "cannot rename files while checksum manifest ") && strings.HasSuffix(reason, " is present; approve a review to update verified FLAC fingerprints"):
			label = "Preview the checksum changes before approving file renames."
		case strings.HasPrefix(reason, "invalid concert date: "), reason == "conflicting concert dates or multi-date compilation", reason == "concert date is missing or ambiguous":
			label = "Confirm the concert date against the notes."
		case strings.Contains(reason, "existing") && strings.Contains(reason, "conflicts"):
			label = "Review conflicts with existing tags."
		case strings.Contains(reason, "artwork"):
			label = "Choose the artwork to use."
		case strings.HasPrefix(reason, "this completed recording has outdated report entries"):
			label = "This recording has outdated report entries. Preview the changes under Companion file changes and save a review to update them."
		case strings.HasPrefix(reason, "cannot update fingerprints in "):
			label = "Verify that the fingerprints and FLACs are from the same edition. Open Source details & diagnostics for the affected file and line."
		case strings.HasPrefix(reason, "cannot update reports in "), strings.HasPrefix(reason, "cannot update shntool"), strings.HasPrefix(reason, "cannot check shntool"):
			label = "Check the report filenames and track count against the recording. Open Source details & diagnostics for the affected file."
		case strings.Contains(reason, "track count mismatch"), strings.Contains(reason, "listed track has no audio file"):
			label = "Check the track list against the available audio files."
		case strings.Contains(reason, "duplicate"):
			label = "Resolve duplicate track numbers."
		case reason == "no local concert notes":
			label = "Add local concert notes or enter the details below."
		case reason == "choose which show-notes file to sign":
			label = "Choose which show-notes file to sign, or clear the signature checkbox."
		case strings.HasPrefix(reason, "the saved show-notes file is a technical report."):
			label = "The saved show-notes file is a technical report. Choose another file or clear the requested show-notes changes."
		case strings.Contains(reason, "stale"):
			label = "Files have changed; check your saved review again."
		default:
			label = "Check the source diagnostics before approving."
		}
		if !others[label] {
			out = append(out, label)
			others[label] = true
		}
	}
	if len(unmatched) > 0 {
		noun := "files need"
		if len(unmatched) == 1 {
			noun = "file needs"
		}
		out = append(out, fmt.Sprintf("%d audio %s a track title or number confirmed.", len(unmatched), noun))
	}
	if len(out) == 0 {
		switch r.Status {
		case "ready":
			out = append(out, "Tags are ready to preview.")
		case "waiting":
			if message := r.SettlingMessage(); message != "" {
				out = append(out, message)
			} else {
				out = append(out, "Check that all files are complete and available locally.")
			}
		case "failed":
			out = append(out, "Open the recording to check what went wrong.")
		}
	}
	return out
}

func performerReview(r Recording, t Track) bool {
	if r.Status == "completed" {
		return false
	}
	prefix := "possible other performer in track " + strconv.Itoa(t.Disc) + ":" + strconv.Itoa(t.Track) + ": "
	for _, reason := range r.Reasons {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
}

// Relative display paths must never fall back to an absolute source path.
func relativeDisplayPath(value string) string {
	value = strings.ReplaceAll(value, `\`, "/")
	if strings.HasPrefix(value, "/") || strings.Contains(value, ":") {
		return ""
	}
	for _, component := range strings.Split(value, "/") {
		if component == ".." {
			return ""
		}
	}
	return value
}
