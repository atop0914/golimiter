package version

import (
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	// Defaults must be present so the package compiles and runs
	// without ldflags injection.
	if Version == "" {
		t.Error("Version default is empty")
	}
	if GitCommit == "" {
		t.Error("GitCommit default is empty")
	}
	if BuildDate == "" {
		t.Error("BuildDate default is empty")
	}
}

func TestString(t *testing.T) {
	s := String()
	if !strings.HasPrefix(s, "golimiter ") {
		t.Errorf("String() = %q, want prefix %q", s, "golimiter ")
	}
	// Version, commit and build date all appear in the summary.
	for _, part := range []string{Version, GitCommit, BuildDate} {
		if !strings.Contains(s, part) {
			t.Errorf("String() = %q, missing %q", s, part)
		}
	}
}

func TestLDFlagsInjection(t *testing.T) {
	// Simulate what -ldflags -X does at build time. This keeps the
	// release pipeline honest: the exact flag names must match the
	// variables declared in this package.
	Version = "v1.0.0"
	GitCommit = "deadbeef"
	BuildDate = "2026-08-10T00:00:00Z"
	defer func() {
		Version, GitCommit, BuildDate = "dev", "none", "unknown"
	}()

	s := String()
	want := "golimiter v1.0.0 (deadbeef) built 2026-08-10T00:00:00Z"
	if s != want {
		t.Errorf("String() = %q, want %q", s, want)
	}
}
