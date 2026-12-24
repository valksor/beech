package servers

import (
	"encoding/json/jsontext"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const shed = `"type":"http","url":"https://garden.example/mcp"`

func TestLoginDeclarations(t *testing.T) {
	for name, c := range map[string]struct {
		layout, more string
		want         OAuth
		host         string
		unread       []string
	}{
		"nothing": {claude, ``, OAuth{}, "127.0.0.1", nil},
		"claude": {
			claude, `"oauth":{"clientId":"shed","callbackPort":3118,"scopes":"beds  paths",` +
				`"authServerMetadataUrl":"https://login.example/meta"}`,
			OAuth{ClientID: "shed", CallbackPort: 3118, Scopes: []string{"beds", "paths"}}, "localhost",
			[]string{"oauth.authServerMetadataUrl"},
		},
		"codex": {
			codex, `"oauth":{"client_id":"shed","client_secret":"planted","callback_port":3119,` +
				`"callback_url":"http://127.0.0.1:3119/back"},"scopes":["beds","paths"],` +
				`"oauth_resource":"https://garden.example/mcp"`,
			OAuth{
				ClientID: "shed", ClientSecret: "planted", CallbackPort: 3119, CallbackURL: "http://127.0.0.1:3119/back",
				Scopes: []string{"beds", "paths"},
			}, "127.0.0.1", nil,
		},
		"the other spellings": {
			codex, `"oauth":{"clientId":"shed","callbackPort":1,"callbackUrl":"http://[::1]/back"},` +
				`"oauth_resource":"https://garden.example/"`,
			OAuth{ClientID: "shed", CallbackPort: 1, CallbackURL: "http://[::1]/back"}, "127.0.0.1", nil,
		},
		"what is not used": {
			claude, `"oauth":{"callback_url":"https://garden.example/back","audience":1},` +
				`"oauth_resource":"https://other.example","zone":1`,
			OAuth{}, "127.0.0.1", []string{"oauth.audience", "oauth.callback_url", "oauth_resource", "zone"},
		},
		"a callback of the network": {
			claude, `"oauth":{"callbackUrl":"http://garden.example/back"}`, OAuth{}, "127.0.0.1",
			[]string{"oauth.callbackUrl"},
		},
		"agent plugins": {
			agent, `"oauth":{"clientId":"shed"},"scopes":["beds"],"oauth_resource":"x"`, OAuth{}, "127.0.0.1",
			[]string{"oauth", "oauth_resource", "scopes"},
		},
	} {
		text := "{" + shed + "}"
		if c.more != "" {
			text = "{" + shed + "," + c.more + "}"
		}
		d := definition(t, c.layout, text)
		if len(c.want.Scopes) == 0 {
			d.OAuth.Scopes = nil
		}
		if !reflect.DeepEqual(d.OAuth, c.want) || d.CallbackHost() != c.host || !slices.Equal(d.Unread, c.unread) {
			t.Errorf("%s: %+v at %s, not read: %v", name, d.OAuth, d.CallbackHost(), d.Unread)
		}
	}
	own, err := ReadOwn(declare("barn", "{"+shed+`,"oauth":{"clientId":"shed"}}`))
	if err != nil || own.CallbackHost() != "localhost" {
		t.Errorf("%v %q", err, own.CallbackHost())
	}
}

func TestLoginDeclarationsOfAWrongType(t *testing.T) {
	for more, want := range map[string]string{
		`"oauth":"shed"`:                             `"oauth"`,
		`"oauth":null`:                               `"oauth" is null`,
		`"oauth":{"clientId":1}`:                     `"oauth.clientId"`,
		`"oauth":{"client_secret":[]}`:               `"oauth.client_secret"`,
		`"oauth":{"callbackPort":"3118"}`:            `"oauth.callbackPort"`,
		`"oauth":{"callback_port":70000}`:            `"oauth.callback_port" is not a port`,
		`"oauth":{"callbackUrl":1}`:                  `"oauth.callbackUrl"`,
		`"oauth":{"callback_url":null}`:              `"oauth.callback_url" is null`,
		`"oauth":{"scopes":["beds"]}`:                `"oauth.scopes"`,
		`"oauth":{"clientId":"a","client_id":"b"}`:   `sets both "clientId" and "client_id"`,
		`"scopes":"beds"`:                            `"scopes"`,
		`"scopes":[""]`:                              `an empty scope`,
		`"oauth_resource":1`:                         `"oauth_resource"`,
		`"oauth":{"callbackPort":1,"clientId":null}`: `"oauth.clientId" is null`,
	} {
		_, err := Read(declare("weather", "{"+shed+","+more+"}"), codex)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", more, err)
		}
	}
}

func TestShownDeclaration(t *testing.T) {
	for _, text := range []string{
		`{` + shed + `,"oauth":{"clientId":"shed","client_secret":"planted"}}`,
		`{` + shed + `,"oauth":{"clientSecret":"planted"}}`,
	} {
		got := string(Shown(jsontext.Value(text)))
		if strings.Contains(got, "planted") || !strings.Contains(got, `"[redacted]"`) ||
			!strings.Contains(got, "https://garden.example/mcp") {
			t.Errorf("%s", got)
		}
	}
	for _, text := range []string{`{` + shed + `,"oauth":{"clientId":"shed"}}`, `{` + shed + `}`, `["planted"]`} {
		if got := string(Shown(jsontext.Value(text))); got != text {
			t.Errorf("%s", got)
		}
	}
}

func TestAuthorizationOfADeclaration(t *testing.T) {
	for more, want := range map[string]bool{
		`"headers":{"authorization":"x"}`:            true,
		`"http_headers":{"AUTHORIZATION":"x"}`:       true,
		`"bearer_token_env_var":"TOKEN"`:             true,
		`"env_http_headers":{"Authorization":"A"}`:   true,
		`"headers":{"X-Authorization":"x"}`:          false,
		`"headersHelper":"printf"`:                   false,
		`"oauth":{"clientId":"shed"}`:                false,
		`"env_http_headers":{"X-Beds":"BEDS_TOKEN"}`: false,
	} {
		d := definition(t, codex, "{"+shed+","+more+"}")
		if d.DeclaresAuthorization() != want {
			t.Errorf("%s: %v", more, !want)
		}
	}
}
