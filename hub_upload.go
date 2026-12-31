package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	iotahub "github.com/skycarl/iota-hub-go"
)

const (
	prefHubAPIKey = "iotaHub.apiKey"
	prefHubServer = "iotaHub.server"
	hubKeysPage   = "https://iota-hub.com/developers/keys"
)

// hubDrafts remembers the draft each results folder was uploaded to, so a corrected
// report goes to the same draft. It lasts until the program closes.
var hubDrafts = map[hubDraftKey]string{}

type hubDraftKey struct{ server, folder string }

// hubAPI is the part of the IOTA Hub client that an upload uses.
type hubAPI interface {
	SubmitFiles(context.Context, []iotahub.File, iotahub.SubmitOptions) (*iotahub.SubmitResult, error)
	GetObservation(context.Context, string) (*iotahub.Observation, error)
	CheckObservation(context.Context, iotahub.CheckRequest) (*iotahub.CheckResponse, error)
	ReplaceFile(context.Context, string, iotahub.File) (*iotahub.Observation, error)
	WaitForChecks(context.Context, string, time.Duration, iotahub.Progress) (*iotahub.Observation, error)
}

// hubServer is the address of the Hub to use, production unless the observer changed it.
func hubServer(prefs fyne.Preferences) string {
	return prefs.StringWithFallback(prefHubServer, iotahub.DefaultBaseURL)
}

// hubKeyPref names the saved key of a server. Each server has its own, so a key is
// never sent to another one.
func hubKeyPref(server string) string {
	if server == iotahub.DefaultBaseURL {
		return prefHubAPIKey
	}
	return prefHubAPIKey + "." + server
}

// hubOptions are the options of every client.
func hubOptions(server string) []iotahub.Option {
	return []iotahub.Option{iotahub.WithUserAgent("GoPyOTE/" + Version), iotahub.WithBaseURL(server)}
}

// hubPage parses the address of a page that the server sent. Only web pages are
// opened: https, or http on this computer.
func hubPage(address string) (*url.URL, error) {
	page, err := url.Parse(address)
	if err != nil || page.Hostname() == "" {
		return nil, fmt.Errorf("the server sent an address that is not a web page: %q", address)
	}
	host := page.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if page.Scheme != "https" && (page.Scheme != "http" || !local) {
		return nil, fmt.Errorf("the server sent an address that is not a web page: %q", address)
	}
	return page, nil
}

// newHubClient makes a client for the key.
func newHubClient(server, key string) (*iotahub.Client, error) {
	return iotahub.New(key, hubOptions(server)...)
}

// connectToHub gets a key for this computer. show is called with the code that the
// observer compares and approves in the browser.
func connectToHub(ctx context.Context, server string, show func(*iotahub.ConnectStarted)) (*iotahub.KeyExchangeResult, error) {
	client, err := iotahub.NewWithoutKey(hubOptions(server)...)
	if err != nil {
		return nil, err
	}
	started, err := client.KeyExchangeConnectStart(ctx, "gopyote")
	if err != nil {
		return nil, err
	}
	if _, err := hubPage(started.VerificationURL); err != nil {
		return nil, err
	}
	show(started)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(started.Interval) * time.Second):
		}
		result, err := client.KeyExchangeSignInCollect(ctx, started.RequestID, started.CollectCode)
		var hubError *iotahub.Error
		if errors.As(err, &hubError) && hubError.Code == "sign_in_pending" {
			continue
		}
		return result, err
	}
}

// hubMaxApertureBytes is the Hub's size limit for an aperture record.
const hubMaxApertureBytes = 500 << 20

