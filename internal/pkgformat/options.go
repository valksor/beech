package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// KindOption is the kind of a component that declares a userConfig option.
const KindOption = "user-config"

// Option is one value of "userConfig" that a package asks a person for.
type Option struct {
	Key, Type, Title, Description string
	// Default counts only with HasDefault. For several values it is a JSON array.
	Default             string
	HasDefault          bool
	Required, Sensitive bool
	// Multiple allows several values. Choices are the only values, if there are some.
	Multiple bool
	Choices  []string
	Min, Max *float64
	// Broken says why no value can be given.
	Broken string
}

var (
	optionKey       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	optionReference = regexp.MustCompile(`\$\{user_config\.([A-Za-z_][A-Za-z0-9_]*)\}`)
)

// ValidOptionKey reports whether a key can name an option.
func ValidOptionKey(key string) bool { return optionKey.MatchString(key) }

// OptionReferences are the keys that the texts name as ${user_config.KEY}, each once.
func OptionReferences(texts ...string) []string {
	var keys []string
	for _, text := range texts {
		for _, match := range optionReference.FindAllStringSubmatch(text, -1) {
			keys = append(keys, match[1])
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// Options are the userConfig options of a package, in the order of their declarations.
func Options(pkg Package) []Option {
	var result []Option
	// The environment names of two keys must differ.
	seen := map[string]int{}
	for _, component := range pkg.Components {
		if component.Kind != KindOption {
			continue
		}
		option := readOption(component)
		upper := strings.ToUpper(option.Key)
		if at, ok := seen[upper]; ok {
			if result[at].Key != option.Key {
				result[at].Broken = fmt.Sprintf("the option %q has the same name in other letter case", option.Key)
			}
			continue // reason: the first declaration counts
		}
		seen[upper] = len(result)
		result = append(result, option)
	}
	return result
}

func readOption(component Component) Option {
	key := component.Name
	option := Option{Key: key, Type: "string"}
	var value struct {
		Type        string         `json:"type"`
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Default     jsontext.Value `json:"default"`
		Required    bool           `json:"required"`
		Sensitive   bool           `json:"sensitive"`
		Multiple    bool           `json:"multiple"`
		Choices     []string       `json:"options"`
		Min         *float64       `json:"min"`
		Max         *float64       `json:"max"`
	}
	err := json.Unmarshal(component.Declaration, &value)
	// Also from a declaration that cannot be read, a secret must not be taken for a plain value.
	option.Sensitive, option.Required = value.Sensitive, value.Required
	option.Title, option.Description = value.Title, value.Description
	option.Multiple, option.Choices, option.Min, option.Max = value.Multiple, value.Choices, value.Min, value.Max
	if value.Type != "" {
		option.Type = value.Type
	}
	switch {
	case !ValidOptionKey(key):
		option.Broken = "the key is not a name of letters, digits and '_'"
	case err != nil:
		option.Broken = "its declaration cannot be read"
	case !slices.Contains([]string{"string", "number", "boolean", "directory", "file"}, option.Type):
		option.Broken = fmt.Sprintf("the type %q is not supported", option.Type)
	case option.Multiple && (option.Type == "number" || option.Type == "boolean"):
		option.Broken = fmt.Sprintf("the type %q cannot have several values", option.Type)
	case len(option.Choices) > 0 && (option.Type != "string" || option.Multiple || option.Sensitive):
		option.Broken = "only a plain text can have a list of values to choose from"
	case component.Waits:
		option.Broken = `it can have several values, which was not supported when you approved it: run "beech source update"`
	case value.Default != nil:
		option.setDefault(value.Default)
	}
	return option
}

func (o *Option) setDefault(raw jsontext.Value) {
	text, ok := plainDefault(raw)
	if o.Multiple && raw.Kind() == '[' {
		text, ok = string(raw), json.Unmarshal(raw, new([]string)) == nil
	}
	switch {
	case !ok:
		o.Broken = "the default is not a value of its type"
	case len(o.Choices) > 0 && !slices.Contains(o.Choices, text):
		o.Broken = "the default is not in the list of values"
	default:
		o.Default, o.HasDefault = text, true
	}
}

// hasSeveral reports whether a declaration asks for several values.
func hasSeveral(declaration jsontext.Value) bool {
	var value struct {
		Multiple bool `json:"multiple"`
	}
	// reason: one that cannot be read is broken anyway
	return json.Unmarshal(declaration, &value) == nil && value.Multiple
}

// plainDefault is the text of a default that is one value.
func plainDefault(raw jsontext.Value) (string, bool) {
	switch raw.Kind() {
	case '"':
		var text string
		return text, json.Unmarshal(raw, &text) == nil
	case '0', 't', 'f':
		return string(raw), true
	}
	return "", false
}

// List are the single values in the text of an option. Several ones are a JSON array, or have a comma between them.
func (o Option) List(text string) []string {
	if !o.Multiple {
		return []string{text}
	}
	var list []string
	if strings.HasPrefix(strings.TrimSpace(text), "[") && json.Unmarshal([]byte(text), &list) == nil {
		return list
	}
	list = nil // reason: a text that ends too early can have filled a part of it
	for part := range strings.SplitSeq(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			list = append(list, part)
		}
	}
	return list
}

// Each changes each single value in the text of an option.
func (o Option) Each(text string, change func(string) string) string {
	if !o.Multiple {
		return change(text)
	}
	list := []string{}
	for _, value := range o.List(text) {
		list = append(list, change(value))
	}
	data, err := json.Marshal(list)
	if err != nil {
		return text // reason: a text that is no UTF-8 cannot be a list
	}
	return string(data)
}

// Joined is what replaces "${user_config.KEY}". Claude Code has a comma between several values, and quotes nothing.
func (o Option) Joined(text string) string { return strings.Join(o.List(text), ",") }

// Check refuses a value that does not fit the declaration. Its error never has the value.
func (o Option) Check(text string) error {
	list := o.List(text)
	if strings.ContainsRune(text, 0) || slices.ContainsFunc(list, func(s string) bool { return strings.ContainsRune(s, 0) }) {
		return fmt.Errorf("the value of %s has a NUL byte", o.Key)
	}
	if o.Required && strings.Join(list, "") == "" {
		return fmt.Errorf("the option %s is required, so its value cannot be empty", o.Key)
	}
	for _, value := range list {
		if err := o.checkOne(value); value != "" && err != nil {
			return err
		}
	}
	return nil
}

func (o Option) checkOne(value string) error {
	switch o.Type {
	case "string":
		if len(o.Choices) > 0 && !slices.Contains(o.Choices, value) {
			return fmt.Errorf("the value of %s must be one of: %s", o.Key, strings.Join(o.Choices, ", "))
		}
	case "number":
		number, err := strconv.ParseFloat(value, 64)
		switch {
		case err != nil || math.IsInf(number, 0) || math.IsNaN(number):
			return fmt.Errorf("the value of %s must be a number", o.Key)
		case o.Min != nil && number < *o.Min, o.Max != nil && number > *o.Max:
			return fmt.Errorf("the value of %s must be a number: %s", o.Key, strings.Join(o.Limits(), ", "))
		}
	case "boolean":
		if value != "true" && value != "false" {
			return fmt.Errorf("the value of %s must be true or false", o.Key)
		}
	case "directory", "file":
		if !filepath.IsAbs(value) {
			return fmt.Errorf("the value of %s must be an absolute path", o.Key)
		}
	}
	return nil
}

// Limits says what the declaration allows, for a person.
func (o Option) Limits() []string {
	var limits []string
	if len(o.Choices) > 0 {
		limits = append(limits, "one of: "+strings.Join(o.Choices, ", "))
	}
	if o.Type == "number" {
		for _, end := range []struct {
			name string
			at   *float64
		}{{"at least ", o.Min}, {"at most ", o.Max}} {
			if end.at != nil {
				limits = append(limits, end.name+strconv.FormatFloat(*end.at, 'f', -1, 64))
			}
		}
	}
	if o.Multiple {
		limits = append(limits, "several values")
	}
	return limits
}
