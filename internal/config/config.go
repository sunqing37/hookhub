// Package config holds framework-level (non-source-specific) configuration:
// HTTP server port and logging. Webhook source-specific config (Bugly
// thresholds, Feishu webhooks, etc.) lives inside each source's own package
// (e.g. internal/webhook/bugly).
package config

import (
	"os"
	"strconv"
	"strings"
)

// Config aggregates the runtime knobs that every source shares.
type Config struct {
	Server ServerConfig
	Log    LogConfig
}

// ServerConfig describes the HTTP listener.
type ServerConfig struct {
	Port int
}

// LogConfig describes structured-log output and on-disk rotation.
type LogConfig struct {
	Dir        string // empty = stdout only (no file logging)
	MaxSizeMB  int
	MaxDays    int
	DateFormat string // formatter token, e.g. "yyyy-MM-dd HH:mm:ss"
}

const (
	envPort          = "PORT"
	envLogDir        = "HOOKHUB_LOG_DIR"
	envLogMaxSize    = "HOOKHUB_LOG_MAX_SIZE_MB"
	envLogMaxDays    = "HOOKHUB_LOG_MAX_DAYS"
	envLogDateFormat = "HOOKHUB_LOG_DATE_FORMAT"

	defaultPort          = 8080
	defaultLogMaxSizeMB  = 10
	defaultLogMaxDays    = 7
	defaultLogDateFormat = "yyyy-MM-dd HH:mm:ss"
)

// FromEnv builds a Config from the supplied env getter. Pass nil for os.Getenv.
//
// Returning (*Config, error) preserves room to add validation (e.g. port range)
// without breaking callers.
func FromEnv(getEnv func(string) string) (*Config, error) {
	if getEnv == nil {
		getEnv = os.Getenv
	}
	return &Config{
		Server: ServerConfig{
			Port: optionalInt(getEnv(envPort), defaultPort),
		},
		Log: LogConfig{
			Dir:        strings.TrimSpace(getEnv(envLogDir)),
			MaxSizeMB:  optionalInt(getEnv(envLogMaxSize), defaultLogMaxSizeMB),
			MaxDays:    optionalInt(getEnv(envLogMaxDays), defaultLogMaxDays),
			DateFormat: optionalStr(getEnv(envLogDateFormat), defaultLogDateFormat),
		},
	}, nil
}

func optionalInt(raw string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return v
	}
	return def
}

func optionalStr(raw, def string) string {
	if v := strings.TrimSpace(raw); v != "" {
		return v
	}
	return def
}
