// Package codemode runs a short JavaScript program in a process of its own, and lets it call what its parent offers.
package codemode

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

// WorkerCommand is the argument that makes Beech the process that runs a program. It is no command of a person.
const WorkerCommand = "execute-worker"

const (
	// MaxCode is the size of a program, and MaxSeconds the longest time that a caller can ask for.
	MaxCode    = 100 << 10
	MaxSeconds = 300

	maxMessage = 4 << 10
)

// The functions of a program that the parent answers.
const (
	Search = "search"
	Load   = "load"
	Tool   = "call"
)

// The types of the lines between the parent and its worker.
const (
	typeRun   = "run"
	typeReply = "reply"
	typeCall  = "call"
	typeDone  = "done"
	typeLimit = "limit"

	limitOutput = "output"
)

// Limits are what a program gets. The parent ends the worker when one is passed.
type Limits struct {
	Time   time.Duration
	Memory int64
	// Output is of what the program printed and returned together, and Line of one line of the worker.
	Output, Line int
	// Calls is of the whole program, and Parallel of those that run at the same time. Further ones wait.
	Calls, Parallel int
}

// Defaults are the limits of a program that asks for no other time.
func Defaults() Limits {
	return Limits{
		Time: time.Minute, Memory: 256 << 20, Output: 100 << 10, Line: 1 << 20, Calls: 100, Parallel: 8,
	}
}

// parentLine is a line to the worker: the program, or the answer of one of its calls.
type parentLine struct {
	Type   string `json:"type"`
	Code   string `json:"code,omitzero"`
	Memory int64  `json:"memory,omitzero"`
	Output int    `json:"output,omitzero"`
	Line   int    `json:"line,omitzero"`
	ID     int    `json:"id,omitzero"`
	// Value is what the call gave, and Error why it failed.
	Value jsontext.Value `json:"value,omitzero"`
	Error string         `json:"error,omitzero"`
}

// workerLine is a line of the worker.
type workerLine struct {
	Type string `json:"type"`
	// ID, Name and Args are of a call.
	ID   int              `json:"id,omitzero"`
	Name string           `json:"name,omitzero"`
	Args []jsontext.Value `json:"args,omitzero"`
	// Result, Printed and Failure are of the end.
	Result  jsontext.Value `json:"result,omitzero"`
	Printed string         `json:"output,omitzero"`
	Failure *Failure       `json:"error,omitzero"`
	Limit   string         `json:"limit,omitzero"`
}

// Failure is why a program did not end well. Line counts from 1 in its code, and is 0 when it is not known.
type Failure struct {
	Message string `json:"message"`
	Line    int    `json:"line,omitzero"`
}

// LimitError says which limit a program passed.
type LimitError struct{ Text string }

func (e *LimitError) Error() string { return e.Text }

// CheckCode refuses a program that cannot start.
func CheckCode(code string) error {
	switch {
	case code == "":
		return errors.New(`"code" is empty`)
	case len(code) > MaxCode:
		return fmt.Errorf(`"code" is over %d KB, which is the limit for a program`, MaxCode>>10)
	}
	return nil
}

// encodeLine writes one line. A program can make a text that is not valid UTF-8, which must not stop the line.
func encodeLine(value any) ([]byte, error) {
	// In one order, so that a program sees the same answer as the same JSON.
	data, err := json.Marshal(value, jsontext.AllowInvalidUTF8(true), json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode a line: %w", err)
	}
	return append(data, '\n'), nil
}

func decodeLine(data []byte, into any) error {
	return json.Unmarshal(data, into, json.RejectUnknownMembers(true), jsontext.AllowInvalidUTF8(true))
}
