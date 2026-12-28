package main

import (
	"context"
	"errors"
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
	created  []iotahub.File
	options  iotahub.SubmitOptions
	replaced []string
}

func (h *fakeHub) SubmitFiles(_ context.Context, files []iotahub.File, options iotahub.SubmitOptions) (*iotahub.SubmitResult, error) {
	h.created, h.options = files, options
	return &iotahub.SubmitResult{Observation: &iotahub.Observation{ObservationID: "new"}}, nil
}

func (h *fakeHub) GetObservation(context.Context, string) (*iotahub.Observation, error) {
	return h.draft, h.getErr
}

func (h *fakeHub) ReplaceFile(_ context.Context, id string, file iotahub.File) (*iotahub.Observation, error) {
	h.replaced = append(h.replaced, id+"/"+file.Slot)
	return nil, nil
}

func (h *fakeHub) WaitForChecks(_ context.Context, id string, _ time.Duration, _ iotahub.Progress) (*iotahub.Observation, error) {
	return &iotahub.Observation{ObservationID: id}, nil
}

func TestHubUpload(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "curve.log"), []byte("log"), 0644); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(folder, "20240102_428_Monachia_Simpson_POS.json")
	obs := t.TempDir()
	files, note := hubUploadFiles(folder, report, filepath.Join(obs, "curve.csv"))
	if len(files) != 3 || note != "No curve.pymovie or curve.lc found" || files[1].Name != "20240102_428_Monachia_Simpson_POS.csv" ||
		files[2].Slot != iotahub.SlotLog || files[2].Name != "20240102_428_Monachia_Simpson_POS.pyote_log.txt" {
		t.Fatalf("files = %+v", files)
	}
	for _, name := range []string{"curve.lc", "other.pymovie", "curve.pymovie"} {
		if err := os.WriteFile(filepath.Join(obs, name), []byte("record"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	files, note = hubUploadFiles(folder, report, filepath.Join(obs, "curve.csv"))
	if len(files) != 4 || note != "" || files[3].Slot != iotahub.SlotApertureRecord || filepath.Base(files[3].Path) != "curve.pymovie" ||
		files[3].Name != "20240102_428_Monachia_Simpson_POS.pymovie" {
		t.Fatalf("files = %+v", files)
	}
	quiet := func(string) {}
	ctx := context.Background()

	for name, c := range map[string]struct {
		draftID string
		hub     *fakeHub
	}{
		"first upload":  {"", &fakeHub{}},
		"deleted draft": {"old", &fakeHub{getErr: &iotahub.Error{Status: 404}}},
	} {
		draft, err := uploadToHub(ctx, c.hub, c.draftID, files, quiet)
		if err != nil || draft.ObservationID != "new" || len(c.hub.created) != 4 {
			t.Errorf("%s: draft %+v, error %v", name, draft, err)
		}
		if !c.hub.options.NoSubmit {
			t.Errorf("%s: an upload must not submit", name)
		}
	}

	again := &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "draft"}}
	draft, err := uploadToHub(ctx, again, "old", files, quiet)
	if err != nil || draft.ObservationID != "old" || again.created != nil ||
		strings.Join(again.replaced, " ") != "old/report old/lightcurve old/log old/aperture_record" {
		t.Errorf("second upload: draft %+v, replaced %v, error %v", draft, again.replaced, err)
	}

	again = &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "draft",
		Files: map[string]*iotahub.FileVersion{"aperture_record": {SizeBytes: 6}}}}
	if _, err := uploadToHub(ctx, again, "old", files, quiet); err != nil || len(again.replaced) != 3 {
		t.Errorf("the same aperture record was uploaded again: %v, error %v", again.replaced, err)
	}

	submitted := &fakeHub{draft: &iotahub.Observation{SubmissionStatus: "submitted"}}
	if _, err := uploadToHub(ctx, submitted, "old", files, quiet); !errors.Is(err, errHubSubmitted) || submitted.replaced != nil {
		t.Errorf("an upload changed a submitted observation (error %v)", err)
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
	}, "No curve.pymovie found")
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
		"Missing|observer_email", "No event found.", "No curve.pymovie found|Aperture record", "2 checks did not run"} {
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
	showHubDraft(w, client, &iotahub.Observation{ObservationID: "obs1", Readiness: &iotahub.Readiness{State: "ready"}}, "")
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
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0644); err != nil {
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
