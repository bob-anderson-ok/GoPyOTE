package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
	iotahub "github.com/skycarl/iota-hub-go"
)

const (
	prefHubAPIKey = "iotaHub.apiKey"
	hubKeysPage   = "https://iota-hub.com/developers/keys"
)

// hubDrafts remembers the draft each results folder was uploaded to, so a corrected
// report goes to the same draft. It lasts until the program closes.
var hubDrafts = map[string]string{}

// hubAPI is the part of the IOTA Hub client that an upload uses.
type hubAPI interface {
	SubmitFiles(context.Context, []iotahub.File, iotahub.SubmitOptions) (*iotahub.SubmitResult, error)
	GetObservation(context.Context, string) (*iotahub.Observation, error)
	ReplaceFile(context.Context, string, iotahub.File) (*iotahub.Observation, error)
	WaitForChecks(context.Context, string, time.Duration, iotahub.Progress) (*iotahub.Observation, error)
}

// newHubClient makes a client for the key. IOTA_HUB_BASE_URL selects a test server.
func newHubClient(key string) (*iotahub.Client, error) {
	options := []iotahub.Option{iotahub.WithUserAgent("GoPyOTE/" + Version)}
	if baseURL := os.Getenv("IOTA_HUB_BASE_URL"); baseURL != "" {
		options = append(options, iotahub.WithBaseURL(baseURL))
	}
	return iotahub.New(key, options...)
}

// hubUploadFiles lists the files of an observation. The Hub takes the log as .txt.
func hubUploadFiles(folder, lightCurvePath string) []iotahub.File {
	files := []iotahub.File{
		{Slot: iotahub.SlotReport, Path: filepath.Join(folder, jsonReportFileName)},
		{Slot: iotahub.SlotLightcurve, Path: lightCurvePath},
	}
	name := strings.TrimSuffix(filepath.Base(lightCurvePath), filepath.Ext(lightCurvePath))
	logPath := filepath.Join(folder, name+".log")
	if _, err := os.Stat(logPath); err == nil {
		files = append(files, iotahub.File{Slot: iotahub.SlotLog, Path: logPath, Name: name + "_log.txt"})
	}
	return files
}

// uploadToHub uploads the files and waits for the Hub's checks. It never submits. With
// the id of an earlier draft it replaces the files there, unless that draft is gone.
func uploadToHub(ctx context.Context, hub hubAPI, draftID string, files []iotahub.File, progress iotahub.Progress) (*iotahub.Observation, error) {
	if draftID != "" {
		draft, err := hub.GetObservation(ctx, draftID)
		var hubError *iotahub.Error
		switch {
		case errors.As(err, &hubError) && hubError.Status == 404:
			draftID = "" // deleted on the Hub: start again
		case err != nil:
			return nil, err
		case draft.SubmissionStatus != "draft":
			return nil, fmt.Errorf("this observation is already submitted; change it on IOTA Hub: %s", draft.WebURL)
		}
	}
	if draftID == "" {
		result, err := hub.SubmitFiles(ctx, files, iotahub.SubmitOptions{NoSubmit: true, Progress: progress})
		if err != nil {
			return nil, err
		}
		return result.Observation, nil
	}
	for _, file := range files {
		progress("Uploading " + filepath.Base(file.Path) + "...")
		if _, err := hub.ReplaceFile(ctx, draftID, file); err != nil {
			return nil, err
		}
	}
	return hub.WaitForChecks(ctx, draftID, 0, progress)
}

// hubDraftReady says whether the Hub would accept the draft's submission.
func hubDraftReady(draft *iotahub.Observation) bool {
	return draft.Readiness != nil && draft.Readiness.State == "ready"
}

// hubDraftText describes the draft and what the Hub's checks found.
func hubDraftText(draft *iotahub.Observation) string {
	var lines []string
	if hubDraftReady(draft) {
		lines = append(lines, "The observation is on IOTA Hub as a draft, and it is ready to submit. A submission cannot be undone.")
	} else {
		lines = append(lines, "The observation is on IOTA Hub as a draft. It needs attention before it can be submitted: "+
			"correct the report and upload it again, or finish the draft on IOTA Hub.")
	}
	if draft.Readiness != nil {
		for _, slot := range draft.Readiness.MissingRequired {
			lines = append(lines, "- Missing file: "+slot)
		}
	}
	if draft.Checks != nil {
		for _, finding := range draft.Checks.Findings {
			if finding.Dismissal == nil {
				lines = append(lines, strings.TrimSpace("- "+finding.Message+" "+finding.HowToFix))
			}
		}
	}
	if iotahub.OWCUnresolved(draft) {
		line := "- Not linked to an Occult Watcher event."
		if reason := draft.OWC.Resolution.Reason; reason != "" {
			line += " " + strings.TrimSuffix(reason, ".") + "."
		}
		lines = append(lines, line+" It can be linked on IOTA Hub, and can be submitted without a link.")
	}
	if skipped := iotahub.SkippedChecks(draft); len(skipped) > 0 {
		names := make([]string, len(skipped))
		for i, check := range skipped {
			names[i] = check.Name
		}
		lines = append(lines, "- Checks that did not run: "+strings.Join(names, ", ")+". They do not block submission.")
	}
	return strings.Join(lines, "\n\n")
}

