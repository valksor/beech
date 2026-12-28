package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/valksor/beech/internal/store"
)

// callLife is how long a stored answer counts.
const callLife = time.Hour

// hostWait is how long the entry of a client waits for the host to take the "ask" of a call. A test shortens it.
var (
	hostWait = 10 * time.Second
	hostLook = 20 * time.Millisecond
)

// The senders of a tool call.
const (
	byClient = "client"
	byHost   = "host"
)

// sharedCall is the one answer of a tool call that a host and the entry of a client can both send.
type sharedCall struct {
	// Same is the digest of the call, and Final that of the call with the input that a hook changed.
	Same  string `json:"same"`
	Final string `json:"final"`
	By    string `json:"by"`
	// HostHas means that the host has read the answer.
	HostHas bool       `json:"host_has"`
	Answer  keptAnswer `json:"answer"`
}

// keptAnswer is a verdict as it is stored, before it is in the form of a sender.
type keptAnswer struct {
	Decision    string                    `json:"decision,omitzero"`
	Reasons     []string                  `json:"reasons,omitzero"`
	Contexts    []string                  `json:"contexts,omitzero"`
	Person      []string                  `json:"person,omitzero"`
	Asked       []string                  `json:"asked,omitzero"`
	Stop        bool                      `json:"stop,omitzero"`
	StopReasons []string                  `json:"stop_reasons,omitzero"`
	Input       jsontext.Value            `json:"input,omitzero"`
	Permissions jsontext.Value            `json:"permissions,omitzero"`
	Interrupt   bool                      `json:"interrupt,omitzero"`
	Top         map[string]jsontext.Value `json:"top,omitzero"`
	Specific    map[string]jsontext.Value `json:"specific,omitzero"`
	Ran         []Ran                     `json:"ran,omitzero"`
}

func keep(v verdict) keptAnswer {
	return keptAnswer{
		Decision: v.decision, Reasons: v.reasons, Contexts: v.contexts, Person: v.person, Asked: v.asked, Stop: v.stop,
		StopReasons: v.stopReasons, Input: v.input, Permissions: v.permissions, Interrupt: v.interrupt, Top: v.top,
		Specific: v.specific, Ran: v.ran,
	}
}

func (k keptAnswer) verdict() verdict {
	return verdict{
		decision: k.Decision, reasons: k.Reasons, contexts: k.Contexts, person: k.Person, asked: k.Asked, stop: k.Stop,
		stopReasons: k.StopReasons, input: k.Input, permissions: k.Permissions, interrupt: k.Interrupt, top: k.Top,
		specific: k.Specific, ran: k.Ran,
	}
}

// shared is where the answer of one call is, and what the call must be for it.
type shared struct{ file, same string }

// shareable is the call of the event, or nil when only one sender can have it.
func (r *runner) shareable() (*shared, error) {
	folder, id := r.project.Session.Folder, r.event.fields.text("tool_use_id")
	name := r.event.name
	if folder == "" || id == "" || !toolEvent(name) || name == "PermissionRequest" || name == "PermissionDenied" {
		return nil, nil
	}
	same, err := r.digest(r.event)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(name + "\x00" + id))
	return &shared{filepath.Join(folder, store.SessionCalls, hex.EncodeToString(sum[:16])), same}, nil
}

