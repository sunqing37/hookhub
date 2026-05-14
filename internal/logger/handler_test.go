package logger_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"hookhub/internal/logger"
)

func newTestLogger(buf *bytes.Buffer, opts *logger.FormatOptions) *slog.Logger {
	return slog.New(logger.NewFormattedHandler(buf, opts))
}

func TestDefaultFormat(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil)
	log.Info("hello")

	line := buf.String()
	// Should contain [INFO] and the message.
	if !strings.Contains(line, "[INFO]") {
		t.Errorf("missing [INFO]: %s", line)
	}
	if !strings.Contains(line, "hello") {
		t.Errorf("missing message: %s", line)
	}
	// Should NOT have [tag] when no tag set.
	// Count bracket pairs: [date] [level] = 2 pairs of [].
	parts := strings.SplitN(line, "] ", 3)
	if len(parts) < 3 {
		t.Fatalf("unexpected format: %s", line)
	}
	// The 3rd part should start with the message directly, not another bracket.
	if strings.HasPrefix(parts[2], "[") {
		t.Errorf("unexpected [tag] without tag set: %s", line)
	}
}

func TestWithTag(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil).With("tag", "webhook")
	log.Info("event received")

	line := buf.String()
	if !strings.Contains(line, "[webhook]") {
		t.Errorf("missing [webhook] tag: %s", line)
	}
	if !strings.Contains(line, "event received") {
		t.Errorf("missing message: %s", line)
	}
	// "tag" should NOT appear as key=value.
	if strings.Contains(line, "tag=webhook") {
		t.Errorf("tag should not appear as attr: %s", line)
	}
}

func TestAttrsFormatted(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil).With("tag", "test")
	log.Info("request", "method", "POST", "status", 200)

	line := buf.String()
	if !strings.Contains(line, "method=POST") {
		t.Errorf("missing method attr: %s", line)
	}
	if !strings.Contains(line, "status=200") {
		t.Errorf("missing status attr: %s", line)
	}
}

func TestCustomDateFormat_UserPattern(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, &logger.FormatOptions{
		DateFormat: "HH:mm:ss",
	})
	log.Info("short")

	line := buf.String()
	// The date portion between first [ and ] should be 8 chars (HH:MM:SS).
	end := strings.Index(line, "]")
	datePart := line[1:end]
	if len(datePart) != 8 {
		t.Errorf("date part length = %d (%q), want 8", len(datePart), datePart)
	}
}

func TestCustomDateFormat_GoLayout(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, &logger.FormatOptions{
		DateFormat: "2006/01/02",
	})
	log.Info("go layout")

	line := buf.String()
	// Should contain a date like [2026/05/09].
	end := strings.Index(line, "]")
	datePart := line[1:end]
	if len(datePart) != 10 {
		t.Errorf("date part = %q, want 10 chars", datePart)
	}
	if !strings.Contains(datePart, "/") {
		t.Errorf("expected / separator: %s", datePart)
	}
}

func TestParseDateFormat(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"yyyy-MM-dd HH:mm:ss", "2006-01-02 15:04:05"},
		{"yyyy/MM/dd HH:mm:ss", "2006/01/02 15:04:05"},
		{"HH:mm:ss", "15:04:05"},
		{"yy-MM-dd", "06-01-02"},
		// SSS with dot: dot preserved, no duplication.
		{"yyyy-MM-dd HH:mm:ss.SSS", "2006-01-02 15:04:05.000"},
		// SSS without dot: dot auto-inserted.
		{"yyyy-MM-dd HH:mm:ssSSS", "2006-01-02 15:04:05.000"},
		// SS variant.
		{"HH:mm:ss.SS", "15:04:05.00"},
		// Go layout passes through unchanged.
		{"2006-01-02 15:04:05", "2006-01-02 15:04:05"},
		{"15:04:05", "15:04:05"},
	}
	for _, c := range cases {
		got := logger.ParseDateFormat(c.input)
		if got != c.want {
			t.Errorf("ParseDateFormat(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, &logger.FormatOptions{
		Level: slog.LevelWarn,
	})
	log.Info("should be hidden")
	log.Warn("should be visible")

	line := buf.String()
	if strings.Contains(line, "should be hidden") {
		t.Errorf("INFO should be filtered out: %s", line)
	}
	if !strings.Contains(line, "should be visible") {
		t.Errorf("WARN should be visible: %s", line)
	}
}

func TestStringQuoting(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil)
	log.Info("test", "path", "/foo bar/baz")

	line := buf.String()
	// Value with space should be quoted.
	if !strings.Contains(line, `path="/foo bar/baz"`) {
		t.Errorf("expected quoted value: %s", line)
	}
}

func TestEmptyStringQuoted(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil)
	log.Info("test", "key", "")

	line := buf.String()
	if !strings.Contains(line, `key=""`) {
		t.Errorf("empty string should be quoted: %s", line)
	}
}

func TestWithGroup(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil).WithGroup("http")
	log.Info("request", "method", "GET")

	line := buf.String()
	if !strings.Contains(line, "http.method=GET") {
		t.Errorf("expected group prefix: %s", line)
	}
}

func TestPresetAttrs(t *testing.T) {
	var buf bytes.Buffer
	log := newTestLogger(&buf, nil).With("component", "api")
	log.Info("start")

	line := buf.String()
	if !strings.Contains(line, "component=api") {
		t.Errorf("missing preset attr: %s", line)
	}
}
