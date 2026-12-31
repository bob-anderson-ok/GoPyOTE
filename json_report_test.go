package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

const testOccelmnt = `<Occultations><Event>
<Elements>JPL#58:2025-11-27@2026-03-11[OWC],0.29,2026,3,11,23.99,1,2,3,4,5,6</Elements>
<Star>UCAC4 361-172758,1.5,2.5,12.1,12.0,11.8,0.1</Star>
</Event></Occultations>`

// setCameraTiming sets the session's camera timing for one test.
func setCameraTiming(t *testing.T, acqDelay, starRow, rowDelta string, tangra bool) {
	t.Helper()
	old := []string{sessionAcqDelay, sessionStarRow, sessionRowDelta, sessionCameraName}
	oldTangra, oldExposure, oldFactor := isTangraCSV, lastCsvExposureSecs, blockIntegrationFactor
	t.Cleanup(func() {
		sessionAcqDelay, sessionStarRow, sessionRowDelta, sessionCameraName = old[0], old[1], old[2], old[3]
		isTangraCSV, lastCsvExposureSecs, blockIntegrationFactor = oldTangra, oldExposure, oldFactor
	})
	sessionAcqDelay, sessionStarRow, sessionRowDelta, sessionCameraName = acqDelay, starRow, rowDelta, "Test camera"
	isTangraCSV, lastCsvExposureSecs, blockIntegrationFactor = tangra, 0.04, 1
}

// testReport returns a complete positive: a fit with D at dSecs and R two seconds later.
func testReport(t *testing.T, dSecs float64) (jsonReportForm, *sodisPreFill) {
	t.Helper()
	site := filepath.Join(t.TempDir(), "home.site")
	if err := os.WriteFile(site, []byte("latitude_decimal: 47.6\nlongitude_decimal: -122.3\naltitude: 50\n"+
		"observer1: Hanna Observer\nemail: hanna@example.com\nnearest_city: Seattle\ncountry_code: US\n"+
		"telescope: 3\naperture: 20.3\ntime_source: a\ncamera: Test camera\n"), 0644); err != nil {
		t.Fatal(err)
	}
	fill := &sodisPreFill{
		// The edges are out of order on purpose, each with its own error.
		fitResult:          &fitResult{edgeTimes: []float64{12, 10}, bestShift: dSecs - 10},
		mcResult:           &mcTrialsResult{numEdges: 2, edgeStds: []float64{0.02, 0.0104}},
		lcData:             &LightCurveData{TimeValues: []float64{dSecs - 60, dSecs, dSecs + 60}, SourceFilePath: "/obs/curve.csv"},
		occTitle:           "(2731) Cucula",
		sitePath:           site,
		occelmntXml:        testOccelmnt,
		noiseSigma:         0.125,
		csvExposureSecs:    0.04,
		detailsEventTimeUT: "11 Mar 2026 23:59:30",
	}
	form := prefillJSONReport(fill)
	form.timeDevice = "IOTA-VTI"
	form.stability = "Steady"
	form.transparency = "Clear"
	return form, fill
}

func mustBuild(t *testing.T, form jsonReportForm, fill *sodisPreFill) *jsonReport {
	t.Helper()
	r, problems := buildJSONReport(form, fill)
	if problems != nil {
		t.Fatalf("problems: %q", problems)
	}
	return r
}

