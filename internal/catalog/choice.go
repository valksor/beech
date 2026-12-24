package catalog

import (
	"maps"
	"slices"
)

// NotChosen are the installed packages that were not read, because a person did not choose them, by marketplace.
func (v View) NotChosen() map[string][]string {
	result := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		if entry := v.packages[key]; entry.pkg.NotChosen {
			result[entry.market] = append(result[entry.market], entry.pkg.Name)
		}
	}
	return result
}
