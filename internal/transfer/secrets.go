package transfer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
)

var (
	// valueReference is a name that a person stores a value for, without a default.
	valueReference = regexp.MustCompile(`\$\{[^{}:]+\}`)
	defaulted      = regexp.MustCompile(`\$\{([^{}:]+):-([^{}]*)\}`)
	authScheme     = regexp.MustCompile(`(?i)^\s*(bearer|basic|token|apikey)\s+`)
	secretName     = regexp.MustCompile(
		`(?i)token|secret|passw|pwd|api[-_]?key|access[-_]?key|private[-_]?key|auth|credential|cookie|^key$|[-_]key$`)
	knownToken = regexp.MustCompile(
		`(sk-|sk_live_|sk_test_|gh[pousr]_|github_pat_|glpat-|xox[abprs]-|AKIA|AIza|eyJ)[A-Za-z0-9_.-]{8,}`)
	longRun     = regexp.MustCompile(`^[A-Za-z0-9_+=-]{20,}$`)
	number      = regexp.MustCompile(`^[0-9]+$`)
	headerValue = regexp.MustCompile(`^([A-Za-z0-9-]+):\s*(.*)$`)
	badInName   = regexp.MustCompile(`[^A-Za-z0-9_]+`)
)

// literal reports a text that is more than names of stored values, such as "Bearer ${NAME}".
func literal(value string) bool {
	rest := authScheme.ReplaceAllString(value, "")
	return strings.TrimSpace(valueReference.ReplaceAllString(rest, "")) != ""
}

// looksToken reports a text that has the form of a token.
func looksToken(text string) bool {
	return knownToken.MatchString(text) || longRun.MatchString(text) && !strings.HasPrefix(text, "-") &&
		strings.ContainsAny(text, "0123456789") && strings.ContainsFunc(text, func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	})
}

// secretsOf replaces the literal values of one declaration with references to stored values.
type secretsOf struct {
	// taken are the names that are in use, each with what it stands for.
	taken map[string]string
	// replaced says for a person what was replaced, without the values.
	replaced []string
}

// name is a free name for a stored value, from a text.
func (s *secretsOf) name(from, what string) string {
	base := strings.Trim(badInName.ReplaceAllString(from, "_"), "_")
	if base == "" {
		base = "VALUE"
	}
	if secrets.CheckName(base) != nil {
		base = "VALUE_" + base
	}
	name := base
	for i := 2; s.taken[name] != "" && s.taken[name] != what; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	if s.taken == nil {
		s.taken = map[string]string{}
	}
	s.taken[name] = what
	return name
}

func (s *secretsOf) reference(from, what string) string {
	name := s.name(from, what)
	s.replaced = append(s.replaced, fmt.Sprintf("%s is ${%s}", what, name))
	return "${" + name + "}"
}

// values replaces each literal value of "env" or of headers: a rule gives only names too.
func (s *secretsOf) values(values map[string]string, what string, naming func(string) string) {
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value := values[key]
		if literal(value) {
			values[key] = authScheme.FindString(value) + s.reference(naming(key), what+" "+key)
		}
	}
}

// defaults removes a default that looks like a secret.
func (s *secretsOf) defaults(text, what string) string {
	return defaulted.ReplaceAllStringFunc(text, func(found string) string {
		parts := defaulted.FindStringSubmatch(found)
		if parts[2] == "" || !secretName.MatchString(parts[1]) && !looksToken(parts[2]) {
			return found
		}
		s.replaced = append(s.replaced, fmt.Sprintf("the default of ${%s} in %s is gone", parts[1], what))
		return "${" + parts[1] + "}"
	})
}

// address keeps the scheme, the host and the fixed path of a URL. The values of a query and a token in the path are
// replaced.
func (s *secretsOf) address(address, what string) string {
	address = s.defaults(address, what)
	base, query, hasQuery := strings.Cut(address, "?")
	if scheme, rest, ok := strings.Cut(base, "://"); ok {
		parts := strings.Split(rest, "/")
		if at := strings.LastIndex(parts[0], "@"); at >= 0 {
			parts[0] = parts[0][at+1:]
			s.replaced = append(s.replaced, "the user and password in "+what+" are gone")
		}
		for i := 1; i < len(parts); i++ {
			if looksToken(parts[i]) {
				parts[i] = s.reference("URL_PART", what+" part "+fmt.Sprint(i))
			}
		}
		base = scheme + "://" + strings.Join(parts, "/")
	}
	if !hasQuery {
		return base
	}
	pairs := strings.Split(query, "&")
	for i, pair := range pairs {
		name, value, ok := strings.Cut(pair, "=")
		switch {
		case ok && literal(value):
			pairs[i] = name + "=" + s.reference(strings.ToUpper(name), what+" parameter "+name)
		case !ok && looksToken(name):
			pairs[i] = s.reference("QUERY", what+" query")
		}
	}
	return base + "?" + strings.Join(pairs, "&")
}

// args replaces each argument that can be a secret. Beech cannot know it for sure, so it goes by the name in front of
// the value and by the form of the value.
func (s *secretsOf) args(args []string, what string) {
	flag := ""
	for i, arg := range args {
		before := flag
		flag = ""
		if strings.HasPrefix(arg, "-") {
			flag = arg
		}
		at := fmt.Sprintf("%s argument %d", what, i+1)
		args[i] = s.argument(s.defaults(arg, at), before, at)
	}
}

