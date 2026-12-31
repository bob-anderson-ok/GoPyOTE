package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// Preferences that remember what a .site file has no line for.
const (
	prefJSONReportDevice  = "jsonReport.timeDevice"
	prefJSONReportStation = "jsonReport.station"
)

// showJSONReportDialog lets the observer check and complete the report for IOTA Hub,
// then writes it to the results folder. onSave runs after it is written.
func showJSONReportDialog(w fyne.Window, prefs fyne.Preferences, fill *sodisPreFill, onSave func()) {
	if resultsFolder == "" {
		dialog.ShowError(fmt.Errorf("no results folder — open a CSV first"), w)
		return
	}

	form := prefillJSONReport(fill)
	if form.timeDevice == "" {
		form.timeDevice = prefs.String(prefJSONReportDevice)
	}
	form.station = prefs.String(prefJSONReportStation)
	prefilled := form
	form.restore(jsonReportForms[resultsFolder])

	entry := func(value *string, placeHolder string) *widget.Entry {
		e := widget.NewEntry()
		e.SetPlaceHolder(placeHolder)
		e.SetText(*value)
		e.OnChanged = func(s string) { *value = s }
		return e
	}
	multiLine := func(value *string) *widget.Entry {
		e := widget.NewMultiLineEntry()
		e.Wrapping = fyne.TextWrapWord
		e.SetMinRowsVisible(3)
		e.SetText(*value)
		e.OnChanged = func(s string) { *value = s }
		return e
	}
	choice := func(value *string, options []reportOption) *widget.Select {
		labels := make([]string, len(options))
		selected := ""
		for i, o := range options {
			labels[i] = o.label
			if o.value == *value {
				selected = o.label
			}
		}
		s := widget.NewSelect(labels, nil)
		s.PlaceHolder = "(choose one)"
		s.Selected = selected
		s.OnChanged = func(label string) {
			for _, o := range options {
				if o.label == label {
					*value = o.value
				}
			}
		}
		return s
	}
	item := func(label string, object fyne.CanvasObject) *widget.FormItem {
		return widget.NewFormItem(label, object)
	}
	section := func(title string, items ...*widget.FormItem) fyne.CanvasObject {
		heading := widget.NewLabelWithStyle(title, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
		return container.NewVBox(heading, widget.NewSeparator(), widget.NewForm(items...))
	}

	times := widget.NewLabel(jsonReportTimesText(fill))
	times.Wrapping = fyne.TextWrapWord
	timesBox := container.NewVBox(
		widget.NewLabelWithStyle("D and R", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		widget.NewSeparator(), times)
	if sessionAcqDelay == "" {
		noDelay := widget.NewCheck("No camera delay correction is needed for this camera", func(on bool) {
			form.noDelayNeeded = on
		})
		noDelay.Checked = form.noDelayNeeded
		timesBox.Add(noDelay)
	}

	resultSelect := choice(&form.result, reportResults)
	setResult := resultSelect.OnChanged
	showTimes := func() {
		if form.result == "Positive" {
			timesBox.Show()
		} else {
			timesBox.Hide()
		}
	}
	resultSelect.OnChanged = func(label string) {
		setResult(label)
		showTimes()
	}
	showTimes()

	more := widget.NewCheck("There were more observers than these", func(on bool) { form.moreObservers = on })
	more.Checked = form.moreObservers

	content := container.NewVBox(
		section("Event",
			item("Result", resultSelect),
			item("Event date (UTC)", entry(&form.date, "YYYY-MM-DD")),
			item("Predicted time at site (UTC)", entry(&form.predictedTime, "HH:MM:SS")),
			item("Asteroid number", entry(&form.asteroidNumber, "empty if unnumbered")),
			item("Asteroid name", entry(&form.asteroidName, "")),
			item("Star catalogue", entry(&form.starCatalogue, "UCAC4, TYC, HIP ...")),
			item("Star number", entry(&form.starNumber, "361-172758")),
		),
		timesBox,
		section("Observer",
			item("Observer", entry(&form.observer1, "")),
			item("Second observer", entry(&form.observer2, "optional")),
			item("", more),
			item("Email", entry(&form.email, "")),
			item("Station name", entry(&form.station, "optional")),
		),
		section("Site",
			item("Location", entry(&form.location, "nearest city, state or country")),
			item("Latitude", entry(&form.latitude, "decimal degrees, north positive")),
			item("Longitude", entry(&form.longitude, "decimal degrees, east positive")),
			item("Altitude (m)", entry(&form.altitude, "")),
			item("Datum", choice(&form.datum, reportDatums)),
		),
		section("Equipment and timing",
			item("Telescope", choice(&form.telescope, reportTelescopes)),
			item("Aperture (cm)", entry(&form.aperture, "")),
			item("Camera", entry(&form.camera, "")),
			item("Time source", choice(&form.timeSource, reportTimeSources)),
			item("Timing device", choice(&form.timeDevice, reportTimeDevices)),
		),
		section("Conditions",
			item("Stability", choice(&form.stability, reportStabilities)),
			item("Transparency", choice(&form.transparency, reportTransparencies)),
		),
		section("Comments",
			item("Archived with the observation", multiLine(&form.comments)),
			item("For the reviewer only", multiLine(&form.reviewerComments)),
		),
	)
	scroll := container.NewVScroll(container.New(layout.NewCustomPaddedLayout(0, 0, 0, 14), content)) // clear of the scroll bar

	var dlg dialog.Dialog
	save := func() (savePath string, ok bool) {
		report, problems := buildJSONReport(form, fill)
		if problems != nil {
			dialog.ShowInformation("The report is not complete", "- "+strings.Join(problems, "\n- "), w)
			return "", false
		}
		if report.OptionalData.LightCurve != nil {
			report.OptionalData.LightCurve.File = hubFileStem(report) + ".csv" // its name on the Hub
		}
		data, err := encodeJSONReport(report)
		if err != nil {
			dialog.ShowError(fmt.Errorf("error making the IOTA Hub report: %w", err), w)
			return "", false
		}
		savePath = filepath.Join(resultsFolder, hubFileStem(report)+".json")
		if err := os.WriteFile(savePath, data, 0644); err != nil {
			dialog.ShowError(fmt.Errorf("error writing the IOTA Hub report: %w", err), w)
			return "", false
		}
		jsonReportForms[resultsFolder] = savedJSONReport{prefilled, form}
		prefs.SetString(prefJSONReportDevice, form.timeDevice)
		prefs.SetString(prefJSONReportStation, strings.TrimSpace(form.station))
		logAction(fmt.Sprintf("IOTA Hub report saved: %s", savePath))
		onSave()
		return savePath, true
	}
	saveBtn := widget.NewButton("Save", func() {
		if savePath, ok := save(); ok {
			dlg.Hide()
			dialog.ShowInformation("IOTA Hub report saved", savePath, w)
		}
	})
	uploadBtn := widget.NewButton("Save and upload", func() {
		if savePath, ok := save(); ok {
			dlg.Hide()
			showHubUpload(w, prefs, resultsFolder, savePath, fill.lcData.SourceFilePath)
		}
	})
	uploadBtn.Importance = widget.HighImportance
	accountBtn := widget.NewButton("IOTA Hub account", func() { showHubConnectDialog(w, prefs, "", nil) })
	cancelBtn := widget.NewButton("Cancel", func() { dlg.Hide() })

	buttons := container.NewHBox(accountBtn, layout.NewSpacer(), cancelBtn, saveBtn, uploadBtn)
	dlg = dialog.NewCustomWithoutButtons("IOTA Hub report", container.NewBorder(nil, buttons, nil, nil, scroll), w)
	dlg.Resize(fyne.NewSize(800, 650))
	dlg.Show()
}

// jsonReportTimesText describes the D and R times the report will have, or what is
// still needed to get them.
func jsonReportTimesText(fill *sodisPreFill) string {
	if !hasTimestamps(fill.lcData) {
		return "The light curve has no times."
	}
	if fill.fitResult == nil || len(fill.fitResult.edgeTimes) != 2 {
		return "Run a fit that finds one D and one R first."
	}
	if p := cameraTimingProblem(); p != "" {
		return "Camera timing: " + p
	}
	delay := computeCameraDelay(nil, nil)
	var delaySecs float64
	if delay != nil {
		delaySecs = delay.delaySecs
	}
	first, second := 0, 1
	if fill.fitResult.edgeTimes[0] > fill.fitResult.edgeTimes[1] {
		first, second = 1, 0
	}
	line := func(name string, i int) string {
		s := fmt.Sprintf("%s  %s", name, formatSecondsForSODIS(fill.fitResult.edgeTimes[i]+fill.fitResult.bestShift-delaySecs+86400))
		if fill.mcResult != nil && len(fill.mcResult.edgeStds) == 2 {
			s += fmt.Sprintf("  ± %.3f s (1 sigma)", max(0.001, fill.mcResult.edgeStds[i]))
		}
		return s
	}
	text := line("D", first) + "\n" + line("R", second)
	if fill.mcResult == nil {
		text += "\nThe errors are missing: run Monte Carlo for this fit first."
	}
	if delay != nil {
		text += "\n" + timingCorrectionSummary(delay)
	} else {
		text += "\nNo camera delay is applied. Enter it in Camera timing adjustments, or confirm that none is needed."
	}
	return text
}
