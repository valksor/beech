package hooks

import (
	"encoding/json/jsontext"
	"testing"
)

// A cancel guards like a deny, so it stays when the caller may not see the hook. Its other members do not.
func TestHiddenCancel(t *testing.T) {
	for action, kept := range map[string]int{`"cancel"`: 1, `"accept"`: 0} {
		got := hide("ElicitationResult", answer{specific: map[string]jsontext.Value{
			"action": jsontext.Value(action), "content": jsontext.Value(`{"bed":"north"}`),
		}}).specific
		if len(got) != kept || kept == 1 && string(got["action"]) != action {
			t.Errorf("%s: %v", action, got)
		}
	}
}
