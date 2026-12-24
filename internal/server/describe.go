package server

import (
	"fmt"
	"slices"
	"strings"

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
func serverEntries(view catalog.View) []catalog.Entry {
	var result []catalog.Entry
	for _, server := range offered(view) {
		count := "tools not listed yet"
		// reason: search reports a list that cannot be read
		if tools, _, saved, _ := savedTools(view, server); saved {
			count = catalog.Plural(len(tools), kindTool)
		}
		result = append(result, catalog.Entry{Line: "- " + server.Name + ": " + count, Items: 1})
	}
	return result
}

// describeWith gives each description at most width bytes, and returns the number of items that do not fit.
func describeWith(view catalog.View, servers []catalog.Entry, width int) (string, int) {
	skills, packages := view.ItemEntries(width)
	var labels []string
	total := 0
	for _, item := range view.Items {
		if item.Offered() {
			total++
			labels = append(labels, strings.TrimSuffix(item.Name, ":"+item.Info.Name))
		}
	}
	for _, server := range offered(view) {
		if !server.Own() {
			labels = append(labels, server.Package)
		}
	}
	var programs []catalog.Entry
	for _, program := range offeredPrograms(view) {
		name, _, _ := strings.Cut(program.Package, "@")
		labels = append(labels, name)
		line := "- " + program.Tool() + ": " + catalog.Short(programDescription(program), width)
		programs = append(programs, catalog.Entry{Line: line, Items: 1})
	}
	total += len(servers) + len(programs)
	if total == 0 {
		return basicIntro + "\nNothing is available here.", 0
	}

	intro := firstLine(labels)
	if view.Direct && len(servers) > 0 {
		intro += "\n" + directNote
	}
	var entries []catalog.Entry
	for _, section := range []struct {
		heading string
		lines   []catalog.Entry
	}{
		{"Skills:", skills}, {"Commands and agents per package:", packages}, {"MCP servers:", servers},
		{"Programs:", programs},
	} {
		if len(section.lines) > 0 {
			entries = append(append(entries, catalog.Entry{Line: section.heading}), section.lines...)
		}
	}
	return catalog.Fit(intro, entries, total, maxDescription, func(hidden int) string {
		return fmt.Sprintf("\nNot listed here: %s. search finds them.", catalog.Plural(hidden, "item"))
	})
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