// hubUploadFiles lists the files of an observation, under the name of its report. The
// log and the aperture record (PyMovie's .pymovie or Tangra's .lc, saved with the light
// curve) are left out if there are none; apertureNote then says why there is no record.
func hubUploadFiles(folder, reportPath, lightCurvePath string) (files []iotahub.File, apertureNote string) {
	stem := strings.TrimSuffix(filepath.Base(reportPath), filepath.Ext(reportPath))
	files = []iotahub.File{
		{Slot: iotahub.SlotReport, Path: reportPath},
		{Slot: iotahub.SlotLightcurve, Path: lightCurvePath, Name: stem + ".csv"},
	}
	name := strings.TrimSuffix(filepath.Base(lightCurvePath), filepath.Ext(lightCurvePath))
	logPath := filepath.Join(folder, name+".log")
	if _, err := os.Stat(logPath); err == nil {
		files = append(files, iotahub.File{Slot: iotahub.SlotLog, Path: logPath, Name: stem + ".pyote_log.txt"})
	}
	name = strings.TrimSuffix(name, "-NetSignalAdded") // GoPyOTE's copy of a Tangra light curve
	beside := filepath.Join(filepath.Dir(lightCurvePath), name)
	apertureNote = "No " + name + ".pymovie or " + name + ".lc found"
	for _, path := range []string{beside + ".pymovie", beside + ".lc"} {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		if info.Size() > hubMaxApertureBytes {
			apertureNote = "Not uploaded, over 500 MB: " + filepath.Base(path)
			logAction("Not uploaded, over 500 MB: " + path)
			continue
		}
		files = append(files, iotahub.File{Slot: iotahub.SlotApertureRecord, Path: path, Name: stem + filepath.Ext(path)})
		return files, ""
	}
	return files, apertureNote
}

// hubIdentity is what the Hub recognizes the report's observation by. The date is that
// of D, or of the predicted time for a miss, as the Hub reads it.
func hubIdentity(r *jsonReport) iotahub.CheckRequest {
	d := &r.ReportData
	identity := iotahub.CheckRequest{
		AsteroidName: d.Asteroid.Name,
		StarCatalog:  d.Star.Catalogue,
		StarID:       d.Star.Number,
		ObservedDate: d.Event.Date,
		Station:      r.OptionalData.Submission.Station,
	}
	if d.Asteroid.Number != nil {
		identity.AsteroidID = strconv.Itoa(*d.Asteroid.Number)
	}
	observed := ""
	if len(d.Events) > 0 {
		observed = d.Events[0].D.TimeUtc
	} else if d.Event.PredictedTimeAtSiteUtc != nil {
		observed = *d.Event.PredictedTimeAtSiteUtc
	}
	if date, _, dated := strings.Cut(observed, "T"); dated {
		identity.ObservedDate = date
	}
	return identity
}

// findOnHub looks for the report's observation on the Hub. The draft this program made
// for it is simply updated: its id is returned. Any other match is the observer's to
// decide on. Without either, the upload is a new report.
func findOnHub(ctx context.Context, hub hubAPI, draftID, reportPath string) (string, *iotahub.CheckObservation, error) {
	if draftID != "" {
		draft, err := hub.GetObservation(ctx, draftID)
		var hubError *iotahub.Error
		switch {
		case errors.As(err, &hubError) && hubError.Status == 404: // deleted on the Hub
		case err != nil:
			return "", nil, err
		case draft.SubmissionStatus == "draft":
			return draftID, nil, nil
		default:
			return "", &iotahub.CheckObservation{ObservationID: draftID, Status: draft.Status, WebURL: draft.WebURL}, nil
		}
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return "", nil, err
	}
	var report jsonReport
	if err := json.Unmarshal(data, &report); err != nil {
		return "", nil, err
	}
	found, err := hub.CheckObservation(ctx, hubIdentity(&report))
	if err != nil {
		return "", nil, err
	}
	return "", found.Observation, nil
}

