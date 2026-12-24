package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path"
)

// commandKeys are the front matter keys of the keys that a command of the map form has.
var commandKeys = map[string]string{"description": "description", "argumentHint": "argument-hint", "model": "model"}

// mappedCommand reads one command of the map form. Its text is a file or is in the declaration itself.
func (r *reader) mappedCommand(name, declaredIn string, raw jsontext.Value) {
	item := Item{Kind: "command", Name: name, File: declaredIn}
	meta, source, err := commandEntry(raw, &item)
	if err == nil && source != "" {
		clean, ok := r.inside(source)
		if !ok || path.Ext(clean) != ".md" || !r.isFile(clean) {
			err = fmt.Errorf("the \"source\" %q is not a .md file of the package", source)
		}
		item.File = clean
	}
	if err != nil {
		r.pkg.Items = append(r.pkg.Items, Item{Kind: item.Kind, Name: name, File: declaredIn, Broken: err.Error()})
		return
	}
	r.item(item, meta, func(map[string]any) string { return name })
}

// commandEntry reads the keys of a command. meta replaces the values of the front matter.
func commandEntry(raw jsontext.Value, item *Item) (meta map[string]any, source string, err error) {
	var entry object
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, "", errors.New("the command is not a JSON object")
	}
	meta = map[string]any{}
	for _, key := range sortedKeys(entry) {
		var target any
		switch key {
		case "source":
			target = &source
		case "content":
			target = &item.Content
		case "description", "argumentHint", "model":
			var text string
			err = errors.Join(err, field(entry, key, into(&text)))
			meta[commandKeys[key]] = text
			continue
		case "allowedTools":
			var tools []string
			err = errors.Join(err, field(entry, key, into(&tools)))
			list := make([]any, len(tools))
			for i, tool := range tools {
				list[i] = tool
			}
			meta["allowed-tools"] = list
			continue
		default:
			item.Unsupported = append(item.Unsupported, key)
			continue
		}
		err = errors.Join(err, field(entry, key, into(target)))
	}
	if err == nil && (source == "") == (item.Content == "") {
		err = errors.New("the command needs exactly one of \"source\" and \"content\"")
	}
	return meta, source, err
}
