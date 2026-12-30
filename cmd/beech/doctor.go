package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/ripscan"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/secrets"
	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

type doctorCheck struct {
	ID      string    `json:"id"`
	Status  string    `json:"status"`
	Message string    `json:"message"`
	Subject string    `json:"subject,omitempty"`
	File    string    `json:"file,omitempty"`
	Seen    time.Time `json:"seen,omitzero"`
}

type doctorReport struct {
	Directory string        `json:"directory"`
	Home      string        `json:"home"`
	Checks    []doctorCheck `json:"checks"`
}

func runDoctor(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	probe := flags.Bool("probe", false, "")
	role := flags.String("role", "", "")
	values, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(values) > 1 {
		return errors.New("doctor accepts at most one directory")
	}
	caller := callerFrom(role)
	if *role == "" {
		caller = callerFrom(nil)
	}
	if len(values) == 1 {
		caller.Dir, caller.DirErr = values[0], nil
	}
	report := examine(ctx, caller, *probe)
	if *asJSON {
		return printJSON(os.Stdout, report)
	}
	line(os.Stdout, "Directory %s", report.Directory)
	line(os.Stdout, "Beech home %s", report.Home)
	for _, check := range report.Checks {
		line(os.Stdout, "%s  %s  %s", check.ID, check.Status, check.Message)
		if check.Subject != "" {
			line(os.Stdout, "  %s", check.Subject)
		}
		if check.File != "" {
			line(os.Stdout, "  %s", check.File)
		}
		if !check.Seen.IsZero() {
			line(os.Stdout, "  Last seen %s", check.Seen.Format(time.RFC3339))
		}
	}
	return nil
}

func examine(ctx context.Context, caller catalog.Caller, probe bool) doctorReport {
	report := doctorReport{Directory: caller.Dir}
	home, err := store.Open()
	if err != nil {
		report.add("home", "invalid", "Use an absolute, accessible Beech home.")
		return report
	}
	report.Home = home.Dir()
	setup := config.ReadSetup(home)
	settings, configErr := setup.Effective(false)
	report.configuration(settings, configErr)
	err = setup.SourceErr
	if err != nil {
		report.add("sources", "invalid", "Beech could not read its installed source records.")
	}
	view := catalog.ResolveFiles(caller, catalog.Files{Home: home, Config: settings, Sources: setup.Sources, Names: setup.Names})
	report.Directory = view.Directory
	if len(view.Problems) > 0 {
		report.add("catalog", "invalid", "Check the selected directory, role, and installed sources with beech show.")
	}
	for _, profile := range settings.Profiles {
		report.profile(profile, view)
	}
	if len(settings.Profiles) == 0 {
		report.add("client", "missing", "Use beech connect to configure a client profile.")
	}
	if count, err := sessions.Open(home); err != nil {
		report.add("host.sessions", "unknown", "Beech could not read all saved host sessions.")
	} else {
		report.add("host.sessions", "saved", fmt.Sprintf("Open host sessions: %d.", count))
	}
	report.executables(ctx, settings, view, probe && configErr == nil)
	report.servers(ctx, home, view, probe && configErr == nil && err == nil)
	return report
}

func (r *doctorReport) add(id, status, message string) *doctorCheck {
	r.Checks = append(r.Checks, doctorCheck{ID: id, Status: status, Message: message})
	return &r.Checks[len(r.Checks)-1]
}

func (r *doctorReport) configuration(settings config.Config, err error) {
	file := filepath.Join(r.Home, "config.json")
	switch {
	case err != nil && settings.Version == 0:
		r.add("config", "invalid", "Repair config.json. No valid saved copy is available.").File = file
	case err != nil:
		r.add("config", "stale", "Beech is using the last valid copy. Restore or repair config.json.").File = file
	default:
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			r.add("config", "missing", "No config.json exists. Start with beech source add or beech connect.").File = file
		} else {
			r.add("config", "ok", "Beech can read its current configuration.").File = file
		}
	}
}

func (r *doctorReport) profile(profile config.Profile, view catalog.View) {
	state, err := connect.InspectIn(r.Home, profile, view.Directory)
	clientStatus := diagnosticStatus(state.Status)
	if err != nil && state.Status == "" {
		clientStatus = "unknown"
	}
	client := r.add("client", clientStatus, "Client MCP configuration. Use beech connect to see the required entry.")
	client.Subject, client.File = profile.ID(), state.File
	if state.LastStart != nil {
		client.Seen = state.LastStart.Time
	}
	hook := r.add("client.hooks", diagnosticStatus(state.HookStatus), "Client hook configuration. Use beech connect to see the required entry.")
	hook.Subject, hook.File = profile.ID(), state.HookFile
	if state.LastHook != nil {
		hook.Seen = state.LastHook.Time
		if state.LastHook.Failure != nil {
			r.add("client.hook_failure", "failed", "Beech recorded a hook failure for this profile.").Subject = profile.ID()
		}
	}
	r.hookCoverage(state, view)
}

