// Package version resolves the version string the CLI and the web build report.
package version

import "runtime/debug"

// Resolve reports the release version. An -ldflags override wins; otherwise
// the module version from the build info is used, which is the requested
// version for `go install module@version` and a VCS-stamped pseudo-version
// (e.g. v0.1.1-0.20260903003039-c6c6eb0bb191) for a plain `go build` inside a
// git checkout. Only builds without VCS information — `-buildvcs=false`, or a
// source archive without .git — keep the "dev" default.
func Resolve(override string) string {
	if override != "dev" {
		return override
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return override
}
