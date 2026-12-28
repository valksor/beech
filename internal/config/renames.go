package config

import (
	"maps"
	"slices"
	"strings"
)

// Renamed is a copy of the configuration in which a package has its new name in each rule, role, approval, declared
// program, grant and option value. from and to are "<package>@<marketplace>".
func (c Config) Renamed(from, to string) Config {
	one := func(text string) string {
		if text == from {
			return to
		}
		if rest, ok := strings.CutPrefix(text, from+"/"); ok {
			return to + "/" + rest
		}
		return text
	}
	list := func(refs []string) []string {
		var result []string
		for _, text := range refs {
			// A rule can have the new name already.
			if next := one(text); next == text || !slices.Contains(refs, next) {
				result = append(result, next)
			}
		}
		return result
	}
	c.Rules = slices.Clone(c.Rules)
	for i, rule := range c.Rules {
		rule.Packages, rule.Items, rule.Off = list(rule.Packages), list(rule.Items), list(rule.Off)
		rule.Sandbox, rule.Home = list(rule.Sandbox), renamedKeys(rule.Home, one)
		rule.Required = slices.Clone(rule.Required)
		for r := range rule.Required {
			rule.Required[r].Hook = one(rule.Required[r].Hook)
		}
		c.Rules[i] = rule
	}
	c.Roles = maps.Clone(c.Roles)
	for name, role := range c.Roles {
		role.Packages, role.Items = list(role.Packages), list(role.Items)
		c.Roles[name] = role
	}
	c.Programs = maps.Clone(c.Programs)
	for name, program := range c.Programs {
		program.Package = one(program.Package)
		c.Programs[name] = program
	}
	c.Servers, c.Grants, c.Options = renamedKeys(c.Servers, one), renamedKeys(c.Grants, one), renamedKeys(c.Options, one)
	return c
}

func renamedKeys[V any](from map[string]V, one func(string) string) map[string]V {
	if from == nil {
		return nil
	}
	result := map[string]V{}
	for key, value := range from {
		result[one(key)] = value
	}
	return result
}

// Holds are the references of approvals, grants, option values and mirrored homes that a package has, which cannot be
// joined with those of another one.
func (c Config) Holds(pkg string) []string {
	var found []string
	fits := func(key string) bool { return key == pkg || strings.HasPrefix(key, pkg+"/") }
	add := func(what, key string) {
		if fits(key) {
			found = append(found, what+" "+key)
		}
	}
	for key := range c.Servers {
		add("the read-only marks of", key)
	}
	for key := range c.Grants {
		add("the grant of", key)
	}
	for key := range c.Options {
		add("the option values of", key)
	}
	for _, rule := range c.Rules {
		for key := range rule.Home {
			add("the mirrored home of", key)
		}
		for _, required := range rule.Required {
			add("the required hook", required.Hook)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}
