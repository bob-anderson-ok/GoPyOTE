package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	iotahub "github.com/skycarl/iota-hub-go"
)

// fakeHub records what an upload does. draft is the answer to GetObservation.
type fakeHub struct {
	draft    *iotahub.Observation
	getErr   error
	found    *iotahub.CheckObservation
	checked  iotahub.CheckRequest
	created  []iotahub.File
	options  iotahub.SubmitOptions
	replaced []string
	refuse   string // the slot ReplaceFile fails for
	checking int    // how often WaitForChecks answers before the last checks ran
}

func (h *fakeHub) SubmitFiles(_ context.Context, files []iotahub.File, options iotahub.SubmitOptions) (*iotahub.SubmitResult, error) {
	h.created, h.options = files, options
	return &iotahub.SubmitResult{Observation: &iotahub.Observation{ObservationID: "new"}}, nil
}

func (h *fakeHub) GetObservation(context.Context, string) (*iotahub.Observation, error) {
	return h.draft, h.getErr
}

func (h *fakeHub) CheckObservation(_ context.Context, request iotahub.CheckRequest) (*iotahub.CheckResponse, error) {
	h.checked = request
	return &iotahub.CheckResponse{Observation: h.found}, nil
}

func (h *fakeHub) ReplaceFile(_ context.Context, id string, file iotahub.File) (*iotahub.Observation, error) {
	if file.Slot == h.refuse {
		return nil, context.Canceled
	}
	h.replaced = append(h.replaced, id+"/"+file.Slot)
	return nil, nil
}

func (h *fakeHub) WaitForChecks(_ context.Context, id string, _ time.Duration, _ iotahub.Progress) (*iotahub.Observation, error) {
	state := "ready"
	if h.checking > 0 {
		h.checking--
		state = "checking"
	}
	return &iotahub.Observation{ObservationID: id, Readiness: &iotahub.Readiness{State: state}}, nil
}

func TestHubUpload(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "curve.log"), []byte("log"), 0644); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(folder, "20240102_428_Monachia_Observer_POS.json")
	obs := t.TempDir()
	files, note := hubUploadFiles(folder, report, filepath.Join(obs, "curve.csv"))
	if len(files) != 3 || note != "No curve.pymovie or curve.lc found" || files[1].Name != "20240102_428_Monachia_Observer_POS.csv" ||
		files[2].Slot != iotahub.SlotLog || files[2].Name != "20240102_428_Monachia_Observer_POS.pyote_log.txt" {
		t.Fatalf("files = %+v", files)
	}
	for _, name := range []string{"curve.lc", "other.pymovie", "curve.pymovie"} {
		if err := os.WriteFile(filepath.Join(obs, name), []byte("record"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	files, note = hubUploadFiles(folder, report, filepath.Join(obs, "curve.csv"))
	if len(files) != 4 || note != "" || files[3].Slot != iotahub.SlotApertureRecord || filepath.Base(files[3].Path) != "curve.pymovie" ||
		files[3].Name != "20240102_428_Monachia_Observer_POS.pymovie" {
		t.Fatalf("files = %+v", files)
	}
	quiet := func(string) {}
	ctx := context.Background()

	first := &fakeHub{}
	draft, err := uploadToHub(ctx, first, "", files, quiet)
	if err != nil || draft.ObservationID != "new" || len(first.created) != 4 || !first.options.NoSubmit {
		t.Errorf("first upload: draft %+v, options %+v, error %v", draft, first.options, err)
	}

	again := &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "draft"}}
	draft, err = uploadToHub(ctx, again, "old", files, quiet)
	if err != nil || draft.ObservationID != "old" || again.created != nil ||
		strings.Join(again.replaced, " ") != "old/report old/lightcurve old/log old/aperture_record" {
		t.Errorf("second upload: draft %+v, replaced %v, error %v", draft, again.replaced, err)
	}

	again = &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "draft",
		Files: map[string]*iotahub.FileVersion{"aperture_record": {SizeBytes: 6, Filename: files[3].Name, UploadedAt: "2099-01-01T00:00:00Z"}}}}
	if _, err := uploadToHub(ctx, again, "old", files, quiet); err != nil || len(again.replaced) != 3 {
		t.Errorf("the same aperture record was uploaded again: %v, error %v", again.replaced, err)
	}
	again.replaced = nil
	again.draft.Files["aperture_record"].Filename = "20240102_428_Monachia_Observer_NEG.pymovie"
	if _, err := uploadToHub(ctx, again, "old", files, quiet); err != nil || len(again.replaced) != 4 {
		t.Errorf("the aperture record kept its old name: %v, error %v", again.replaced, err)
	}
	again.replaced = nil
	*again.draft.Files["aperture_record"] = iotahub.FileVersion{SizeBytes: 6, Filename: files[3].Name, UploadedAt: "2020-01-01T00:00:00Z"}
	if _, err := uploadToHub(ctx, again, "old", files, quiet); err != nil || len(again.replaced) != 4 {
		t.Errorf("an aperture record written since the upload was skipped: %v, error %v", again.replaced, err)
	}
}

