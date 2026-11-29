package app

import (
	"crypto/md5"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewManifestCannotGrowBeyondCompanionLimit(t *testing.T) {
	for _, extension := range []string{".ffp", ".md5"} {
		t.Run(extension, func(t *testing.T) {
			e, audio := engineFixture(t, Write)
			path := filepath.Join(e.Source, "checksums"+extension)
			input := filepath.Base(audio) + ":" + fixtureFFPChecksum + "\n"
			if extension == ".ffp" {
				writeFFPFixture(t, audio, input)
			} else {
				input = ""
				for _, file := range []string{audio, filepath.Join(e.Source, "notes.txt")} {
					data, err := os.ReadFile(file)
					if err != nil {
						t.Fatal(err)
					}
					input += fmt.Sprintf("%x *%s\n", md5.Sum(data), filepath.Base(file))
				}
			}
			input += "#" + strings.Repeat(" ", maxCompanionBytes-len(input)-1)
			if err := os.WriteFile(path, []byte(input), 0644); err != nil {
				t.Fatal(err)
			}
			item := fixturePlan(t, e).Recordings[0]
			item.RenameFiles = true
			item.CleanupMD5 = extension == ".md5"
			item.Reviewed = true
			preview, err := e.previewChecksumChanges(item)
			if err != nil || !strings.Contains(preview.Blocker, errManifestTooLarge.Error()) {
				t.Fatalf("preview must explain size limit: %+v, %v", preview, err)
			}
			if err := e.OpenStorage(); err != nil {
				t.Fatal(err)
			}
			before := checkedHash(t, audio)
			job, err := e.applyItem(item)
			if job != "" || !errors.Is(err, errManifestTooLarge) {
				t.Fatalf("apply must reject the oversized replacement: %q, %v", job, err)
			}
			checkNotesBytes(t, path, []byte(input))
			if checkedHash(t, audio) != before {
				t.Fatal("rejected apply modified audio file")
			}
			requireAbsent(t, filepath.Join(e.Source, item.ProposedFilename(item.Tracks[0])))
		})
	}
}
