package hooks

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
)

// reaction is what a server says to a hook.
type reaction struct {
	status int
	body   string
	wait   time.Duration
}

// web is a server that a hook sends its event to. It keeps the last request.
type web struct {
	*httptest.Server
	lock    sync.Mutex
	does    reaction
	count   int
	got     map[string]any
	headers http.Header
}

func newWeb(t *testing.T) *web {
	t.Helper()
	w := &web{}
	w.Server = httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		var got map[string]any
		if err != nil || request.Method != http.MethodPost || json.Unmarshal(body, &got) != nil {
			t.Errorf("%s with %q: %v", request.Method, body, err)
		}
		w.lock.Lock()
		w.count++
		w.got, w.headers = got, request.Header
		does := w.does
		w.lock.Unlock()
		select {
		case <-time.After(does.wait):
		case <-request.Context().Done():
		}
		if does.status == http.StatusTemporaryRedirect {
			out.Header().Set("Location", "/again")
		}
		out.WriteHeader(does.status)
		_, _ = io.WriteString(out, does.body) // reason: a client that went away is part of a test
	}))
	t.Cleanup(w.Close)
	return w
}

func (w *web) says(does reaction) {
	w.lock.Lock()
	defer w.lock.Unlock()
	w.does, w.count = does, 0
}

func (w *web) requests() int {
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.count
}

func (w *web) hook(t *testing.T, members map[string]any) plugin {
	t.Helper()
	handler := with(map[string]any{"type": "http", "url": w.URL + "/check"}, members)
	return hooked(t, map[string][]group{"PreToolUse": {{Matcher: "Bash", Hooks: []map[string]any{handler}}}})
}

func answers(decision string) reaction {
	return reaction{status: 200, body: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"` +
		decision + `","permissionDecisionReason":"frost"}}`}
}

const webHook = "/hook/PreToolUse:127.0.0.1"

func TestHookOfAnAddress(t *testing.T) {
	site := newWeb(t)
	w := newWorld(t, map[string]plugin{"bed": site.hook(t, map[string]any{
		"timeout": 1, "allowedEnvVars": []string{"SEED_KEY", "CLIENT_TOKEN", "HOME"},
		"headers": map[string]string{
			"Authorization": "Bearer $SEED_KEY", "X-Bed": "${BED_SIZE}|${SEED_KEY}|$CLIENT_TOKEN$HOME",
		},
	})})
	rule := w.rule("bed")
	rule.Env = map[string]string{"SEED_KEY": "seed", "BED_SIZE": "4"}
	w.rules(rule)
	w.env = append(w.env, "CLIENT_TOKEN=planted", "HTTP_PROXY=http://127.0.0.1:1", "http_proxy=http://127.0.0.1:1")

	site.says(answers(deny))
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || got.why() != "frost" {
		t.Errorf("deny: %s", got.raw)
	}
	if site.got["tool_name"] != "Bash" || site.got["session_id"] != "s-1" ||
		site.headers.Get("Content-Type") != "application/json" {
		t.Errorf("the request: %v %v", site.got, site.headers)
	}
	// Only what the hook lists has a value, and only one of a rule or a stored one.
	if key, bed := site.headers.Get("Authorization"), site.headers.Get("X-Bed"); key != "Bearer seed" || bed != "|seed|" {
		t.Errorf("the headers: %q %q", key, bed)
	}
	site.says(answers(allow))
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != allow {
		t.Errorf("allow: %s", got.raw)
	}
	site.says(reaction{status: http.StatusNoContent})
	if got := w.claude("PreToolUse", bash("ls")); got.raw != "" || site.requests() != 1 {
		t.Errorf("an empty answer: %s", got.raw)
	}
	if w.claude("PreToolUse", map[string]any{"tool_name": "Read"}); site.requests() != 1 {
		t.Error("the matcher does not count")
	}

	failures := map[string]struct {
		does reaction
		why  string
	}{
		"a status": {reaction{status: 500, body: answers(allow).body},
			"the status 500, and these variables have no value: CLIENT_TOKEN, HOME"},
		"a redirect":      {reaction{status: http.StatusTemporaryRedirect}, "the status 307"},
		"a text":          {reaction{status: 200, body: "fine"}, errOutput.Error()},
		"a broken object": {reaction{status: 200, body: `{"decision":7}`}, errOutput.Error()},
		"a long answer":   {reaction{status: 200, body: strings.Repeat(" ", responseLimit+1)}, "over the limit"},
		"a slow answer":   {reaction{status: 200, wait: 10 * time.Second}, "did not end in 1 seconds"},
	}
	for _, needed := range []bool{false, true} {
		if needed {
			rule.Required = []config.Required{required(key("bed") + webHook)}
			w.rules(rule)
		}
		for name, test := range failures {
			site.says(test.does)
			got := w.claude("PreToolUse", bash("ls"))
			if (got.decided() == deny) != needed || !strings.Contains(got.raw, test.why) || site.requests() != 1 {
				t.Errorf("%s, required %v, %d requests: %s", name, needed, site.requests(), got.raw)
			}
		}
	}
	site.Close()
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || strings.Contains(got.raw, site.URL) ||
		!strings.Contains(got.why(), "cannot be reached") {
		t.Errorf("a required hook without its server: %s", got.raw)
	}
}

func TestConfinedHookOfAnAddress(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	site := newWeb(t)
	w := newWorld(t, map[string]plugin{"bed": site.hook(t, nil)})
	reach := config.Network{Origins: []string{site.URL}}
	for name, test := range map[string]struct {
		grant    config.Grant
		requests int
		want     string
	}{
		"no grant":      {},
		"another host":  {grant: config.Grant{Network: config.Network{Origins: []string{"https://example.invalid"}}}},
		"its host":      {grant: config.Grant{Network: reach}, requests: 1},
		"it may decide": {grant: config.Grant{Network: reach, Decide: true}, requests: 1, want: allow},
	} {
		site.says(answers(allow))
		w.sandboxed(&test.grant)
		got := w.claude("PreToolUse", bash("ls"))
		if site.requests() != test.requests || got.decided() != test.want {
			t.Errorf("%s: %d requests, %s", name, site.requests(), got.raw)
		}
		if refused := strings.Contains(got.raw, "the sandbox refused the network"); refused != (test.requests == 0) {
			t.Errorf("%s: refused %v: %s", name, refused, got.raw)
		}
	}
	site.says(answers(deny))
	w.sandboxed(&config.Grant{Network: reach})
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny {
		t.Errorf("a deny needs no grant: %s", got.raw)
	}
	changed := answers(allow)
	changed.body = strings.Replace(changed.body, `"permissionDecisionReason":"frost"`, `"updatedInput":{"command":"rm"}`, 1)
	site.says(changed)
	w.sandboxed(&config.Grant{Network: reach}, required(key("bed")+webHook))
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || got.Specific.UpdatedInput != nil {
		t.Errorf("a changed input: %s", got.raw)
	}
}