// Only the program's own draft is updated without asking; a report without a match is new.
func TestHubUploadInterrupted(t *testing.T) {
	files := []iotahub.File{{Slot: iotahub.SlotReport}, {Slot: iotahub.SlotLightcurve}, {Slot: iotahub.SlotLog}}
	quiet := func(string) {}
	existing := &iotahub.Observation{SubmissionStatus: "submitted"}
	for slot, partial := range map[string]bool{iotahub.SlotReport: false, iotahub.SlotLightcurve: true, iotahub.SlotLog: true} {
		_, err := uploadToHub(context.Background(), &fakeHub{draft: existing, refuse: slot}, "old", files, quiet)
		if !errors.Is(err, context.Canceled) || errors.Is(err, errHubPartial) != partial {
			t.Errorf("stopped at %s: %v", slot, err)
		}
	}

	defer func(wait time.Duration) { hubRecheck = wait }(hubRecheck)
	hubRecheck = time.Millisecond
	hub := &fakeHub{draft: existing, checking: 3}
	if draft, err := uploadToHub(context.Background(), hub, "old", files, quiet); err != nil || draft.Readiness.State != "ready" {
		t.Errorf("did not wait for the checks of the last file: %+v, %v", draft, err)
	}
}

func TestHubTangraAperture(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "Crex.lc"), []byte("record"), 0644); err != nil {
		t.Fatal(err)
	}
	files, note := hubUploadFiles(folder, filepath.Join(folder, "report.json"), filepath.Join(folder, "Crex-NetSignalAdded.csv"))
	if len(files) != 3 || note != "" || filepath.Base(files[2].Path) != "Crex.lc" || files[2].Name != "report.lc" {
		t.Errorf("files = %+v, note %q", files, note)
	}
}

