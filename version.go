// Package workshop holds the version of the Workshop module.
//
// The constants below are owned by `go tool devtool release-local`, which
// sets them when it tags a release. Don't edit them by hand.
package workshop

import "github.com/steading-ai/workshop/version"

const (
	major = 0
	minor = 12
	patch = 0
)

// Version is the module version, such as v0.3.0, without build metadata.
// Binaries report version.WithBuildInfo(workshop.Version()).
func Version() version.Version {
	return version.Version{Major: major, Minor: minor, Patch: patch}
}
