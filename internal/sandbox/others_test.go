package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// A confined program cannot have the system start another program for it, which would run without the sandbox. Each
// target belongs to the test, and writes a marker when it runs.
func TestNoOtherProgramActs(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("open and launchctl of macOS")
	}
	w := newWorld(t)
	name := "beech-test-" + strconv.Itoa(os.Getpid())
	marker := filepath.Join(testrepo.Dir(t), "marker")
	// without runs a command of the test itself, outside the sandbox.
	without := func(program string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, program, args...).Run()
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	// Without one, the control without the sandbox cannot work.
	if err := without("/bin/launchctl", "print", domain); err != nil {
		t.Skip("open and launchctl need a desktop session of the user: ", err)
	}

	app := filepath.Join(w.limits.Project, "Target.app")
	testrepo.Write(t, app, map[string]string{
		"Contents/Info.plist": `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
			`<key>CFBundleExecutable</key><string>run</string><key>CFBundleIdentifier</key><string>test.` + name +
			`</string><key>CFBundlePackageType</key><string>APPL</string><key>LSUIElement</key><true/></dict></plist>`,
		"Contents/MacOS/run": "#!/bin/sh\necho >\"" + marker + "\"\n",
	})
	if err := os.Chmod(filepath.Join(app, "Contents", "MacOS", "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(w.limits.Project, "job.plist")
	testrepo.Write(t, w.limits.Project, map[string]string{"job.plist": fmt.Sprintf(
		`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>%s</string>`+
			`<key>ProgramArguments</key><array><string>/usr/bin/touch</string><string>%s</string></array>`+
			`<key>RunAtLoad</key><true/></dict></plist>`, name, marker)})
	remove := func() {
		_ = without("/bin/launchctl", "bootout", domain+"/"+name) // reason: there is no job to remove in most cases
	}
	t.Cleanup(func() {
		remove()
		// The system notes each application that it opened.
		if err := without("/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/"+
			"Support/lsregister", "-u", app); err != nil {
			t.Log(err)
		}
	})

	for way, script := range map[string]string{
		"open":      gets(`/usr/bin/open -g -n -W "` + app + `"`),
		"launchctl": gets(`/bin/launchctl bootstrap ` + domain + ` "` + job + `"`),
	} {
		for _, confined := range []bool{false, true} {
			if err := os.RemoveAll(marker); err != nil {
				t.Fatal(err)
			}
			output, err := w.run(confined, script)
			if sandboxSaid(output) {
				t.Fatalf("%s: %v: %s", way, err, output)
			}
			if confined {
				_, missing := os.Stat(marker)
				loaded := without("/bin/launchctl", "print", domain+"/"+name) == nil
				if err == nil || !os.IsNotExist(missing) || loaded {
					t.Errorf("%s, confined: %v, marker %v, job loaded %v: %s", way, err, missing, loaded, output)
				}
			} else {
				for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
					if _, err := os.Stat(marker); err == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: the control without the sandbox fails: %v: %s", way, err, output)
					}
				}
			}
			remove()
		}
	}
}
