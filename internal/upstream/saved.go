package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

const toolsFolder = "tools"

// List is the saved tool list of one server.
type List struct {
	Server string    `json:"server"`
	Source string    `json:"source"`
	Time   time.Time `json:"time"`
	// Declaration is the digest of the declaration that the tools came from.
	Declaration string      `json:"declaration"`
	Tools       []*mcp.Tool `json:"tools"`
}

// ListFolder is where the lists are saved. Each file is replaced as a whole, so its time shows each new list.
func ListFolder(home string) string { return filepath.Join(home, toolsFolder) }

func listFile(home string, server catalog.Server) string {
	sum := sha256.Sum256([]byte(server.Ref() + "\n" + server.Source))
	return filepath.Join(home, toolsFolder, hex.EncodeToString(sum[:16])+".json")
}

func saveList(home string, server catalog.Server, tools []*mcp.Tool) error {
	if err := os.MkdirAll(filepath.Join(home, toolsFolder), 0o700); err != nil {
		return fmt.Errorf("make the folder of the tool lists: %w", err)
	}
	return store.WriteJSON(listFile(home, server), List{
		Server: server.Ref(), Source: server.Source, Time: time.Now().UTC().Truncate(time.Second),
		Declaration: server.Digest, Tools: append([]*mcp.Tool{}, tools...),
	})
}

// Saved returns the saved list of a server, if there is one of its declaration.
func Saved(home string, server catalog.Server) (List, bool, error) {
	file := listFile(home, server)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return List{}, false, nil
	}
	if err != nil {
		return List{}, false, fmt.Errorf("read a saved tool list: %w", err)
	}
	var list List
	if err := store.DecodeJSON(file, data, &list); err != nil {
		return List{}, false, err
	}
	return list, list.Declaration == server.Digest, nil
}

// SavedFiles returns the readable files also with an error, so that one bad file does not keep the others.
func SavedFiles(home string, fits func(server string) bool) (map[string]string, error) {
	entries, err := os.ReadDir(filepath.Join(home, toolsFolder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the saved tool lists: %w", err)
	}
	found := map[string]string{}
	var failed []error
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		file := filepath.Join(home, toolsFolder, entry.Name())
		var header struct {
			Server string `json:"server"`
		}
		data, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(data, &header)
		}
		switch {
		case err != nil:
			failed = append(failed, fmt.Errorf("read %s: %w", file, err))
		case fits(header.Server):
			found[file] = header.Server
		}
	}
	return found, errors.Join(failed...)
}

// RemoveFiles removes saved lists that SavedFiles found.
func RemoveFiles(files map[string]string) error {
	var failed []error
	for file := range files {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, fmt.Errorf("remove a saved tool list: %w", err))
		}
	}
	return errors.Join(failed...)
}

// Marks counts a mark only while it is approved and set, so that no server can widen it.
func Marks(tools []*mcp.Tool, approved []string) (counted, waiting, lost []string) {
	set := map[string]bool{}
	for _, tool := range tools {
		// An approval cannot hold an empty name.
		if tool.Name == "" || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			continue
		}
		set[tool.Name] = true
		if slices.Contains(approved, tool.Name) {
			counted = append(counted, tool.Name)
		} else {
			waiting = append(waiting, tool.Name)
		}
	}
	for _, name := range approved {
		if !set[name] {
			lost = append(lost, name)
		}
	}
	slices.Sort(counted)
	slices.Sort(waiting)
	slices.Sort(lost)
	return counted, waiting, lost
}
