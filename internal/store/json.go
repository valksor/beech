package store

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ReadJSON reads a file of the home folder as DecodeJSON does.
func ReadJSON(file string, target any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	return DecodeJSON(file, data, target)
}

// DecodeJSON is strict, so that no key of a file is silently dropped at the next write. file names it in errors.
func DecodeJSON(file string, data []byte, target any) error {
	if !bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{")) {
		return fmt.Errorf("%s: not a JSON object", file)
	}
	if err := json.Unmarshal(data, target, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// WriteJSON replaces a file of the home folder with the value.
func WriteJSON(file string, value any) error {
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("encode %s: %w", file, err)
	}
	return WriteFile(file, append(data, '\n'))
}

// WriteFile replaces a file atomically, with mode 0600.
func WriteFile(file string, data []byte) (err error) {
	// CreateTemp makes the file with mode 0600.
	temp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+tempMark+"*")
	if err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(temp.Name()))
		}
	}()
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	if err := os.Rename(temp.Name(), file); err != nil {
		return fmt.Errorf("replace %s: %w", file, err)
	}
	return nil
}
