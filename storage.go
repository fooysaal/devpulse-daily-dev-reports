package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const (
	dayPattern    = "[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]"
	diskBlockSize = 4096
)

type storedReportFiles struct {
	Paths []string
	Bytes int64
}

func (s storedReportFiles) Count() string {
	return countOf(len(s.Paths), "report", "reports")
}

func (s storedReportFiles) Size() string {
	if s.Bytes >= 1_000_000 {
		return fmt.Sprintf("%.1f MB", float64(s.Bytes)/1_000_000)
	}
	return fmt.Sprintf("%d KB", (s.Bytes+999)/1_000)
}

func teamReportFiles(dataDir string) storedReportFiles {
	return teamReportFilesBetween(dataDir, "0000-00-00", "9999-99-99")
}

func teamReportFilesBetween(dataDir, from, to string) storedReportFiles {
	var files storedReportFiles
	paths, _ := filepath.Glob(filepath.Join(dataDir, dayPattern, "*.json"))
	for _, path := range paths {
		if day := dayOfReportFile(path); day < from || day > to {
			continue
		}
		if info, err := os.Stat(path); err == nil {
			files.Paths = append(files.Paths, path)
			// Small files still take a whole disk block, so their plain size would promise too little space.
			files.Bytes += (info.Size() + diskBlockSize - 1) / diskBlockSize * diskBlockSize
		}
	}
	return files
}

func dayOfReportFile(path string) string {
	return filepath.Base(filepath.Dir(path))
}

func (s storedReportFiles) delete() error {
	for _, path := range s.Paths {
		if err := ignoreMissing(os.Remove(path)); err != nil {
			return err
		}
		// os.Remove leaves the folder alone while something else is still in it.
		os.Remove(filepath.Dir(path))
	}
	return nil
}

type storagePanel struct {
	All       storedReportFiles
	From      string
	To        string
	Selected  *storedReportFiles
	Error     string
	Reclaimed bool
}

func newStoragePanel(dataDir string, query url.Values) (storagePanel, error) {
	panel := storagePanel{All: teamReportFiles(dataDir), From: query.Get("from"), To: query.Get("to"), Reclaimed: query.Has("reclaimed")}
	if !query.Has("from") && !query.Has("to") {
		if len(panel.All.Paths) > 0 {
			panel.From = dayOfReportFile(panel.All.Paths[0])
		}
		return panel, nil
	}
	if err := checkDateRange(panel.From, panel.To); err != nil {
		return panel, err
	}
	selected := teamReportFilesBetween(dataDir, panel.From, panel.To)
	panel.Selected = &selected
	return panel, nil
}

func checkDateRange(from, to string) error {
	_, fromErr := time.Parse(time.DateOnly, from)
	_, toErr := time.Parse(time.DateOnly, to)
	if fromErr != nil || toErr != nil {
		return errors.New("Choose a first and a last day.")
	}
	if from > to {
		return errors.New("The first day is after the last day.")
	}
	return nil
}

func (t *teamDashboard) reclaimSpace(w http.ResponseWriter, r *http.Request, config Config, manager string) {
	from, to := r.PostFormValue("from"), r.PostFormValue("to")
	err := checkDateRange(from, to)
	if err == nil {
		files := teamReportFilesBetween(t.dataDir, from, to)
		log.Printf("%s deletes %s from %s to %s", manager, files.Count(), from, to)
		err = t.rememberReclaimed(files)
		if err == nil {
			err = files.delete()
		}
	}
	if err != nil {
		t.renderSettings(w, r, config, manager, err.Error())
		return
	}
	http.Redirect(w, r, "/settings?reclaimed#storage", http.StatusSeeOther)
}

// rememberReclaimed keeps the last deleted day, so that the Performers page doesn't mistake deleted days for days without activity.
func (t *teamDashboard) rememberReclaimed(files storedReportFiles) error {
	if len(files.Paths) == 0 {
		return nil
	}
	lastDay := dayOfReportFile(files.Paths[len(files.Paths)-1])
	return updateConfig(t.configPath, func(config *Config) error {
		config.ReclaimedUntil = max(config.ReclaimedUntil, lastDay)
		return nil
	})
}