// uploadToHub uploads the files and waits for the Hub's checks. It never submits. With
// the id of an observation it replaces the files there, instead of making a new draft.
func uploadToHub(ctx context.Context, hub hubAPI, id string, files []iotahub.File, progress iotahub.Progress) (*iotahub.Observation, error) {
	if id == "" {
		result, err := hub.SubmitFiles(ctx, files, iotahub.SubmitOptions{NoSubmit: true, Progress: progress})
		if err != nil {
			return nil, err
		}
		return hubChecked(ctx, hub, result.Observation, progress)
	}
	existing, err := hub.GetObservation(ctx, id)
	if err != nil {
		return nil, err
	}
	// The report goes first: if it describes another observation than the submitted one,
	// the Hub refuses it and nothing has changed.
	for i, file := range files {
		if file.Slot == iotahub.SlotApertureRecord && sameFile(file, existing.Files[file.Slot]) {
			continue // it can be large
		}
		progress("Uploading " + filepath.Base(file.Path) + "...")
		if _, err := hub.ReplaceFile(ctx, id, file); err != nil {
			if i > 0 {
				err = fmt.Errorf("%w: %w", errHubPartial, err)
			}
			return nil, err
		}
	}
	draft, err := hub.WaitForChecks(ctx, id, 0, progress)
	if err != nil {
		return nil, err
	}
	return hubChecked(ctx, hub, draft, progress)
}

// errHubPartial is an update that stopped after the first file.
var errHubPartial = errors.New("only some of the files on IOTA Hub were replaced, upload again to finish")

// hubRecheck is how long to wait for the checks of the last file to start.
var hubRecheck = 2 * time.Second

// hubChecked waits, for up to a minute, while the draft only has the result of checks
// that ran before its last file arrived.
func hubChecked(ctx context.Context, hub hubAPI, draft *iotahub.Observation, progress iotahub.Progress) (*iotahub.Observation, error) {
	for range 30 {
		if draft.Readiness == nil || draft.Readiness.State != "checking" {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(hubRecheck):
		}
		var err error
		if draft, err = hub.WaitForChecks(ctx, draft.ObservationID, 0, progress); err != nil {
			return nil, err
		}
	}
	return draft, nil
}

// sameFile says whether the Hub already has this file: under this name, which follows
// the report, with this size, and not written here since. PyMovie writes a file of the
// same size when only an aperture moved. The five minutes allow for the clock being off.
func sameFile(file iotahub.File, uploaded *iotahub.FileVersion) bool {
	info, err := os.Stat(file.Path)
	if err != nil || uploaded == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339, uploaded.UploadedAt)
	return err == nil && info.ModTime().Add(5*time.Minute).Before(at) &&
		info.Size() == uploaded.SizeBytes && file.Name == uploaded.Filename
}

// hubEventInDoubt says whether the Hub found an Occult Watcher event that disagrees
// with the report, or several that fit it.
func hubEventInDoubt(draft *iotahub.Observation) bool {
	if !iotahub.OWCUnresolved(draft) {
		return false
	}
	status := draft.OWC.Resolution.Status
	return status == "mismatch" || status == "ambiguous"
}

// hubDraftReady says whether the Hub would accept the draft's submission.
func hubDraftReady(draft *iotahub.Observation) bool {
	return draft.Readiness != nil && draft.Readiness.State == "ready"
}

// hubSlots are the files of an upload, in the order the draft screen lists them.
var hubSlots = []struct{ slot, label string }{
	{iotahub.SlotReport, "Report"},
	{iotahub.SlotLightcurve, "Light curve"},
	{iotahub.SlotLog, "Log"},
	{iotahub.SlotApertureRecord, "Aperture record"},
}

// hubText is a wrapped label in the given size.
func hubText(text string, size fyne.ThemeSizeName, bold bool) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	label.SizeName = size
	label.TextStyle.Bold = bold
	return label
}

// hubPanel puts the content on a rounded background, beside an icon.
func hubPanel(icon fyne.Resource, tint color.Color, content ...fyne.CanvasObject) fyne.CanvasObject {
	background := canvas.NewRectangle(tint)
	background.CornerRadius = 8
	side := container.New(layout.NewCustomPaddedLayout(9, 0, 6, 0), container.NewVBox(widget.NewIcon(icon)))
	body := container.New(layout.NewCustomPaddedVBoxLayout(-8), content...)
	return container.NewStack(background, container.NewPadded(container.NewBorder(nil, nil, side, nil, body)))
}

// hubTint is a theme color, faint enough to be a background.
func hubTint(name fyne.ThemeColorName) color.Color {
	r, g, b, _ := theme.Color(name).RGBA()
	return color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 45}
}

