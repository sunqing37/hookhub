package config_test

import (
	"testing"

	"hookhub/internal/config"
)

func TestFromEnv_Defaults(t *testing.T) {
	cfg, err := config.FromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("default port = %d, want 8080", cfg.Server.Port)
	}
	if cfg.Log.MaxSizeMB != 10 {
		t.Errorf("log max size = %d, want 10", cfg.Log.MaxSizeMB)
	}
	if cfg.Log.MaxDays != 7 {
		t.Errorf("log max days = %d, want 7", cfg.Log.MaxDays)
	}
	if cfg.Log.DateFormat != "yyyy-MM-dd HH:mm:ss" {
		t.Errorf("log date fmt = %q", cfg.Log.DateFormat)
	}
	if cfg.Log.Dir != "" {
		t.Errorf("log dir should be empty when unset, got %q", cfg.Log.Dir)
	}
}

func TestFromEnv_Overrides(t *testing.T) {
	stub := map[string]string{
		"PORT":                    "9090",
		"HOOKHUB_LOG_DIR":         "logs",
		"HOOKHUB_LOG_MAX_SIZE_MB": "100",
		"HOOKHUB_LOG_MAX_DAYS":    "30",
		"HOOKHUB_LOG_DATE_FORMAT": "HH:mm:ss",
	}
	cfg, err := config.FromEnv(func(k string) string { return stub[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("port = %d", cfg.Server.Port)
	}
	if cfg.Log.Dir != "logs" {
		t.Errorf("dir = %q", cfg.Log.Dir)
	}
	if cfg.Log.MaxSizeMB != 100 {
		t.Errorf("size = %d", cfg.Log.MaxSizeMB)
	}
	if cfg.Log.MaxDays != 30 {
		t.Errorf("days = %d", cfg.Log.MaxDays)
	}
	if cfg.Log.DateFormat != "HH:mm:ss" {
		t.Errorf("date = %q", cfg.Log.DateFormat)
	}
}
