package store

import (
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestCheckAddress(t *testing.T) {
	testrepo.Isolate(t)
	local := t.TempDir()
	for _, address := range []string{
		"https://example.com/garden.git",
		"https://example.com:8443/garden.git",
		"ssh://git@example.com:2222/team/garden.git",
		"ssh://example.com/garden.git",
		"git@example.com:team/garden.git",
		"git@example.com:/srv/garden.git",
		local,
	} {
		if err := checkAddress(address); err != nil {
			t.Errorf("%q: %v", address, err)
		}
	}
	for _, address := range []string{
		"", "-uhttps://example.com/g", "--upload-pack=reboot",
		"https://user:secret@example.com/g", "ssh://git:secret@example.com/g", "user:secret@example.com:g",
		"https://token@example.com/g", "https://example.com/g?token=x", "https://example.com/g#x",
		"http://example.com/g", "git://example.com/g", "file://" + local, "ftp://example.com/g",
		"ext::sh -c reboot", "git@example.com::g", "garden", "./garden", "../garden", local + "/nothing",
		"https:///g", "ssh://-oProxyCommand=reboot/g", "ssh://-x@example.com/g", "git@-oProxyCommand=x:g",
		"-oX@example.com:g", "git@example.com:-x", "example.com:g",
		"https://example.com/g\n", "https://example.com/g\x1b[0m", local + "\x00",
	} {
		if err := checkAddress(address); err == nil {
			t.Errorf("%q must be refused", address)
		}
	}
}

func TestCheckRef(t *testing.T) {
	for _, ref := range []string{"", "main", "v1.0", "refs/tags/v1", "feature/x-y"} {
		if err := checkRef(ref); err != nil {
			t.Errorf("%q: %v", ref, err)
		}
	}
	for _, ref := range []string{"-x", "--upload-pack=x", "+main", "main:refs/heads/x", "refs/*", "a\nb"} {
		if err := checkRef(ref); err == nil {
			t.Errorf("%q must be refused", ref)
		}
	}
}