// showHubKeyDialog asks for an API key, checks it with the Hub and remembers it.
func showHubKeyDialog(w fyne.Window, prefs fyne.Preferences, onSaved func()) {
	entry := widget.NewPasswordEntry()
	entry.SetPlaceHolder("iotahub_...")
	keysURL, _ := url.Parse(hubKeysPage)
	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord

	var dlg dialog.Dialog
	var saveBtn *widget.Button
	saveBtn = widget.NewButton("Save", func() {
		key := strings.TrimSpace(entry.Text)
		client, err := newHubClient(key)
		if err != nil {
			status.SetText(err.Error())
			return
		}
		saveBtn.Disable()
		status.SetText("Checking the key...")
		go func() {
			_, err := client.ListObservations(context.Background(), iotahub.ObservationFilter{SubmissionStatus: "draft", Limit: 1})
			fyne.Do(func() {
				saveBtn.Enable()
				if err != nil {
					status.SetText(err.Error())
					return
				}
				prefs.SetString(prefHubAPIKey, key)
				dlg.Hide()
				if onSaved != nil {
					onSaved()
				}
			})
		}()
	})
	saveBtn.Importance = widget.HighImportance
	removeBtn := widget.NewButton("Remove saved key", func() {
		prefs.RemoveValue(prefHubAPIKey)
		dlg.Hide()
	})
	if prefs.String(prefHubAPIKey) == "" {
		removeBtn.Disable()
	}

	dlg = dialog.NewCustomWithoutButtons("IOTA Hub API key", container.NewVBox(
		container.NewHBox(widget.NewLabel("Create an API key on IOTA Hub and paste it here."), widget.NewHyperlink("Open the API keys page", keysURL)),
		entry, status,
		container.NewHBox(removeBtn, layout.NewSpacer(), widget.NewButton("Cancel", func() { dlg.Hide() }), saveBtn),
	), w)
	dlg.Resize(fyne.NewSize(600, 220))
	dlg.Show()
}

// showHubUpload uploads the saved report with its light curve and log, asking for an
// API key first if there is none.
func showHubUpload(w fyne.Window, prefs fyne.Preferences, folder, lightCurvePath string) {
	key := prefs.String(prefHubAPIKey)
	if key == "" {
		showHubKeyDialog(w, prefs, func() { showHubUpload(w, prefs, folder, lightCurvePath) })
		return
	}
	client, err := newHubClient(key)
	if err != nil {
		dialog.ShowError(err, w)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	status := widget.NewLabel("Uploading...")
	bar := widget.NewProgressBarInfinite()
	busy := dialog.NewCustom("Uploading to IOTA Hub", "Cancel", container.NewVBox(status, bar), w)
	busy.SetOnClosed(cancel)
	busy.Resize(fyne.NewSize(450, 160))
	busy.Show()

	draftID := hubDrafts[folder]
	files := hubUploadFiles(folder, lightCurvePath)
	logAction("Uploading to IOTA Hub")
	go func() {
		draft, err := uploadToHub(ctx, client, draftID, files, func(message string) {
			fyne.Do(func() { status.SetText(message) })
		})
		canceled := ctx.Err() != nil
		fyne.Do(func() {
			busy.Hide()
			var hubError *iotahub.Error
			if errors.As(err, &hubError) && hubError.ObservationID() != "" {
				hubDrafts[folder] = hubError.ObservationID() // the next upload completes it
			}
			switch {
			case canceled:
				logAction("IOTA Hub upload canceled")
			case err != nil:
				logAction(fmt.Sprintf("IOTA Hub upload failed: %v", err))
				dialog.ShowError(fmt.Errorf("the upload to IOTA Hub failed: %w", err), w)
			default:
				hubDrafts[folder] = draft.ObservationID
				logAction("Uploaded to IOTA Hub: " + draft.WebURL)
				showHubDraft(w, client, draft)
			}
		})
	}()
}

// showHubDraft shows an uploaded draft and lets the observer submit it.
func showHubDraft(w fyne.Window, client *iotahub.Client, draft *iotahub.Observation) {
	text := widget.NewLabel(hubDraftText(draft))
	text.Wrapping = fyne.TextWrapWord

	var dlg dialog.Dialog
	buttons := container.NewHBox(layout.NewSpacer(), widget.NewButton("Close", func() { dlg.Hide() }))
	if page, err := url.Parse(draft.WebURL); err == nil && draft.WebURL != "" {
		buttons.Add(widget.NewButton("Open on IOTA Hub", func() {
			if err := fyne.CurrentApp().OpenURL(page); err != nil {
				dialog.ShowError(err, w)
			}
		}))
	}
	if hubDraftReady(draft) {
		var submitBtn *widget.Button
		submitBtn = widget.NewButton("Submit", func() {
			submitBtn.Disable()
			go func() {
				_, err := client.SubmitDraft(context.Background(), draft.ObservationID,
					iotahub.SubmitRequest{Version: draft.Version}, iotahub.NewIdempotencyKey())
				fyne.Do(func() {
					if err != nil {
						submitBtn.Enable()
						dialog.ShowError(fmt.Errorf("the observation was not submitted: %w", err), w)
						return
					}
					logAction("Submitted to IOTA Hub")
					dlg.Hide()
					dialog.ShowInformation("IOTA Hub", "The observation is submitted.", w)
				})
			}()
		})
		submitBtn.Importance = widget.HighImportance
		buttons.Add(submitBtn)
	}
	dlg = dialog.NewCustomWithoutButtons("IOTA Hub", container.NewBorder(nil, buttons, nil, nil, container.NewVScroll(text)), w)
	dlg.Resize(fyne.NewSize(600, 350))
	dlg.Show()
}
