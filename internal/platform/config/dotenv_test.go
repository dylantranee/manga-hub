package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

func TestLoadDotEnvIgnoresMissingFile(t *testing.T) {
	err := config.LoadDotEnv(filepath.Join(t.TempDir(), "does-not-exist.env"))
	if err != nil {
		t.Fatalf("LoadDotEnv on missing file: %v", err)
	}
}

func TestLoadDotEnvSetsUnsetVarsAndPreservesExisting(t *testing.T) {
	const (
		unsetKey    = "MANGAHUB_TEST_DOTENV_UNSET"
		existingKey = "MANGAHUB_TEST_DOTENV_EXISTING"
		quotedKey   = "MANGAHUB_TEST_DOTENV_QUOTED"
		emptyKey    = "MANGAHUB_TEST_DOTENV_EMPTY"
	)
	for _, k := range []string{unsetKey, existingKey, quotedKey, emptyKey} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("Unsetenv(%s): %v", k, err)
		}
	}
	t.Setenv(existingKey, "from-shell")

	path := filepath.Join(t.TempDir(), ".env")
	content := `
# comment
` + unsetKey + `=from-file # inline comment
export ` + existingKey + `=from-file
` + quotedKey + `="hello world"
` + emptyKey + `=
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := config.LoadDotEnv(path); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}

	if got := os.Getenv(unsetKey); got != "from-file" {
		t.Errorf("%s = %q, want %q", unsetKey, got, "from-file")
	}
	if got := os.Getenv(existingKey); got != "from-shell" {
		t.Errorf("%s = %q, want %q (existing env must win)", existingKey, got, "from-shell")
	}
	if got := os.Getenv(quotedKey); got != "hello world" {
		t.Errorf("%s = %q, want %q", quotedKey, got, "hello world")
	}
	if got, ok := os.LookupEnv(emptyKey); !ok || got != "" {
		t.Errorf("%s = (%q, %v), want (\"\", true)", emptyKey, got, ok)
	}
}

func TestLoadDotEnvRejectsMalformedLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("NO_EQUALS_HERE\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := config.LoadDotEnv(path); err == nil {
		t.Fatal("expected error for malformed line, got nil")
	}
}
