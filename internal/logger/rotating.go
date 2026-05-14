package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RotatingWriter writes to date-stamped log files and automatically rotates
// them by size within a single day. Files older than maxDays are cleaned up
// on each day transition.
//
// File layout (prefix = "bugly"):
//
//	logs/bugly-2026-05-09.log      ← today's active log
//	logs/bugly-2026-05-09.log.1    ← today's first size-based backup
//	logs/bugly-2026-05-08.log      ← yesterday
//	…
//
// It is safe for concurrent use.
type RotatingWriter struct {
	dir     string
	prefix  string
	maxSize int64
	maxDays int
	now     func() time.Time

	mu   sync.Mutex
	file *os.File
	size int64
	date string // "2006-01-02"
}

const dateLayout = "2006-01-02"

// NewRotatingWriter creates a RotatingWriter.
//
//   - dir:          directory to store log files
//   - prefix:       filename prefix (e.g. "bugly" → "bugly-2026-05-09.log")
//   - maxSizeBytes: max size per file before intra-day rotation (0 = unlimited)
//   - maxDays:      delete files older than this many days (0 = keep forever)
func NewRotatingWriter(dir, prefix string, maxSizeBytes int64, maxDays int) (*RotatingWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create log dir %s: %w", dir, err)
	}
	w := &RotatingWriter{
		dir:     dir,
		prefix:  prefix,
		maxSize: maxSizeBytes,
		maxDays: maxDays,
		now:     time.Now,
	}
	if err := w.openForDate(w.today()); err != nil {
		return nil, err
	}
	return w, nil
}

// SetClock injects a deterministic time source (for tests).
func (w *RotatingWriter) SetClock(now func() time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now != nil {
		w.now = now
	}
}

func (w *RotatingWriter) today() string {
	return w.now().Format(dateLayout)
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	today := w.now().Format(dateLayout)

	// Day changed → close current file, open a new dated file, clean old files.
	if today != w.date {
		_ = w.closeLocked()
		if err := w.openForDate(today); err != nil {
			return 0, err
		}
		w.cleanOldFiles()
	}

	// Intra-day size rotation.
	if w.maxSize > 0 && w.size+int64(len(p)) > w.maxSize {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}

	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

// Close closes the underlying file.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closeLocked()
}

func (w *RotatingWriter) closeLocked() error {
	if w.file != nil {
		err := w.file.Close()
		w.file = nil
		return err
	}
	return nil
}

// datePath returns the main log file path for a given date string.
// e.g. "logs/bugly-2026-05-09.log"
func (w *RotatingWriter) datePath(date string) string {
	return filepath.Join(w.dir, fmt.Sprintf("%s-%s.log", w.prefix, date))
}

func (w *RotatingWriter) openForDate(date string) error {
	path := w.datePath(date)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log %s: %w", path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.size = info.Size()
	w.date = date
	return nil
}

// rotateLocked shifts intra-day backups for the current date:
//
//	bugly-2026-05-09.log   → bugly-2026-05-09.log.1
//	bugly-2026-05-09.log.1 → bugly-2026-05-09.log.2
//	…
func (w *RotatingWriter) rotateLocked() error {
	_ = w.closeLocked()

	basePath := w.datePath(w.date)

	// Find the highest existing backup index.
	highest := 0
	for i := 1; ; i++ {
		if _, err := os.Stat(fmt.Sprintf("%s.%d", basePath, i)); os.IsNotExist(err) {
			break
		}
		highest = i
	}

	// Shift from highest down to 1.
	for i := highest; i >= 0; i-- {
		src := basePath
		if i > 0 {
			src = fmt.Sprintf("%s.%d", basePath, i)
		}
		dst := fmt.Sprintf("%s.%d", basePath, i+1)
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}

	w.file = nil
	w.size = 0
	return w.openForDate(w.date)
}

// cleanOldFiles removes log files (and their intra-day backups) whose date
// is older than maxDays from today.
func (w *RotatingWriter) cleanOldFiles() {
	if w.maxDays <= 0 {
		return
	}
	cutoff := w.now().AddDate(0, 0, -w.maxDays).Format(dateLayout)
	pattern := filepath.Join(w.dir, w.prefix+"-*")
	matches, _ := filepath.Glob(pattern)
	for _, m := range matches {
		date := w.extractDate(filepath.Base(m))
		if date != "" && date < cutoff {
			_ = os.Remove(m)
		}
	}
}

// extractDate pulls the date string from a filename like "bugly-2026-05-09.log"
// or "bugly-2026-05-09.log.1". Returns "" if the name doesn't match.
func (w *RotatingWriter) extractDate(name string) string {
	// Expected: "{prefix}-{YYYY-MM-DD}.log" or "{prefix}-{YYYY-MM-DD}.log.N"
	pfx := w.prefix + "-"
	if !strings.HasPrefix(name, pfx) {
		return ""
	}
	rest := name[len(pfx):]
	// rest looks like "2026-05-09.log" or "2026-05-09.log.1"
	if len(rest) < 14 { // "YYYY-MM-DD.log" = 14 chars minimum
		return ""
	}
	date := rest[:10]
	if _, err := time.Parse(dateLayout, date); err != nil {
		return ""
	}
	return date
}
