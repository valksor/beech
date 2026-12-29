package ripscan

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// tally is the last line of the scanner. Its part about code files is there only when there are some.
var tally = regexp.MustCompile(`(?m)^ripwire scan: ([0-9]+) finding\(s\) total \(([0-9]+) skill file\(s\) scanned, ([0-9]+) unscannable file\(s\) skipped, ([0-9]+) denylisted subtree\(s\) not descended(?:, ([0-9]+) code file\(s\) not flow-scanned)?\)[ \t]*\r?\n?\z`)

func safe(s string, max int) string {
	if len(s) > max {
		s = s[:max] + "..."
	}
	s = strconv.QuoteToASCII(strings.ToValidUTF8(s, "\ufffd"))
	return strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`).Replace(s)
}

func attributes(start xml.StartElement) (map[string]string, error) {
	result := map[string]string{}
	for _, a := range start.Attr {
		if a.Name.Space != "" {
			return nil, errors.New("namespaced attribute")
		}
		if _, ok := result[a.Name.Local]; ok {
			return nil, errors.New("duplicate attribute")
		}
		result[a.Name.Local] = a.Value
	}
	return result, nil
}

func count(s string) (int, error) {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return 0, errors.New("invalid count")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("invalid count")
		}
	}
	return strconv.Atoi(s)
}

func document(data []byte) (map[string]string, []map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var header map[string]string
	var rows []map[string]string
	depth, done := 0, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		switch t := tok.(type) {
		case xml.Comment:
			if depth != 0 {
				return nil, nil, errors.New("unexpected comment")
			}
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return nil, nil, errors.New("unexpected text")
			}
		case xml.StartElement:
			if t.Name.Space != "" || done {
				return nil, nil, errors.New("unexpected element")
			}
			a, err := attributes(t)
			if err != nil {
				return nil, nil, err
			}
			if depth == 0 && t.Name.Local == "skillscan" && header == nil {
				header = a
			} else if depth == 1 && t.Name.Local == "f" {
				rows = append(rows, a)
			} else {
				return nil, nil, errors.New("unexpected element")
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 {
				done = true
			}
		default:
			return nil, nil, errors.New("unexpected XML token")
		}
	}
	_, capped := header["capped"]
	_, shown := header["shown"]
	if !done || depth != 0 || header["schema"] != "ripwire.scan-skills/v1" || capped || shown {
		return nil, nil, errors.New("incomplete report")
	}
	return header, rows, nil
}

func report(data []byte, stderr string, status int, root string) ([]string, error) {
	header, rows, err := document(data)
	if err != nil {
		return nil, fmt.Errorf("invalid Ripwire report: %w", err)
	}
	files, err := count(header["files"])
	if err != nil {
		return nil, err
	}
	findings, err := count(header["findings"])
	if err != nil || findings != len(rows) {
		return nil, errors.New("finding count does not match")
	}
	skipped := 0
	if v, ok := header["skipped"]; ok {
		skipped, err = count(v)
		if err != nil {
			return nil, err
		}
	}
	flow := 0
	if v, ok := header["code_not_flow_scanned"]; ok {
		flow, err = count(v)
		if err != nil {
			return nil, err
		}
	}
	matches := tally.FindAllStringSubmatch(stderr, -1)
	if len(matches) == 0 {
		return nil, errors.New("missing scanner coverage summary")
	}
	match := matches[len(matches)-1]
	nums := make([]int, 5)
	for i := range nums {
		if i == 4 && match[i+1] == "" {
			break // reason: without such files, the scanner leaves this part out
		}
		nums[i], err = count(match[i+1])
		if err != nil {
			return nil, err
		}
	}
	if nums[0] != findings || nums[1] != files || nums[2] != skipped || skipped != 0 || nums[4] != flow {
		return nil, errors.New("scanner skipped unreadable files or coverage counts disagree")
	}
	worst := 0
	const displayLimit = 20
	var findingsByLevel [2][]string
	critical := ""
	for _, row := range rows {
		if row["p"] == "" || row["rule"] == "" {
			return nil, errors.New("finding is missing its path or rule")
		}
		level := 0
		switch row["sev"] {
		case "info":
		case "warn":
			level = 1
		case "critical":
			level = 2
		default:
			return nil, errors.New("unknown severity")
		}
		if level > worst {
			worst = level
		}
		path := row["p"]
		prefix := strings.TrimRight(root, "/") + "/"
		if !strings.HasPrefix(path, prefix) {
			return nil, errors.New("finding path is outside snapshot")
		}
		path = strings.TrimPrefix(path, prefix)
		finding := fmt.Sprintf("Ripwire %s: %s (%s)", row["sev"], safe(path, 300), safe(row["rule"], 120))
		switch {
		case level == 2:
			if critical == "" {
				critical = finding
			}
		case len(findingsByLevel[level]) < displayLimit:
			findingsByLevel[level] = append(findingsByLevel[level], finding)
		}
	}
	verdict := []string{"clean", "warn", "critical"}[worst]
	if status != worst || header["verdict"] != verdict {
		return nil, errors.New("verdict and process status disagree")
	}
	if worst == 2 {
		return nil, fmt.Errorf("critical finding: %s", critical)
	}
	warnings := slices.Concat(findingsByLevel[1], findingsByLevel[0])
	warnings = warnings[:min(len(warnings), displayLimit)]
	if len(rows) > len(warnings) {
		warnings = append(warnings, fmt.Sprintf("Ripwire reported %d more findings", len(rows)-len(warnings)))
	}
	if nums[3] > 0 {
		warnings = append(warnings, fmt.Sprintf("Ripwire did not scan %d denylisted subtree(s). Review them before use.", nums[3]))
	}
	if flow > 0 {
		warnings = append(warnings, fmt.Sprintf("Ripwire did not check network flow in %d script file(s). Review them before use.", flow))
	}
	return warnings, nil
}