// digest is of what "the same call" is, in the form of Claude Code. The folder is that of the session, and the ID of a
// conversation does not count: only one of the two senders may know it.
func (r *runner) digest(e event) (string, error) {
	calls := e.calls
	if e.unreadable {
		calls = e.own
	}
	forms := []any{e.fields.text("tool_use_id"), e.name, resolved(r.projectDir), resolved(e.directory)}
	for _, c := range calls {
		input := slices.Clone(c.fields["tool_input"])
		if len(input) > 0 {
			// The numbers stay as they are written, so that two large ones never count as one.
			err := input.Canonicalize(jsontext.CanonicalizeRawInts(false), jsontext.CanonicalizeRawFloats(false))
			if err != nil {
				return "", fmt.Errorf("compare the input of the call: %w", err)
			}
		}
		forms = append(forms, c.fields.text("tool_name"), string(input))
	}
	data, err := json.Marshal(forms, lenient)
	if err != nil {
		return "", fmt.Errorf("compare the call: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func resolved(directory string) string {
	found := existing(directory)
	if real, err := filepath.EvalSymlinks(found); err == nil {
		return real
	}
	return found
}

// finalDigest is that of the call with the input that the answer gives it.
func (r *runner) finalDigest(input jsontext.Value) (string, error) {
	changed, err := r.event.fields.with("tool_input", input)
	if err != nil {
		return "", err
	}
	next := r.event
	next.fields = changed
	if err := next.split(r.request.Client); err != nil {
		return "", err
	}
	return r.digest(next)
}

// read is the stored answer, if there is one for this call.
func (s *shared) read() (sharedCall, bool) {
	var found sharedCall
	info, err := os.Stat(s.file + ".json")
	if err != nil || time.Since(info.ModTime()) >= callLife {
		return found, false
	}
	data, err := os.ReadFile(s.file + ".json")
	if err != nil || json.Unmarshal(data, &found, lenient) != nil {
		return sharedCall{}, false // reason: the hooks then run again
	}
	return found, found.Same == s.same || found.Final == s.same
}

func (s *shared) write(call sharedCall) error {
	data, err := json.Marshal(call, lenient, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode the answer of the call: %w", err)
	}
	return store.WriteFile(s.file+".json", data)
}

// once runs the hooks of a call once for both of its senders. The second one waits for the first, and takes its
// answer. Without the files the hooks run again, which is safe.
func (r *runner) once(call *shared, sender string) (verdict, error) {
	if call == nil || os.MkdirAll(filepath.Dir(call.file), 0o700) != nil {
		return r.decide()
	}
	unlock, err := store.Flock(r.ending, call.file+".lock")
	if err != nil {
		return r.decide()
	}
	// reason: the end of the process releases the lock too
	defer func() { _ = unlock() }()
	// The same sender again means another call, so only the other one takes the answer.
	if found, ok := call.read(); ok && found.By != sender {
		if sender == byHost && !found.HostHas {
			found.HostHas = true
			_ = call.write(found) // reason: without the mark the entry of the client blocks the call
		}
		return found.Answer.verdict(), nil
	}
	result, err := r.decide()
	// Hooks that were stopped did not give the answer of the call.
	if err != nil || r.ending.Err() != nil {
		return result, err
	}
	final := call.same
	if result.input != nil {
		if final, err = r.finalDigest(result.input); err != nil {
			return result, nil // reason: the second sender runs the hooks again
		}
	}
	// reason: without the file the second sender runs the hooks again
	_ = call.write(sharedCall{Same: call.same, Final: final, By: sender, HostHas: sender == byHost, Answer: keep(result)})
	prune(filepath.Dir(call.file))
	return result, nil
}

// prune removes the answers that are too old to count.
func prune(folder string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return // reason: the end of the session removes the folder
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) >= callLife {
			_ = os.Remove(filepath.Join(folder, entry.Name())) // reason: another process can have removed it
		}
	}
}

// hostSends reports whether the host sends this call too, and asks a person about it.
func (r *runner) hostSends() bool {
	host := r.project.Session
	if !host.Person || r.event.name != "PreToolUse" || !slices.Contains(host.Events, r.event.name) {
		return false
	}
	names := toolNames(r.request.Client, r.event.fields.text("tool_name"))
	return slices.ContainsFunc(host.Tools, func(tool string) bool {
		return tool == "*" || slices.Contains(names, tool)
	})
}

// taken waits until the host has read the answer of the call.
func (s *shared) taken(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, hostWait)
	defer cancel()
	look := time.NewTicker(hostLook)
	defer look.Stop()
	for {
		if found, ok := s.read(); ok && found.HostHas {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-look.C:
		}
	}
}

// forClient is what the entry of a client gets. On an "ask" that the host asks a person about, the entry has no
// decision, and it blocks the call when the host does not take the question in time.
func (r *runner) forClient() (verdict, error) {
	call, err := r.shareable()
	if err != nil {
		return verdict{}, err
	}
	result, err := r.once(call, byClient)
	switch {
	case err != nil || result.decision != ask:
	case call == nil || !r.hostSends():
		r.refuseAsk(&result)
	case call.taken(r.ending):
		result.decision, result.reasons, result.input = "", nil, nil
	default:
		r.request.Ask = false
		r.refuseAsk(&result)
	}
	return result, err
}