func TestJSONReportPositive(t *testing.T) {
	setCameraTiming(t, "10", "", "", false)
	form, fill := testReport(t, 86370)
	form.comments = "Seeing < 2\", steady"
	r := mustBuild(t, form, fill)

	event := r.ReportData.Events[0]
	if event.D != (jsonEdge{"2026-03-11T23:59:29.990Z", 0.01}) || event.R != (jsonEdge{"2026-03-11T23:59:31.990Z", 0.02}) {
		t.Errorf("D, R = %+v", event)
	}
	if *event.Snr != 8 {
		t.Errorf("snr = %v", *event.Snr)
	}
	if *r.ReportData.Asteroid.Number != 2731 || r.ReportData.Asteroid.Name != "Cucula" {
		t.Errorf("asteroid = %+v", r.ReportData.Asteroid)
	}
	if r.ReportData.Star != (jsonStar{"UCAC4", "361-172758"}) {
		t.Errorf("star = %+v", r.ReportData.Star)
	}
	if r.ReportData.Site.Location != "Seattle, US" || r.ReportData.Telescope.Type != "SCT" ||
		r.ReportData.Timing.Source != "GpsTimeInserted" {
		t.Errorf("site file values: %+v", r.ReportData)
	}
	timing := r.OptionalData.Timing
	if timing.InstrumentalDelays != "AcquisitionDelayApplied" || *timing.AcquisitionDelayMs != 10 || timing.Shutter != "" {
		t.Errorf("timing = %+v", timing)
	}
	if want := "[GoPyOTE] Corrections applied to D and R: -0.0100 s (acquisition delay -0.0100 s)"; r.OptionalData.Submission.ReviewerComments != want {
		t.Errorf("reviewer comments = %q", r.OptionalData.Submission.ReviewerComments)
	}

	data, err := encodeJSONReport(r)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) || !strings.Contains(string(data), `Seeing < 2\", steady`) {
		t.Errorf("file = %s", data)
	}
}

// The light curve only has times of day, so the date has to come from the prediction.
func TestJSONReportMidnight(t *testing.T) {
	cases := []struct {
		name, predicted, date string
		dSecs                 float64
		wantD, wantR, start   string
	}{
		{"D before, R after", "23:59:30", "2026-03-11", 86399, "2026-03-11T23:59:59.000Z", "2026-03-12T00:00:01.000Z", "2026-03-11T23:58:59.000Z"},
		{"predicted before, D after", "23:59:30", "2026-03-11", 86430, "2026-03-12T00:00:30.000Z", "2026-03-12T00:00:32.000Z", "2026-03-11T23:59:30.000Z"},
		{"recording starts after midnight", "23:59:30", "2026-03-11", 70, "2026-03-12T00:01:10.000Z", "2026-03-12T00:01:12.000Z", "2026-03-12T00:00:10.000Z"},
		{"predicted after, D before", "00:00:20", "2026-03-12", 86399, "2026-03-11T23:59:59.000Z", "2026-03-12T00:00:01.000Z", "2026-03-11T23:58:59.000Z"},
		{"no predicted time", "", "2026-03-11", 82800, "2026-03-11T23:00:00.000Z", "2026-03-11T23:00:02.000Z", "2026-03-11T22:59:00.000Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setCameraTiming(t, "0", "", "", false)
			form, fill := testReport(t, c.dSecs)
			form.predictedTime, form.date = c.predicted, c.date
			r := mustBuild(t, form, fill)
			e := r.ReportData.Events[0]
			if e.D.TimeUtc != c.wantD || e.R.TimeUtc != c.wantR || r.OptionalData.Recording.StartUtc != c.start {
				t.Errorf("D %s, R %s, start %s", e.D.TimeUtc, e.R.TimeUtc, r.OptionalData.Recording.StartUtc)
			}
		})
	}

	t.Run("no predicted time, recording past midnight", func(t *testing.T) {
		setCameraTiming(t, "0", "", "", false)
		form, fill := testReport(t, 86430)
		form.predictedTime = ""
		if _, problems := buildJSONReport(form, fill); len(problems) != 1 || !strings.Contains(problems[0], "past midnight") {
			t.Errorf("problems = %q", problems)
		}
	})

	t.Run("the delay moves D to the day before", func(t *testing.T) {
		setCameraTiming(t, "100", "", "", false)
		form, fill := testReport(t, 0.05)
		if e := mustBuild(t, form, fill).ReportData.Events[0]; e.D.TimeUtc != "2026-03-11T23:59:59.950Z" || e.R.TimeUtc != "2026-03-12T00:00:01.950Z" {
			t.Errorf("D %s, R %s", e.D.TimeUtc, e.R.TimeUtc)
		}
	})
}

