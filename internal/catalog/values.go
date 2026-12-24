package catalog

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
)

// byDepth orders matching rules so that a later one wins: the global ones, then the deeper directory.
func byDepth(rules []config.Rule) []config.Rule {
	depth := func(rule config.Rule) int {
		if rule.Global {
			return -1
		}
		dir, err := filepath.EvalSymlinks(rule.Directory)
		if err != nil {
			dir = rule.Directory // reason: it matched, so it is there unless it has just gone
		}
		return len(strings.FieldsFunc(dir, func(c rune) bool { return c == filepath.Separator }))
	}
	result := slices.Clone(rules)
	slices.SortStableFunc(result, func(a, b config.Rule) int { return cmp.Compare(depth(a), depth(b)) })
	return result
}

// values merges what the rules give that name one of these, and says which rule each value is from.
func (v View) values(named func(config.Ref) bool) (env, from map[string]string) {
	env, from = map[string]string{}, map[string]string{}
	for _, rule := range v.rules {
		names := slices.ContainsFunc(slices.Concat(rule.Packages, rule.Items, rule.RequiredHooks()),
			func(text string) bool {
				ref, err := config.ParseRef(text)
				return err == nil && named(ref)
			})
		if !names {
			continue
		}
		maps.Copy(env, rule.Env)
		for name := range rule.Env {
			from[name] = rule.Name
		}
	}
	return env, from
}

// ServerValues are what the rules give a server: those that name its package or the server itself.
func (v View) ServerValues(s Server) (env, from map[string]string) {
	return v.values(func(ref config.Ref) bool {
		if s.Own() {
			return ref.Own() && ref.Name == s.Name
		}
		return ref.PackageRef() == s.PackageName() &&
			(ref.Kind == "" || ref.Kind == config.KindServer && ref.Name == s.Declared)
	})
}
