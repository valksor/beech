package ripscan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	clean := `<skillscan schema="ripwire.scan-skills/v1" files="1" findings="0" verdict="clean"></skillscan>`
	summary := "ripwire scan: 0 finding(s) total (1 skill file(s) scanned, 0 unscannable file(s) skipped, 0 denylisted subtree(s) not descended)\n"
	// Ripwire 0.7.3 prints this part only when there are such files.
	scripts := strings.Replace(summary, "not descended)", "not descended, 2 code file(s) not flow-scanned)", 1)
	withScripts := strings.Replace(clean, ` verdict=`, ` code_not_flow_scanned="2" verdict=`, 1)
	tests := []struct {
		name, xml, stderr string
		status            int
		fail              bool
		warnings          int
	}{
		{"clean", clean, summary, 0, false, 0},
		{"scripts", withScripts, scripts, 0, false, 1},
		{"coverage", withScripts, strings.Replace(scripts, "0 denylisted", "1 denylisted", 1), 0, false, 2},
		{"scripts only in the report", withScripts, summary, 0, true, 0},
		{"scripts only in the summary", clean, scripts, 0, true, 0},
		{"other number of scripts", withScripts, strings.Replace(scripts, "2 code", "3 code", 1), 0, true, 0},
		{"unknown part of the summary", clean, strings.Replace(summary, "not descended)", "not descended, 2 other file(s))", 1), 0, true, 0},
		{"wrong status", clean, summary, 1, true, 0},
		{"truncated", strings.TrimSuffix(clean, "</skillscan>"), summary, 0, true, 0},
		{"extra document", clean + clean, summary, 0, true, 0},
		{"unreadable", strings.Replace(clean, ` verdict=`, ` skipped="1" verdict=`, 1), strings.Replace(summary, "0 unscannable", "1 unscannable", 1), 0, true, 0},
		{"count mismatch", strings.Replace(clean, `findings="0"`, `findings="1"`, 1), summary, 0, true, 0},
		{"capped", strings.Replace(clean, ` verdict=`, ` capped="1" verdict=`, 1), summary, 0, true, 0},
		{"critical", `<skillscan schema="ripwire.scan-skills/v1" files="1" findings="1" verdict="critical"><f p="/snapshot/x:1" rule="r" sev="critical"/></skillscan>`, strings.Replace(summary, "0 finding", "1 finding", 1), 2, true, 0},
		{"warning", `<skillscan schema="ripwire.scan-skills/v1" files="1" findings="1" verdict="warn"><f p="/snapshot/&lt;x&gt;:1" rule="r" sev="warn"/></skillscan>`, strings.Replace(summary, "0 finding", "1 finding", 1), 1, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warnings, err := report([]byte(tt.xml), tt.stderr, tt.status, "/snapshot")
			if (err != nil) != tt.fail || len(warnings) != tt.warnings {
				t.Fatalf("warnings=%q error=%v", warnings, err)
			}
			for _, w := range warnings {
				if strings.ContainsAny(w, "<>\x1b") {
					t.Fatalf("unsafe warning %q", w)
				}
			}
		})
	}
}

func TestVerify(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ripwire")
	if err := verify(t.Context(), path, "wrong", verifySignature); err == nil || !strings.Contains(err.Error(), "reinstall") {
		t.Fatalf("missing: %v", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf 'ripwire 0.1.0\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := verify(t.Context(), path, "wrong", verifySignature); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("mismatch: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
		t.Fatal(err)
	}
	if err := verify(t.Context(), path, "wrong", verifySignature); err == nil || !strings.Contains(err.Error(), "reinstall") {
		t.Fatalf("broken bundle: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verify(t.Context(), path, "wrong", verifySignature); err == nil {
		t.Fatal("accepted non executable")
	}
}

func TestCriticalAfterWarningAndLastTally(t *testing.T) {
	xml := `<skillscan schema="ripwire.scan-skills/v1" files="1" findings="2" verdict="critical"><f p="/snapshot/warn:1" rule="warning" sev="warn"/><f p="/snapshot/critical:2" rule="FRONTMATTER:model-override" sev="critical"/></skillscan>`
	stderr := "ripwire scan: 0 finding(s) total (0 skill file(s) scanned, 0 unscannable file(s) skipped, 0 denylisted subtree(s) not descended)\n" +
		"ripwire scan: 2 finding(s) total (1 skill file(s) scanned, 0 unscannable file(s) skipped, 0 denylisted subtree(s) not descended)\n"
	_, err := report([]byte(xml), stderr, 2, "/snapshot")
	if err == nil || !strings.Contains(err.Error(), "FRONTMATTER:model-override") || strings.Contains(err.Error(), "/snapshot/") {
		t.Fatalf("critical result: %v", err)
	}
}

func TestNoPathFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ripwire")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	_, err := Check(context.Background(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "reinstall") {
		t.Fatalf("unexpected result with scanner on PATH: %v", err)
	}
}

func TestSubprocessOutputLimit(t *testing.T) {
	var out bounded
	cmd := exec.Command("/usr/bin/head", "-c", strconv.Itoa(limit+1), "/dev/zero")
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil || !out.overflow || out.buffer.Len() > limit {
		t.Fatalf("overflow=%v size=%d error=%v", out.overflow, out.buffer.Len(), err)
	}
}

func TestReportPrioritizesWarnings(t *testing.T) {
	xml := `<skillscan schema="ripwire.scan-skills/v1" files="1" findings="21" verdict="warn">` +
		strings.Repeat(`<f p="/snapshot/example:1" rule="notice" sev="info"/>`, 20) +
		`<f p="/snapshot/example:2" rule="actual-warning" sev="warn"/></skillscan>`
	summary := "ripwire scan: 21 finding(s) total (1 skill file(s) scanned, 0 unscannable file(s) skipped, 0 denylisted subtree(s) not descended)"
	warnings, err := report([]byte(xml), summary, 1, "/snapshot")
	if err != nil || len(warnings) != 21 || !strings.Contains(warnings[0], "actual-warning") {
		t.Fatalf("warnings=%q error=%v", warnings, err)
	}
}

func TestLaunchDiagnostics(t *testing.T) {
	for _, tt := range []struct{ detail, want string }{
		{"bwrap: execvp /bundle/ripwire: Permission denied", "filesystem that allows execution"},
		{"bwrap: execvp /bundle/ripwire: No such file or directory", "requires glibc"},
		{"bwrap: setting up uid map: Permission denied", "sandbox failed"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			err := launchError(tt.detail, false)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}
