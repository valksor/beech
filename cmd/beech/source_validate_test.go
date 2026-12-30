package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/sourcecheck"
	"github.com/valksor/beech/internal/testrepo"
)

func TestSourceValidateSafeOutputAndCleanup(t *testing.T) {
	const secret = "credential-sentinel-123"
	home := testrepo.Isolate(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state.json")
	if err := os.WriteFile(state, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	oldScan := sourcecheck.Scan
	t.Cleanup(func() { sourcecheck.Scan = oldScan })

	for _, tc := range []struct {
		name, scan, code string
		malformed, fail  bool
	}{
		{"clean", "clean", "", false, false},
		{"warning", "warn", "SCAN_WARNING", false, false},
		{"scanner refusal", "refuse", "SCAN_REFUSED", false, true},
		{"malformed", "clean", "SOURCE_INVALID", true, true},
	} {
		for _, asJSON := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/text", true: "/json"}[asJSON], func(t *testing.T) {
				files := testrepo.Market("m")
				files["private-"+secret] = secret
				if tc.malformed {
					files[".claude-plugin/marketplace.json"] = "{" + secret
				}
				repo := testrepo.New(t, files)
				temporary := t.TempDir()
				t.Setenv("TMPDIR", temporary)
				scans := 0
				sourcecheck.Scan = func(_ context.Context, root string) ([]string, error) {
					scans++
					switch tc.scan {
					case "warn":
						return []string{root + "/" + secret}, nil
					case "refuse":
						return nil, errors.New(root + "/" + secret)
					default:
						return nil, nil
					}
				}
				args := []string{repo}
				if asJSON {
					args = append(args, "--json")
				}
				var out bytes.Buffer
				err := runSourceValidate(context.Background(), &out, args)
				if (err != nil) != tc.fail {
					t.Fatalf("error = %v, output = %s", err, out.String())
				}
				shown := out.String()
				if err != nil {
					shown += err.Error()
				}
				if strings.Contains(shown, secret) || strings.Contains(shown, repo) || strings.Contains(shown, temporary) {
					t.Fatal("output contains private data")
				}
				if tc.code != "" && !strings.Contains(shown, tc.code) {
					t.Fatalf("missing diagnostic %s: %s", tc.code, shown)
				}
				if !tc.malformed && scans != 1 {
					t.Fatalf("scanner calls = %d", scans)
				}
				if asJSON {
					var result struct {
						OK          bool `json:"ok"`
						Diagnostics []struct {
							Location string `json:"location"`
						} `json:"diagnostics"`
					}
					if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.OK == tc.fail {
						t.Fatalf("invalid JSON result: %v %s", err, out.String())
					}
					for _, d := range result.Diagnostics {
						if d.Location != "." {
							t.Fatalf("location = %q", d.Location)
						}
					}
				} else if tc.code != "" && !strings.Contains(out.String(), "  .  ") {
					t.Fatal("missing relative location")
				}
				if got, err := os.ReadFile(state); err != nil || string(got) != secret {
					t.Fatalf("live state changed: %v", err)
				}
				entries, err := os.ReadDir(temporary)
				if err != nil || len(entries) != 0 {
					t.Fatalf("temporary staging remains: %v, %v", entries, err)
				}
			})
		}
	}
}

func TestSourceValidateCommandReportsRelativeItem(t *testing.T) {
	home := testrepo.Isolate(t)
	files := testrepo.Market("m")
	files["a/skills/s/SKILL.md"] = "---\ndescription: [\nprivate-source-excerpt\n---\n"
	repo := testrepo.New(t, files)
	output, err := plain(t, "", "source", "validate", repo, "--json")
	if err == nil || !strings.Contains(output, "ITEM_INVALID") || !strings.Contains(output, "a/skills/s/SKILL.md") ||
		strings.Contains(output, "private-source-excerpt") || strings.Contains(output, repo) {
		t.Fatalf("%v: %s", err, output)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("validation created the Beech home: %v", err)
	}
}

func TestSourceValidateRejectsMalformedComponent(t *testing.T) {
	testrepo.Isolate(t)
	files := testrepo.Market("m")
	files["a/.mcp.json"] = "{\"mcpServers\": [private-component"
	repo := testrepo.New(t, files)
	for _, args := range [][]string{{"source", "validate", repo}, {"source", "validate", repo, "--json"}} {
		output, err := plain(t, "", args...)
		if err == nil || !strings.Contains(output, "COMPONENT_INVALID") || !strings.Contains(output, "a/.mcp.json") ||
			strings.Contains(output, "private-component") {
			t.Fatalf("%v: %s", err, output)
		}
	}
}
