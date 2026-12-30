package secretstore

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestScrubberRedactsRawEncodedAndLongestFirst(t *testing.T) {
	var s Scrubber
	short := "12345"
	secret := "sk-live-secret+value/9988=="
	longer := secret + "-extra"

	s.Add(short)
	s.Add(secret)
	s.Add(longer)

	if s.Empty() {
		t.Fatal("expected scrubber to be populated")
	}
	if got := s.Scrub("keep 12345 untouched"); got != "keep 12345 untouched" {
		t.Fatalf("short value should not be scrubbed, got %q", got)
	}

	sample := strings.Join([]string{
		"raw=" + secret,
		"long=" + longer,
		"q=" + url.QueryEscape(secret),
		"b64=" + base64.StdEncoding.EncodeToString([]byte(secret)),
		"rawb64=" + base64.RawURLEncoding.EncodeToString([]byte(secret)),
	}, " ")

	got := s.Scrub(sample)
	for _, needle := range []string{secret, longer, url.QueryEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret))} {
		if strings.Contains(got, needle) {
			t.Fatalf("scrubbed output still contains %q: %q", needle, got)
		}
	}
	if strings.Contains(got, "-extra") {
		t.Fatalf("longest-first ordering failed, residue left: %q", got)
	}
	if strings.Count(got, RedactedPlaceholder) != 5 {
		t.Fatalf("expected 5 redacted placeholders, got %q", got)
	}

	s.Wipe()
	if !s.Empty() {
		t.Fatal("expected scrubber to be empty after Wipe")
	}
	if got := s.Scrub(secret); got != secret {
		t.Fatalf("wiped scrubber should be a no-op, got %q", got)
	}
}

func TestScrubberRedactsPEMBodyLines(t *testing.T) {
	var s Scrubber
	pem := "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n-----END " + "PRIVATE KEY-----"
	s.Add(pem)

	got := s.Scrub("leaked line: MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7")
	if strings.Contains(got, "MIIEvQIBADAN") {
		t.Fatalf("expected PEM body line to be scrubbed, got %q", got)
	}
}
