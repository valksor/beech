package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var uniqueID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// neutral keeps equal IDs equal, because tests need to see which events belong together.
func neutral(out io.Writer, log recorder, pairs []string) error {
	replace := make([]string, 0, 2*len(pairs))
	for _, pair := range pairs {
		from, to, ok := strings.Cut(pair, "=")
		if !ok || from == "" {
			return fmt.Errorf("%q is not <old>=<new>", pair)
		}
		replace = append(replace, from, to)
	}
	replacer := strings.NewReplacer(replace...)
	file, err := os.Open(string(log))
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	defer func() { _ = file.Close() }() // reason: read only
	ids, printed := map[string]string{}, map[string]bool{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 64<<20)
	for scanner.Scan() {
		var record struct {
			Kind  string `json:"kind"`
			Value any    `json:"value"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return fmt.Errorf("parse log: %w", err)
		}
		if record.Kind == "model" {
			continue
		}
		if value, ok := record.Value.(map[string]any); ok {
			if env, ok := value["env"].(map[string]any); ok {
				delete(env, "PATH")
			}
		}
		line, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("encode record: %w", err)
		}
		text := uniqueID.ReplaceAllStringFunc(string(line), func(id string) string {
			if ids[id] == "" {
				ids[id] = fmt.Sprintf("00000000-0000-4000-8000-%012d", len(ids)+1)
			}
			return ids[id]
		})
		text = replacer.Replace(text)
		if printed[text] { // for example the same shell command for each event
			continue
		}
		printed[text] = true
		if _, err := fmt.Fprintln(out, text); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	return scanner.Err()
}
