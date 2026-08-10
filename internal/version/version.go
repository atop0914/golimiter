// Package version exposes build-time version information for GoLimiter.
//
// The variables are meant to be overridden at build time via -ldflags,
// typically from the Makefile:
//
//	go build -ldflags "-X github.com/atop0914/golimiter/internal/version.Version=v1.0.0 \
//	                   -X github.com/atop0914/golimiter/internal/version.GitCommit=abc1234 \
//	                   -X github.com/atop0914/golimiter/internal/version.BuildDate=2026-08-10T12:00:00Z" \
//	           -o bin/basic ./examples/basic
//
// When no ldflags are applied the variables fall back to sensible defaults
// so that the package remains usable in plain `go build` / `go test` runs.
package version

import "fmt"

// Version is the semantic version of the library. Overridden by ldflags
// during release builds; defaults to "dev" for unreleased builds.
var Version = "dev"

// GitCommit is the short commit SHA the binary was built from.
// Overridden by ldflags during release builds.
var GitCommit = "none"

// BuildDate is the UTC timestamp of the build, formatted as RFC3339.
// Overridden by ldflags during release builds.
var BuildDate = "unknown"

// String returns a single-line human readable version summary:
//
//	golimiter dev (none) built unknown
func String() string {
	return fmt.Sprintf("golimiter %s (%s) built %s", Version, GitCommit, BuildDate)
}
