package host

import (
	"encoding/json/jsontext"

	"github.com/valksor/beech/internal/buildinfo"
)

const (
	version = 1
	// resultLimit is the largest result of a tool that a "hook" request can have.
	resultLimit = 8 << 20
	// hookSeconds is longer than all hooks of one event get together.
	hookSeconds = 600
)

type limits struct {
	LineBytes   int `json:"line_bytes"`
	ResultBytes int `json:"result_bytes"`
	HookSeconds int `json:"hook_seconds"`
}

type greeting struct {
	Version int      `json:"version"`
	Beech   string   `json:"beech"`
	Methods []string `json:"methods"`
	Limits  limits   `json:"limits"`
}

func (c *connection) hello(params jsontext.Value) (any, error) {
	var in struct {
		Version int `json:"version"`
		Host    *struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"host"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if in.Version != version {
		failed := refused(codeVersion, "this Beech has version %d of the protocol", version)
		failed.Data = map[string][]int{"supported": {version}}
		return nil, failed
	}
	c.greeted = true
	return greeting{
		Version: version, Beech: buildinfo.Version,
		Methods: []string{"hello", "cancel", "session", "catalog", "hook", "command", "status", "login", "open"},
		Limits:  limits{LineBytes: lineLimit, ResultBytes: resultLimit, HookSeconds: hookSeconds},
	}, nil
}
