package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// This file builds the JSON occultation report that IOTA Hub accepts. The format is
// Hristo Pavlov's: http://www.hristopavlov.net/json-report-format.html
// The dialog that fills it in is in json_report_dialog.go.

// hubFileStem is the IOTA Hub's standard name for an observation's files, without
// the ending: 20240102_428_Monachia_Observer_POS, with a numeric station before the
// result. The Hub does not rename the files of a JSON report itself.
func hubFileStem(r *jsonReport) string {
	clean := func(s, joint string) string {
		return strings.Join(strings.FieldsFunc(s, func(c rune) bool {
			return !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '-'
		}), joint)
	}
	d := &r.ReportData
	parts := []string{strings.ReplaceAll(d.Event.Date, "-", "")}
	if d.Asteroid.Number != nil {
		parts = append(parts, strconv.Itoa(*d.Asteroid.Number))
	}
	parts = append(parts, clean(d.Asteroid.Name, "_"))
	if words := strings.Fields(d.Observers.Names[0]); len(words) > 0 {
		last := words[len(words)-1]
		switch strings.ToLower(strings.Trim(last, ".,")) {
		case "jr", "sr", "ii", "iii", "iv":
			if len(words) > 1 {
				last = words[len(words)-2]
			}
		}
		parts = append(parts, strings.ReplaceAll(clean(last, ""), "-", ""))
	}
	if n, err := strconv.Atoi(r.OptionalData.Submission.Station); err == nil && n > 0 && n < 10000 {
		parts = append(parts, strconv.Itoa(n))
	}
	result := "NEG"
	if d.Result == "Positive" {
		result = "POS"
	}
	return strings.Join(append(parts, result), "_")
}

type jsonReport struct {
	ReportData   jsonReportData   `json:"reportData"`
	OptionalData jsonOptionalData `json:"optionalData"`
}

type jsonReportData struct {
	FormatVersion int                `json:"formatVersion"`
	Result        string             `json:"result"`
	Event         jsonEventDate      `json:"event"`
	Asteroid      jsonAsteroid       `json:"asteroid"`
	Star          jsonStar           `json:"star"`
	Observers     jsonObservers      `json:"observers"`
	Site          jsonSite           `json:"site"`
	Telescope     jsonTelescope      `json:"telescope"`
	Timing        jsonTiming         `json:"timing"`
	Conditions    jsonConditions     `json:"conditions"`
	Comments      string             `json:"comments"`
	Events        []jsonOccultations `json:"events"`
}

type jsonEventDate struct {
	Date                   string  `json:"date"`
	PredictedTimeAtSiteUtc *string `json:"predictedTimeAtSiteUtc"`
}

type jsonAsteroid struct {
	Number *int   `json:"number"`
	Name   string `json:"name"`
}

type jsonStar struct {
	Catalogue string `json:"catalogue"`
	Number    string `json:"number"`
}

type jsonObservers struct {
	Names          []string `json:"names"`
	MoreThanListed bool     `json:"moreThanListed"`
}

type jsonSite struct {
	Location       string  `json:"location"`
	Longitude      float64 `json:"longitude"`
	Latitude       float64 `json:"latitude"`
	AltitudeMetres float64 `json:"altitudeMetres"`
	Datum          string  `json:"datum"`
}

type jsonTelescope struct {
	ApertureCm float64 `json:"apertureCm"`
	Type       string  `json:"type"`
}

type jsonTiming struct {
	Method string `json:"method"`
	Source string `json:"source"`
	Device string `json:"device"`
}

type jsonConditions struct {
	Stability    string `json:"stability"`
	Transparency string `json:"transparency"`
}

// jsonOccultations is one disappearance and reappearance.
type jsonOccultations struct {
	SecondStar bool     `json:"secondStar"`
	D          jsonEdge `json:"d"`
	R          jsonEdge `json:"r"`
	Snr        *float64 `json:"snr"`
}

type jsonEdge struct {
	TimeUtc      string  `json:"timeUtc"`
	ErrorSeconds float64 `json:"errorSeconds"`
}

