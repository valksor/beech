package main

import (
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/transfer"
)

// printImportMissing ends an import with what a person has to give on this computer, and the command for each.
func printImportMissing(out io.Writer, home store.Store, file transfer.File) {
	settings, err := config.Load(home.Dir())
	if err != nil {
		line(out, "problem: %v", err)
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		line(out, "problem: the stored values cannot be listed: %v", err)
	}
	view := catalog.Resolve(callerFrom(nil))
	installed, problems := installedIn(home)
	for _, err := range problems {
		line(out, "problem: %v", err)
	}
	installed = slices.DeleteFunc(installed, func(p installedPackage) bool {
		_, ok := file.Sources[p.market]
		return !ok
	})

	missing, broken := missingValues(installed, entries, view)
	added, brokenAdded := addedMissing(view, entries)
	for _, value := range added {
		if _, ok := file.OwnServers[value.Server]; ok {
			missing = append(missing, value)
		}
	}
	for _, err := range append(broken, brokenAdded...) {
		line(out, "problem: %v", err)
	}
	printMissingValues(out, missing)
	for _, option := range optionsOf(installed, settings, entries) {
		if option.State == "missing" || option.Sensitive && option.State == "not set" {
			line(out, "missing option %s of %s: beech option set %s %s", option.Key, option.Package,
				catalog.ShellWord(option.Package), catalog.ShellWord(option.Key))
		}
	}
	printMissingEnv(out, settings, file)
	printLogins(out, view, entries, file)
	printMissingRuntimes(out, settings, file)
}

func printMissingEnv(out io.Writer, settings config.Config, file transfer.File) {
	for _, wanted := range file.Rules {
		i := slices.IndexFunc(settings.Rules, func(r config.Rule) bool { return r.Name == wanted.Name })
		if i < 0 {
			continue
		}
		rule := settings.Rules[i]
		missing := slices.DeleteFunc(slices.Clone(wanted.EnvNames), func(name string) bool {
			_, ok := rule.Env[name]
			return ok
		})
		if len(missing) > 0 {
			line(out, "missing values of the rule %s: %s. To set them: %s", rule.Name, strings.Join(missing, ", "),
				ruleCommand(rule, missing))
		}
	}
}

// ruleCommand makes the rule again with a place for each missing value, because "rule set" replaces all of a rule.
func ruleCommand(rule config.Rule, missing []string) string {
	words := []string{"beech", "rule", "set", rule.Name}
	add := func(flag string, values ...string) {
		for _, value := range values {
			words = append(words, flag, value)
		}
	}
	if rule.Global {
		words = append(words, "--global")
	} else {
		add("--dir", rule.Directory)
	}
	add("--package", rule.Packages...)
	add("--item", rule.Items...)
	add("--off", rule.Off...)
	for _, name := range slices.Sorted(maps.Keys(rule.Env)) {
		add("--env", name+"="+rule.Env[name])
	}
	for _, name := range missing {
		add("--env", name+"=<value>")
	}
	for _, required := range rule.Required {
		add("--required", required.Hook)
		for _, program := range required.Programs {
			add("--required-program", required.Hook+"="+program)
		}
		if required.Answer == config.AnswerExplicit {
			add("--required-explicit", required.Hook)
		}
	}
	add("--sandbox", rule.Sandbox...)
	for _, key := range slices.Sorted(maps.Keys(rule.Home)) {
		value := key
		if link := rule.Home[key].Link; len(link) > 0 {
			value += "=" + strings.Join(link, ",")
		}
		add("--mirror-home", value)
	}
	return catalog.ShellLine(words)
}

// printLogins names each web server of the file without a login, because the file does not say which had one.
func printLogins(out io.Writer, view catalog.View, entries []secrets.Entry, file transfer.File) {
	for _, server := range view.Servers {
		_, own := file.OwnServers[server.Name]
		_, market := file.Sources[server.Marketplace]
		if server.Own() && !own || !server.Own() && !market {
			continue
		}
		definition := server.Definition
		if server.Broken != "" || definition.Transport == servers.Stdio || definition.DeclaresAuthorization() ||
			definition.HeadersHelper != "" || loginOf(entries, server) != nil {
			continue
		}
		line(out, "If the server %s asks for a login: beech server login %s", server.Name, catalog.ShellWord(server.Name))
	}
}

func printMissingRuntimes(out io.Writer, settings config.Config, file transfer.File) {
	for _, name := range slices.Sorted(maps.Keys(file.Runtimes)) {
		minimum := file.Runtimes[name]
		here, ok := settings.Runtimes[name]
		flag := ""
		if minimum != "" {
			flag = " --minimum " + minimum
		}
		command := "beech runtime set " + catalog.ShellWord(name) + " <path>" + flag
		switch {
		case !ok:
			line(out, "missing runtime %s: %s", name, command)
		case minimum != "" && here.Minimum != minimum:
			line(out, "the runtime %s has the minimum %s on the other computer, and %s here: %s", name, minimum,
				declared(here.Minimum), command)
		}
	}
}
