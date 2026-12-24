package claudedir

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
)

const (
	settingsFile = "settings.json"
	enabledKey   = "enabledPlugins"
)

// member is one of a JSON object, in the order of its file.
type member struct {
	name  string
	value jsontext.Value
}

var errNoObject = errors.New("not a JSON object")

// loose accepts what Claude Code accepts, so that a hook cannot make its own settings unreadable here.
var loose = []jsontext.Options{jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)}

func members(data []byte) ([]member, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), loose...)
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return nil, errNoObject
	}
	var result []member
	for decoder.PeekKind() != '}' {
		name, err := decoder.ReadToken()
		if err != nil {
			return nil, errNoObject
		}
		key := name.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return nil, errNoObject
		}
		result = append(result, member{key, value.Clone()})
	}
	if _, err := decoder.ReadToken(); err != nil {
		return nil, errNoObject
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errNoObject
	}
	return result, nil
}

func write(list []member) ([]byte, error) {
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out, append([]jsontext.Options{jsontext.WithIndent("  ")}, loose...)...)
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return nil, err
	}
	for _, m := range list {
		if err := encoder.WriteToken(jsontext.String(m.name)); err != nil {
			return nil, err
		}
		if err := encoder.WriteValue(m.value); err != nil {
			return nil, err
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// settings plans "enabledPlugins" of settings.json. All other members and their order stay.
func (s *pass) settings(enabled map[string]bool) error {
	wanted, err := json.Marshal(enabled, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode %s: %w", enabledKey, err)
	}
	data, there, ok, err := s.read(settingsFile)
	if err != nil {
		return err
	}
	var list []member
	if there {
		if ok {
			list, err = members(data)
		}
		if !ok || err != nil {
			s.report("%s is not a JSON object, so it has no \""+enabledKey+"\" of Beech: repair or remove it", settingsFile)
			return nil
		}
	}
	found, same := false, true
	for i, m := range list {
		if m.name != enabledKey {
			continue
		}
		found = true
		current := m.value.Clone()
		if current.Canonicalize(loose...) != nil || !bytes.Equal(current, wanted) {
			list[i].value, same = wanted, false
		}
	}
	if found && same {
		return nil
	}
	if !found {
		list = append(list, member{enabledKey, wanted})
	}
	encoded, err := write(list)
	if err != nil {
		return fmt.Errorf("encode %s: %w", settingsFile, err)
	}
	s.replace(settingsFile, encoded)
	return nil
}