type jsonOptionalData struct {
	Generator  jsonGenerator       `json:"generator"`
	Submission jsonSubmission      `json:"submission"`
	Equipment  jsonEquipment       `json:"equipment"`
	Timing     jsonTimingDetails   `json:"timing"`
	LightCurve *jsonLightCurveFile `json:"lightCurve,omitempty"`
	Recording  *jsonRecording      `json:"recording,omitempty"`
}

type jsonGenerator struct {
	Application string `json:"application"`
	Version     string `json:"version"`
}

type jsonSubmission struct {
	Station          string `json:"station,omitempty"`
	Email            string `json:"email"`
	ReviewerComments string `json:"reviewerComments"`
}

type jsonEquipment struct {
	Camera               string `json:"camera,omitempty"`
	CameraModelForDelays string `json:"cameraModelForDelays,omitempty"`
}

type jsonTimingDetails struct {
	InstrumentalDelays string   `json:"instrumentalDelays,omitempty"`
	ExposureSeconds    float64  `json:"exposureSeconds,omitempty"`
	AcquisitionDelayMs *float64 `json:"acquisitionDelayMs,omitempty"`
	Shutter            string   `json:"shutter,omitempty"`
	RollingCorrections string   `json:"rollingCorrections,omitempty"`
	StarLine           *int     `json:"starLine,omitempty"`
}

type jsonLightCurveFile struct {
	File   string `json:"file"`
	Points int    `json:"points"`
}

type jsonRecording struct {
	StartUtc string `json:"startUtc"`
	EndUtc   string `json:"endUtc"`
}

// reportOption is one choice of a drop-down: the text shown and the value written.
type reportOption struct{ label, value string }

var (
	reportResults = []reportOption{
		{"Positive (occultation observed)", "Positive"},
		{"Negative (miss)", "Negative"},
	}
	reportDatums = []reportOption{
		{"WGS84 (GPS)", "WGS84"},
		{"NAD1927", "NAD1927"},
		{"European Datum 1950", "EP1950"},
		{"Tokyo", "Tokyo"},
		{"Great Britain (Ordnance Survey 1980)", "GBSN80"},
		{"Other", "Other"},
	}
	reportTelescopes = []reportOption{
		{"Refractor", "Refractor"},
		{"Newtonian", "Newtonian"},
		{"SCT (also Cassegrain, Maksutov)", "SCT"},
		{"Dobsonian", "Dobsonian"},
		{"Binoculars", "Binoculars"},
		{"No optical aid", "NoOpticalAid"},
		{"Other (describe in comments)", "Other"},
	}
	reportTimeSources = []reportOption{
		{"GPS, time inserted", "GpsTimeInserted"},
		{"GPS, other linking", "GpsOtherLinking"},
		{"Video and audio time signal", "VideoAudioTimeSignal"},
		{"Tape recorder and time signal", "TapeRecorderTimeSignal"},
		{"Eye-ear and time signal", "EyeEarTimeSignal"},
		{"Stopwatch", "Stopwatch"},
		{"Radio broadcast, calibrated", "RadioBroadcast"},
		{"Other (NTP, cellphone, ...)", "Other"},
	}
	reportTimeDevices = []reportOption{
		{"IOTA-VTI", "IOTA-VTI"},
		{"GPS", "GPS"},
		{"GPS-ABC", "GPS-ABC"},
		{"KIWI-OSD", "KIWI-OSD"},
		{"ADVS", "ADVS"},
		{"Computer NTP", "Computer NTP"},
		{"Cellphone", "Cellphone"},
		{"WWV Radio Time", "WWV Radio Time"},
		{"Beeperbox", "Beeperbox"},
		{"Stopwatch", "Stopwatch"},
		{"Other (describe in comments)", "Other - Specify in Comments"},
	}
	reportStabilities = []reportOption{
		{"Steady", "Steady"},
		{"Slight flickering", "SlightFlickering"},
		{"Strong flickering", "StrongFlickering"},
	}
	reportTransparencies = []reportOption{
		{"Clear", "Clear"},
		{"Fog", "Fog"},
		{"Thin cloud (loss under 2 mag)", "ThinCloud"},
		{"Thick cloud (loss over 2 mag)", "ThickCloud"},
		{"Broken cloud", "BrokenCloud"},
		{"Star faint", "StarFaint"},
		{"Averted vision", "AvertedVision"},
	}
)

