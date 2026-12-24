// Package version holds the single release-version string used by the
// management UI and release scripts. The root VERSION file is the source for
// packaging; this default can be overridden with -ldflags -X.
package version

// Version is the ltmesh release version.
var Version = "0.4.0"