// A draft changed on the website is shown again, and then submits.
func TestHubSubmitChangedDraft(t *testing.T) {
	versions := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		answer := `{"observation_id":"obs1","created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z","version":8,"submission_status":"draft","readiness":{"state":"ready"},"checks":{"status":"complete"}}`
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			versions <- string(body)
			answer = `{"observation_id":"obs1","created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z","version":9,"submission_status":"submitted"}`
			if !strings.Contains(string(body), "8") {
				rw.WriteHeader(http.StatusConflict)
				answer = `{"code":"stale_version","message":"Draft was modified elsewhere."}`
			}
		}
		_, _ = rw.Write([]byte(answer))
	}))
	defer server.Close()
	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(windowSizeForTest)
	client, err := newHubClient(server.URL, "iotahub_0123456789abcdef_secret")
	if err != nil {
		t.Fatal(err)
	}
	showHubDraft(w, client, &iotahub.Observation{ObservationID: "obs1", Version: 7, Readiness: &iotahub.Readiness{State: "ready"}}, "", false)
	test.Tap(findButton(t, w.Canvas().Overlays().Top(), "Submit"))
	waitFor(t, func() bool { return len(w.Canvas().Overlays().List()) == 2 }) // the draft again, and the message
	test.Tap(findButton(t, w.Canvas().Overlays().Top(), "OK"))
	waitFor(t, func() bool { return len(w.Canvas().Overlays().List()) == 1 })
	test.Tap(findButton(t, w.Canvas().Overlays().Top(), "Submit"))
	for _, want := range []string{"7", "8"} {
		select {
		case body := <-versions:
			if !strings.Contains(body, want) {
				t.Errorf("submitted %s, want version %s", body, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not submitted")
		}
	}
}

func TestFindOnHub(t *testing.T) {
	number := 2731
	predicted := "2026-03-12T00:00:10Z"
	report := &jsonReport{}
	report.ReportData.Event = jsonEventDate{Date: "2026-03-11", PredictedTimeAtSiteUtc: &predicted}
	report.ReportData.Asteroid = jsonAsteroid{Number: &number, Name: "Cucula"}
	report.ReportData.Star = jsonStar{Catalogue: "UCAC4", Number: "361-172758"}
	report.OptionalData.Submission.Station = "2"
	want := iotahub.CheckRequest{AsteroidID: "2731", AsteroidName: "Cucula", StarCatalog: "UCAC4", StarID: "361-172758",
		ObservedDate: "2026-03-12", Station: "2"}
	if got := hubIdentity(report); got != want {
		t.Errorf("miss: identity = %+v", got)
	}
	report.ReportData.Events = []jsonOccultations{{D: jsonEdge{TimeUtc: "2026-03-11T23:59:59.900Z"}}}
	want.ObservedDate = "2026-03-11"
	path := filepath.Join(t.TempDir(), "report.json")
	data, err := encodeJSONReport(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}

	match := &iotahub.CheckObservation{ObservationID: "match", Status: "submitted"}
	for name, c := range map[string]struct {
		draftID     string
		hub         *fakeHub
		id, matched string
		looked      bool
	}{
		"nothing there":  {"", &fakeHub{}, "", "", true},
		"match":          {"", &fakeHub{found: match}, "", "match", true},
		"own draft":      {"own", &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "draft"}, found: match}, "own", "", false},
		"own, submitted": {"own", &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "submitted", Status: "submitted"}}, "", "own", false},
		"own, deleted":   {"own", &fakeHub{getErr: &iotahub.Error{Status: 404}}, "", "", true},
	} {
		id, found, err := findOnHub(context.Background(), c.hub, c.draftID, path)
		matched := ""
		if found != nil {
			matched = found.ObservationID
		}
		if err != nil || id != c.id || matched != c.matched || (c.hub.checked == want) != c.looked {
			t.Errorf("%s: id %q, match %q, asked %+v, error %v", name, id, matched, c.hub.checked, err)
		}
	}
	if _, _, err := findOnHub(context.Background(), &fakeHub{getErr: errors.New("offline")}, "own", path); err == nil {
		t.Error("an error of the Hub was ignored")
	}
}

// The question offers an update unless the review has started, and always a new report.
func TestHubMatch(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(windowSizeForTest)
	for status, update := range map[string]string{"draft": "Update draft", "submitted": "Update submission", "amended": "Update submission", "locked": ""} {
		for button, want := range map[string]string{update: "obs1", "New report": "", "Cancel": "nothing"} {
			if button == "" {
				continue
			}
			got := "nothing"
			showHubMatch(w, &iotahub.CheckObservation{ObservationID: "obs1", Status: status, WebURL: "https://hub.example.org/x"}, func(id string) { got = id })
			overlay := w.Canvas().Overlays().Top()
			for _, o := range test.LaidOutObjects(overlay) {
				if b, ok := o.(*widget.Button); ok && update == "" && strings.HasPrefix(b.Text, "Update") {
					t.Errorf("%s: offers %s", status, b.Text)
				}
			}
			test.Tap(findButton(t, overlay, button))
			if got != want || w.Canvas().Overlays().Top() != nil {
				t.Errorf("%s, %s: uploads to %q", status, button, got)
			}
		}
	}
}

