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
	// Default counts only with HasDefault.
	Default             string
	HasDefault          bool
	Required, Sensitive bool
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
		option := readOption(component.Name, component.Declaration)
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

func readOption(key string, declaration jsontext.Value) Option {
	option := Option{Key: key, Type: "string"}
	var value struct {
		Type        string         `json:"type"`
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Default     jsontext.Value `json:"default"`
		Required    bool           `json:"required"`
		Sensitive   bool           `json:"sensitive"`
		Multiple    bool           `json:"multiple"`
	}
	err := json.Unmarshal(declaration, &value)
	// Also from a declaration that cannot be read, a secret must not be taken for a plain value.
	option.Sensitive, option.Required = value.Sensitive, value.Required
	option.Title, option.Description = value.Title, value.Description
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
	case value.Multiple:
		option.Broken = `"multiple" is not supported yet`
	case value.Default != nil:
		text, ok := plainDefault(value.Default)
		if !ok {
			option.Broken = "the default is not one value"
		}
		option.Default, option.HasDefault = text, ok
	}
	return option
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

// Check refuses a value that does not fit the type. Its error never has the value.
func (o Option) Check(value string) error {
	switch {
	case strings.ContainsRune(value, 0):
		return fmt.Errorf("the value of %s has a NUL byte", o.Key)
	case value == "" && o.Required:
		return fmt.Errorf("the option %s is required, so its value cannot be empty", o.Key)
	case value == "":
		return nil
	}
	switch o.Type {
	case "number":
		if number, err := strconv.ParseFloat(value, 64); err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return fmt.Errorf("the value of %s must be a number", o.Key)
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