// hubDraftView shows the draft and what the Hub's checks found. apertureNote says why
// no aperture record was uploaded, updated that a submitted observation got new files.
func hubDraftView(draft *iotahub.Observation, apertureNote string, updated bool) fyne.CanvasObject {
	view := container.NewVBox()
	section := func(title string) {
		view.Add(hubText(title, theme.SizeNameText, true))
	}
	plain := theme.Color(theme.ColorNameInputBackground)

	switch {
	case updated:
		view.Add(hubPanel(theme.NewSuccessThemedResource(theme.ConfirmIcon()), hubTint(theme.ColorNameSuccess),
			hubText("Submission updated", theme.SizeNameSubHeadingText, true),
			hubText("The submitted observation on IOTA Hub now has these files.", theme.SizeNameText, false)))
	case draft.SubmissionStatus == "submitted":
		view.Add(hubPanel(theme.NewSuccessThemedResource(theme.ConfirmIcon()), hubTint(theme.ColorNameSuccess),
			hubText("Submitted", theme.SizeNameSubHeadingText, true),
			hubText("The observation was submitted to IOTA Hub.", theme.SizeNameText, false)))
	case hubDraftReady(draft):
		text := "Saved on IOTA Hub as a draft. Submit it here or on IOTA Hub."
		if hubEventInDoubt(draft) {
			text = "Saved on IOTA Hub as a draft. Check the Occult Watcher event below, then submit it here or on IOTA Hub."
		}
		view.Add(hubPanel(theme.InfoIcon(), hubTint(theme.ColorNamePrimary),
			hubText("Draft, not submitted yet", theme.SizeNameSubHeadingText, true),
			hubText(text, theme.SizeNameText, false)))
	default:
		view.Add(hubPanel(theme.NewWarningThemedResource(theme.WarningIcon()), hubTint(theme.ColorNameWarning),
			hubText("Draft, needs attention", theme.SizeNameSubHeadingText, true),
			hubText("Saved on IOTA Hub as a draft, not submitted. Correct the report and upload it again, or finish the draft on IOTA Hub.",
				theme.SizeNameText, false)))
	}

	if draft.Checks != nil {
		first := true
		for _, finding := range draft.Checks.Findings {
			if finding.Dismissal != nil {
				continue
			}
			if first {
				if draft.Checks.OpenFindings > 0 {
					section("To fix")
				} else {
					section("To check (does not block submission)")
				}
				first = false
			}
			content := []fyne.CanvasObject{hubText(finding.Name, theme.SizeNameText, true),
				hubText(finding.Message, theme.SizeNameText, false)}
			if finding.HowToFix != "" {
				content = append(content, hubText(finding.HowToFix, theme.SizeNameText, false))
			}
			view.Add(hubPanel(theme.NewWarningThemedResource(theme.WarningIcon()), plain, content...))
		}
	}

	missing := map[string]bool{}
	if draft.Readiness != nil {
		for _, slot := range draft.Readiness.MissingRequired {
			missing[slot] = true
		}
	}
	files := container.New(layout.NewCustomPaddedVBoxLayout(-8))
	addFile := func(label, name string, icon fyne.Resource, importance widget.Importance) {
		value := widget.NewLabel(name)
		value.Truncation = fyne.TextTruncateEllipsis
		value.Importance = importance
		title := container.NewGridWrap(fyne.NewSize(130, widget.NewLabel(label).MinSize().Height), widget.NewLabel(label))
		files.Add(container.NewBorder(nil, nil, container.NewHBox(widget.NewIcon(icon), title), nil, value))
	}
	addMissing := func(label string) {
		addFile(label, "Missing", theme.NewWarningThemedResource(theme.WarningIcon()), widget.WarningImportance)
	}
	for _, s := range hubSlots {
		if missing[s.slot] {
			addMissing(s.label)
		} else if file := draft.Files[s.slot]; file != nil {
			addFile(s.label, file.Filename, theme.NewSuccessThemedResource(theme.ConfirmIcon()), widget.MediumImportance)
		} else if s.slot == iotahub.SlotApertureRecord && apertureNote != "" {
			addFile(s.label, apertureNote, theme.InfoIcon(), widget.MediumImportance)
		}
		delete(missing, s.slot)
	}
	if draft.Readiness != nil {
		for _, item := range draft.Readiness.MissingRequired {
			if missing[item] {
				addMissing(hubItemLabel(item))
			}
		}
	}
	if len(files.Objects) > 0 {
		view.Add(container.New(layout.NewCustomPaddedVBoxLayout(-4), hubText("Files", theme.SizeNameText, true), files))
	}

	if iotahub.OWCUnresolved(draft) {
		content := []fyne.CanvasObject{hubText("Not linked to an Occult Watcher event", theme.SizeNameText, true)}
		if reason := draft.OWC.Resolution.Reason; reason != "" {
			content = append(content, hubText(reason, theme.SizeNameText, false))
		}
		content = append(content, hubText("Optional. It can be linked on IOTA Hub.", theme.SizeNameText, false))
		view.Add(hubPanel(theme.InfoIcon(), plain, content...))
	} else if draft.OWC != nil && draft.OWC.OWCEventID != "" {
		view.Add(hubPanel(theme.NewSuccessThemedResource(theme.ConfirmIcon()), plain,
			hubText("Linked to its Occult Watcher event", theme.SizeNameText, true)))
	}
	if skipped := iotahub.SkippedChecks(draft); len(skipped) > 0 {
		list := container.New(layout.NewCustomPaddedVBoxLayout(-8))
		for _, check := range skipped {
			list.Add(hubText(check.Name+": "+check.Reason, theme.SizeNameText, false))
		}
		title := fmt.Sprintf("%d checks did not run (does not block submission)", len(skipped))
		if len(skipped) == 1 {
			title = "1 check did not run (does not block submission)"
		}
		view.Add(widget.NewAccordion(widget.NewAccordionItem(title, list)))
	}
	return view
}

