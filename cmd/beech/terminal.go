package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf16"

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
	if _, err := fmt.Print(question); err != nil {
		return fmt.Errorf("ask: %w", err)
	}
	answer := make(chan string, 1)
	// The read cannot be stopped, so a stop signal ends the wait and then the process.
	go func() {
		text, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			text = "" // end of input is a no
		}
		answer <- strings.TrimRight(text, "\r\n")
	}()
	select {
	case text := <-answer:
		if text == "yes" {
			return nil
		}
	case <-ctx.Done():
	}
	return errNotApproved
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
