package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/servers"
)

// declaration has the keys of an entry in a .mcp.json that the flags of "server add" can give.
type declaration struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

var errAddForm = errors.New("server add takes a name, and then --url <url> with optional --header, " +
	"or \"--\" with a command and optional --env before it, or --json <declaration>\n" + usage)

// readAdd reads the name and the declaration of "server add".
func readAdd(args []string) (name string, declared jsontext.Value, err error) {
	var command []string
	if split := slices.Index(args, "--"); split >= 0 {
		args, command = args[:split], args[split+1:]
		if len(command) == 0 {
			return "", nil, errAddForm
		}
	}
	flags := flag.NewFlagSet("server add", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var headers, env []string
	address := flags.String("url", "", "")
	whole := flags.String("json", "", "")
	repeated(flags, "header", &headers)
	repeated(flags, "env", &env)
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return "", nil, err
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })

	var next declaration
	switch {
	case given["json"] && len(given) == 1 && command == nil:
		return values[0], jsontext.Value(*whole), nil
	case given["url"] && !given["json"] && !given["env"] && command == nil:
		next.Type, next.URL = servers.HTTP, *address
		// A header name has no letter case.
		if next.Headers, err = pairs("--header", ":", headers, strings.ToLower); err != nil {
			return "", nil, err
		}
		for key, value := range next.Headers {
			next.Headers[key] = strings.TrimSpace(value)
		}
	case command != nil && !given["url"] && !given["json"] && !given["header"]:
		next.Command, next.Args = command[0], command[1:]
		if next.Env, err = pairs("--env", "=", env, nil); err != nil {
			return "", nil, err
		}
	default:
		return "", nil, errAddForm
	}
	data, err := json.Marshal(next)
	if err != nil {
		return "", nil, fmt.Errorf("encode the declaration: %w", err)
	}
	return values[0], data, nil
}

// pairs reads each "<name><separator><value>", and refuses a name that is there twice. same makes names that count
// as one equal. No values give nil, so that config.json gets no empty key.
func pairs(option, separator string, values []string, same func(string) string) (map[string]string, error) {
	var result map[string]string
	seen := map[string]bool{}
	for _, text := range values {
		name, value, found := strings.Cut(text, separator)
		if !found || name == "" {
			return nil, fmt.Errorf("%s %q is not <name>%s<value>", option, text, separator)
		}
		key := name
		if same != nil {
			key = same(name)
		}
		if seen[key] {
			return nil, fmt.Errorf("%s gives %q twice", option, name)
		}
		if result == nil {
			result = map[string]string{}
		}
		seen[key], result[name] = true, value
	}
	return result, nil
}

// addServer adds a server, or replaces the declaration of one.
func addServer(ctx context.Context, args []string) error {
	name, declared, err := readAdd(args)
	if err != nil {
		return err
	}
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.AddServer(ctx, name, declared) })
}

func removeServer(ctx context.Context, name string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RemoveServer(ctx, name) })
}
