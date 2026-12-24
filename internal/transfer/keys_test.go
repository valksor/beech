package transfer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
)

// A new key of the configuration must be carried by the export, or left out of it on purpose.
func TestEachKeyOfTheConfigurationIsKnown(t *testing.T) {
	for _, known := range []struct {
		of   any
		keys string
	}{
		{config.Config{}, "version rules roles runtimes profiles secret_store servers own_servers programs grants options projects"},
		{config.Rule{}, "name directory global packages items off env required sandbox home"},
		{config.Project{}, "directory hooks pinned home sandbox grant"},
		{config.Grant{}, "source git read write programs network decide here_documents"},
		{config.Role{}, "all packages items write"},
	} {
		kind := reflect.TypeOf(known.of)
		var keys []string
		for i := range kind.NumField() {
			key, _, _ := strings.Cut(kind.Field(i).Tag.Get("json"), ",")
			keys = append(keys, key)
		}
		if got := strings.Join(keys, " "); got != known.keys {
			t.Errorf("%s has the keys %q. Make the export carry a new one, or leave it out on purpose. Then add it here",
				kind, got)
		}
	}
}
