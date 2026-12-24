package catalog

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Entry is one line of a list of what is offered, and the number of items that it stands for. A heading stands for
// none.
type Entry struct {
	Line  string
	Items int
}

// ItemEntries lists each offered skill, and counts the offered commands and agents per package. A description has at
// most width bytes, and there is none with a width of 0.
func (v View) ItemEntries(width int) (skills, packages []Entry) {
	counts := map[string]map[string]int{}
	var labels []string
	for _, item := range v.Items {
		if !item.Offered() {
			continue
		}
		if item.Info.Kind == "skill" {
			line := "- " + item.Name
			if width > 0 {
				line += ": " + Short(item.Info.Description, width)
			}
			skills = append(skills, Entry{line, 1})
			continue
		}
		label := strings.TrimSuffix(item.Name, ":"+item.Info.Name)
		if counts[label] == nil {
			counts[label] = map[string]int{}
			labels = append(labels, label)
		}
		counts[label][item.Info.Kind]++
	}
	slices.Sort(labels)
	for _, label := range labels {
		entry := Entry{}
		var parts []string
		for _, kind := range []string{"command", "agent"} {
			if count := counts[label][kind]; count > 0 {
				parts = append(parts, Plural(count, kind))
				entry.Items += count
			}
		}
		entry.Line = "- " + label + ": " + strings.Join(parts, ", ")
		packages = append(packages, entry)
	}
	return skills, packages
}

// Fit joins the intro and the lines to a text of at most limit bytes. It leaves out the last lines that do not fit,
// and note says their number, which it also returns. total is the number of items of all entries.
func Fit(intro string, entries []Entry, total, limit int, note func(hidden int) string) (string, int) {
	full := intro
	for _, e := range entries {
		full += "\n" + e.Line
	}
	if len(full) <= limit {
		return full, 0
	}
	room := limit - len(note(total))
	text, heading, shown := intro, "", 0
	for _, e := range entries {
		if e.Items == 0 {
			heading = "\n" + e.Line // it is written only with its first line
			continue
		}
		next := heading + "\n" + e.Line
		if len(text)+len(next) > room {
			break
		}
		text, heading, shown = text+next, "", shown+e.Items
	}
	return text + note(total-shown), total - shown
}

// Plural writes a count of things.
func Plural(count int, word string) string {
	if count == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", count, word)
}

// Short is one line of at most width bytes, cut between characters.
func Short(text string, width int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= width {
		return text
	}
	end := max(width-len("..."), 0)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "..."
}
