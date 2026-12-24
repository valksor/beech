package hooks

import (
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
)

// onlyMacOS skips a test of what only the sandbox of macOS does.
func onlyMacOS(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the sandbox of macOS")
	}
}

// The shell of macOS cannot write a here-document without the grant, so the hook did not work, whatever it answered.
func TestHereDocumentInAHook(t *testing.T) {
	onlyMacOS(t)
	w := confinedWorld(t, "PreToolUse")
	guard := "cat <<END\n" + `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",` +
		`"permissionDecisionReason":"frost"}}` + "\nEND\n"
	need := required(key("bed") + "/hook/guard.sh")

	w.sandboxed(nil)
	w.confinedDoes(guard)
	got := w.claude("PreToolUse", bash("ls"))
	if !w.ran() || got.decided() != "" || !strings.Contains(got.SystemMessage, "could not write a here-document") ||
		!strings.Contains(got.SystemMessage, `"--here-documents" in "beech grant set bed@garden"`) {
		t.Errorf("without the grant: %s", got.raw)
	}
	w.sandboxed(nil, need)
	w.confinedDoes(guard)
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || strings.Contains(got.raw, "frost") {
		t.Errorf("a required hook without the grant: %s", got.raw)
	}
	w.sandboxed(&config.Grant{HereDocuments: true}, need)
	w.confinedDoes(guard)
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || !strings.Contains(got.raw, "frost") ||
		strings.Contains(got.raw, "here-document") {
		t.Errorf("with the grant: %s", got.raw)
	}

	// A guard that still said no keeps its deny, also when its failure alone blocks nothing.
	w.sandboxed(nil)
	w.confinedDoes("cat <<END >/dev/null\nx\nEND\necho frost >&2; exit 2")
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny ||
		!strings.Contains(got.SystemMessage, "could not write a here-document") {
		t.Errorf("a deny after the failure: %s", got.raw)
	}
	// Without the sandbox, the same words are only words of the hook.
	w.rules(w.rule("bed"))
	w.confinedDoes(`echo '` + sandbox.NoHereDocument + `' >&2`)
	if got := w.claude("PreToolUse", bash("ls")); !w.ran() || strings.Contains(got.raw, "Beech:") {
		t.Errorf("without the sandbox: %s", got.raw)
	}
}

// The person hears which host the sandbox refused.
func TestRefusedHostOfAHook(t *testing.T) {
	w := confinedWorld(t, "PreToolUse")
	grant := config.Grant{Network: config.Network{Origins: []string{"https://example.invalid"}}}
	w.sandboxed(&grant)
	// The shell of the hook does not need a here-document.
	w.confinedDoes("/usr/bin/curl -sS -m 5 http://refused.invalid/ >/dev/null 2>&1; " +
		"/usr/bin/curl -sS -m 5 http://refused.invalid/ >/dev/null 2>&1; true")
	got := w.claude("PreToolUse", bash("ls"))
	want := "Beech: the hook PreToolUse:guard.sh of bed@garden: the sandbox refused the network to refused.invalid:80"
	if !w.ran() || strings.Count(got.SystemMessage, want) != 1 || got.decided() != "" {
		t.Errorf("%s", got.raw)
	}
	w.confinedDoes("")
	if got := w.claude("PreToolUse", bash("ls")); strings.Contains(got.raw, "refused") {
		t.Errorf("nothing was asked for: %s", got.raw)
	}
}
