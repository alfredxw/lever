package secretstore

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
	"sync"
)

const (
	// MinScrubSecretBytes avoids false-redacting tiny strings such as "1" or "dev"
	// inside normal command logs.
	MinScrubSecretBytes = 6
	// MinEncodedScrubSecretBytes avoids false-redacting short encoded variants.
	MinEncodedScrubSecretBytes = 8
	RedactedPlaceholder        = "[REDACTED]"
)

// Scrubber replaces known active secret values (plus URL-escaped and Base64
// encodings) with RedactedPlaceholder inside streamed or persisted text.
// Secrets are held strictly in memory and zero-wiped when Wipe is called.
type Scrubber struct {
	mu       sync.RWMutex
	raw      [][]byte
	patterns []string
	replacer *strings.Replacer
}

// Add registers a secret value for redaction. Short values (< MinScrubSecretBytes)
// and empty strings are ignored to avoid corrupting unrelated log output.
func (s *Scrubber) Add(value string) {
	if s == nil {
		return
	}
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < MinScrubSecretBytes {
		return
	}
	candidates := deriveScrubVariants(trimmed)
	if len(candidates) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	existing := make(map[string]struct{}, len(s.patterns)+len(candidates))
	for _, p := range s.patterns {
		existing[p] = struct{}{}
	}
	for _, c := range candidates {
		if _, ok := existing[c]; ok {
			continue
		}
		existing[c] = struct{}{}
		buf := []byte(c)
		s.raw = append(s.raw, buf)
		s.patterns = append(s.patterns, c)
		changed = true
	}
	if !changed {
		return
	}
	// Longest-first avoids leaving suffix residue when one secret contains another.
	sort.Slice(s.patterns, func(i, j int) bool {
		if len(s.patterns[i]) != len(s.patterns[j]) {
			return len(s.patterns[i]) > len(s.patterns[j])
		}
		return s.patterns[i] < s.patterns[j]
	})
	pairs := make([]string, 0, len(s.patterns)*2)
	for _, p := range s.patterns {
		pairs = append(pairs, p, RedactedPlaceholder)
	}
	s.replacer = strings.NewReplacer(pairs...)
}

// Scrub replaces any registered secret variant found in text with RedactedPlaceholder.
func (s *Scrubber) Scrub(text string) string {
	if s == nil || text == "" {
		return text
	}
	s.mu.RLock()
	r := s.replacer
	s.mu.RUnlock()
	if r == nil {
		return text
	}
	return r.Replace(text)
}

// Empty reports whether any secret patterns are currently registered.
func (s *Scrubber) Empty() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	empty := s.replacer == nil
	s.mu.RUnlock()
	return empty
}

// Wipe clears all in-memory secret buffers and resets the scrubber.
func (s *Scrubber) Wipe() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.raw {
		clear(s.raw[i])
		s.raw[i] = nil
	}
	s.raw = nil
	s.patterns = nil
	s.replacer = nil
}

func deriveScrubVariants(secret string) []string {
	seen := make(map[string]struct{}, 6)
	out := make([]string, 0, 6)
	add := func(v string, minLen int) {
		if len(v) < minLen {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}

	add(secret, MinScrubSecretBytes)
	// For multi-line PEM blocks, also redact individual non-header body lines >= 16 bytes
	// so partial line echoes cannot leak key material.
	if strings.Contains(secret, "\n") {
		for _, line := range strings.Split(secret, "\n") {
			line = strings.TrimSpace(line)
			if len(line) >= 16 && !strings.HasPrefix(line, "-----") {
				add(line, 16)
			}
		}
	}

	if len(secret) >= MinEncodedScrubSecretBytes {
		add(url.QueryEscape(secret), MinEncodedScrubSecretBytes)
		add(url.PathEscape(secret), MinEncodedScrubSecretBytes)
		b := []byte(secret)
		add(base64.StdEncoding.EncodeToString(b), MinEncodedScrubSecretBytes)
		add(base64.RawStdEncoding.EncodeToString(b), MinEncodedScrubSecretBytes)
		add(base64.URLEncoding.EncodeToString(b), MinEncodedScrubSecretBytes)
		add(base64.RawURLEncoding.EncodeToString(b), MinEncodedScrubSecretBytes)
	}
	return out
}
