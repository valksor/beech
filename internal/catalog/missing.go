package catalog

import (
	"fmt"
	"maps"
	"slices"
)

// MissingOptions says for each package of a marketplace which required option has no value.
func (v View) MissingOptions(market string) []string {
	var result []string
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		if v.packages[key].market != market {
			continue
		}
		for _, option := range v.packages[key].options {
			if why := missing(key, option); why != "" {
				result = append(result, fmt.Sprintf("the package %s: %s", key, why))
			}
		}
	}
	return result
}
