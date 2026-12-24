package host

import (
	"context"
	"encoding/json/v2"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// searched are the names that "search" of "beech mcp" gives a client with the handle.
func searched(t *testing.T, dir, handle string) []string {
	t.Helper()
	caller := session.Bind(catalog.Caller{Dir: dir, Role: scope.DefaultRole}, &handle, nil)
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Run(ctx, caller, inRead, outWrite) // reason: the stop of the test ends it with an error
		_ = outWrite.Close()                          // reason: a pipe never fails to close
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	connected, err := client.Connect(context.Background(), &mcp.IOTransport{Reader: outRead, Writer: inWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := connected.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "search", Arguments: map[string]any{"limit": 100}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var found struct {
		Matches []struct {
			Name string `json:"name"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(data, &found); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, match := range found.Matches {
		names = append(names, match.Name)
	}
	return slices.Sorted(slices.Values(names))
}

func TestCatalogAndSearch(t *testing.T) {
	w := newWorld(t)
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden","seeds@garden"],
		"env":{"BED_SOIL":"clay-of-the-rule"}}]`)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	binding := secrets.Binding{Source: "s", Package: "seeds@garden", Variable: "BED_KEY"}
	if err := secrets.Open(home, "file").Set(context.Background(), binding, "secret-of-the-bed", ""); err != nil {
		t.Fatal(err)
	}
	c := dial(t)
	s := w.session(c, `,"off":["beds@garden/skill/watering"]`)
	full := w.session(c, "")

	for _, one := range []made{full, s} {
		got := c.ask("catalog", one.of(""))
		for _, value := range []string{"clay-of-the-rule", "secret-of-the-bed"} {
			if strings.Contains(got.raw, value) {
				t.Errorf("a stored value: %s", got.raw)
			}
		}
		var forAgents, forPersons []string
		for _, item := range got.Result["items"].([]any) {
			entry := item.(map[string]any)
			if entry["person_only"] == true {
				forPersons = append(forPersons, entry["name"].(string))
				if entry["argument_hint"] != "<bed>" {
					t.Errorf("%v", entry)
				}
				continue
			}
			forAgents = append(forAgents, entry["name"].(string))
		}
		slices.Sort(forAgents)
		if want := searched(t, w.dir, one.handle); !slices.Equal(forAgents, want) {
			t.Errorf("catalog %q, search %q", forAgents, want)
		}
		if !slices.Equal(forPersons, []string{"seeds:frost"}) {
			t.Errorf("for persons: %q", forPersons)
		}
	}
}
