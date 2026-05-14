package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
)

const DefaultDateFormat = "yyyy-MM-dd HH:mm:ss"

// FormatOptions controls how FormattedHandler renders each log line.
type FormatOptions struct {
	// DateFormat defines the timestamp format using common pattern tokens:
	//   yyyy=year  MM=month  dd=day  HH=hour(24h)  hh=hour(12h)  mm=minute  ss=second  SSS=millis
	// Go time layouts (e.g. "2006-01-02 15:04:05") are also accepted as-is.
	// Default: "yyyy-MM-dd HH:mm:ss"
	DateFormat string

	// Level is the minimum log level. Default: slog.LevelInfo.
	Level slog.Leveler
}

// dateFormatReplacer converts common pattern tokens to Go's reference time.
// strings.NewReplacer scans left-to-right and prefers earlier (longer) entries
// at the same position, so "yyyy" is matched before "yy", ".SSS" before "SSS", etc.
//
// NOTE: Go only recognises fractional-second digits (.000) when they follow the
// seconds field (05). Therefore SSS/SS/S must always be used together with ss.
// The replacer auto-inserts the "." so both "ss.SSS" and "ssSSS" work correctly.
var dateFormatReplacer = strings.NewReplacer(
	"yyyy", "2006",
	"yy", "06",
	".SSS", ".000",
	".SS", ".00",
	".S", ".0",
	"SSS", ".000",
	"SS", ".00",
	"MM", "01",
	"dd", "02",
	"HH", "15",
	"hh", "03",
	"mm", "04",
	"ss", "05",
	"S", ".0",
)

// ParseDateFormat converts a common date format pattern (e.g. "yyyy-MM-dd HH:mm:ss")
// to a Go time layout string. If the input is already a Go layout (no known tokens),
// it passes through unchanged.
func ParseDateFormat(pattern string) string {
	return dateFormatReplacer.Replace(pattern)
}

// FormattedHandler is a slog.Handler that outputs lines in the format:
//
//	[2026-05-09 16:39:00] [INFO] [tag] message key=value key=value
//
// The [tag] segment is populated via slog.Logger.With("tag", "xxx") and is
// omitted entirely when empty. All remaining attributes are appended as
// key=value pairs.
type FormattedHandler struct {
	opts   FormatOptions
	writer io.Writer
	mu     *sync.Mutex
	tag    string
	prefix string // dot-separated group prefix
	attrs  []slog.Attr
}

// NewFormattedHandler creates a handler that writes to w.
// Pass nil opts to use defaults.
func NewFormattedHandler(w io.Writer, opts *FormatOptions) *FormattedHandler {
	o := FormatOptions{
		DateFormat: ParseDateFormat(DefaultDateFormat),
		Level:      slog.LevelInfo,
	}
	if opts != nil {
		if opts.DateFormat != "" {
			o.DateFormat = ParseDateFormat(opts.DateFormat)
		}
		if opts.Level != nil {
			o.Level = opts.Level
		}
	}
	return &FormattedHandler{
		opts:   o,
		writer: w,
		mu:     &sync.Mutex{},
	}
}

func (h *FormattedHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.opts.Level.Level()
}

func (h *FormattedHandler) Handle(_ context.Context, r slog.Record) error {
	var buf strings.Builder
	buf.Grow(256)

	// [date]
	buf.WriteByte('[')
	buf.WriteString(r.Time.Format(h.opts.DateFormat))
	buf.WriteString("] ")

	// [LEVEL]
	buf.WriteByte('[')
	buf.WriteString(r.Level.String())
	buf.WriteString("] ")

	// [tag] — omitted when empty
	if h.tag != "" {
		buf.WriteByte('[')
		buf.WriteString(h.tag)
		buf.WriteString("] ")
	}

	// message
	buf.WriteString(r.Message)

	// pre-set attrs (from With)
	for _, a := range h.attrs {
		appendAttr(&buf, h.prefix, a)
	}

	// record attrs
	r.Attrs(func(a slog.Attr) bool {
		appendAttr(&buf, h.prefix, a)
		return true
	})

	buf.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.writer, buf.String())
	return err
}

// WithAttrs returns a new handler carrying the given attributes.
// The special key "tag" is extracted into the [tag] bracket.
func (h *FormattedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := h.clone()
	for _, a := range attrs {
		if a.Key == "tag" {
			c.tag = a.Value.String()
		} else {
			c.attrs = append(c.attrs, a)
		}
	}
	return c
}

func (h *FormattedHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := h.clone()
	if c.prefix != "" {
		c.prefix += "." + name
	} else {
		c.prefix = name
	}
	return c
}

func (h *FormattedHandler) clone() *FormattedHandler {
	return &FormattedHandler{
		opts:   h.opts,
		writer: h.writer,
		mu:     h.mu,
		tag:    h.tag,
		prefix: h.prefix,
		attrs:  append([]slog.Attr(nil), h.attrs...),
	}
}

// appendAttr writes " key=value" (with leading space) to buf.
func appendAttr(buf *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}

	// Flatten group values: group.subKey=subValue
	if a.Value.Kind() == slog.KindGroup {
		gp := a.Key
		if prefix != "" {
			gp = prefix + "." + a.Key
		}
		for _, ga := range a.Value.Group() {
			appendAttr(buf, gp, ga)
		}
		return
	}

	buf.WriteByte(' ')
	if prefix != "" {
		buf.WriteString(prefix)
		buf.WriteByte('.')
	}
	buf.WriteString(a.Key)
	buf.WriteByte('=')

	if a.Value.Kind() == slog.KindString {
		s := a.Value.String()
		if needsQuote(s) {
			fmt.Fprintf(buf, "%q", s)
		} else {
			buf.WriteString(s)
		}
	} else {
		buf.WriteString(a.Value.String())
	}
}

func needsQuote(s string) bool {
	if s == "" {
		return true
	}
	for _, c := range s {
		if c <= ' ' || c == '"' || c == '\\' || c == '=' {
			return true
		}
	}
	return false
}
