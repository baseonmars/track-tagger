package launcher

import "track-tagger/internal/filenameformat"

func filenameFormatExample(format string) string {
	name, err := filenameformat.Example(format)
	if err != nil {
		return err.Error()
	}
	return "Example: " + name
}
