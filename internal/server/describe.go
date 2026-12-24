package server

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/valksor/beech/internal/catalog"
)

const (
	// maxDescription is what Claude Code shows of a tool description and of server instructions.
	maxDescription = 2048
	// maxFirstLine is what Codex shows: only the first line, and at most this many characters.
	maxFirstLine = 250
	basicIntro   = "Find skills, commands, agents and tools. " +
		"Call search at the start of each task, then call load for each one that fits."
	// directNote says how a name of Claude in a text maps to a direct tool.
	directNote = "The tools of MCP servers are Beech tools named <server>__<tool>. For a tool that a text names " +
		"mcp__plugin_<package>_<server>__<tool> or mcp__<server>__<tool>, load that name to get the name to call."
)

// entry is one line of the catalog and the number of items that it stands for.
type entry struct {
	line  string
	items int
}

// describe is the catalog that the description of search and the server instructions hold.
// It shortens the descriptions before it leaves out items, because a name alone can still match a task.
func describe(view catalog.View) string {
	var text string
	servers := serverEntries(view)
	for _, width := range []int{100, 70, 50, 30} {
		var hidden int
		if text, hidden = describeWith(view, servers, width); hidden == 0 {
			break
		}
	}
	return text
}

// serverEntries names each offered server with the number of tools of its saved list.
func serverEntries(view catalog.View) []entry {
	var result []entry
	for _, server := range offered(view) {
		count := "tools not listed yet"
		// reason: search reports a list that cannot be read
		if tools, _, saved, _ := savedTools(view, server); saved {
			count = plural(len(tools), kindTool)
		}
		result = append(result, entry{"- " + server.Name + ": " + count, 1})
	}
	return result
}

// describeWith gives each description at most width bytes, and returns the number of items that do not fit.
func describeWith(view catalog.View, servers []entry, width int) (string, int) {
	var skills, packages []entry
	counts := map[string]map[string]int{}
	var labels []string
	total := 0
	for _, item := range view.Items {
		if !item.Offered() {
			continue
		}
		total++
		labels = append(labels, strings.TrimSuffix(item.Name, ":"+item.Info.Name))
		if item.Info.Kind == "skill" {
			skills = append(skills, entry{"- " + item.Name + ": " + short(item.Info.Description, width), 1})
			continue
		}
		label := strings.TrimSuffix(item.Name, ":"+item.Info.Name)
		if counts[label] == nil {
			counts[label] = map[string]int{}
			packages = append(packages, entry{line: label})
		}
		counts[label][item.Info.Kind]++
	}
	for _, server := range offered(view) {
		if !server.Own() {
			labels = append(labels, server.Package)
		}
	}
	var programs []entry
	for _, program := range offeredPrograms(view) {
		name, _, _ := strings.Cut(program.Package, "@")
		labels = append(labels, name)
		programs = append(programs, entry{"- " + program.Tool() + ": " + short(programDescription(program), width), 1})
	}
	total += len(servers) + len(programs)
	if total == 0 {
		return basicIntro + "\nNothing is available here.", 0
	}
	slices.SortFunc(packages, func(a, b entry) int { return strings.Compare(a.line, b.line) })
	for i, pkg := range packages {
		var parts []string
		for _, kind := range []string{"command", "agent"} {
			count := counts[pkg.line][kind]
			if count > 0 {
				parts = append(parts, plural(count, kind))
				packages[i].items += count
			}
		}
		packages[i].line = "- " + pkg.line + ": " + strings.Join(parts, ", ")
	}

	intro := firstLine(labels)
	if view.Direct && len(servers) > 0 {
		intro += "\n" + directNote
	}
	var entries []entry
	if len(skills) > 0 {
		entries = append(append(entries, entry{line: "Skills:"}), skills...)
	}
	if len(packages) > 0 {
		entries = append(append(entries, entry{line: "Commands and agents per package:"}), packages...)
	}
	if len(servers) > 0 {
		entries = append(append(entries, entry{line: "MCP servers:"}), servers...)
	}
	if len(programs) > 0 {
		entries = append(append(entries, entry{line: "Programs:"}), programs...)
	}
	full := intro
	for _, e := range entries {
		full += "\n" + e.line
	}
	if len(full) <= maxDescription {
		return full, 0
	}

	note := func(hidden int) string {
		return fmt.Sprintf("\nNot listed here: %s. search finds them.", plural(hidden, "item"))
	}
	room := maxDescription - len(note(total))
	text, heading, shown := intro, "", 0
	for _, e := range entries {
		if e.items == 0 {
			heading = "\n" + e.line // it is written only with its first line
			continue
		}
		next := heading + "\n" + e.line
		if len(text)+len(next) > room {
			break
		}
		text, heading, shown = text+next, "", shown+e.items
	}
	return text + note(total-shown), total - shown
}

// firstLine names as many packages as fit.
func firstLine(labels []string) string {
	slices.Sort(labels)
	labels = slices.Compact(labels)
	for shown := len(labels); shown > 0; shown-- {
		text := basicIntro + " Packages: " + strings.Join(labels[:shown], ", ")
		if shown < len(labels) {
			text += fmt.Sprintf(" and %d more", len(labels)-shown)
		}
		if text += "."; len(text) <= maxFirstLine {
			return text
		}
	}
	return basicIntro
}

func plural(count int, word string) string {
	if count == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", count, word)
}

// short is one line of at most width bytes, cut between characters.
func short(text string, width int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= width {
		return text
	}
	end := width - len("...")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "..."
}