func TestJSONReportRollingShutterAndTangra(t *testing.T) {
	setCameraTiming(t, "30", "500", "0.02", true)
	form, fill := testReport(t, 86370)
	form.reviewerComments = "Mine"
	r := mustBuild(t, form, fill)
	// -30 ms + 500 rows * 0.02 ms - half of a 40 ms frame = -40 ms
	if got := r.ReportData.Events[0].D.TimeUtc; got != "2026-03-11T23:59:29.960Z" {
		t.Errorf("D = %s", got)
	}
	timing := r.OptionalData.Timing
	if *timing.AcquisitionDelayMs != 20 || timing.Shutter != "Rolling" || timing.RollingCorrections != "CombinedLineDelay" || *timing.StarLine != 500 {
		t.Errorf("timing = %+v", timing)
	}
	want := "Mine\n[GoPyOTE] Corrections applied to D and R: -0.0400 s (acquisition delay -0.0300 s, rolling shutter +0.0100 s, half a frame for a Tangra light curve -0.0200 s)"
	if got := r.OptionalData.Submission.ReviewerComments; got != want {
		t.Errorf("reviewer comments = %q", got)
	}
}

func TestJSONReportNegative(t *testing.T) {
	setCameraTiming(t, "", "", "", false)
	form, fill := testReport(t, 86370)
	form.result, fill.fitResult, fill.mcResult = "Negative", nil, nil
	r := mustBuild(t, form, fill)
	data, _ := encodeJSONReport(r)
	if !strings.Contains(string(data), `"events": []`) || r.OptionalData.LightCurve != nil || r.OptionalData.Timing.InstrumentalDelays != "" {
		t.Errorf("file = %s", data)
	}
	if got := r.OptionalData.Recording.StartUtc; got != "2026-03-11T23:58:30.000Z" {
		t.Errorf("start = %s", got)
	}
	form.predictedTime = ""
	if _, problems := buildJSONReport(form, fill); len(problems) != 1 || !strings.Contains(problems[0], "Predicted time") {
		t.Errorf("problems = %q", problems)
	}
}

func TestJSONReportProblems(t *testing.T) {
	cases := []struct {
		name            string
		acq, row, delta string
		change          func(*jsonReportForm, *sodisPreFill)
		want            string
	}{
		{"no delay", "", "", "", func(*jsonReportForm, *sodisPreFill) {}, "Camera delay is missing"},
		{"delay typo", "1O", "", "", func(*jsonReportForm, *sodisPreFill) {}, "is not a number"},
		{"no star row", "10", "", "0.02", func(*jsonReportForm, *sodisPreFill) {}, "star row is needed"},
		{"no fit", "10", "", "", func(_ *jsonReportForm, p *sodisPreFill) { p.fitResult = nil }, "run a fit"},
		{"no Monte Carlo", "10", "", "", func(_ *jsonReportForm, p *sodisPreFill) { p.mcResult = nil }, "run Monte Carlo"},
		{"no times", "10", "", "", func(_ *jsonReportForm, p *sodisPreFill) { p.lcData.TimeValues = make([]float64, 3) }, "no times"},
		{"latitude", "10", "", "", func(f *jsonReportForm, _ *sodisPreFill) { f.latitude = "95" }, "Latitude must be"},
		{"no aperture", "10", "", "", func(f *jsonReportForm, _ *sodisPreFill) { f.aperture = "" }, "Aperture is missing"},
		{"device", "10", "", "", func(f *jsonReportForm, _ *sodisPreFill) { f.timeDevice = "" }, "Timing device is missing"},
		{"other device", "10", "", "", func(f *jsonReportForm, _ *sodisPreFill) { f.timeDevice = "Other - Specify in Comments" }, "Comments must describe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setCameraTiming(t, c.acq, c.row, c.delta, false)
			form, fill := testReport(t, 86370)
			c.change(&form, fill)
			r, problems := buildJSONReport(form, fill)
			if r != nil || len(problems) != 1 || !strings.Contains(problems[0], c.want) {
				t.Errorf("problems = %q", problems)
			}
		})
	}

	setCameraTiming(t, "", "", "", false)
	form, fill := testReport(t, 86370)
	form.noDelayNeeded = true
	if got := mustBuild(t, form, fill).OptionalData.Timing.InstrumentalDelays; got != "NotRequired" {
		t.Errorf("instrumentalDelays = %q", got)
	}
}