// argument is one argument without its secret. before is the flag in front of it, or "".
func (s *secretsOf) argument(arg, before, at string) string {
	name, value, assigned := strings.Cut(arg, "=")
	bare := strings.TrimLeft(name, "-")
	header := headerValue.FindStringSubmatch(arg)
	user := before == "-u" || before == "--user"
	switch {
	case before == "-H" || before == "--header" || header != nil && secretName.MatchString(header[1]):
		if header != nil && literal(header[2]) {
			return header[1] + ": " + authScheme.FindString(header[2]) + s.reference(strings.ToUpper(header[1]), at)
		}
		return s.token(arg, at)
	case user && !strings.Contains(arg, "://") && strings.Contains(arg, ":"):
		return s.password(arg, at)
	// What stands after "--flag=" is read as an argument of its own.
	case assigned && strings.HasPrefix(name, "-") && !secretName.MatchString(bare):
		if name != "-u" && name != "--user" {
			name = ""
		}
		return arg[:len(arg)-len(value)] + s.argument(value, name, at)
	}
	address := strings.Contains(arg, "://")
	if address {
		// A part of such an address would not be a value that a person knows, so all of it goes.
		probe := &secretsOf{}
		if probe.address(arg, at); len(probe.replaced) > 0 {
			return s.reference("URL", at)
		}
	}
	if text, found := s.parts(arg, at); found {
		return text
	}
	switch {
	case address:
	case assigned && secretName.MatchString(bare):
		if literal(value) {
			return name + "=" + s.reference(strings.ToUpper(bare), at)
		}
	case strings.HasPrefix(before, "-") && !strings.Contains(before, "=") && !strings.HasPrefix(arg, "-") &&
		secretName.MatchString(strings.TrimLeft(before, "-")) && literal(arg):
		return s.reference(strings.ToUpper(strings.TrimLeft(before, "-")), at)
	default:
		return s.token(arg, at)
	}
	return arg
}

// token replaces an argument that has the form of a token.
func (s *secretsOf) token(arg, at string) string {
	_, value, assigned := strings.Cut(arg, "=")
	if looksToken(arg) || assigned && looksToken(value) || authScheme.MatchString(arg) && literal(arg) {
		return s.reference("ARG", at)
	}
	return arg
}

// password replaces what stands after the name in "name:password". Two numbers are a user and a group.
func (s *secretsOf) password(arg, at string) string {
	name, password, _ := strings.Cut(arg, ":")
	if !literal(password) || number.MatchString(name) && number.MatchString(password) {
		return arg
	}
	return name + ":" + s.reference("USER_PASSWORD", at)
}

// parts replaces the values with a secret name between semicolons, as in a connection string.
func (s *secretsOf) parts(arg, at string) (result string, found bool) {
	parts := strings.Split(arg, ";")
	if len(parts) < 2 {
		return arg, false
	}
	for i, part := range parts {
		name, value, ok := strings.Cut(part, "=")
		if ok && secretName.MatchString(strings.TrimSpace(name)) && literal(value) {
			parts[i] = name + "=" + s.reference(strings.ToUpper(strings.TrimSpace(name)), at)
			found = true
		}
	}
	return strings.Join(parts, ";"), found
}

// words reports whether a command line holds something that args would replace.
func secretWords(words []string) bool {
	probe := &secretsOf{}
	probe.args(slices.Clone(words), "")
	return len(probe.replaced) > 0
}

// withoutSecrets is the declaration of a server that a person added, as a file can have it. kept are the keys that
// Beech reads. An error says why the server cannot be in a file at all.
func withoutSecrets(declaration jsontext.Value, unread []string) (result jsontext.Value, replaced []string, err error) {
	var keys map[string]jsontext.Value
	if err := json.Unmarshal(declaration, &keys); err != nil {
		return nil, nil, fmt.Errorf("its declaration cannot be read: %w", err)
	}
	s := &secretsOf{}
	var oauth map[string]jsontext.Value
	if json.Unmarshal(keys["oauth"], &oauth) == nil {
		for _, name := range []string{"client_secret", "clientSecret"} {
			if _, ok := oauth[name]; ok {
				delete(oauth, name)
				s.replaced = append(s.replaced, "the client secret of the login is gone: give it at \"beech server login\"")
			}
		}
	}
	for _, key := range unread {
		if name, ok := strings.CutPrefix(key, "oauth."); ok {
			delete(oauth, name)
		} else {
			delete(keys, key)
		}
		s.replaced = append(s.replaced, "the key "+key+", which Beech does not read, is gone")
	}
	if oauth != nil {
		keys["oauth"] = encoded(oauth, keys["oauth"])
	}

	text := func(key string) (string, bool) {
		var value string
		return value, keys[key] != nil && json.Unmarshal(keys[key], &value) == nil
	}
	list := func(key string) []string {
		var value []string
		if json.Unmarshal(keys[key], &value) != nil {
			return nil
		}
		return value
	}
	for _, key := range []string{"env", "headers", "http_headers"} {
		var values map[string]string
		if json.Unmarshal(keys[key], &values) != nil || values == nil {
			continue
		}
		if key == "env" {
			s.values(values, "env", func(name string) string { return name })
		} else {
			s.values(values, "header", strings.ToUpper)
		}
		keys[key] = encoded(values, keys[key])
	}
	if args := list("args"); args != nil {
		s.args(args, "args")
		keys["args"] = encoded(args, keys["args"])
	}
	if address, ok := text("url"); ok {
		keys["url"] = encoded(s.address(address, "url"), keys["url"])
	}
	// No name is filled into this command, so there is nothing to put in the place of a value.
	if helper, ok := text("headersHelper"); ok && secretWords(pkgformat.ShellWords(helper)) {
		return nil, nil, fmt.Errorf("its headersHelper seems to have a secret in it: move it into a script")
	}
	return encoded(keys, declaration), s.replaced, nil
}
