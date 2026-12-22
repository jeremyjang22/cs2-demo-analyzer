package worker

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The failure this exists for: a staging worker and the production worker
// on one PC, sharing a scratch folder, each running their own job 1.
func TestJobDirsDoNotCollideAcrossWorkers(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "scratch") // not there yet
	prod, err := jobDir(scratch, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prod, "upload"), []byte("production's demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	staging, err := jobDir(scratch, 1)
	if err != nil {
		t.Fatal(err)
	}
	if staging == prod {
		t.Fatalf("both workers' job 1 got %s", prod)
	}
	if _, err := os.Stat(filepath.Join(prod, "upload")); err != nil {
		t.Fatalf("starting the second job 1 touched the first's files: %v", err)
	}
}

func TestSweepScratchTakesOnlyOldJobFolders(t *testing.T) {
	scratch := t.TempDir()
	now := time.Now()
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(scratch, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	crashed := mk("job-7-123", StaleAfter+time.Hour)
	running := mk("job-8-456", time.Minute) // another worker's, mid-job
	other := mk("not-a-job", 10*StaleAfter)

	removed, err := sweepScratch(scratch, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != crashed {
		t.Fatalf("removed %v, want only %s", removed, crashed)
	}
	for _, keep := range []string{running, other} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("%s was removed", keep)
		}
	}
}

func TestSweepScratchWithNoFolderYet(t *testing.T) {
	removed, err := sweepScratch(filepath.Join(t.TempDir(), "missing"), time.Now())
	if err != nil || removed != nil {
		t.Fatalf("got %v, %v", removed, err)
	}
}
