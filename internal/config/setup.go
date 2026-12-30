package config

import (
	"github.com/valksor/beech/internal/store"
)

// Setup reads config and the installed sources together. Use Effective to
// resolve a last-valid copy, or inspect Err to require the current config.
type Setup struct {
	Config    Config
	Bytes     []byte
	Err       error
	Sources   map[string]store.Source
	Names     map[string]store.ServerName
	SourceErr error
	dir       string
}

func ReadSetup(home store.Store) Setup {
	data, readErr, sources, names, sourceErr := home.ReadSetup()
	settings, raw, err := readConfig(home.Dir(), data, readErr)
	return Setup{Config: settings, Bytes: raw, Err: err, Sources: sources, Names: names, SourceErr: sourceErr, dir: home.Dir()}
}

func (s Setup) Effective(cache bool) (Config, error) {
	return effective(s.dir, s.Config, s.Bytes, s.Err, cache)
}
