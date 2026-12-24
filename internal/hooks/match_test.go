package hooks

import (
	"testing"
)

func TestMatchers(t *testing.T) {
	for _, test := range []struct {
		matcher, event, client, tool string
		want                         bool
	}{
		{"", "PreToolUse", ClaudeCode, "Bash", true},
		{"*", "PreToolUse", ClaudeCode, "Bash", true},
		{"Bash", "PreToolUse", ClaudeCode, "Bash", true},
		{"Bash", "PreToolUse", ClaudeCode, "BashOutput", false},
		{"Edit|Write", "PreToolUse", ClaudeCode, "Write", true},
		{"Edit, Write", "PreToolUse", ClaudeCode, "Write", true},
		{"Edit|Write", "PreToolUse", ClaudeCode, "Read", false},
		{"clear,startup", "StopFailure", ClaudeCode, "startup", false},
		{"rate_limit|overloaded", "StopFailure", ClaudeCode, "overloaded", true},
		{"^(?!Bash).*", "PreToolUse", ClaudeCode, "Write", true},
		{"^(?!Bash).*", "PreToolUse", ClaudeCode, "Bash", false},
		{"Note.*", "PreToolUse", ClaudeCode, "NotebookEdit", true},
		{"Edit.", "PreToolUse", ClaudeCode, "NotebookEdit", false},
		{"(", "PreToolUse", ClaudeCode, "Bash", true},
		{"Task", "PreToolUse", ClaudeCode, "Agent", true},
		{"Agent", "PreToolUse", ClaudeCode, "Task", true},
		{"Edit", "PreToolUse", Codex, "apply_patch", true},
		{"Write", "PreToolUse", Codex, "apply_patch", true},
		{"apply_patch", "PreToolUse", Codex, "apply_patch", true},
		{"Edit", "PreToolUse", ClaudeCode, "apply_patch", false},
		{"mcp__plugin_bed_seeds__.*", "PreToolUse", ClaudeCode, "mcp__plugin_bed_seeds__sow", true},
		{"mcp__plugin_bed_seeds__sow", "PreToolUse", ClaudeCode, "mcp__plugin_bed_seeds__sow", true},
		{"mcp__plugin_bed_seeds__sow", "PreToolUse", ClaudeCode, "mcp__seeds__sow", false},
	} {
		if got := matches(test.matcher, test.event, toolNames(test.client, test.tool)); got != test.want {
			t.Errorf("%q for %q of %s: %v", test.matcher, test.tool, test.client, got)
		}
	}
	if !matches("never", "UserPromptSubmit", nil) {
		t.Error("an event without a value ignores the matcher")
	}
	for model, want := range map[string]bool{
		"claude-opus-4-6": true, "claude-opus-4-6-20260101": true, "us.anthropic.claude-opus-4-6-v1:0": true,
		"claude-opus-4-6[1m]": true, "claude-sonnet-5": false, "my-own-model": true,
	} {
		if got := matches("claude-opus-4-6", "PostModelSwitch", modelNames(model)); got != want {
			t.Errorf("the model %q: %v", model, got)
		}
	}
}

