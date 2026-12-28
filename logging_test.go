package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// IOTA Hub reads the light curve's header between these markers, as in PyOTE's log.
func TestLogCSVHeader(t *testing.T) {
	saved := resultsFolder
	resultsFolder = t.TempDir()
	defer func() { resultsFolder = saved }()
	if err := createActionLog("curve.csv"); err != nil {
		t.Fatal(err)
	}
	logCSVHeader([]string{"# PyMovie Version 4.1.5", "", "# source: 100%.avi"})
	closeActionLog()

	data, err := os.ReadFile(filepath.Join(resultsFolder, "curve.log"))
	if err != nil {
		t.Fatal(err)
	}
	stamp := `\[\S+ \S+\] `
	want := stamp + "=+ file header lines =+\n" + stamp + "# PyMovie Version 4.1.5\n" +
		stamp + "# source: 100%.avi\n" + stamp + "=+ end header lines =+\n"
	if !regexp.MustCompile(want).Match(data) {
		t.Errorf("log = %s", data)
	}
}