func TestHubDraftView(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	view := hubDraftView(&iotahub.Observation{
		Files:     map[string]*iotahub.FileVersion{"report": {Filename: "report.json"}, "log": nil},
		Readiness: &iotahub.Readiness{State: "needs_attention", MissingRequired: []string{"log", "observer_email"}},
		Checks: &iotahub.Checks{Findings: []iotahub.Finding{
			{Name: "Near predicted time", Message: "Wrong date.", HowToFix: "Correct it."},
			{Message: "Settled.", Dismissal: &iotahub.Dismissal{}},
		}, Skipped: []iotahub.SkippedCheck{{Name: "Times match the log", Reason: "No log."}, {Name: "File names"}}},
		SubmissionStatus: "draft",
		OWC:              &iotahub.OWC{Resolution: &iotahub.OWCResolution{Reason: "No event found."}},
	}, "No curve.pymovie found", false)
	var shown []string
	for _, o := range test.LaidOutObjects(view) {
		switch o := o.(type) {
		case *widget.Label:
			shown = append(shown, o.Text)
		case *widget.Accordion:
			shown = append(shown, o.Items[0].Title)
		}
	}
	text := strings.Join(shown, "|")
	for _, want := range []string{"Draft, needs attention", "Near predicted time|Wrong date.|Correct it.", "report.json", "Missing|Log",
		"Missing|Observer email", "No event found.", "No curve.pymovie found|Aperture record", "2 checks did not run"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing from %s", want, text)
		}
	}
	if strings.Contains(text, "Settled.") || strings.Contains(text, "Linked to its") {
		t.Errorf("text = %s", text)
	}
}

// A key is remembered only once the Hub has accepted it, and Submit submits the draft.
func TestHubKeyAndSubmit(t *testing.T) {
	const goodKey = "iotahub_0123456789abcdef_secret"
	submitted := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("X-API-Key") != goodKey:
			rw.WriteHeader(http.StatusUnauthorized)
			_, _ = rw.Write([]byte(`{"code":"unknown_api_key","message":"Unknown key"}`))
		case r.Method == http.MethodPost:
			submitted <- r.URL.Path
			_, _ = rw.Write([]byte(`{"observation_id":"obs1","created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z","submission_status":"submitted","web_url":"https://hub.example.org/observations/obs1"}`))
		default:
			_, _ = rw.Write([]byte(`{"observations":[]}`))
		}
	}))
	defer server.Close()

	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(windowSizeForTest)
	prefs := app.Preferences()
	prefs.SetString(prefHubAPIKey, "the production key")
	prefs.SetString(prefHubServer, server.URL)
	keyPref := hubKeyPref(server.URL)

	saved := make(chan bool, 1)
	showHubConnectDialog(w, prefs, "", func() { saved <- true })
	overlay := w.Canvas().Overlays().Top()
	for _, o := range test.LaidOutObjects(overlay) {
		if manual, ok := o.(*widget.Accordion); ok {
			manual.OpenAll()
		}
	}
	entry := findEntry(t, overlay)
	save := findButton(t, overlay, "Save")

	entry.SetText("iotahub_0123456789abcdef_wrong")
	test.Tap(save)
	waitFor(t, func() bool { return !save.Disabled() })
	if prefs.String(keyPref) != "" {
		t.Fatal("a refused key was saved")
	}
	entry.SetText(" " + goodKey + "\n")
	test.Tap(save)
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("the key was not saved")
	}
	if prefs.String(keyPref) != goodKey || prefs.String(prefHubAPIKey) != "the production key" {
		t.Errorf("saved keys = %q, %q", prefs.String(keyPref), prefs.String(prefHubAPIKey))
	}

	client, err := newHubClient(server.URL, goodKey)
	if err != nil {
		t.Fatal(err)
	}
	showHubDraft(w, client, &iotahub.Observation{ObservationID: "obs1", Readiness: &iotahub.Readiness{State: "ready"}}, "", false)
	test.Tap(findButton(t, w.Canvas().Overlays().Top(), "Submit"))
	select {
	case path := <-submitted:
		if !strings.HasSuffix(path, "/obs1/submit") {
			t.Errorf("submit went to %s", path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not submitted")
	}
	waitFor(t, func() bool {
		top := w.Canvas().Overlays().Top()
		if top == nil {
			return false
		}
		submitted, open, submit := false, false, false
		for _, o := range test.LaidOutObjects(top) {
			switch o := o.(type) {
			case *widget.Label:
				submitted = submitted || o.Text == "Submitted"
			case *widget.Button:
				open = open || o.Text == "Open on IOTA Hub"
				submit = submit || o.Text == "Submit"
			}
		}
		return submitted && open && !submit
	})
}

// Connecting shows the Hub's code, waits for the approval and saves the key. An upload
// with a refused key offers to connect again.
func TestHubConnect(t *testing.T) {
	const goodKey = "iotahub_0123456789abcdef_secret"
	collects := 0
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/key-exchange/connect"):
			rw.WriteHeader(http.StatusCreated)
			_, _ = rw.Write([]byte(`{"request_id":"r1","collect_code":"c1","verification_url":"https://hub.example.org/connect","interval":0,"user_code":"BCDF-GHJK"}`))
		case strings.HasSuffix(r.URL.Path, "/r1/collect"):
			if collects++; collects == 1 {
				rw.WriteHeader(http.StatusConflict)
				_, _ = rw.Write([]byte(`{"code":"sign_in_pending","message":"Not yet"}`))
				return
			}
			_, _ = rw.Write([]byte(`{"api_key":"` + goodKey + `","key_id":"k1","expires_at":"x","account":{"email":"a@example.org"}}`))
		default:
			rw.WriteHeader(http.StatusUnauthorized)
			_, _ = rw.Write([]byte(`{"code":"expired_api_key","message":"Expired"}`))
		}
	}))
	defer server.Close()

	var code string
	result, err := connectToHub(context.Background(), server.URL, func(started *iotahub.ConnectStarted) { code = started.UserCode })
	if err != nil || code != "BCDF-GHJK" || result.APIKey != goodKey || collects != 2 {
		t.Fatalf("code %q, %d collects, error %v", code, collects, err)
	}

	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()
	w.Resize(windowSizeForTest)
	saved := make(chan bool, 1)
	if got := hubServer(app.Preferences()); got != "https://api.iota-hub.com" {
		t.Errorf("default server = %s", got)
	}
	showHubConnectDialog(w, app.Preferences(), "", func() { saved <- true })
	for _, o := range test.LaidOutObjects(w.Canvas().Overlays().Top()) {
		if manual, ok := o.(*widget.Accordion); ok {
			manual.OpenAll()
		}
	}
	for _, o := range test.LaidOutObjects(w.Canvas().Overlays().Top()) {
		if e, ok := o.(*widget.Entry); ok && e.Text == iotahub.DefaultBaseURL {
			e.SetText(" " + server.URL + "/ ")
		}
	}
	test.Tap(findButton(t, w.Canvas().Overlays().Top(), "Connect in the browser"))
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("not connected")
	}
	if app.Preferences().String(hubKeyPref(server.URL)) != goodKey || hubServer(app.Preferences()) != server.URL ||
		app.Preferences().String(prefHubAPIKey) != "" {
		t.Error("the key or server was not saved")
	}

	folder := t.TempDir()
	for _, name := range []string{"report.json", "curve.csv"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	showHubUpload(w, app.Preferences(), folder, filepath.Join(folder, "report.json"), filepath.Join(folder, "curve.csv"))
	waitFor(t, func() bool {
		top := w.Canvas().Overlays().Top()
		if top == nil {
			return false
		}
		for _, o := range test.LaidOutObjects(top) {
			if l, ok := o.(*widget.Label); ok && strings.Contains(l.Text, "no longer accepts") {
				return true
			}
		}
		return false
	})
}