func TestConditions(t *testing.T) {
	line := func(text string) call { return call{names: []string{"Bash"}, command: text} }
	for _, test := range []struct {
		condition, command string
		want               bool
	}{
		// The rows of the table in the documentation of Claude Code.
		{"Bash(git *)", "git status", true},
		{"Bash(git *)", "FOO=bar git push", true},
		{"Bash(git *)", "npm test && git push", true},
		{"Bash(git *)", "npm test", false},
		{"Bash(rm *)", "echo $(rm -rf /)", true},
		{"Bash(rm *)", "echo `rm -rf /`", true},
		{"Bash(rm *)", "echo $(date)", false},
		{"Bash(git push *)", "echo $(date)", true},
		{"Bash(git push *)", "echo $HOME", true},
		{"Bash(git push *)", "git push", true},
		{"Bash(git push:*)", "git push origin", true},
		{"Bash(git push:*)", "git pull", false},
		{"Bash(rm *)", "echo 'a; rm x'", false},
		{"Bash(rm *)", `echo "a && rm x"`, false},
		{"Bash(rm *)", "echo a # ; rm x", false},
		{"Bash(rm *)", "ls\nrm x", true},
		{"Bash(rm *)", "ls | rm x", true},
		{"Bash(rm *)", "ls & rm x", true},
		{"Bash(rm *)", "ls 2>&1", false},
		{"Bash(rm *)", "echo 'open", true},
		{"Bash(rm *)", "(rm x)", true},
		{"Bash(rm *)", "if true; then rm x; fi", true},
		{"Bash(rm *)", "cat <<EOF\nEOF", true},
		{"Bash(rm *)", `"r"m x`, true},
		{"Bash(rm *)", "$TOOL x", true},
		{"Bash", "anything", true},
		{"Write", "anything", false},
		{"mcp__beds", "anything", false},
	} {
		if got := holds(test.condition, line(test.command), "/work", "/home/g"); got != test.want {
			t.Errorf("%s for %q: %v", test.condition, test.command, got)
		}
	}
	file := func(tool, path string) call { return call{names: []string{tool}, paths: []string{path}} }
	for _, test := range []struct {
		condition string
		call      call
		want      bool
	}{
		{"Edit(*.md)", file("Edit", "/work/a/b.md"), true},
		{"Edit(*.md)", file("Write", "b.md"), true},
		{"Edit(*.md)", file("Edit", "/work/b.txt"), false},
		{"Edit(*.md)", file("Read", "/work/b.md"), false},
		{"Edit(beds/*.md)", file("Edit", "/work/beds/b.md"), true},
		{"Edit(beds/*.md)", file("Edit", "/work/a/beds/b.md"), false},
		{"Edit(beds/**)", file("Edit", "/work/beds/a/b"), true},
		{"Edit(**/beds)", file("Edit", "/work/a/beds/b"), true},
		{"Edit(./b.md)", file("Edit", "/work/b.md"), true},
		{"Edit(*.md)", file("Edit", "/elsewhere/b.md"), false},
		{"Edit(//elsewhere/*.md)", file("Edit", "/elsewhere/b.md"), true},
		{"Edit(~/.beds)", file("Edit", "/home/g/.beds"), true},
		{"Edit(~/.beds)", file("Edit", "/work/.beds"), false},
		{"Edit(/from/settings)", file("Edit", "/work/x"), true},
		{"Edit([ab])", file("Edit", "/work/x"), true},
		{"Read(*.env)", file("Grep", "/work/a.env"), true},
		{"Write(*.md)", file("Edit", "/work/b.md"), false},
		{"WebFetch(domain:x)", call{names: []string{"WebFetch"}}, true},
		{"mcp__beds__sow", call{names: []string{"mcp__beds__sow"}}, true},
		{"mcp__beds", call{names: []string{"mcp__beds__sow"}}, true},
		{"mcp__beds__*", call{names: []string{"mcp__beds__sow"}}, true},
		{"mcp__bed", call{names: []string{"mcp__beds__sow"}}, false},
	} {
		if got := holds(test.condition, test.call, "/work", "/home/g"); got != test.want {
			t.Errorf("%s for %v %v: %v", test.condition, test.call.names, test.call.paths, got)
		}
	}
}

func TestPatches(t *testing.T) {
	text := "*** Begin Patch\n*** Add File: new.txt\n+one\n*** Update File: /abs/old.txt\n*** Move to: moved.txt\n" +
		"@@ func\n a\n-b\n+c\n*** End of File\n *** Delete File: gone.txt\n*** End Patch"
	got, err := readPatch(text, "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := []operation{
		{kind: "add", path: "/work/new.txt", content: "one\n"},
		{kind: "update", path: "/abs/old.txt", to: "/work/moved.txt", old: "a\nb\n", new: "a\nc\n", hunks: true},
	}
	// A line with a space in front is context of the file before it, as Codex reads it.
	want[1].old += "*** Delete File: gone.txt\n"
	want[1].new += "*** Delete File: gone.txt\n"
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("%+v", got)
	}
	// A header with spaces in front names a file after an added one.
	got, err = readPatch("*** Begin Patch\n*** Add File: a\n+a\n  *** Delete File: b\n*** End Patch", "/work")
	if err != nil || len(got) != 2 || got[1].path != "/work/b" {
		t.Errorf("%+v %v", got, err)
	}
	for _, broken := range []string{
		"", "*** Begin Patch\n*** End Patch", "*** Add File: a\n+a", "*** Begin Patch\nrm -rf\n*** End Patch",
		"*** Begin Patch\n*** Move to: b\n*** End Patch", "*** Begin Patch\n*** Add File: \n*** End Patch",
	} {
		if _, err := readPatch(broken, "/work"); err == nil {
			t.Errorf("%q was read", broken)
		}
	}
}
