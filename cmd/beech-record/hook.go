package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"
)

// answerMark lets the scripted model choose the answer: the event text contains for example "answer=deny".
var answerMark = regexp.MustCompile(`answer=([a-z-]+)`)

func hook(log recorder, client string) error {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read event: %w", err)
	}
	var event struct {
		Name string `json:"hook_event_name"`
		Tool string `json:"tool_name"`
	}
	if err := json.Unmarshal(input, &event); err != nil {
		return fmt.Errorf("parse event: %w", err)
	}
	answer := ""
	if match := answerMark.FindSubmatch(input); match != nil && event.Name == "PreToolUse" {
		answer = string(match[1])
	}
	record := process()
	record["client"], record["event"], record["answer"] = client, json.RawMessage(input), answer
	if err := log.add("hook", record); err != nil {
		return err
	}
	out := map[string]any{"hookEventName": event.Name}
	switch answer {
	case "allow", "deny", "ask":
		out["permissionDecision"], out["permissionDecisionReason"] = answer, "recorded answer "+answer
	case "change":
		out["permissionDecision"] = "allow"
		out["updatedInput"] = map[string]any{"command": "echo changed-by-hook"}
	case "context":
		out["additionalContext"] = "context from the recorded hook"
	case "exit-two":
		fmt.Fprintln(os.Stderr, "recorded block with exit code 2")
		os.Exit(2)
	case "crash":
		os.Exit(3)
	case "slow":
		time.Sleep(30 * time.Second)
		return nil
	default:
		return nil
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"hookSpecificOutput": out})
}
