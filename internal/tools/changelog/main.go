// Command changelog checks the entries of the changelog, and writes from them what a release needs. Run it in the top
// folder of the repository. changelog/README.md describes the entries.
//
//	changelog check [<commit>]    checks the texts, and that the commits after <commit> bring an entry.
//	                              Without <commit>, those that origin/master does not have
//	changelog release <folder>    writes version, CHANGELOG.md and notes.md of the next release into the folder.
//	                              COMMIT_MESSAGE is the message of the last commit
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "changelog:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "check":
		return check(".", "origin/master")
	case len(args) == 2 && args[0] == "check":
		return check(".", args[1])
	case len(args) == 2 && args[0] == "release":
		message, ok := os.LookupEnv("COMMIT_MESSAGE")
		if !ok {
			return errors.New("COMMIT_MESSAGE is not set")
		}
		return release(".", args[1], message, time.Now().UTC())
	}
	return errors.New("usage: changelog check [<commit>] | changelog release <folder>")
}

func git(repo string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(output)), nil
}

// lines are those of the text that are not empty.
func lines(text string) []string {
	return strings.FieldsFunc(text, func(c rune) bool { return c == '\n' })
}
