package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacy(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_DATA_HOME", base)
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(base, legacyAppName)
	if err := os.MkdirAll(filepath.Join(legacy, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, legacyAppName+".db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := MigrateLegacy(c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.DBPath); err != nil {
		t.Fatalf("database was not moved to %s: %v", c.DBPath, err)
	}
	if _, err := os.Stat(filepath.Join(c.DataDir, "keys")); err != nil {
		t.Fatal("keys directory was not moved")
	}
	if _, err := os.Stat(legacy); err == nil {
		t.Fatal("old directory should be gone")
	}
	if err := MigrateLegacy(c); err != nil { // second run is a no-op
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	c, _ := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.BaseDir = "relative"
	if c.Validate() == nil {
		t.Fatal("relative base dir must be rejected")
	}
}
