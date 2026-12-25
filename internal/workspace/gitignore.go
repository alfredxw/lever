package workspace

import (
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const maxIgnoreFileBytes = 256 << 10

type ignoreRule struct {
	negate   bool
	dirOnly  bool
	anchored bool
	re       *regexp.Regexp
}

type ignoreScope struct {
	dir    string // slash-separated relative dir ("." for root)
	rules  []ignoreRule
	parent *ignoreScope
}

func loadIgnoreScope(root *os.Root, relDir string, parent *ignoreScope) *ignoreScope {
	var rules []ignoreRule
	// .gitignore applies first, then .ignore overrides (matching ripgrep precedence).
	for _, name := range []string{".gitignore", ".ignore"} {
		filePath := name
		if relDir != "." && relDir != "" {
			filePath = relDir + "/" + name
		}
		rules = append(rules, readIgnoreFile(root, filePath)...)
	}
	if len(rules) == 0 {
		return parent
	}
	return &ignoreScope{dir: relDir, rules: rules, parent: parent}
}

func readIgnoreFile(root *os.Root, relPath string) []ignoreRule {
	rel := filepath.FromSlash(relPath)
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || isCloudOnlyInfo(info) || info.Size() > maxIgnoreFileBytes {
		return nil
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil
	}
	defer f.Close()
	var rules []ignoreRule
	scanner := bufio.NewScanner(io.LimitReader(f, maxIgnoreFileBytes))
	for scanner.Scan() {
		if rule, ok := parseIgnoreRule(scanner.Text()); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

func parseIgnoreRule(raw string) (ignoreRule, bool) {
	line := strings.TrimSuffix(raw, "\r")
	// Trim unescaped trailing spaces.
	for len(line) > 0 && line[len(line)-1] == ' ' {
		if len(line) >= 2 && line[len(line)-2] == '\\' {
			line = line[:len(line)-2] + " "
			break
		}
		line = line[:len(line)-1]
	}
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	}
	var rule ignoreRule
	if strings.HasPrefix(line, "!") {
		rule.negate = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	if line == "" {
		return ignoreRule{}, false
	}
	if strings.HasSuffix(line, "/") {
		rule.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return ignoreRule{}, false
	}
	if strings.HasPrefix(line, "/") {
		rule.anchored = true
		line = strings.TrimLeft(line, "/")
	} else if strings.Contains(line, "/") {
		rule.anchored = true
	}
	re, err := compileIgnoreGlob(line, rule.anchored)
	if err != nil {
		return ignoreRule{}, false
	}
	rule.re = re
	return rule, true
}

func compileIgnoreGlob(pattern string, anchored bool) (*regexp.Regexp, error) {
	var b strings.Builder
	if anchored {
		b.WriteString("^")
	} else {
		b.WriteString("(^|/)")
	}
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '\\':
			if i+1 < len(pattern) {
				i++
				b.WriteString(regexp.QuoteMeta(string(pattern[i])))
			} else {
				b.WriteString(`\\`)
			}
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(.*/)?")
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := i + 1
			if end < len(pattern) && (pattern[end] == '!' || pattern[end] == '^') {
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				end++
			}
			for end < len(pattern) && pattern[end] != ']' {
				end++
			}
			if end < len(pattern) {
				cls := pattern[i+1 : end]
				if strings.HasPrefix(cls, "!") {
					cls = "^" + cls[1:]
				}
				b.WriteByte('[')
				b.WriteString(cls)
				b.WriteByte(']')
				i = end
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// ignored evaluates ignore rules from nearest directory up to root.
// Within each scope, the last matching rule decides; deeper scopes override parents.
func (s *ignoreScope) ignored(relPath string, isDir bool) bool {
	if s == nil {
		return false
	}
	for cur := s; cur != nil; cur = cur.parent {
		local := relPath
		if cur.dir != "" && cur.dir != "." {
			prefix := cur.dir + "/"
			if !strings.HasPrefix(relPath, prefix) {
				continue
			}
			local = relPath[len(prefix):]
		}
		base := path.Base(local)
		decided := 0 // 0=none, 1=ignore, -1=whitelist
		for _, r := range cur.rules {
			if r.dirOnly && !isDir {
				continue
			}
			target := local
			if !r.anchored {
				target = base
			}
			if r.re.MatchString(target) {
				if r.negate {
					decided = -1
				} else {
					decided = 1
				}
			}
		}
		if decided != 0 {
			return decided > 0
		}
	}
	return false
}