// The .site file stores the SODIS codes; these give the report's values for them.
// An eVscope (8) has no value of its own.
var (
	siteTelescopeToReport = map[string]string{
		"1": "Refractor", "2": "Newtonian", "3": "SCT", "4": "Dobsonian",
		"5": "Binoculars", "6": "Other", "7": "NoOpticalAid", "8": "Other",
	}
	siteTimeSourceToReport = map[string]string{
		"a": "GpsTimeInserted", "b": "Other", "c": "Other", "d": "RadioBroadcast",
		"f": "Stopwatch", "g": "Other",
	}
	// Only the sources that name one device: a GPS source doesn't say which.
	siteTimeSourceToDevice = map[string]string{
		"b": "Computer NTP", "c": "Cellphone", "f": "Stopwatch",
	}
)

// jsonReportForm holds the values the observer sees and can change in the dialog.
type jsonReportForm struct {
	result                                  string
	date, predictedTime                     string // "2006-01-02", "15:04:05" (UTC)
	asteroidNumber, asteroidName            string
	starCatalogue, starNumber               string
	observer1, observer2                    string
	moreObservers                           bool
	email, station                          string
	location, latitude, longitude, altitude string
	datum                                   string
	aperture, telescope, camera             string
	timeSource, timeDevice                  string
	stability, transparency                 string
	comments, reviewerComments              string
	noDelayNeeded                           bool // the observer confirmed that no camera delay applies
}

// texts lists the entries and choices of the form.
func (f *jsonReportForm) texts() []*string {
	return []*string{&f.result, &f.date, &f.predictedTime, &f.asteroidNumber, &f.asteroidName,
		&f.starCatalogue, &f.starNumber, &f.observer1, &f.observer2, &f.email, &f.station,
		&f.location, &f.latitude, &f.longitude, &f.altitude, &f.datum, &f.aperture, &f.telescope,
		&f.camera, &f.timeSource, &f.timeDevice, &f.stability, &f.transparency, &f.comments, &f.reviewerComments}
}

// savedJSONReport is a form as it was filled in by GoPyOTE and as the observer saved it.
type savedJSONReport struct{ prefilled, saved jsonReportForm }

// jsonReportForms remembers the last saved form of each results folder, so a report can
// be corrected without typing it again. It lasts until the program closes.
var jsonReportForms = map[string]savedJSONReport{}

// restore puts back what the observer had changed in the last saved form. Everything
// else stays as GoPyOTE fills it in now.
func (f *jsonReportForm) restore(last savedJSONReport) {
	texts, before, after := f.texts(), last.prefilled.texts(), last.saved.texts()
	for i := range texts {
		if *after[i] != *before[i] {
			*texts[i] = *after[i]
		}
	}
	f.moreObservers = last.saved.moreObservers
	f.noDelayNeeded = last.saved.noDelayNeeded && sessionAcqDelay == ""
}