// hubItemLabel names a missing item that is not a file, such as "asteroid_id".
func hubItemLabel(item string) string {
	if item == "asteroid_id" {
		return "Asteroid number"
	}
	label := strings.ReplaceAll(item, "_", " ")
	if label == "" {
		return label
	}
	return strings.ToUpper(label[:1]) + label[1:]
}

// hubDraftTitle names the observation as the Hub read it from the report.
func hubDraftTitle(draft *iotahub.Observation) string {
	title := draft.Metadata.AsteroidName
	if number := draft.Metadata.AsteroidID; number != "" {
		title = strings.TrimSpace("(" + number + ") " + title)
	}
	if title == "" {
		return "IOTA Hub"
	}
	return "IOTA Hub: " + title
}

// showHubConnectDialog connects this computer to the observer's IOTA Hub account, in
// the browser or with an API key, and remembers the key. note says why it is needed.
func showHubConnectDialog(w fyne.Window, prefs fyne.Preferences, note string, onSaved func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var dlg dialog.Dialog
	save := func(server, key string) {
		prefs.SetString(prefHubServer, server)
		prefs.SetString(hubKeyPref(server), key)
		dlg.Hide()
		if onSaved != nil {
			onSaved()
		}
	}
	status := hubText("", theme.SizeNameText, false)
	fail := func(err error) {
		status.Importance = widget.DangerImportance
		status.SetText(err.Error())
	}
	inform := func(text string) {
		status.Importance = widget.MediumImportance
		status.SetText(text)
	}

	current := hubServer(prefs)
	serverEntry := widget.NewEntry()
	serverEntry.SetText(current)
	enteredServer := func() string {
		if server := strings.TrimRight(strings.TrimSpace(serverEntry.Text), "/"); server != "" {
			return server
		}
		return iotahub.DefaultBaseURL
	}

	code := hubText("", theme.SizeNameHeadingText, true)
	code.Alignment = fyne.TextAlignCenter
	page := widget.NewHyperlink("Open the page again", nil)
	page.Alignment = fyne.TextAlignCenter
	approval := container.NewVBox(code, page)
	approval.Hide()
	var connectBtn *widget.Button
	connectBtn = widget.NewButtonWithIcon("Connect in the browser", theme.LoginIcon(), func() {
		connectBtn.Disable()
		inform("Contacting IOTA Hub...")
		server := enteredServer()
		go func() {
			result, err := connectToHub(ctx, server, func(started *iotahub.ConnectStarted) {
				fyne.Do(func() {
					code.SetText(started.UserCode)
					if address, err := hubPage(started.VerificationURL); err == nil {
						page.SetURL(address)
						_ = fyne.CurrentApp().OpenURL(address) // the link is there if this fails
					}
					approval.Show()
					inform("Sign in to IOTA Hub in the browser, check that it shows this code, and approve.")
				})
			})
			fyne.Do(func() {
				if ctx.Err() != nil {
					return // the dialog is closed
				}
				if err != nil {
					approval.Hide()
					connectBtn.Enable()
					fail(err)
					return
				}
				logAction("Connected to IOTA Hub")
				save(server, result.APIKey)
				if onSaved == nil {
					dialog.ShowInformation("IOTA Hub", "Connected as "+result.Account.Email+".", w)
				}
			})
		}()
	})
	connectBtn.Importance = widget.HighImportance

	entry := widget.NewPasswordEntry()
	entry.SetPlaceHolder("iotahub_...")
	keysURL, _ := url.Parse(hubKeysPage)
	keysLink := widget.NewHyperlink("Open the API keys page", keysURL)
	serverEntry.OnChanged = func(string) { // the page is the production server's
		if enteredServer() == iotahub.DefaultBaseURL {
			keysLink.Show()
		} else {
			keysLink.Hide()
		}
	}
	serverEntry.OnChanged("")
	var saveBtn *widget.Button
	saveBtn = widget.NewButton("Save", func() {
		server := enteredServer()
		key := strings.TrimSpace(entry.Text)
		if key == "" { // change to a server that was connected before
			key = prefs.String(hubKeyPref(server))
		}
		client, err := newHubClient(server, key)
		if err != nil {
			fail(err)
			return
		}
		saveBtn.Disable()
		inform("Checking the key...")
		go func() {
			_, err := client.ListObservations(ctx, iotahub.ObservationFilter{SubmissionStatus: "draft", Limit: 1})
			fyne.Do(func() {
				if ctx.Err() != nil {
					return // the dialog is closed
				}
				saveBtn.Enable()
				if err != nil {
					fail(err)
					return
				}
				save(server, key)
			})
		}()
	})
	manual := widget.NewAccordion(widget.NewAccordionItem("Use an API key instead", container.NewVBox(
		container.NewHBox(widget.NewLabel("Create an API key on IOTA Hub and paste it here."), keysLink),
		container.NewBorder(nil, nil, nil, container.NewVBox(saveBtn),
			widget.NewForm(widget.NewFormItem("API key", entry), widget.NewFormItem("Server", serverEntry))))))

	disconnectBtn := widget.NewButton("Disconnect", func() {
		prefs.RemoveValue(hubKeyPref(current))
		dlg.Hide()
	})
	at := ""
	if current != iotahub.DefaultBaseURL {
		at = " at " + current
	}
	if prefs.String(hubKeyPref(current)) == "" {
		disconnectBtn.Hide()
	} else if note == "" {
		note = "This computer is connected to IOTA Hub" + at + ". Connect again to change the account."
	}
	if note == "" {
		note = "Connect GoPyOTE to your IOTA Hub account" + at + " to upload observations."
	}

	dlg = dialog.NewCustomWithoutButtons("Connect to IOTA Hub", container.NewBorder(nil,
		container.NewHBox(disconnectBtn, layout.NewSpacer(), widget.NewButton("Close", func() { dlg.Hide() })), nil, nil,
		container.NewVScroll(container.NewVBox(hubText(note, theme.SizeNameText, false), container.NewCenter(connectBtn), approval, status, manual)),
	), w)
	dlg.SetOnClosed(cancel)
	dlg.Resize(fyne.NewSize(620, 460))
	dlg.Show()
}