func TestSplitNames(t *testing.T) {
	for title, want := range map[string][2]string{
		"(2731) Cucula": {"2731", "Cucula"}, "(-) 2019 XY5": {"", "2019 XY5"},
		"(428) Monachia 2024 Jan 02": {"428", "Monachia"}, "(428) Monachia 2024-01-02": {"428", "Monachia"},
		"Cucula": {"", "Cucula"}, "": {"", ""},
	} {
		if number, name := splitAsteroidTitle(title); number != want[0] || name != want[1] {
			t.Errorf("%q: %q, %q", title, number, name)
		}
	}
	for star, want := range map[string][2]string{
		"UCAC4 361-172758": {"UCAC4", "361-172758"}, "4UC 361-172758": {"UCAC4", "361-172758"},
		"TYC 1234-5678-1": {"TYC", "1234-5678-1"}, "Gaia DR3 123456": {"Gaia DR3", "123456"},
		"J171354.39-281225.8": {"J-coords", "171354.39-281225.8"}, "": {"", ""},
	} {
		if catalogue, number := splitStarName(star); catalogue != want[0] || number != want[1] {
			t.Errorf("%q: %q, %q", star, catalogue, number)
		}
	}
}

// Saving from the dialog writes the report and remembers the timing device.
func TestJSONReportDialog(t *testing.T) {
	setCameraTiming(t, "10", "", "", false)
	oldFolder := resultsFolder
	t.Cleanup(func() { resultsFolder = oldFolder })
	resultsFolder = t.TempDir()

	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(windowSizeForTest)
	app.Preferences().SetString(prefJSONReportDevice, "GPS")

	_, fill := testReport(t, 86370)
	saved := false
	showJSONReportDialog(w, app.Preferences(), fill, func() { saved = true })
	overlay := w.Canvas().Overlays().Top()
	path := filepath.Join(resultsFolder, "20260311_2731_Cucula_Observer_POS.json")

	test.Tap(findButton(t, overlay, "Save"))
	if _, err := os.Stat(path); err == nil || saved {
		t.Fatal("a report without the sky conditions was saved")
	}
	w.Canvas().Overlays().Remove(w.Canvas().Overlays().Top())

	for _, s := range findSelects(overlay) {
		if s.Selected == "" {
			s.SetSelected(s.Options[0])
		}
	}
	test.Tap(findButton(t, overlay, "Save"))
	data, err := os.ReadFile(path)
	if err != nil || !saved {
		t.Fatalf("not saved: %v", err)
	}
	for _, want := range []string{`"stability": "Steady"`, `"device": "GPS"`, `"result": "Positive"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("no %s in %s", want, data)
		}
	}
}

// The button on the Fit tab opens the report; without a fit it starts as a miss.
func TestJSONReportButton(t *testing.T) {
	setCameraTiming(t, "", "", "", false)
	oldFolder := resultsFolder
	t.Cleanup(func() { resultsFolder = oldFolder })
	resultsFolder = t.TempDir()

	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	ac := &appContext{window: w, app: app, prefs: app.Preferences(), lightCurvePlot: NewLightCurvePlot(nil, nil)}
	w.SetContent(buildFitTab(ac).Content)
	w.Resize(windowSizeForTest)

	test.Tap(findButton(t, w.Content(), "IOTA Hub report"))
	dialog := w.Canvas().Overlays().Top()
	if dialog == nil {
		t.Fatal("no dialog")
	}
	if got := findSelects(dialog)[0].Selected; got != "Negative (miss)" {
		t.Errorf("result = %q", got)
	}
}

var windowSizeForTest = fyne.NewSize(1000, 750)

func findButton(t *testing.T, root fyne.CanvasObject, text string) *widget.Button {
	t.Helper()
	for _, o := range test.LaidOutObjects(root) {
		if b, ok := o.(*widget.Button); ok && b.Text == text {
			return b
		}
	}
	t.Fatalf("no %q button", text)
	return nil
}

func findSelects(root fyne.CanvasObject) (found []*widget.Select) {
	for _, o := range test.LaidOutObjects(root) {
		if s, ok := o.(*widget.Select); ok {
			found = append(found, s)
		}
	}
	return found
}

func TestHubFileStem(t *testing.T) {
	number := func(n int) *int { return &n }
	for want, c := range map[string]struct {
		number                          *int
		name, observer, station, result string
	}{
		"20240102_428_Monachia_Observer_POS":   {number(428), "Monachia", "Pat Observer", "Home", "Positive"},
		"20240102_428_Monachia_Observer_2_NEG": {number(428), "Monachia", "Pat Observer", "2", "Negative"},
		"20240102_55555_2000_YP70_Dunham_POS":  {number(55555), "2000 YP70", "David Dunham Jr.", "", "Positive"},
		"20240102_2024_AB1_SmithJones_POS":     {nil, "2024 AB1", "A. Smith-Jones", "", "Positive"},
		"20240102_1_a_b_Müller_POS":            {number(1), "a/../b", "Jörg Müller", "", "Positive"},
	} {
		r := &jsonReport{}
		r.ReportData.Event.Date, r.ReportData.Result = "2024-01-02", c.result
		r.ReportData.Asteroid.Number, r.ReportData.Asteroid.Name = c.number, c.name
		r.ReportData.Observers.Names = []string{c.observer}
		r.OptionalData.Submission.Station = c.station
		if got := hubFileStem(r); got != want {
			t.Errorf("stem = %s, want %s", got, want)
		}
	}
}

// Without event files the light curve's own header gives the prediction.
func TestJSONReportFromLightCurveHeader(t *testing.T) {
	header := []string{"# date at frame 0: 2024-01-02", "#OCCULTATION-PREDICTED-CENTER-TIME: 2024-01-02T03:12:05", "#OCCULTATION-STAR: UCAC4 499-001238"}
	f := prefillJSONReport(&sodisPreFill{occTitle: "(428) Monachia", lcData: &LightCurveData{SkippedLines: header}})
	if f.date != "2024-01-02" || f.predictedTime != "03:12:05" || f.starCatalogue != "UCAC4" || f.starNumber != "499-001238" {
		t.Errorf("form = %+v", f)
	}
	f = prefillJSONReport(&sodisPreFill{occelmntXml: testOccelmnt, detailsEventTimeUT: "11 Mar 2026 23:59:30", lcData: &LightCurveData{SkippedLines: header}})
	if f.date != "2026-03-11" || f.predictedTime != "23:59:30" || f.starNumber != "361-172758" {
		t.Errorf("the event files must come first: %+v", f)
	}
	f = prefillJSONReport(&sodisPreFill{lcData: &LightCurveData{SkippedLines: []string{"# date at frame 0: 2010-01-01"}}})
	if f.date != "" {
		t.Errorf("a made-up date was used: %s", f.date)
	}
}

// A saved form comes back with what the observer changed, and with GoPyOTE's own values
// where the observer changed nothing.
func TestJSONReportFormRestore(t *testing.T) {
	prefilled := jsonReportForm{result: "Positive", date: "2024-01-02", observer1: "Hanna Observer"}
	saved := prefilled
	saved.observer1, saved.stability, saved.comments = "Hanna B. Observer", "Steady", "Thin haze"
	saved.moreObservers, saved.noDelayNeeded = true, true

	setCameraTiming(t, "", "", "", false)
	form := jsonReportForm{result: "Positive", date: "2024-01-03", observer1: "Hanna Observer"}
	form.restore(savedJSONReport{prefilled, saved})
	want := saved
	want.date = "2024-01-03"
	if form != want {
		t.Errorf("form = %+v, want %+v", form, want)
	}

	setCameraTiming(t, "10", "", "", false) // a delay was entered since
	form.restore(savedJSONReport{prefilled, saved})
	if form.noDelayNeeded {
		t.Error("the form still says that no delay is needed")
	}
	if form.restore(savedJSONReport{}); form.observer1 != saved.observer1 {
		t.Error("a folder without a saved form changed the form")
	}
	if texts := reflect.TypeOf(form).NumField() - 2; len(form.texts()) != texts {
		t.Errorf("texts lists %d of %d fields", len(form.texts()), texts)
	}
}
