package pkgformat

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/BurntSushi/toml"
)

func isAgentFile(file string) bool { return path.Ext(file) == ".md" || path.Ext(file) == ".toml" }

// readTOML reads an agent of Codex. Its instructions take the place of the text of a Markdown agent.
func readTOML(text string) (values map[string]any, instructions string, err error) {
	// Git calls such a file binary, so the diff of an update would not show its text.
	if strings.ContainsRune(text, 0) {
		return nil, "", errors.New("the text has a NUL byte")
	}
	if _, err := toml.Decode(text, &values); err != nil {
		return nil, "", fmt.Errorf("the file is not valid TOML: %w", err)
	}
	// Some packages use the shorter name. With both, it stays among the keys that Beech does not read.
	if _, official := values["developer_instructions"]; !official && values["instructions"] != nil {
		values["developer_instructions"] = values["instructions"]
		delete(values, "instructions")
	}
	for _, key := range []string{"name", "description", "developer_instructions"} {
		if value, ok := values[key].(string); !ok || strings.TrimSpace(value) == "" {
			return nil, "", fmt.Errorf("the agent needs a text %q", key)
		}
	}
	instructions, _ = values["developer_instructions"].(string) // reason: it was checked above
	return values, instructions, nil
}

// tomlAgent gives the values of a TOML agent in the form of the front matter of a Markdown agent.
func (r *reader) tomlAgent(item *Item, data []byte) (meta map[string]any, body string, err error) {
	values, body, err := readTOML(string(data))
	if err != nil {
		return nil, "", err
	}
	meta = map[string]any{}
	for _, key := range sortedKeys(values) {
		switch key {
		case "name", "description", "model":
			meta[key] = values[key]
		case "developer_instructions":
		case "tools":
			if meta["tools"], err = enabled(values[key]); err != nil {
				return nil, "", fmt.Errorf("\"tools\": %w", err)
			}
		case "mcp_servers":
			servers, ok := values[key].(map[string]any)
			if !ok {
				return nil, "", errors.New("\"mcp_servers\" is not a table")
			}
			item.Servers = sortedKeys(servers)
		default:
			item.Unsupported = append(item.Unsupported, key)
		}
	}
	return meta, body, nil
}

// enabled reads tools as a list of names, or as a table where "false" leaves one out.
func enabled(value any) (any, error) {
	switch value := value.(type) {
	case []any:
		return value, nil
	case map[string]any:
		result := []any{}
		for _, name := range sortedKeys(value) {
			if value[name] != false {
				result = append(result, name)
			}
		}
		return result, nil
	}
	return nil, errors.New("must be a list or a table")
}
