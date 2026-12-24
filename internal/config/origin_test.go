package config

import "testing"

func TestParseOrigin(t *testing.T) {
	for text, want := range map[string]Origin{
		"https://example.invalid":       {"example.invalid", 443},
		"http://Example.Invalid.":       {"example.invalid", 80},
		"https://example.invalid:8443":  {"example.invalid", 8443},
		"http://127.0.0.1:8080":         {"127.0.0.1", 8080},
		"http://[0:0:0:0:0:0:0:1]:8080": {"::1", 8080},
	} {
		if got, err := ParseOrigin(text); err != nil || got != want {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, text := range []string{
		"", "example.invalid", "example.invalid:443", "ftp://example.invalid", "https://", "https://:443",
		"https://example.invalid/", "https://example.invalid/path", "https://example.invalid?a=1", "https://example.invalid?",
		"https://example.invalid#", "https://me@example.invalid", "https://*.example.invalid", "https://exa mple.invalid",
		"https://exаmple.invalid", "https://example.invalid:0", "https://example.invalid:65536",
		"https://example.invalid:", "https://[fe80::1%25eth0]",
	} {
		if got, err := ParseOrigin(text); err == nil {
			t.Errorf("%q: %+v", text, got)
		}
	}
}
