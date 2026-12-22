package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// StaleAfter is how old a job folder must be before a starting worker
// deletes it as a crashed run's leftovers. Far past any job's timeout, so a
// folder still in use - by this worker's last life or by another worker
// sharing the same scratch - is never taken.
const StaleAfter = 24 * time.Hour

// jobDir makes a fresh folder for one attempt at a job.
//
// It is unique per attempt rather than named job-<id>: two workers on one PC
// serving different databases (production and staging) both have a job 1,
// and with a fixed name the second would clear the first's files from under
// it, since a fixed folder has to be emptied first in case a crashed attempt
// left something there.
func jobDir(scratch string, id int64) (string, error) {
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(scratch, fmt.Sprintf("job-%d-", id))
}

// sweepScratch deletes the job folders a crashed worker left behind: a
// finished attempt removes its own, so any job folder older than StaleAfter
// belongs to no one. Anything else in scratch is not the worker's to touch.
func sweepScratch(scratch string, now time.Time) (removed []string, err error) {
	entries, err := os.ReadDir(scratch)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "job-") {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < StaleAfter {
			continue
		}
		dir := filepath.Join(scratch, e.Name())
		if err := os.RemoveAll(dir); err != nil {
			return removed, err
		}
		removed = append(removed, dir)
	}
	return removed, nil
}
