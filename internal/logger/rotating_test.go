package logger_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hookhub/internal/logger"
)

func TestBasicWrite(t *testing.T) {
	dir := t.TempDir()
	w, err := logger.NewRotatingWriter(dir, "app", 4096, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	msg := "hello\n"
	n, err := w.Write([]byte(msg))
	if err != nil || n != len(msg) {
		t.Fatalf("Write() = (%d, %v)", n, err)
	}

	today := time.Now().Format("2006-01-02")
	path := filepath.Join(dir, "app-"+today+".log")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("expected file %s to exist: %v", path, err)
	}
	if string(data) != msg {
		t.Errorf("file content = %q, want %q", data, msg)
	}
}

func TestIntraDaySizeRotation(t *testing.T) {
	dir := t.TempDir()

	// 100 bytes max per file.
	w, err := logger.NewRotatingWriter(dir, "app", 100, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	line := strings.Repeat("A", 60) + "\n" // 61 bytes

	// 1st write (61 bytes): fits.
	if _, err := w.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	// 2nd write (61+61=122 > 100): triggers rotation.
	if _, err := w.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}

	today := time.Now().Format("2006-01-02")
	backup := filepath.Join(dir, "app-"+today+".log.1")
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		t.Errorf("expected backup %s to exist", backup)
	}

	// .1 should contain the first line.
	data, _ := os.ReadFile(backup)
	if string(data) != line {
		t.Errorf("backup content = %q, want first line", string(data))
	}
}

func TestDayTransition(t *testing.T) {
	dir := t.TempDir()
	w, err := logger.NewRotatingWriter(dir, "app", 4096, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	day1 := time.Date(2026, 5, 8, 23, 59, 0, 0, time.Local)
	day2 := time.Date(2026, 5, 9, 0, 1, 0, 0, time.Local)

	w.SetClock(func() time.Time { return day1 })
	if _, err := w.Write([]byte("day1\n")); err != nil {
		t.Fatal(err)
	}

	w.SetClock(func() time.Time { return day2 })
	if _, err := w.Write([]byte("day2\n")); err != nil {
		t.Fatal(err)
	}

	file1 := filepath.Join(dir, "app-2026-05-08.log")
	file2 := filepath.Join(dir, "app-2026-05-09.log")

	d1, err := os.ReadFile(file1)
	if err != nil {
		t.Fatalf("day1 log missing: %v", err)
	}
	if string(d1) != "day1\n" {
		t.Errorf("day1 content = %q", d1)
	}

	d2, err := os.ReadFile(file2)
	if err != nil {
		t.Fatalf("day2 log missing: %v", err)
	}
	if string(d2) != "day2\n" {
		t.Errorf("day2 content = %q", d2)
	}
}

func TestCleanOldFiles(t *testing.T) {
	dir := t.TempDir()
	w, err := logger.NewRotatingWriter(dir, "app", 4096, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Seed old files manually: 5 days ago and 4 days ago.
	old5 := filepath.Join(dir, "app-2026-05-01.log")
	old4 := filepath.Join(dir, "app-2026-05-02.log")
	old4bak := filepath.Join(dir, "app-2026-05-02.log.1")
	recent := filepath.Join(dir, "app-2026-05-05.log")
	for _, f := range []string{old5, old4, old4bak, recent} {
		_ = os.WriteFile(f, []byte("x"), 0o644)
	}

	// Set clock to May 6 and write — this triggers cleanup on day transition.
	day := time.Date(2026, 5, 6, 12, 0, 0, 0, time.Local)
	w.SetClock(func() time.Time { return day })
	if _, err := w.Write([]byte("trigger cleanup\n")); err != nil {
		t.Fatal(err)
	}

	// cutoff = May 6 - 3 days = May 3 → files dated before May 3 should be removed.
	if _, err := os.Stat(old5); !os.IsNotExist(err) {
		t.Error("May 1 file should have been cleaned")
	}
	if _, err := os.Stat(old4); !os.IsNotExist(err) {
		t.Error("May 2 file should have been cleaned")
	}
	if _, err := os.Stat(old4bak); !os.IsNotExist(err) {
		t.Error("May 2 backup should have been cleaned")
	}
	// May 5 is within 3 days of May 6, should be kept.
	if _, err := os.Stat(recent); os.IsNotExist(err) {
		t.Error("May 5 file should have been kept")
	}
}

func TestZeroMaxSize_NoRotation(t *testing.T) {
	dir := t.TempDir()
	w, err := logger.NewRotatingWriter(dir, "app", 0, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte("line\n")); err != nil {
			t.Fatal(err)
		}
	}

	today := time.Now().Format("2006-01-02")
	backup := filepath.Join(dir, "app-"+today+".log.1")
	if _, err := os.Stat(backup); err == nil {
		t.Error("no rotation expected when maxSize=0")
	}
}

func TestCreatesDir(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "sub", "deep")

	w, err := logger.NewRotatingWriter(nested, "app", 4096, 1)
	if err != nil {
		t.Fatalf("expected auto-mkdir, got: %v", err)
	}
	w.Close()
}