// showHubUpload uploads the saved report with its light curve and log, connecting
// to the Hub first if needed. If the Hub already has the observation, it asks first.
func showHubUpload(w fyne.Window, prefs fyne.Preferences, folder, reportPath, lightCurvePath string) {
	showHubUploadTo(w, prefs, folder, reportPath, lightCurvePath, nil)
}

// showHubUploadTo uploads to the observation the observer chose, "" for a new one. With
// no choice yet it looks for the observation on the Hub.
func showHubUploadTo(w fyne.Window, prefs fyne.Preferences, folder, reportPath, lightCurvePath string, chosen *string) {
	server := hubServer(prefs)
	key := prefs.String(hubKeyPref(server))
	if key == "" {
		showHubConnectDialog(w, prefs, "", func() { showHubUpload(w, prefs, folder, reportPath, lightCurvePath) })
		return
	}
	client, err := newHubClient(server, key)
	if err != nil {
		dialog.ShowError(err, w)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	status := widget.NewLabel("Looking for this observation on IOTA Hub...")
	bar := widget.NewProgressBarInfinite()
	busy := dialog.NewCustom("Uploading to IOTA Hub", "Cancel", container.NewVBox(status, bar), w)
	busy.SetOnClosed(cancel)
	busy.Resize(fyne.NewSize(450, 160))
	busy.Show()

	remembered := hubDraftKey{server, folder}
	draftID := hubDrafts[remembered]
	files, apertureNote := hubUploadFiles(folder, reportPath, lightCurvePath)
	logAction("Uploading to IOTA Hub")
	go func() {
		var id string
		var match *iotahub.CheckObservation
		var err error
		if chosen != nil {
			id = *chosen
		} else {
			id, match, err = findOnHub(ctx, client, draftID, reportPath)
		}
		var draft *iotahub.Observation
		if err == nil && match == nil {
			draft, err = uploadToHub(ctx, client, id, files, func(message string) {
				fyne.Do(func() { status.SetText(message) })
			})
		}
		canceled := ctx.Err() != nil
		fyne.Do(func() {
			busy.Hide()
			var hubError *iotahub.Error
			if errors.As(err, &hubError) && hubError.ObservationID() != "" {
				hubDrafts[remembered] = hubError.ObservationID() // the next upload completes it
			}
			switch {
			case canceled:
				logAction("IOTA Hub upload canceled")
				if errors.Is(err, errHubPartial) {
					dialog.ShowInformation("Upload canceled", "Only some of the files on IOTA Hub were replaced. Upload again to finish.", w)
				}
			case hubError != nil && hubError.Status == 401: // the key expired or was revoked
				logAction(fmt.Sprintf("IOTA Hub refused the key: %v", err))
				showHubConnectDialog(w, prefs, "IOTA Hub no longer accepts this computer's key. Connect again to continue the upload.",
					func() { showHubUpload(w, prefs, folder, reportPath, lightCurvePath) })
			case match != nil:
				logAction("Already on IOTA Hub: " + match.WebURL)
				showHubMatch(w, match, func(id string) {
					showHubUploadTo(w, prefs, folder, reportPath, lightCurvePath, &id)
				})
			case hubError != nil && hubError.Code == "identity_changed":
				logAction(fmt.Sprintf("IOTA Hub refused the update: %v", err))
				dialog.ShowError(errors.New("the submitted observation was not changed, because this report has another asteroid, star, date, "+
					"result or station.\nTo correct one of those, upload it as a new report or ask a coordinator"), w)
			case err != nil:
				logAction(fmt.Sprintf("IOTA Hub upload failed: %v", err))
				dialog.ShowError(fmt.Errorf("the upload to IOTA Hub failed: %w", err), w)
			default:
				hubDrafts[remembered] = draft.ObservationID
				logAction("Uploaded to IOTA Hub: " + draft.WebURL)
				showHubDraft(w, client, draft, apertureNote, draft.SubmissionStatus == "submitted")
			}
		})
	}()
}

// showHubMatch asks what to do about an observation that is already on the Hub. upload is
// called with its id to update it, or with "" for a new report.
func showHubMatch(w fyne.Window, match *iotahub.CheckObservation, upload func(id string)) {
	text, update := "This observation was already submitted to IOTA Hub.", "Update submission"
	switch match.Status {
	case "draft":
		text, update = "This observation is already on IOTA Hub as a draft.", "Update draft"
	case "locked":
		text, update = "This observation was already submitted to IOTA Hub, and its review has started. It can no longer be changed.", ""
	}
	var dlg dialog.Dialog
	choose := func(id string) func() {
		return func() {
			dlg.Hide()
			upload(id)
		}
	}
	buttons := container.NewHBox(layout.NewSpacer(), widget.NewButton("Cancel", func() { dlg.Hide() }))
	if page, err := hubPage(match.WebURL); err == nil {
		buttons.Add(widget.NewButtonWithIcon("Open on IOTA Hub", theme.ComputerIcon(), func() {
			if err := fyne.CurrentApp().OpenURL(page); err != nil {
				dialog.ShowError(err, w)
			}
		}))
	}
	buttons.Add(widget.NewButton("New report", choose("")))
	if update != "" {
		updateBtn := widget.NewButton(update, choose(match.ObservationID))
		updateBtn.Importance = widget.HighImportance
		buttons.Add(updateBtn)
	}
	dlg = dialog.NewCustomWithoutButtons("Already on IOTA Hub", container.NewBorder(nil, buttons, nil, nil, container.NewVBox(
		hubText(text, theme.SizeNameText, true),
		hubText("Nothing has been uploaded yet. Choose New report only for a separate observation, such as a second station.", theme.SizeNameText, false),
	)), w)
	dlg.Resize(fyne.NewSize(620, 220))
	dlg.Show()
}

// showHubDraft shows an uploaded observation, and lets the observer submit a draft.
// updated says that the upload changed a submitted one.
func showHubDraft(w fyne.Window, client *iotahub.Client, draft *iotahub.Observation, apertureNote string, updated bool) {
	var dlg dialog.Dialog
	buttons := container.NewHBox(layout.NewSpacer(), widget.NewButton("Close", func() { dlg.Hide() }))
	if page, err := hubPage(draft.WebURL); err == nil {
		buttons.Add(widget.NewButtonWithIcon("Open on IOTA Hub", theme.ComputerIcon(), func() {
			if err := fyne.CurrentApp().OpenURL(page); err != nil {
				dialog.ShowError(err, w)
			}
		}))
	}
	if draft.SubmissionStatus != "submitted" && hubDraftReady(draft) {
		var submitBtn *widget.Button
		submitBtn = widget.NewButton("Submit", func() {
			submitBtn.Disable()
			go func() {
				submitted, err := client.SubmitDraft(context.Background(), draft.ObservationID,
					iotahub.SubmitRequest{Version: draft.Version}, iotahub.NewIdempotencyKey())
				var current *iotahub.Observation
				var hubError *iotahub.Error
				if errors.As(err, &hubError) && hubError.Code == "stale_version" { // changed on the website since
					current, _ = client.WaitForChecks(context.Background(), draft.ObservationID, 0, nil)
				}
				fyne.Do(func() {
					if current != nil {
						logAction("Not submitted, the draft was changed on IOTA Hub")
						dlg.Hide()
						showHubDraft(w, client, current, apertureNote, false)
						if current.SubmissionStatus != "submitted" {
							dialog.ShowInformation("Not submitted yet", "This draft was changed on IOTA Hub after the upload. Check it, then submit it again.", w)
						}
						return
					}
					if err != nil {
						submitBtn.Enable()
						dialog.ShowError(fmt.Errorf("the observation was not submitted: %w", err), w)
						return
					}
					logAction("Submitted to IOTA Hub")
					dlg.Hide()
					showHubDraft(w, client, submitted, "", false)
				})
			}()
		})
		submitBtn.Importance = widget.HighImportance
		buttons.Add(submitBtn)
	}
	dlg = dialog.NewCustomWithoutButtons(hubDraftTitle(draft),
		container.NewBorder(nil, container.NewVBox(widget.NewSeparator(), buttons), nil, nil, container.NewVScroll(container.New(layout.NewCustomPaddedLayout(0, 0, 0, 14), hubDraftView(draft, apertureNote, updated)))), w)
	dlg.Resize(fyne.NewSize(660, 540))
	dlg.Show()
}
