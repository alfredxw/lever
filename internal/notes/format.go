// Package notes defines Lever's standard Markdown on-disk note format,
// metadata indexing, line-level three-way merge, and v0.4.0 XML migration.
package notes

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const MaxContent = 1 << 20

var IDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Document is the canonical in-memory representation of a Lever note.
type Document struct {
	ID             string
	Title          string
	Project        string
	Markdown       string
	RawFrontmatter string
	DerivedID      bool // A path-based ID must be persisted before moving the file.
}

type frontmatter struct {
	ID      string `yaml:"id,omitempty"`
	Title   string `yaml:"title,omitempty"`
	Project string `yaml:"project,omitempty"`
}

// DeriveID returns a deterministic UUID derived from a library-relative path
// for external Markdown files that do not yet carry YAML frontmatter.
func DeriveID(relPath string) string {
	sum := sha256.Sum256([]byte("lever:note:" + filepath.ToSlash(relPath)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// NormalizeLineEndings converts CRLF and lone CR to LF.
func NormalizeLineEndings(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// ValidateMarkdown verifies size, character validity, and task marker uniqueness.
func ValidateMarkdown(md string) (map[string]Marker, error) {
	md = NormalizeLineEndings(md)
	if len(md) > MaxContent || !validText(md) {
		return nil, errors.New("a note must contain valid UTF-8 Markdown up to 1 MiB")
	}
	return Markers(md)
}

func validText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if (r < ' ' && r != '\t' && r != '\n' && r != '\r') || r == 0xfffe || r == 0xffff {
			return false
		}
	}
	return true
}

func clipRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

// Encode serializes a Lever note to standard Markdown with YAML frontmatter.
func Encode(doc Document) (string, error) {
	if !IDPattern.MatchString(doc.ID) {
		return "", errors.New("note ID must be a UUID")
	}
	if !validText(doc.Title) || !validText(doc.Project) {
		return "", errors.New("note metadata contains invalid characters")
	}
	body := NormalizeLineEndings(doc.Markdown)
	if len(body) > MaxContent || !validText(body) {
		return "", errors.New("note content must be valid UTF-8 up to 1 MiB")
	}
	if _, err := Markers(body); err != nil {
		return "", err
	}
	yamlBytes, err := encodeFrontmatter(doc)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString("---\n")
	out.Write(yamlBytes)
	out.WriteString("---\n")
	if body != "" {
		out.WriteByte('\n')
		out.WriteString(body)
		if !strings.HasSuffix(body, "\n") {
			out.WriteByte('\n')
		}
	}
	return out.String(), nil
}

func encodeFrontmatter(doc Document) ([]byte, error) {
	if strings.TrimSpace(doc.RawFrontmatter) != "" {
		var root yaml.Node
		if err := yaml.Unmarshal([]byte(doc.RawFrontmatter), &root); err == nil &&
			root.Kind == yaml.DocumentNode && len(root.Content) == 1 && root.Content[0].Kind == yaml.MappingNode {
			mapping := root.Content[0]
			setYAMLMappingString(mapping, "id", doc.ID, false)
			setYAMLMappingString(mapping, "title", doc.Title, true)
			setYAMLMappingString(mapping, "project", doc.Project, true)
			var yamlBuf bytes.Buffer
			enc := yaml.NewEncoder(&yamlBuf)
			enc.SetIndent(2)
			if err := enc.Encode(&root); err != nil {
				return nil, err
			}
			if err := enc.Close(); err != nil {
				return nil, err
			}
			return yamlBuf.Bytes(), nil
		}
	}
	fm := frontmatter{
		ID:      doc.ID,
		Title:   doc.Title,
		Project: doc.Project,
	}
	var yamlBuf bytes.Buffer
	enc := yaml.NewEncoder(&yamlBuf)
	enc.SetIndent(2)
	if err := enc.Encode(fm); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return yamlBuf.Bytes(), nil
}

func setYAMLMappingString(mapping *yaml.Node, key, value string, omitEmpty bool) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Kind == yaml.ScalarNode && mapping.Content[i].Value == key {
			if omitEmpty && value == "" {
				mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)
				return
			}
			valNode := mapping.Content[i+1]
			if valNode.Kind == yaml.ScalarNode && valNode.Value == value && valNode.Tag == "!!str" {
				return
			}
			valNode.Kind = yaml.ScalarNode
			valNode.Tag = "!!str"
			valNode.Value = value
			valNode.Style = 0
			valNode.Content = nil
			return
		}
	}
	if omitEmpty && value == "" {
		return
	}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	)
}

