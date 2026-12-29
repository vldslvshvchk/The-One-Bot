package updater

import (
	"regexp"
	"strconv"
	"strings"
)

var tagRe = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// ValidTag checks that a GitHub release tag matches vX.Y.Z[-prerelease].
func ValidTag(tag string) bool {
	return tagRe.MatchString(strings.TrimSpace(tag))
}

// ParseSemver parses vX.Y.Z into numeric components and optional prerelease tag.
func ParseSemver(v string) (major, minor, patch int, pre string, ok bool) {
	v = strings.TrimSpace(v)
	if v != "" && !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	m := tagRe.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, 0, "", false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, "", false
	}
	return maj, min, pat, m[4], true
}

// IsNewer reports whether candidate is strictly newer than current.
// Returns false if candidate is invalid or current is a non-semver dev build.
func IsNewer(current, candidate string) bool {
	cmaj, cmin, cpat, cpre, cok := ParseSemver(candidate)
	if !cok {
		return false
	}
	maj, min, pat, pre, ok := ParseSemver(current)
	if !ok {
		return false
	}
	if cmaj != maj {
		return cmaj > maj
	}
	if cmin != min {
		return cmin > min
	}
	if cpat != pat {
		return cpat > pat
	}
	// Release without prerelease is newer than prerelease of the same version.
	if pre != "" && cpre == "" {
		return true
	}
	if pre == "" && cpre != "" {
		return false
	}
	return comparePrerelease(cpre, pre) > 0
}

// comparePrerelease compares SemVer prerelease strings numerically when identifiers are digits.
func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, erra := strconv.Atoi(pa[i])
		nb, errb := strconv.Atoi(pb[i])
		switch {
		case erra == nil && errb == nil:
			if na < nb {
				return -1
			}
			return 1
		case erra == nil:
			return -1
		case errb == nil:
			return 1
		case pa[i] < pb[i]:
			return -1
		default:
			return 1
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}
