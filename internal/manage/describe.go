package manage

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// The notes of a hook, which the other views of the commands say too.
const (
	// AsyncNote says what an async hook cannot do.
	AsyncNote = "async: Beech does not wait for it or use its answer, and asyncRewake wakes nobody"
	// SendsData is for a package that has hooks or tools.
	SendsData = "Hooks and tools of this package can send data."
)

// Redact changes each declaration to what a person sees.
func Redact(market pkgformat.Marketplace) {
	lists := [][]pkgformat.Component{market.Unsupported}
	for _, pkg := range market.Packages {
		lists = append(lists, pkg.Components)
	}
	for _, components := range lists {
		for i := range components {
			if declared := components[i].Declaration; declared != nil {
				components[i].Declaration = servers.Shown(declared)
			}
		}
	}
}

// PrintRulesFor lists the rules that already name a package of the new marketplace, so that they apply after a yes.
func PrintRulesFor(out *Lines, home store.Store, snapshot store.Snapshot) {
	market := snapshot.Marketplace.Name
	mentions := configured(out, home).Mentions(func(ref config.Ref) bool {
		return ref.Marketplace == market && has(snapshot, config.Ref{Package: ref.Package, Marketplace: market})
	})
	mentions = slices.DeleteFunc(mentions, func(m config.Mention) bool { return !m.Rule })
	if len(mentions) == 0 {
		return
	}
	line(out, "")
	line(out, "Rules that already name a package of this marketplace, and apply after a yes:")
	for _, mention := range mentions {
		line(out, "  %s: %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
}

var runnable = []string{
	"hook", "portable-hook", "mcp-server", "lsp-server", "monitor", "program", "workflow", "module",
}

// Describe shows what a person approves: what can run, the licenses and what Beech does not support.
func Describe(out *Lines, snapshot store.Snapshot) {
	market := snapshot.Marketplace
	line(out, "Marketplace %s", market.Name)
	if market.Loose {
		line(out, "  The source has no marketplace file. Its skills are one package.")
	}
	if market.Owner != "" {
		line(out, "  owner: %s", market.Owner)
	}
	if market.Description != "" {
		line(out, "  %s", market.Description)
	}
	line(out, "  source: %s", snapshot.Source)
	for _, commit := range snapshot.Commits {
		// The other commits are shown with their packages.
		if commit.Package == "" {
			line(out, "  commit: %s", commit.Commit)
		}
		if commit.Bundle {
			line(out, "  MCP bundle: %s", commitText(commit))
		}
	}
	line(out, "  snapshot: %s", snapshot.ID)
	PrintScanWarnings(out, snapshot.ScanWarnings)
	for _, component := range market.Unsupported {
		line(out, "  not supported: %s %s", component.Kind, component.Name)
	}
	for _, pkg := range market.Packages {
		// A big marketplace has hundreds that are not chosen, so the callers list them in their own way.
		if pkg.NotChosen {
			continue
		}
		line(out, "")
		DescribePackage(out, market.Name, pkg)
		if pkg.Unavailable == "" {
			printNeeds(out, store.PackageDir(snapshot.Dir, market.Name, pkg.Name, pkg.Version), pkg)
		}
	}
	PrintUnchosenDependencies(out, snapshot)
}

// PrintScanWarnings shows findings and coverage limits from the candidate's scan.
func PrintScanWarnings(out *Lines, warnings []string) {
	if len(warnings) > 0 {
		line(out, "Ripwire scan warnings")
		*out = append(*out, warnings...)
	}
}

func DescribePackage(out *Lines, market string, pkg pkgformat.Package) {
	if pkg.NotChosen {
		line(out, "Package %s@%s is %s", pkg.Name, market, pkg.Unavailable)
		return
	}
	if pkg.Unavailable != "" {
		line(out, "Package %s@%s is not available: %s", pkg.Name, market, pkg.Unavailable)
		return
	}
	line(out, "Package %s@%s, version %s", pkg.Name, market, pkg.Version)
	if pkg.Description != "" {
		line(out, "  %s", pkg.Description)
	}
	if pkg.Layout != "" {
		line(out, "  layout: %s", pkg.Layout)
	}
	line(out, "  license: %s", Declared(pkg.License))
	if pkg.Origin != nil {
		line(out, "  %s", originText(pkg.Origin))
	}
	for _, dependency := range pkg.Dependencies {
		line(out, "  %s", dependencyText(dependency))
	}
	describeComponents(out, pkg, true)
	for _, text := range privacyLines(pkg) {
		line(out, "  %s", text)
	}
	for _, item := range pkg.Items {
		if item.InlineShell {
			line(out, "  %s", inlineText(pkg.Name, item))
		}
	}
	for _, item := range pkg.Items {
		for _, file := range item.Executables {
			line(out, "  %s", executableText(pkg.Name, item, file))
		}
	}
	for _, item := range pkg.Items {
		line(out, "  %s", itemText(pkg.Name, item))
	}
	describeComponents(out, pkg, false)
}

// describeComponents lists those that can run, or all the others.
func describeComponents(out *Lines, pkg pkgformat.Package, canRun bool) {
	for _, component := range pkg.Components {
		if slices.Contains(runnable, component.Kind) != canRun {
			continue
		}
		for _, text := range componentLines(pkg, component) {
			line(out, "  %s", text)
		}
	}
}

func dependencyName(dependency pkgformat.Dependency) string {
	return dependency.Name + "@" + dependency.Marketplace
}

func dependencyText(dependency pkgformat.Dependency) string {
	text := "depends on: " + dependencyName(dependency)
	if dependency.Version != "" {
		text += ", version " + dependency.Version
	}
	return text
}

// componentLines describe a component. A hook has one line for each of its handlers.
func componentLines(pkg pkgformat.Package, component pkgformat.Component) []string {
	if component.Kind == pkgformat.KindOption {
		return []string{optionLine(component)}
	}
	if component.Kind == "hook" || component.Kind == "portable-hook" {
		var result []string
		for _, handler := range pkgformat.Handlers(pkg.Only(component)) {
			result = append(result, handlerText(handler))
		}
		if len(result) > 0 {
			return result
		}
		return []string{"not supported: " + describeComponent(component)}
	}
	return []string{componentText(pkg, component)}
}

// handlerText is one readable line of a hook: its event, matcher and command.
func handlerText(handler pkgformat.Handler) string {
	text := "hook " + handler.Name
	if handler.Matcher != "" {
		text += " on " + handler.Matcher
	}
	command := handler.Command
	if len(handler.Args) > 0 {
		command = catalog.ShellLine(append([]string{handler.Command}, handler.Args...))
	}
	if sends := handler.Sends(); sends != "" {
		command = sends
	}
	if command != "" {
		text += ": " + command
	}
	if handler.Unsupported != "" {
		return "not supported: " + text + " (" + handler.Unsupported + ")"
	}
	var marks []string
	if handler.Item != "" {
		marks = append(marks, "after the "+strings.Replace(handler.Item, "/", " ", 1)+" was loaded")
		if handler.Once {
			marks = append(marks, "once")
		}
	}
	if handler.If != "" {
		marks = append(marks, "only if "+handler.If)
	}
	if handler.Timeout > 0 {
		marks = append(marks, fmt.Sprintf("timeout %g s", handler.Timeout))
	}
	if handler.Block {
		marks = append(marks, "blocks when it fails")
	}
	if handler.Async {
		marks = append(marks, AsyncNote)
	}
	if len(marks) > 0 {
		text += " [" + strings.Join(marks, "; ") + "]"
	}
	return "can run: " + text
}

// privacyLines say for a package with items that only a person may run which of its hooks do not run.
func privacyLines(pkg pkgformat.Package) []string {
	if !slices.ContainsFunc(pkg.Items, func(i pkgformat.Item) bool { return i.PersonOnly }) {
		return nil
	}
	var withheld []string
	handlers := pkgformat.Handlers(pkg)
	for _, handler := range handlers {
		if handler.Unsupported == "" && hooks.Withheld(catalog.Hook{Handler: handler, Private: true}) {
			withheld = append(withheld, handler.Name)
		}
	}
	if len(handlers) == 0 && !slices.ContainsFunc(pkg.Components, func(c pkgformat.Component) bool {
		return c.Kind == pkgformat.KindServer
	}) {
		return nil
	}
	result := []string{SendsData}
	if len(withheld) > 0 {
		slices.Sort(withheld)
		result = append(result, "Only a person may run some items of this package, so these hooks run only where a "+
			"person can start them (a host with commands, or Claude Code with the entries of Beech), or when a rule names "+
			"them: "+strings.Join(slices.Compact(withheld), ", "))
	}
	return result
}

func componentText(pkg pkgformat.Package, component pkgformat.Component) string {
	if slices.Contains(runnable, component.Kind) {
		return "can run" + support(pkg, component) + ": " + describeComponent(component)
	}
	return "not supported: " + describeComponent(component)
}

func inlineText(pkg string, item pkgformat.Item) string {
	return fmt.Sprintf("can run: inline shell in the %s %s:%s (%s)", item.Kind, pkg, item.Name,
		cmp.Or(item.File, "marketplace entry"))
}

func executableText(pkg string, item pkgformat.Item, file string) string {
	return fmt.Sprintf("can run: executable file %s in the %s %s:%s", file, item.Kind, pkg, item.Name)
}

func itemText(pkg string, item pkgformat.Item) string {
	if item.Broken != "" {
		return fmt.Sprintf("broken, not offered: %s %s:%s (%s): %s", item.Kind, pkg, item.Name, item.File, item.Broken)
	}
	var marks string
	if item.PersonOnly {
		marks += " [only a person can run it]"
	}
	if len(item.AllowedTools) > 0 {
		marks += " [asks for: " + strings.Join(item.AllowedTools, ", ") + "]"
	}
	if len(item.Servers) > 0 {
		marks += " [MCP servers, not started: " + strings.Join(item.Servers, ", ") + "]"
	}
	// The hooks of an item have lines of their own.
	unsupported := slices.DeleteFunc(slices.Clone(item.Unsupported), func(key string) bool { return key == "hooks" })
	if len(unsupported) > 0 {
		marks += " [not supported: " + strings.Join(unsupported, ", ") + "]"
	}
	return fmt.Sprintf("%s %s:%s%s: %s", item.Kind, pkg, item.Name, marks, item.Description)
}

func support(pkg pkgformat.Package, component pkgformat.Component) string {
	if catalog.Runs(pkg, component) {
		return ""
	}
	return ", not supported yet"
}

func describeComponent(component pkgformat.Component) string {
	text := component.Kind + " " + component.Name
	if component.File != "" {
		text += " (" + component.File + ")"
	}
	if component.Declaration != nil {
		text += ": " + string(servers.Shown(component.Declaration))
	}
	return text
}

// PrintChoosable lists, before a source is added, the packages that were not read and how to choose them.
func PrintChoosable(out *Lines, snapshot store.Snapshot, tooMany bool) {
	names := snapshot.NotChosen()
	if len(names) == 0 {
		return
	}
	line(out, "")
	if tooMany {
		addresses := map[string]bool{}
		for _, pkg := range snapshot.Marketplace.Packages {
			if pkg.NotChosen {
				addresses[pkg.Origin.Address] = true
			}
		}
		line(out, "This marketplace names %d other repositories, more than 10, so none of them was read.", len(addresses))
	} else {
		line(out, "The repositories of these packages were not read, because you did not choose them.")
	}
	line(out, "Their packages: %s", strings.Join(names, ", "))
	line(out, "To choose, add \"--package <name>\" to this command, once for each. "+
		"After a yes, you can also run: beech source choose %s --add <name>", snapshot.Marketplace.Name)
}

// PrintUnchosenDependencies says which chosen packages need one that is not chosen, and the command that adds it.
func PrintUnchosenDependencies(out *Lines, snapshot store.Snapshot) {
	market := snapshot.Marketplace.Name
	unchosen := snapshot.NotChosen()
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Unavailable != "" {
			continue
		}
		for _, dependency := range pkg.Dependencies {
			if dependency.Marketplace == market && slices.Contains(unchosen, dependency.Name) {
				line(out, "%s@%s depends on %s, which is not chosen. To choose it, run: beech source choose %s --add %s",
					pkg.Name, market, dependencyName(dependency), market, dependency.Name)
			}
		}
	}
}

// optionLine is one readable line of a declared option.
func optionLine(component pkgformat.Component) string {
	option := pkgformat.Options(pkgformat.Package{Components: []pkgformat.Component{component}})[0]
	marks := []string{option.Type}
	if option.Required {
		marks = append(marks, "required")
	}
	if option.Sensitive {
		marks = append(marks, "sensitive")
	}
	marks = append(marks, option.Limits()...)
	if option.HasDefault {
		marks = append(marks, "default "+option.Default)
	}
	text := fmt.Sprintf("option %s (%s)", option.Key, strings.Join(marks, ", "))
	for _, part := range []string{option.Title, option.Description} {
		if part != "" {
			text += ": " + part
		}
	}
	if option.Broken != "" {
		return "not supported: " + text + " (" + option.Broken + ")"
	}
	return text
}
