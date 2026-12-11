package launcher

import "track-tagger/internal/filenameformat"

func filenameFormatExample(format string) string {
	name, err := filenameformat.Example(format)
	if err != nil {
		return "Check the filename format: " + err.Error()
	}
	return "Sample filename: " + name
}

const filenameNumberingHelp = "%n uses automatic numbering, such as 01 or d2t01."