// fillFromLightCurve fills what the event files did not give from the header lines of
// the light curve. Astrid writes the prediction for the site there, and PyMovie the date.
func fillFromLightCurve(f *jsonReportForm, header []string) {
	lines := map[string]string{}
	for _, line := range header {
		if key, value, ok := strings.Cut(strings.TrimLeft(line, "# "), ":"); ok {
			lines[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	if f.starNumber == "" {
		f.starCatalogue, f.starNumber = splitStarName(lines["OCCULTATION-STAR"])
	}
	if t, err := time.Parse("2006-01-02T15:04:05", lines["OCCULTATION-PREDICTED-CENTER-TIME"]); err == nil {
		if f.date == "" {
			f.date = t.Format(time.DateOnly)
		}
		if f.date == t.Format(time.DateOnly) {
			f.predictedTime = t.Format(time.TimeOnly)
		}
	}
	// A recorder without a date writes a made-up one, such as 2010-01-01.
	if d, err := time.Parse(time.DateOnly, lines["date at frame 0"]); err == nil && f.date == "" && d.YearDay() != 1 {
		f.date = d.Format(time.DateOnly)
	}
}

// prefillJSONReport fills the form from what GoPyOTE already knows. Whatever it
// doesn't know stays empty for the observer to fill in.
func prefillJSONReport(fill *sodisPreFill) jsonReportForm {
	f := jsonReportForm{result: "Negative", datum: "WGS84"}
	if fill.fitResult != nil {
		f.result = "Positive"
	}

	f.asteroidNumber, f.asteroidName = splitAsteroidTitle(fill.occTitle)

	var occ Occultations
	if xml.Unmarshal([]byte(fill.occelmntXml), &occ) == nil && len(occ.Events) > 0 {
		star, _, _ := strings.Cut(occ.Events[0].Star, ",")
		f.starCatalogue, f.starNumber = splitStarName(star)
		if el := splitCSVPreserveEmpty(strings.TrimSpace(occ.Events[0].Elements)); len(el) >= 5 {
			if d, err := time.Parse("2006-1-2", strings.TrimSpace(el[2])+"-"+strings.TrimSpace(el[3])+"-"+strings.TrimSpace(el[4])); err == nil {
				f.date = d.Format(time.DateOnly)
			}
		}
	}
	if fill.lcData != nil {
		fillFromLightCurve(&f, fill.lcData.SkippedLines)
	}
	if t, err := time.Parse("2 Jan 2006 15:04:05", fill.detailsEventTimeUT); err == nil {
		f.date = t.Format(time.DateOnly)
		f.predictedTime = t.Format(time.TimeOnly)
	}

	if fill.sitePath != "" {
		site := parseSiteFileToMap(fill.sitePath)
		f.observer1 = site["observer1"]
		f.observer2 = site["observer2"]
		f.email = site["email"]
		f.latitude = site["latitude_decimal"]
		f.longitude = site["longitude_decimal"]
		f.altitude = site["altitude"]
		f.aperture = site["aperture"]
		f.camera = site["camera"]
		f.location = site["nearest_city"]
		if country := site["country_code"]; country != "" && f.location != "" {
			f.location += ", " + country
		}
		f.telescope = siteTelescopeToReport[site["telescope"]]
		f.timeSource = siteTimeSourceToReport[site["time_source"]]
		f.timeDevice = siteTimeSourceToDevice[site["time_source"]]
	}
	return f
}

var titleDate = regexp.MustCompile(`\s+\d{4}[ -](?:(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*|\d{2})[ -]\d{1,2}\s*$`)

// splitAsteroidTitle splits "(2731) Cucula" into its number and name. An unnumbered
// asteroid, "(-) 2019 XY5", has an empty number. A date some titles end with, as in
// "(428) Monachia 2024 Jan 02", is not part of the name.
func splitAsteroidTitle(title string) (number, name string) {
	title = strings.TrimSpace(titleDate.ReplaceAllString(title, ""))
	if rest, ok := strings.CutPrefix(title, "("); ok {
		if number, name, ok = strings.Cut(rest, ")"); ok {
			number = strings.TrimSpace(number)
			if number == "-" || number == "0" {
				number = ""
			}
			return number, strings.TrimSpace(name)
		}
	}
	return "", title
}

// splitStarName splits "UCAC4 361-172758" into the catalogue and the number, written
// the way the report format asks for.
func splitStarName(star string) (catalogue, number string) {
	star = strings.TrimSpace(star)
	i := strings.LastIndexByte(star, ' ')
	if i < 0 {
		if len(star) > 1 && star[0] == 'J' && star[1] >= '0' && star[1] <= '9' {
			return "J-coords", star[1:]
		}
		return "", star
	}
	catalogue, number = strings.TrimSpace(star[:i]), star[i+1:]
	if catalogue == "4UC" {
		catalogue = "UCAC4"
	}
	return catalogue, number
}

// hasTimestamps reports whether the light curve has times, rather than only frame numbers.
func hasTimestamps(data *LightCurveData) bool {
	if data == nil {
		return false
	}
	for _, t := range data.TimeValues {
		if t != 0 {
			return true
		}
	}
	return false
}

// cameraTimingProblem returns what is wrong with the camera timing values, or "".
// computeCameraDelay reads a value that isn't a number as 0, so a typing mistake
// would otherwise put uncorrected times in the report.
func cameraTimingProblem() string {
	const where = " (see Camera timing adjustments)"
	for _, v := range []struct{ name, text string }{
		{"acquisition delay", sessionAcqDelay},
		{"star row", sessionStarRow},
		{"row delta", sessionRowDelta},
	} {
		if v.text == "" {
			continue
		}
		if _, ok := finiteNumber(v.text); !ok {
			return fmt.Sprintf("the camera's %s, %q, is not a number%s", v.name, v.text, where)
		}
	}
	if sessionRowDelta != "" && sessionAcqDelay == "" {
		return "a row delta is only used together with an acquisition delay, which is empty" + where
	}
	if sessionRowDelta != "" && sessionStarRow == "" {
		return "the camera has a row delta, so the star row is needed too" + where
	}
	return ""
}

func finiteNumber(text string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}

// nearestDay returns the time of day secs (seconds after midnight, 86400 or more past
// midnight) as a full time. With a predicted time that is the day nearest to it, so an
// event close to midnight gets the right date; otherwise it is on date.
func nearestDay(secs float64, date time.Time, predicted *time.Time) time.Time {
	t := date.Add(time.Duration(math.Round(math.Mod(secs, 86400)*1e6)) * time.Microsecond)
	if predicted == nil {
		return t
	}
	best := t
	for _, days := range []int{-1, 1} {
		if c := t.AddDate(0, 0, days); c.Sub(*predicted).Abs() < best.Sub(*predicted).Abs() {
			best = c
		}
	}
	return best
}

func reportTime(t time.Time) string {
	return t.Round(time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// buildJSONReport makes the report from the form and the current analysis. It returns
// every problem it finds, in the observer's words; the report is nil when there are any.
func buildJSONReport(f jsonReportForm, fill *sodisPreFill) (*jsonReport, []string) {
	var problems []string
	problem := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}
	text := func(name, value string) string {
		value = strings.TrimSpace(value)
		if value == "" {
			problem("%s is missing", name)
		}
		return value
	}
	number := func(name, value string, low, high float64) float64 {
		value = text(name, value)
		if value == "" {
			return 0
		}
		v, ok := finiteNumber(value)
		if !ok {
			problem("%s, %q, is not a number", name, value)
		} else if v < low || v > high {
			problem("%s must be from %g to %g", name, low, high)
		}
		return v
	}

	positive := f.result == "Positive"
	r := &jsonReport{}
	d := &r.ReportData
	d.FormatVersion = 1
	d.Result = text("Result", f.result)

	// The event
	date, dateErr := time.Parse(time.DateOnly, strings.TrimSpace(f.date))
	if dateErr != nil {
		problem("Event date must be written as YYYY-MM-DD")
	}
	d.Event.Date = date.Format(time.DateOnly)
	var predicted *time.Time
	if p := strings.TrimSpace(f.predictedTime); p != "" {
		if t, err := time.Parse(time.TimeOnly, p); err != nil {
			problem("Predicted time must be written as HH:MM:SS")
		} else {
			at := time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			predicted = &at
			s := reportTime(at)
			d.Event.PredictedTimeAtSiteUtc = &s
		}
	} else if !positive {
		problem("Predicted time is missing (a miss needs it, as it has no D and R)")
	} else if lc := fill.lcData; hasTimestamps(lc) && lc.TimeValues[0] < 86400 && lc.TimeValues[len(lc.TimeValues)-1] >= 86400 {
		problem("Predicted time is missing (the recording runs past midnight, so the date of D and R depends on it)")
	}

	if n := strings.TrimSpace(f.asteroidNumber); n != "" && n != "-" {
		if v, err := strconv.Atoi(n); err != nil || v < 1 {
			problem("Asteroid number must be a whole number, or empty for an unnumbered asteroid")
		} else {
			d.Asteroid.Number = &v
		}
	}
	d.Asteroid.Name = text("Asteroid name", f.asteroidName)
	d.Star.Catalogue = text("Star catalogue", f.starCatalogue)
	d.Star.Number = text("Star number", f.starNumber)

	// The observer, site and equipment
	d.Observers.Names = []string{text("Observer", f.observer1)}
	if second := strings.TrimSpace(f.observer2); second != "" {
		d.Observers.Names = append(d.Observers.Names, second)
	}
	d.Observers.MoreThanListed = f.moreObservers
	d.Site.Location = text("Location", f.location)
	d.Site.Latitude = roundTo(number("Latitude", f.latitude, -90, 90), 6)
	d.Site.Longitude = roundTo(number("Longitude", f.longitude, -180, 180), 6)
	d.Site.AltitudeMetres = number("Altitude", f.altitude, -500, 9000)
	d.Site.Datum = text("Datum", f.datum)
	d.Telescope.Type = text("Telescope", f.telescope)
	if f.telescope != "NoOpticalAid" || strings.TrimSpace(f.aperture) != "" {
		d.Telescope.ApertureCm = number("Aperture", f.aperture, 0.1, 5000)
	}
	d.Timing.Method = "VideoFrameAnalysis"
	d.Timing.Source = text("Time source", f.timeSource)
	d.Timing.Device = text("Timing device", f.timeDevice)
	d.Conditions.Stability = text("Stability", f.stability)
	d.Conditions.Transparency = text("Transparency", f.transparency)
	d.Comments = strings.TrimSpace(f.comments)
	if d.Comments == "" && (f.telescope == "Other" || strings.HasPrefix(f.timeDevice, "Other")) {
		problem("Comments must describe the telescope or timing device given as \"Other\"")
	}

	o := &r.OptionalData
	o.Generator = jsonGenerator{Application: "GoPyOTE", Version: Version}
	o.Submission.Email = text("Email", f.email)
	o.Submission.Station = strings.TrimSpace(f.station)
	o.Submission.ReviewerComments = strings.TrimSpace(f.reviewerComments)
	o.Equipment.Camera = strings.TrimSpace(f.camera)

	// The light curve
	d.Events = []jsonOccultations{}
	if fill.lcData != nil && len(fill.lcData.TimeValues) > 0 {
		if positive {
			o.LightCurve = &jsonLightCurveFile{
				File:   filepath.Base(fill.lcData.SourceFilePath),
				Points: len(fill.lcData.TimeValues),
			}
		}
		if fill.csvExposureSecs > 0 && hasTimestamps(fill.lcData) {
			o.Timing.ExposureSeconds = roundTo(fill.csvExposureSecs, 6)
		}
	}
	recording := func(at func(secs float64) time.Time) {
		if !hasTimestamps(fill.lcData) {
			return
		}
		times := fill.lcData.TimeValues
		o.Recording = &jsonRecording{
			StartUtc: reportTime(at(times[0]).Round(time.Second)),
			EndUtc:   reportTime(at(times[len(times)-1]).Round(time.Second)),
		}
	}

	if !positive {
		if predicted != nil && hasTimestamps(fill.lcData) {
			times := fill.lcData.TimeValues
			middle := (times[0] + times[len(times)-1]) / 2
			middleAt := nearestDay(middle, date, predicted)
			recording(func(secs float64) time.Time {
				return middleAt.Add(time.Duration((secs - middle) * float64(time.Second)))
			})
		}
		if problems != nil {
			return nil, problems
		}
		return r, nil
	}

	// D and R, with the camera delays applied
	timing := cameraTimingProblem()
	if timing != "" {
		problem("Camera timing: %s", timing)
	}
	delay := computeCameraDelay(nil, nil)
	hasAcq := sessionAcqDelay != ""
	if !hasAcq && !f.noDelayNeeded {
		problem("Camera delay is missing: enter it in Camera timing adjustments, or confirm that none is needed")
	}
	var delaySecs float64
	if delay != nil {
		delaySecs = delay.delaySecs
	}

	switch {
	case !hasTimestamps(fill.lcData):
		problem("The light curve has no times, so there are no D and R times to report")
	case fill.fitResult == nil || len(fill.fitResult.edgeTimes) != 2:
		problem("D and R are missing: run a fit that finds one D and one R")
	case fill.mcResult == nil || len(fill.mcResult.edgeStds) != 2:
		problem("The D and R errors are missing: run Monte Carlo for the current fit")
	default:
		fr, stds := fill.fitResult, fill.mcResult.edgeStds
		first, second := 0, 1
		if fr.edgeTimes[0] > fr.edgeTimes[1] {
			first, second = 1, 0
		}
		dSecs := fr.edgeTimes[first] + fr.bestShift - delaySecs
		rSecs := fr.edgeTimes[second] + fr.bestShift - delaySecs
		if dSecs < 0 { // corrected to just before midnight
			dSecs += 86400
			rSecs += 86400
		}
		dAt := nearestDay(dSecs, date, predicted)
		at := func(secs float64) time.Time {
			return dAt.Add(time.Duration((secs - dSecs) * float64(time.Second)))
		}
		recording(at)
		edge := func(t time.Time, std float64) jsonEdge {
			return jsonEdge{TimeUtc: reportTime(t), ErrorSeconds: max(0.001, roundTo(std, 3))}
		}
		event := jsonOccultations{D: edge(dAt, stds[first]), R: edge(at(rSecs), stds[second])}
		if event.D.TimeUtc == event.R.TimeUtc {
			problem("D and R are the same time")
		}
		if fill.noiseSigma > 0 {
			snr := roundTo(1/fill.noiseSigma, 2)
			event.Snr = &snr
		}
		d.Events = append(d.Events, event)
	}

	if hasAcq {
		o.Timing.InstrumentalDelays = "AcquisitionDelayApplied"
		o.Equipment.CameraModelForDelays = strings.TrimSpace(sessionCameraName)
		acqMs, _ := finiteNumber(sessionAcqDelay)
		if sessionStarRow != "" && sessionRowDelta != "" {
			row, _ := finiteNumber(sessionStarRow)
			rowDelta, _ := finiteNumber(sessionRowDelta)
			acqMs -= row * rowDelta // the delay at the star's row
			o.Timing.Shutter = "Rolling"
			o.Timing.RollingCorrections = "CombinedLineDelay"
			if line := int(row); float64(line) == row {
				o.Timing.StarLine = &line
			}
		}
		acqMs = roundTo(acqMs, 4)
		o.Timing.AcquisitionDelayMs = &acqMs
	} else {
		o.Timing.InstrumentalDelays = "NotRequired"
	}
	if delay != nil && timing == "" {
		note := "[GoPyOTE] " + timingCorrectionSummary(delay)
		if o.Submission.ReviewerComments != "" {
			note = o.Submission.ReviewerComments + "\n" + note
		}
		o.Submission.ReviewerComments = note
	}

	if problems != nil {
		return nil, problems
	}
	return r, nil
}

// timingCorrectionSummary says in one line what was applied to the D and R times.
func timingCorrectionSummary(delay *cameraDelayInfo) string {
	var parts []string
	if sessionAcqDelay != "" {
		acqMs, _ := finiteNumber(sessionAcqDelay)
		parts = append(parts, fmt.Sprintf("acquisition delay -%.4f s", acqMs/1000))
		if sessionStarRow != "" && sessionRowDelta != "" {
			row, _ := finiteNumber(sessionStarRow)
			rowDelta, _ := finiteNumber(sessionRowDelta)
			parts = append(parts, fmt.Sprintf("rolling shutter %+.4f s", row*rowDelta/1000))
		}
	}
	if frameTime := csvFrameTimeSecs(); isTangraCSV && frameTime > 0 {
		parts = append(parts, fmt.Sprintf("half a frame for a Tangra light curve -%.4f s", frameTime/2))
	}
	return fmt.Sprintf("Corrections applied to D and R: %+.4f s (%s)", -delay.delaySecs, strings.Join(parts, ", "))
}

// encodeJSONReport returns the report as the text of the file.
func encodeJSONReport(r *jsonReport) ([]byte, error) {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(r)
	return []byte(sb.String()), err
}
