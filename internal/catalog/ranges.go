package catalog

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

type version struct {
	numbers [3]uint64
	pre     []string
}

type comparator struct {
	op string
	version
}

// versionRange fits a version when all comparators of one of its lists do.
type versionRange [][]comparator

var (
	versionText = regexp.MustCompile(`^v?([0-9xX*]+)(?:\.([0-9xX*]+))?(?:\.([0-9xX*]+))?` +
		`(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	spacedOperator = regexp.MustCompile(`(>=|<=|>|<|=|\^|~)\s+`)
)

// unfit says why the installed version of a package does not fit a range, or nothing. A range that cannot be read
// fits each version, and a note says that.
func unfit(pkg pkgformat.Package, text string) string {
	allowed, ok := readRange(text)
	if !ok {
		return ""
	}
	// A commit can look like a number.
	found, known, ok := readVersion(pkg.Version)
	if pkg.VersionFromCommit || !ok || known == 0 {
		return fmt.Sprintf("has no version that can be compared with %q", text)
	}
	if !allowed.fits(found) {
		return fmt.Sprintf("has the version %s, and it asks for %q", pkg.Version, text)
	}
	return ""
}

// readVersion reads a version that can lack parts, as "1.2" or "1.x". known is how many numbers it has.
func readVersion(text string) (result version, known int, ok bool) {
	parts := versionText.FindStringSubmatch(text)
	if parts == nil {
		return result, 0, false
	}
	open := false
	for i, part := range parts[1:4] {
		if part == "" || part == "x" || part == "X" || part == "*" {
			open = true
			continue
		}
		// A number after an open part means nothing. The size leaves room to add one.
		number, err := strconv.ParseUint(part, 10, 63)
		if err != nil || open {
			return result, 0, false
		}
		result.numbers[i], known = number, i+1
	}
	if parts[4] != "" {
		if known < 3 {
			return result, 0, false
		}
		result.pre = strings.Split(parts[4], ".")
	}
	return result, known, true
}

// readRange reads the forms of npm without the hyphen ranges.
func readRange(text string) (versionRange, bool) {
	var result versionRange
	for alternative := range strings.SplitSeq(text, "||") {
		words := strings.Fields(spacedOperator.ReplaceAllString(alternative, "$1"))
		if len(words) == 0 {
			return nil, false
		}
		var all []comparator
		for _, word := range words {
			rest := strings.TrimLeft(word, "<>=^~")
			found, known, ok := readVersion(rest)
			if !ok {
				return nil, false
			}
			bounds, ok := bounds(word[:len(word)-len(rest)], found, known)
			if !ok {
				return nil, false
			}
			all = append(all, bounds...)
		}
		result = append(result, all)
	}
	return result, true
}

// bounds turns one word of a range into simple comparisons.
func bounds(op string, v version, known int) ([]comparator, bool) {
	// after is the first version that no longer begins with the numbers up to i.
	after := func(i int) version {
		var next version
		copy(next.numbers[:i], v.numbers[:i])
		next.numbers[i] = v.numbers[i] + 1
		return next
	}
	between := func(i int) []comparator { return []comparator{{">=", v}, {"<", after(i)}} }
	switch op {
	case "", "=", "^", "~", ">=", "<=":
		if known == 0 {
			return nil, true
		}
	case ">", "<":
		if known == 0 {
			return nil, false
		}
	default:
		return nil, false
	}
	switch op {
	case "^":
		first := slices.IndexFunc(v.numbers[:known], func(n uint64) bool { return n != 0 })
		if first < 0 {
			first = known - 1
		}
		return between(first), true
	case "~":
		return between(min(known-1, 1)), true
	case ">=", "<":
		return []comparator{{op, v}}, true
	}
	switch {
	case known == 3:
		return []comparator{{cmp.Or(op, "="), v}}, true
	case op == ">":
		return []comparator{{">=", after(known - 1)}}, true
	case op == "<=":
		return []comparator{{"<", after(known - 1)}}, true
	}
	return between(known - 1), true
}

func (r versionRange) fits(v version) bool {
	return slices.ContainsFunc(r, func(all []comparator) bool {
		// As npm does it: a pre-release fits only a list that names a pre-release of the same numbers.
		if len(v.pre) > 0 && !slices.ContainsFunc(all, func(c comparator) bool {
			return len(c.pre) > 0 && c.numbers == v.numbers
		}) {
			return false
		}
		return !slices.ContainsFunc(all, func(c comparator) bool {
			order := compareVersions(v, c.version)
			switch c.op {
			case ">=":
				return order < 0
			case ">":
				return order <= 0
			case "<=":
				return order > 0
			case "<":
				return order >= 0
			}
			return order != 0
		})
	})
}

func compareVersions(a, b version) int {
	if order := slices.Compare(a.numbers[:], b.numbers[:]); order != 0 {
		return order
	}
	if len(a.pre) == 0 || len(b.pre) == 0 {
		return cmp.Compare(len(b.pre), len(a.pre)) // the one without a pre-release is higher
	}
	return slices.CompareFunc(a.pre, b.pre, func(x, y string) int {
		first, errFirst := strconv.ParseUint(x, 10, 64)
		second, errSecond := strconv.ParseUint(y, 10, 64)
		switch {
		case errFirst == nil && errSecond == nil:
			return cmp.Compare(first, second)
		case errFirst == nil:
			return -1
		case errSecond == nil:
			return 1
		}
		return strings.Compare(x, y)
	})
}
