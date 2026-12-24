package config

import (
	"fmt"
	"maps"
	"slices"
)

// Mention is a rule or a role, with those of its references that fit a question.
type Mention struct {
	Rule bool
	Name string
	Refs []string
}

// Where names the rule or the role for a message.
func (m Mention) Where() string {
	if m.Rule {
		return fmt.Sprintf("the rule %q", m.Name)
	}
	return fmt.Sprintf("the role %q", m.Name)
}

// Mentions lists each rule and then each role that has a reference that fits.
func (c Config) Mentions(fits func(Ref) bool) []Mention {
	var result []Mention
	add := func(rule bool, name string, lists ...[]string) {
		refs := slices.DeleteFunc(slices.Concat(lists...), func(text string) bool {
			ref, err := ParseRef(text)
			return err != nil || !fits(ref)
		})
		if len(refs) > 0 {
			result = append(result, Mention{rule, name, refs})
		}
	}
	for _, rule := range c.Rules {
		// A package that only "sandbox" names is listed once, as the others are.
		sandboxed := slices.DeleteFunc(slices.Clone(rule.Sandbox), func(text string) bool {
			return slices.Contains(rule.Packages, text)
		})
		add(true, rule.Name, rule.Packages, rule.Items, rule.Off, rule.RequiredHooks(), sandboxed)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Roles)) {
		add(false, name, c.Roles[name].Packages, c.Roles[name].Items)
	}
	return result
}

// Without is a copy of the configuration in which no rule, role, approval, declared program, grant or option value fits.
func (c Config) Without(fits func(Ref) bool) Config {
	drop := func(refs []string) []string {
		return slices.DeleteFunc(slices.Clone(refs), func(text string) bool {
			ref, err := ParseRef(text)
			return err == nil && fits(ref)
		})
	}
	c.Rules = slices.Clone(c.Rules)
	for i, rule := range c.Rules {
		c.Rules[i].Packages, c.Rules[i].Items, c.Rules[i].Off = drop(rule.Packages), drop(rule.Items), drop(rule.Off)
		c.Rules[i].Sandbox = drop(rule.Sandbox)
		c.Rules[i].Required = slices.DeleteFunc(slices.Clone(rule.Required), func(required Required) bool {
			ref, err := ParseRef(required.Hook)
			return err == nil && fits(ref)
		})
	}
	c.Servers = maps.Clone(c.Servers)
	maps.DeleteFunc(c.Servers, func(text string, _ Server) bool {
		ref, err := ParseRef(text)
		return err == nil && fits(ref)
	})
	c.Programs = maps.Clone(c.Programs)
	maps.DeleteFunc(c.Programs, func(name string, program Program) bool {
		ref, err := ParseRef(program.Ref(name))
		return err == nil && fits(ref)
	})
	c.Grants = maps.Clone(c.Grants)
	maps.DeleteFunc(c.Grants, func(text string, _ Grant) bool {
		ref, err := ParseRef(text)
		return err == nil && fits(ref)
	})
	c.Options = maps.Clone(c.Options)
	maps.DeleteFunc(c.Options, func(text string, _ Options) bool {
		ref, err := ParseRef(text)
		return err == nil && fits(ref)
	})
	c.Roles = maps.Clone(c.Roles)
	for name, role := range c.Roles {
		role.Packages, role.Items = drop(role.Packages), drop(role.Items)
		c.Roles[name] = role
	}
	return c
}