func (r *doctorReport) hookCoverage(profile connect.State, view catalog.View) {
	active := view.Hooks()
	requiredCount := 0
	for _, required := range view.Requirements() {
		if !required.Open {
			continue
		}
		for _, event := range required.Events {
			requiredCount++
			found := slices.ContainsFunc(active, func(h catalog.Hook) bool {
				return required.Fits(h) && h.Event == event.Event && h.Matcher == event.Matcher &&
					h.Reason == "" && h.Unsupported == "" && !hooks.Withheld(h)
			})
			if !found || profile.HookStatus == "" || len(gaps([]connect.State{profile}, event.Event)) != 0 {
				r.add("hooks.required", "blocked", "A required hook lacks coverage for this directory and profile.").Subject = profile.ID
				return
			}
		}
	}
	if requiredCount > 0 {
		r.add("hooks.required", "ok", "The required hooks have matching profile entries.").Subject = profile.ID
	}
}

func diagnosticStatus(status string) string {
	switch status {
	case connect.Present:
		return "ok"
	case connect.Host:
		return "host"
	case connect.Missing:
		return "missing"
	case connect.Different:
		return "different"
	default:
		return "unknown"
	}
}

func (r *doctorReport) executables(ctx context.Context, settings config.Config, view catalog.View, probe bool) {
	if file, err := sandbox.Executable(); err != nil {
		r.add("sandbox", "missing", "Install the supported system sandbox.")
	} else {
		check := r.add("sandbox", "unverified", "The sandbox executable exists. Use --probe to check availability.")
		check.File = file
		if probe {
			check.Status, check.Message = "ok", "The sandbox check passed."
			if sandbox.Available() != nil {
				check.Status, check.Message = "failed", "The sandbox check failed. Check the system sandbox setup."
			}
		}
	}
	if file, err := ripscan.Executable(); err != nil {
		r.add("scanner", "missing", "Install the complete Beech bundle or stage the pinned scanner.")
	} else {
		check := r.add("scanner", "unverified", "The bundled scanner exists. Use --probe to verify its integrity.")
		check.File = file
		if probe {
			check.Status, check.Message = "ok", "The bundled scanner passed its integrity check."
			limited, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if ripscan.Verify(limited) != nil {
				check.Status, check.Message = "failed", "Scanner verification failed. Reinstall the complete Beech bundle."
			}
		}
	}
	if len(view.RuntimeProblems) > 0 {
		r.add("runtime.files", "invalid", "One or more runtime files differ from the configuration. Use beech runtime list.")
	}
	for _, name := range slices.Sorted(maps.Keys(settings.Runtimes)) {
		check := r.add("runtime", "unverified", "Use --probe to check the recorded runtime version.")
		check.Subject = name
		if probe {
			runtime := settings.Runtimes[name]
			version, err := launch.Version(ctx, name, runtime.Path)
			check.Status, check.Message = "ok", "The runtime meets its recorded version requirement."
			if err != nil || runtime.Below(version) {
				check.Status, check.Message = "failed", "The runtime check failed. Use beech runtime list to review the recorded program."
			}
		}
	}
}

func (r *doctorReport) servers(ctx context.Context, home store.Store, view catalog.View, probe bool) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		r.add("server.credentials", "unknown", "Beech could not read its credential inventory.")
	}
	for _, server := range view.Servers {
		if !server.Offered() {
			continue
		}
		if err == nil && len(upstream.Missing(server, entries)) != 0 {
			r.add("server.credentials", "missing", "Use beech secret list to check missing server requirements.").Subject = server.Name
		}
		if login := loginOf(entries, server); login != nil {
			check := r.add("server.login", "saved", "Beech has a saved login for this server.")
			check.Subject, check.Seen = server.Name, login.Set
			if !login.Used {
				check.Status, check.Message = "stale", "The saved login does not fit the current declaration."
			}
		}
		list, current, listErr := upstream.Saved(home.Dir(), server)
		check := r.add("server.health", "unverified", "No successful contact with this declaration has been recorded.")
		check.Subject, check.Seen = server.Name, list.Time
		switch {
		case listErr != nil:
			check.Status, check.Message = "unknown", "Beech could not read the saved server status."
		case current:
			check.Status, check.Message = "saved", "Beech previously contacted this server declaration."
		case !list.Time.IsZero():
			check.Status, check.Message = "stale", "The saved status is for an earlier declaration."
		}
		if probe {
			r.probeServer(ctx, view, server)
		}
	}
}

func (r *doctorReport) probeServer(ctx context.Context, view catalog.View, server catalog.Server) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, err := upstream.Connect(ctx, view, server)
	if err == nil {
		err = connection.Close()
	}
	if err != nil {
		r.add("server.probe", "failed", "The server probe failed. Check the declaration and its requirements.").Subject = server.Name
		return
	}
	r.add("server.probe", "ok", "The server answered the probe.").Subject = server.Name
}