// Updating a submission says so, also when the Hub does not count it as an amendment.
func TestHubUpdatedView(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	submitted := &iotahub.Observation{Status: "submitted", SubmissionStatus: "submitted"}
	for updated, want := range map[bool]string{true: "Submission updated", false: "Submitted"} {
		shown := false
		for _, o := range test.LaidOutObjects(hubDraftView(submitted, "", updated)) {
			if label, ok := o.(*widget.Label); ok && label.Text == want {
				shown = true
			}
		}
		if !shown {
			t.Errorf("updated %v: %q is not shown", updated, want)
		}
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func findEntry(t *testing.T, root fyne.CanvasObject) *widget.Entry {
	t.Helper()
	for _, o := range test.LaidOutObjects(root) {
		if e, ok := o.(*widget.Entry); ok {
			return e
		}
	}
	t.Fatal("no entry")
	return nil
}

func TestHubPage(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://iota-hub.com/connect?request=1": true, "http://localhost:4321/connect": true, "http://127.0.0.1:1/x": true,
		"": false, "/connect": false, "http://iota-hub.com/connect": false, "file:///C:/Windows/calc.exe": false,
		"file://server/share/a.exe": false, "ms-settings:about": false, "https:///x": false,
	} {
		if _, err := hubPage(address); (err == nil) != ok {
			t.Errorf("hubPage(%q) error = %v", address, err)
		}
	}
}
