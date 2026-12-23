package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func unsetTZ(t *testing.T) {
	t.Helper()
	t.Setenv("TZ", "")
	if err := os.Unsetenv("TZ"); err != nil {
		t.Fatal(err)
	}
}

func TestSetDefaultTimezone(t *testing.T) {
	dir := t.TempDir()
	tzFile := filepath.Join(dir, "timezone")
	if err := os.WriteFile(tzFile, []byte("UTC\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("preserves explicit TZ", func(t *testing.T) {
		for _, want := range []string{"Australia/Brisbane", ""} {
			t.Setenv("TZ", want)
			setDefaultTimezone(filepath.Join(dir, "missing"), tzFile)
			if got := os.Getenv("TZ"); got != want {
				t.Fatalf("TZ = %q, want %q", got, want)
			}
		}
	})

	t.Run("localtime symlink wins and reaches shell", func(t *testing.T) {
		zoneFile := filepath.Join(dir, "zoneinfo", "Australia", "Brisbane")
		if err := os.MkdirAll(filepath.Dir(zoneFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(zoneFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "localtime-link")
		if err := os.Symlink(filepath.Join("zoneinfo", "Australia", "Brisbane"), link); err != nil {
			t.Fatal(err)
		}
		unsetTZ(t)
		setDefaultTimezone(link, tzFile)
		if got := os.Getenv("TZ"); got != "Australia/Brisbane" {
			t.Fatalf("TZ = %q, want Australia/Brisbane", got)
		}
		if !slices.Contains(scrubShellEnv(), "TZ=Australia/Brisbane") {
			t.Fatal("detected TZ missing from shell env")
		}
	})

	t.Run("falls back to timezone file", func(t *testing.T) {
		plain := filepath.Join(dir, "localtime-plain")
		if err := os.WriteFile(plain, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		unsetTZ(t)
		setDefaultTimezone(plain, tzFile)
		if got := os.Getenv("TZ"); got != "UTC" {
			t.Fatalf("TZ = %q, want UTC", got)
		}
	})

	t.Run("missing files leave TZ unset", func(t *testing.T) {
		unsetTZ(t)
		setDefaultTimezone(filepath.Join(dir, "missing-a"), filepath.Join(dir, "missing-b"))
		if got, ok := os.LookupEnv("TZ"); ok {
			t.Fatalf("TZ = %q, want unset", got)
		}
	})
}
