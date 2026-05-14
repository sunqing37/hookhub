package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"hookhub/internal/config"
)

func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := `# top comment
export FOO=bar
QUOTED="with spaces"
SINGLE='single'
# inline blank line below

KEY_WITHOUT_EQ
WHITESPACE  =  trim me  
EMPTY=
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"FOO":        "bar",
		"QUOTED":     "with spaces",
		"SINGLE":     "single",
		"WHITESPACE": "trim me",
		"EMPTY":      "",
	} {
		if got := m[k]; got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	if _, exists := m["KEY_WITHOUT_EQ"]; exists {
		t.Errorf("KEY_WITHOUT_EQ should not be present (no '=')")
	}
}

func TestLoadEnvFile_Missing(t *testing.T) {
	if _, err := config.LoadEnvFile(filepath.Join(t.TempDir(), "nope.env")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestApplyToProcess_PreservesExisting(t *testing.T) {
	t.Setenv("X_BUGLY_TEST_KEEP", "old")
	config.ApplyToProcess(map[string]string{
		"X_BUGLY_TEST_KEEP":  "new",
		"X_BUGLY_TEST_FRESH": "fresh",
	}, false)
	if got := os.Getenv("X_BUGLY_TEST_KEEP"); got != "old" {
		t.Errorf("expected to preserve existing value 'old', got %q", got)
	}
	if got := os.Getenv("X_BUGLY_TEST_FRESH"); got != "fresh" {
		t.Errorf("expected fresh value to be set, got %q", got)
	}
}

func TestApplyToProcess_OverrideTrue(t *testing.T) {
	t.Setenv("X_BUGLY_TEST_OVERRIDE", "old")
	config.ApplyToProcess(map[string]string{
		"X_BUGLY_TEST_OVERRIDE": "new",
	}, true)
	if got := os.Getenv("X_BUGLY_TEST_OVERRIDE"); got != "new" {
		t.Errorf("expected override to win, got %q", got)
	}
}
