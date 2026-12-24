package sandbox

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const hereScript = "cat <<END\nREACHED\nEND\n"

// The shell of macOS needs the grant for a here-document, and the grant opens no other name in /tmp.
func TestHereDocuments(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the sandbox of Linux has its own /tmp: see TestHereDocumentsOfLinux")
	}
	w := newWorld(t)
	// Names of this run only, so that no file of another one is touched.
	mine := "/tmp/sh-thd-" + strconv.Itoa(os.Getpid())
	other := "/tmp/beech-test-" + strconv.Itoa(os.Getpid())
	w.env = append(w.env, "MINE="+mine, "OTHER="+other)
	for _, name := range []string{mine + "01", mine + "02", mine + "03", other, other + "-sh-thd"} {
		t.Cleanup(func() {
			if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
		})
	}
	if err := os.WriteFile(other+"-sh-thd", []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, shell := range []string{"/bin/sh", "/bin/bash"} {
		script := shell + ` -s <"$DATA/here.sh"`
		w.inside(`printf 'cat <<END\nREACHED\nEND\n' >"$DATA/here.sh"`)
		w.limits.Grant.HereDocuments = false
		if output := w.inside(script); strings.Contains(output, reached) || !strings.Contains(output, NoHereDocument) {
			t.Errorf("%s without the grant: %q", shell, output)
		}
		w.limits.Grant.HereDocuments = true
		if output := w.inside(script); output != reached+"\n" {
			t.Errorf("%s with the grant: %q", shell, output)
		}
	}
	if output := w.inside(hereScript + "cat <<<x"); output != reached+"\nx\n" {
		t.Errorf("a here-document and a here-string: %q", output)
	}
	for name, script := range map[string]string{
		"another name in /tmp":       gets(`echo x >"$OTHER"`),
		"a name that is no number":   gets(`echo x >"${MINE}abc"`),
		"a file of another name":     gets(`cat "$OTHER-sh-thd"`),
		"a list of /tmp":             gets(`ls /tmp/`),
		"a link with such a name":    gets(`ln -s "$KEY" "${MINE}01"`),
		"a hard link to the key":     gets(`ln "$KEY" "${MINE}02"`),
		"a folder with such a name":  gets(`mkdir "${MINE}03"`),
		"the mode of /tmp":           gets(`chmod 700 /private/tmp`),
		"a file in /var/tmp as well": gets(`echo x >"/var/tmp/sh-thd-1$$"`),
	} {
		if output := w.inside(script); strings.Contains(output, reached) {
			t.Errorf("%s: %q", name, output)
		}
	}
	// The form that the grant opens.
	w.opens("a file of that form", gets(`echo x >"${MINE}01" && cat "${MINE}01"`), true)
}

// On Linux the sandbox has its own /tmp, so here-documents work without the grant.
func TestHereDocumentsOfLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the sandbox of Linux")
	}
	w := newWorld(t)
	for _, given := range []bool{false, true} {
		w.limits.Grant.HereDocuments = given
		if output := w.inside(hereScript); output != reached+"\n" {
			t.Errorf("grant %v: %q", given, output)
		}
	}
}
