package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/term"
)

// requireTerminal is the one gate for each command that approves or changes something.
func requireTerminal() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("this command needs an interactive terminal on standard input and output")
	}
	return nil
}

var errNotApproved = errors.New("not approved: nothing changed")

// confirm asks a person. Only the word yes is a yes.
func confirm(ctx context.Context, question string) error {
	answer, err := ask(ctx, question)
	if err == nil && answer != "yes" {
		return errNotApproved
	}
	return err
}

// ask reads one line of a person. The end of the input and a stop signal are no approval.
func ask(ctx context.Context, question string) (string, error) {
	if _, err := fmt.Print(question); err != nil {
		return "", fmt.Errorf("ask: %w", err)
	}
	type line struct {
		text string
		err  error
	}
	answer := make(chan line, 1)
	// The read cannot be stopped, so a stop signal ends the wait and then the process.
	go func() {
		text, err := bufio.NewReader(os.Stdin).ReadString('\n')
		answer <- line{strings.TrimRight(text, "\r\n"), err}
	}()
	select {
	case got := <-answer:
		if got.err == nil {
			return got.text, nil
		}
	case <-ctx.Done():
	}
	return "", errNotApproved
}

// readHidden reads one line without an echo. The terminal is raw, because a line of the normal mode ends at about
// 1 KB on macOS, and a token can be longer.
func readHidden(ctx context.Context, question string) (_ string, err error) {
	restore, err := hideInput(question)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, restore()) }()
	type answer struct {
		value string
		err   error
	}
	answered := make(chan answer, 1)
	// The read cannot be stopped, so a stop signal ends the wait and then the process.
	go func() {
		value, err := hiddenLine(os.Stdin)
		answered <- answer{value, err}
	}()
	select {
	case got := <-answered:
		return got.value, got.err
	case <-ctx.Done():
		return "", errNotApproved
	}
}

// hideInput makes the terminal raw and asks. restore makes it as it was, and ends the line.
func hideInput(question string) (restore func() error, err error) {
	fd := int(os.Stdin.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("hide the input: %w", err)
	}
	restore = func() error {
		restored := term.Restore(fd, state)
		// reason: a terminal that is gone cannot get an error either
		_, _ = fmt.Println()
		if restored != nil {
			return fmt.Errorf("restore the terminal: %w", restored)
		}
		return nil
	}
	// After the mode, so that no answer to this question is shown.
	if _, err := fmt.Print(question); err != nil {
		return nil, errors.Join(fmt.Errorf("ask: %w", err), restore())
	}
	return restore, nil
}

// hiddenLine edits the line as the normal mode of a terminal does. No error has a part of it.
func hiddenLine(in io.Reader) (string, error) {
	var line []byte
	chunk := make([]byte, 4096)
	for {
		n, err := in.Read(chunk)
		for i, c := range chunk[:n] {
			switch {
			case c == '\r' || c == '\n':
				if strings.Trim(string(chunk[i:n]), "\r\n") != "" {
					return "", errors.New("the value has more than one line: nothing changed")
				}
				return checkedLine(string(line))
			case c == 3 || c == 4 && len(line) == 0: // Ctrl-C, and Ctrl-D as the end of input
				return "", errNotApproved
			case c == 0x7f || c == '\b':
				_, size := utf8.DecodeLastRune(line)
				line = line[:len(line)-size]
			case c == 0x15: // Ctrl-U
				line = line[:0]
			default:
				line = append(line, c)
			}
		}
		if err != nil {
			return "", fmt.Errorf("read the value: %w", err)
		}
	}
}

// checkedLine refuses what a key such as an arrow adds, and what the file cannot keep.
func checkedLine(value string) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsFunc(value, func(c rune) bool { return c != '\t' && unicode.IsControl(c) }) {
		return "", errors.New("the value has a control character or is not UTF-8: nothing changed")
	}
	return value, nil
}

// escape writes each character that is not printable, such as a terminal control code, as \x1b or \u009b.
func escape(text string) string {
	var result strings.Builder
	for _, c := range text {
		if unicode.IsPrint(c) {
			result.WriteRune(c)
			continue
		}
		quoted := fmt.Sprintf("%+q", c)
		result.WriteString(quoted[1 : len(quoted)-1])
	}
	return result.String()
}

// escapeLines does the same and keeps line breaks, for encoded JSON and for error messages.
func escapeLines(text string) string {
	var result strings.Builder
	for _, c := range text {
		if c == '\n' || unicode.IsPrint(c) {
			result.WriteRune(c)
			continue
		}
		for _, unit := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&result, `\u%04x`, unit)
		}
	}
	return result.String()
}
