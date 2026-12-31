// Package plot renders the results layout into static Plotly pages.
package plot

import (
	"sort"

	"github.com/blang/semver/v4"
)

// SortVersions sorts semver ascending (a leading "v" is fine); versions that
// are not semver, like master, go last in alphabetical order.
func SortVersions(v []string) {
	sort.SliceStable(v, func(i, j int) bool { return lessVersion(v[i], v[j]) })
}

func lessVersion(a, b string) bool {
	va, errA := semver.ParseTolerant(a)
	vb, errB := semver.ParseTolerant(b)
	switch {
	case errA == nil && errB == nil:
		if c := va.Compare(vb); c != 0 {
			return c < 0
		}
	case errA == nil:
		return true
	case errB == nil:
		return false
	}
	return a < b
}
