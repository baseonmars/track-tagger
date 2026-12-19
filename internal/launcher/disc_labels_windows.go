package launcher

import "track-tagger/internal/app"

const (
	discLabelsHeading = 63 + iota
	discLabelNumeric
	discLabelShow
	discLabelSet
	discLabelAutomatic
	discLabelsHelp
)

const discLabelsTop = 386
const discLabelsHeight = 136

var discLabelOptions = [...]struct {
	id, x, y    int
	mode, label string
}{
	{discLabelNumeric, 22, discLabelsTop + 25, "disc", "Disc (numeric, e.g. 1)"},
	{discLabelShow, 375, discLabelsTop + 25, "show", "Early/Late Show (early show set 2)"},
	{discLabelSet, 22, discLabelsTop + 49, "set", "Set (set 1)"},
	{discLabelAutomatic, 375, discLabelsTop + 49, "auto", "Automatic (verified show or set)"},
}

var selectedDiscLabelMode string

func loadDiscLabelMode() {
	mode, err := app.LoadDiscLabelMode(directory)
	if err != nil {
		mode = ""
	}
	selectDiscLabelMode(mode)
}

func selectDiscLabelMode(mode string) {
	selectedDiscLabelMode = mode
	for _, option := range discLabelOptions {
		check(option.id, option.mode == mode)
	}
}

func changeDiscLabelMode(id int) {
	if call(user, "IsWindowEnabled", controls[id]) == 0 {
		selectDiscLabelMode(selectedDiscLabelMode)
		return
	}
	for _, option := range discLabelOptions {
		if option.id == id {
			if err := app.SaveDiscLabelMode(directory, option.mode); err != nil {
				selectDiscLabelMode(selectedDiscLabelMode)
				box("Could not save the disc label preference. " + err.Error())
				return
			}
			selectDiscLabelMode(option.mode)
			refreshDiscLabels()
			return
		}
	}
}

func refreshDiscLabels() {
	active := session != nil || busy || updates != nil && updates.installing
	for _, option := range discLabelOptions {
		call(user, "EnableWindow", controls[option.id], mapShow(!active))
	}
	message := "For new reviews. Approve verified show or set labels for each recording."
	if active {
		message = "Choose a style here while Track Tagger is stopped. During processing, use browser Settings."
	} else if selectedDiscLabelMode == "" {
		message = "Could not load the disc label preference. Select a style to save it again."
	}
	set(discLabelsHelp, message)
}
