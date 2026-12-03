// Package workshop holds the version of the Workshop module.
//
// The constants below are owned by `go tool devtool release-local`, which
// sets them when it tags a release. Don't edit them by hand.
package workshop

import "strconv"

const (
	major = 0
	minor = 0
	patch = 0
)

// Version is the module version, such as "v0.3.0".
func Version() string {
	return "v" + strconv.Itoa(major) + "." + strconv.Itoa(minor) + "." + strconv.Itoa(patch)
}
