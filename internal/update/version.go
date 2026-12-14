package update

import (
	"strconv"
	"strings"
)

// Version is a release number, X.Y.Z. A "v" in front is allowed; anything after a "-" or "+" is ignored.
type Version [3]int

// ParseVersion reads a release number. ok is false for anything else, such as "dev".
func ParseVersion(s string) (v Version, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Version{}, false
		}
		v[i] = n
	}
	return v, true
}

// Less tells whether v comes before w.
func (v Version) Less(w Version) bool {
	for i := range v {
		if v[i] != w[i] {
			return v[i] < w[i]
		}
	}
	return false
}

func (v Version) String() string {
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2])
}

// Older tells whether the release number a comes before b. False when either is not a release number.
func Older(a, b string) bool {
	va, okA := ParseVersion(a)
	vb, okB := ParseVersion(b)
	return okA && okB && va.Less(vb)
}