// Decode parses a Markdown file (with or without YAML frontmatter) into a Document.
func Decode(relPath, source string) (Document, error) {
	source = strings.TrimPrefix(source, "\xef\xbb\xbf")
	source = NormalizeLineEndings(source)
	if !validText(source) {
		return Document{}, errors.New("note contains invalid characters")
	}
	fm, rawFM, body, hasFM, err := splitFrontmatter(source)
	if err != nil {
		return Document{}, err
	}
	if len(body) > MaxContent {
		return Document{}, errors.New("note content exceeds 1 MiB")
	}
	doc := Document{
		ID:             strings.TrimSpace(fm.ID),
		Title:          strings.TrimSpace(fm.Title),
		Project:        strings.TrimSpace(fm.Project),
		Markdown:       body,
		RawFrontmatter: rawFM,
	}
	if hasFM && doc.ID != "" && !IDPattern.MatchString(doc.ID) {
		return Document{}, errors.New("invalid note ID in frontmatter")
	}
	if doc.ID == "" {
		doc.ID = DeriveID(relPath)
		doc.DerivedID = true
	}
	if !hasFM && doc.Title == "" {
		base := filepath.Base(relPath)
		ext := filepath.Ext(base)
		doc.Title = clipRunes(strings.TrimSpace(strings.TrimSuffix(base, ext)), 100)
	}
	if _, err := Markers(doc.Markdown); err != nil {
		return Document{}, err
	}
	return doc, nil
}

// WithStableID pins a path-derived ID before a move. A regular YAML mapping
// needs just one new line. Keep the original comments, BOM, line endings and
// body untouched. Empty id keys and flow mappings need the YAML encoder.
func WithStableID(relPath, source string) (string, error) {
	doc, err := Decode(relPath, source)
	if err != nil || !doc.DerivedID {
		return source, err
	}
	if doc.RawFrontmatter != "" {
		field := "id: " + doc.ID
		var fm frontmatter
		if err := yaml.Unmarshal([]byte(field+"\n"+doc.RawFrontmatter), &fm); err == nil && fm.ID == doc.ID {
			i := strings.IndexAny(source, "\r\n")
			eol := source[i : i+1]
			if strings.HasPrefix(source[i:], "\r\n") {
				eol = "\r\n"
			}
			return source[:i] + eol + field + source[i:], nil
		}
	}
	return Encode(doc)
}

func splitFrontmatter(source string) (frontmatter, string, string, bool, error) {
	var fm frontmatter
	if !strings.HasPrefix(source, "---\n") {
		return fm, "", strings.TrimSuffix(source, "\n"), false, nil
	}
	rest := source[len("---\n"):]
	idx := -1
	pos := 0
	for pos <= len(rest) {
		lineEnd := strings.IndexByte(rest[pos:], '\n')
		var line string
		var nextPos int
		if lineEnd < 0 {
			line = rest[pos:]
			nextPos = len(rest)
		} else {
			line = rest[pos : pos+lineEnd]
			nextPos = pos + lineEnd + 1
		}
		if line == "---" {
			idx = pos
			rest = rest[nextPos:]
			break
		}
		if lineEnd < 0 {
			break
		}
		pos = nextPos
	}
	if idx < 0 {
		// Not a valid frontmatter fence; treat entire document as Markdown body.
		return fm, "", strings.TrimSuffix(source, "\n"), false, nil
	}
	yamlBlock := source[len("---\n") : len("---\n")+idx]
	if strings.TrimSpace(yamlBlock) != "" {
		if err := yaml.Unmarshal([]byte(yamlBlock), &fm); err != nil {
			// External Markdown file with non-YAML horizontal rule at top: fall back to plain body.
			return frontmatter{}, "", strings.TrimSuffix(source, "\n"), false, nil
		}
	}
	body := rest
	// Strip the single separator blank line emitted by Encode.
	if strings.HasPrefix(body, "\n") {
		body = body[1:]
	}
	body = strings.TrimSuffix(body, "\n")
	return fm, yamlBlock, body, true, nil
}
