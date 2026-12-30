package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

// openManager is the manager for the caller of this command.
func openManager() (manage.Manager, error) { return manage.Open(callerFrom(nil)) }

// decide makes a change that needs only a yes, shows it, and asks.
func decide(ctx context.Context, look func(manage.Manager) (*manage.Change, error)) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	change, err := look(m)
	if err != nil {
		return err
	}
	return settle(ctx, change)
}

// settle shows a change, asks its question, and applies it.
func settle(ctx context.Context, change *manage.Change) error {
	printDifference(os.Stdout, change.Diff)
	printLines(os.Stdout, change.Lines)
	if change.Nothing {
		return nil
	}
	started := time.Now()
	if err := confirm(ctx, change.Question); err != nil {
		if errors.Is(err, errNotApproved) {
			change.Decline(started)
		}
		return err
	}
	return tell(change.Apply(ctx, manage.Answer{}))
}

// tell prints what a change says after the yes.
func tell(done manage.Report, err error) error {
	printLines(os.Stdout, done.Lines)
	for _, warning := range done.Warnings {
		// reason: a warning that cannot be printed changes nothing
		_, _ = fmt.Fprintln(os.Stderr, escapeLines("beech: warning: "+warning))
	}
	printLines(os.Stdout, done.After)
	return err
}

func printLines(out io.Writer, lines manage.Lines) {
	for _, text := range lines {
		line(out, "%s", text)
	}
}

// printDifference prints the difference of files, which keeps its spaces.
func printDifference(out io.Writer, lines manage.Lines) {
	for _, text := range lines {
		// reason: as for line
		_, _ = fmt.Fprintln(out, escapeExact(text))
	}
}

// show prints what fill adds.
func show(out io.Writer, fill func(*manage.Lines)) {
	var lines manage.Lines
	fill(&lines)
	printLines(out, lines)
}

type (
	installedPackage = manage.Installed
	missingValue     = manage.Missing
)

// The parts of manage that the other views of the commands use too.
var (
	addedMissing     = manage.AddedMissing
	approvedServers  = manage.ApprovedServers
	declaredPrograms = manage.DeclaredPrograms
	goneValues       = manage.GoneValues
	loginsOf         = manage.LoginsOf
	optionPackages   = manage.OptionPackages
	redact           = manage.Redact
	removeValues     = manage.RemoveValues
	declared         = manage.Declared
	definitionOf     = manage.DefinitionOf
	holder           = manage.Holder
	installedIn      = manage.InstalledIn
	missingValues    = manage.MissingValues
	named            = manage.Named
	optionBinding    = manage.OptionBinding
	ownDefinition    = manage.OwnDefinition
	programNotes     = manage.ProgramNotes
	runs             = manage.Runs
	seemsToNeed      = manage.SeemsToNeed
	serverFrom       = manage.ServerFrom
	sourceText       = manage.SourceText

	grantNotes     = manage.GrantNotes
	hookLines      = manage.HookLines
	isInstalled    = manage.IsInstalled
	loadProject    = manage.LoadProject
	projectNotes   = manage.ProjectNotes
	requiredHooks  = manage.RequiredHooks
	requiredText   = manage.RequiredText
	ruleNotes      = manage.RuleNotes
	unnamedCommand = manage.UnnamedCommand

	namesFixedPaths        = manage.NamesFixedPaths
	projectNamesFixedPaths = manage.ProjectNamesFixedPaths
)

type shownProject = manage.ShownProject

func describe(out io.Writer, snapshot store.Snapshot) {
	show(out, func(l *manage.Lines) { manage.Describe(l, snapshot) })
}

func printChoosable(out io.Writer, snapshot store.Snapshot, tooMany bool) {
	show(out, func(l *manage.Lines) { manage.PrintChoosable(l, snapshot, tooMany) })
}

func printRulesFor(out io.Writer, home store.Store, snapshot store.Snapshot) {
	show(out, func(l *manage.Lines) { manage.PrintRulesFor(l, home, snapshot) })
}

func printDiff(ctx context.Context, out io.Writer, candidate *store.Candidate, old store.Snapshot) (err error) {
	var diff manage.Lines
	err = manage.PrintDiff(ctx, &diff, candidate, old)
	printDifference(out, diff)
	return err
}

func summarize(out io.Writer, home store.Store, old, next store.Snapshot) (err error) {
	show(out, func(l *manage.Lines) { err = manage.Summarize(l, home, old, next) })
	return err
}

func printMissingValues(out io.Writer, missing []missingValue) {
	show(out, func(l *manage.Lines) { manage.PrintMissingValues(l, missing) })
}

func newRuntimes(
	ctx context.Context, out io.Writer, home store.Store, snapshot store.Snapshot,
) (found map[string]config.Runtime, err error) {
	show(out, func(l *manage.Lines) { found, err = manage.NewRuntimes(ctx, l, home, snapshot) })
	return found, err
}

func savedFiles(out io.Writer, home store.Store, fits func(config.Ref) bool) (lists map[string]string) {
	show(out, func(l *manage.Lines) { lists = manage.SavedFiles(l, home, fits) })
	return lists
}

func describePackage(out io.Writer, market string, pkg pkgformat.Package) {
	show(out, func(l *manage.Lines) { manage.DescribePackage(l, market, pkg) })
}

func printApproved(out io.Writer, approved []string) {
	show(out, func(l *manage.Lines) { manage.PrintApproved(l, approved) })
}

func printData(out io.Writer, data []store.DataFolder) {
	show(out, func(l *manage.Lines) { manage.PrintData(l, data) })
}

func printLists(out io.Writer, lists map[string]string) {
	show(out, func(l *manage.Lines) { manage.PrintLists(l, lists) })
}

func printOptions(out io.Writer, packages []string) {
	show(out, func(l *manage.Lines) { manage.PrintOptions(l, packages) })
}

func printPrograms(out io.Writer, programs []string) {
	show(out, func(l *manage.Lines) { manage.PrintPrograms(l, programs) })
}

func printValues(out io.Writer, entries []secrets.Entry) {
	show(out, func(l *manage.Lines) { manage.PrintValues(l, entries) })
}

func report(
	ctx context.Context, out io.Writer, view catalog.View, server catalog.Server, person bool,
) (tools []*mcp.Tool, err error) {
	show(out, func(l *manage.Lines) { tools, err = manage.CheckServer(ctx, l, view, server, person) })
	return tools, err
}

func printChange(out io.Writer, market string, change store.PackageChange) {
	show(out, func(l *manage.Lines) { manage.PrintChange(l, market, change) })
}
