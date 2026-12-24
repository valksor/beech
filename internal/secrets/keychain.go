package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	service = "beech"
	keySize = 32
	// The exit status of security is the low byte of the status of the system.
	statusNotFound  = 44  // errSecItemNotFound
	statusNoScreen  = 36  // errSecInteractionNotAllowed, a locked keychain that cannot ask
	statusRefused   = 51  // errSecAuthFailed
	statusCancelled = 128 // errSecUserCanceled
)

// A test replaces these, so that it never reaches the keychain of the person.
var (
	securityProgram = "/usr/bin/security"
	keychainFile    = "" // empty is the login keychain
	securityLimit   = 10 * time.Second
)

var errNoKey = errors.New("the key of the stored values is not in the keychain. " +
	"Remove each value with \"beech secret remove\", and set it again")

func keychain() (string, error) {
	if keychainFile != "" {
		return keychainFile, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the login keychain: %w", err)
	}
	return filepath.Join(home, "Library", "Keychains", "login.keychain-db"), nil
}

// security runs one command. Its errors never have the input or the output, which can hold the key.
func security(ctx context.Context, input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, securityLimit)
	defer cancel()
	command := exec.CommandContext(ctx, securityProgram, args...)
	var stdout, stderr bytes.Buffer
	command.Stdin, command.Stdout, command.Stderr = strings.NewReader(input), &stdout, &stderr
	command.WaitDelay = time.Second
	err := command.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("the keychain did not answer in %g seconds: it can be locked", securityLimit.Seconds())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		if err != nil {
			err = fmt.Errorf("run %s: %w", securityProgram, err)
		}
		return stdout.Bytes(), err
	}
	switch status := exit.ExitCode(); status {
	case statusNotFound:
		return nil, errNoKey
	case statusNoScreen, statusRefused, statusCancelled:
		return nil, fmt.Errorf("the keychain is locked, or the access to it was refused (security ended with %d)", status)
	default:
		// With an input, the message of security could repeat a line of it.
		reason := ""
		if input == "" {
			reason = ": " + strings.TrimSpace(stderr.String())
		}
		return nil, fmt.Errorf("the keychain failed (security ended with %d)%s", status, reason)
	}
}

// account is what the item of the key belongs to: the home folder.
func (s Store) account() string { return filepath.Clean(s.home.Dir()) }

func (s Store) readKey(ctx context.Context) ([]byte, error) {
	file, err := keychain()
	if err != nil {
		return nil, err
	}
	output, err := security(ctx, "", "find-generic-password", "-s", service, "-a", s.account(), "-w", file)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(output)))
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("the item %q of %q in the keychain is not a key of Beech", service, s.account())
	}
	return key, nil
}

// makeKey gives the key on standard input, because each user can read the arguments of a process.
func (s Store) makeKey(ctx context.Context) ([]byte, error) {
	file, err := keychain()
	if err != nil {
		return nil, err
	}
	account, err := word(s.account())
	if err != nil {
		return nil, err
	}
	target, err := word(file)
	if err != nil {
		return nil, err
	}
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("make a key: %w", err)
	}
	line := fmt.Sprintf("add-generic-password -s %s -a %s -w %s %s\n",
		service, account, base64.StdEncoding.EncodeToString(key), target)
	if _, err := security(ctx, line, "-i"); err != nil {
		return nil, fmt.Errorf("store a new key: %w", err)
	}
	stored, err := s.readKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("store a new key: %w", err)
	}
	if !bytes.Equal(stored, key) {
		return nil, errors.New("store a new key: the keychain holds another one")
	}
	return key, nil
}

// word quotes a text for the line that "security -i" splits.
func word(text string) (string, error) {
	if strings.ContainsAny(text, "\r\n\x00") {
		return "", fmt.Errorf("%q has a line break, which the keychain cannot take", text)
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`, nil
}
