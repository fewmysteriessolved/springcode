package project

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Files lists the files under dir for the @ picker: slash separated, relative
// to dir, without the ones an ignore file excludes.
//
// It is the fallback for folders where git cannot answer (a plain temporary
// directory is not a repository), so it walks the tree itself and reads the
// .gitignore of every folder it enters. The rules follow git closely enough
// for a file picker: comments, negation, a trailing slash for folders, a
// leading or inner slash to anchor a pattern, and * ? ** classes.
func Files(dir string) []string {
	var out []string
	rules := readIgnore(filepath.Join(dir, ".git", "info", "exclude"), "")

	var walk func(abs, rel string, rules []ignoreRule)
	walk = func(abs, rel string, rules []ignoreRule) {
		entries, err := os.ReadDir(abs)
		if err != nil {
			return
		}
		// A folder's own rules come after the ones above it, so they win.
		rules = append(rules[:len(rules):len(rules)], readIgnore(filepath.Join(abs, ".gitignore"), rel)...)
		for _, e := range entries {
			name := e.Name()
			if name == ".git" {
				continue
			}
			child := name
			if rel != "" {
				child = rel + "/" + name
			}
			isDir := e.IsDir()
			if ignored(rules, child, isDir) {
				continue // a folder that is out stays out: git cannot re-include below it either
			}
			if isDir {
				walk(filepath.Join(abs, name), child, rules)
				continue
			}
			out = append(out, child)
		}
	}
	walk(dir, "", rules)
	sort.Strings(out)
	return out
}

// ignoreRule is one line of an ignore file, ready to match a relative path.
type ignoreRule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

func readIgnore(path, base string) []ignoreRule {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var rules []ignoreRule
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if r, ok := parseIgnore(sc.Text(), base); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

func parseIgnore(line, base string) (ignoreRule, bool) {
	line = strings.TrimSuffix(line, "\r")
	line = strings.TrimPrefix(line, "\ufeff") // a BOM before the first rule
	line = trimTrailingSpaces(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	}
	r := ignoreRule{}
	if strings.HasPrefix(line, "!") {
		r.negate = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		r.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if line == "" {
		return ignoreRule{}, false
	}
	// A pattern with a slash is anchored to the ignore file's folder; one
	// without may match at any depth.
	anchored := strings.HasPrefix(line, "/") || strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return ignoreRule{}, false
	}
	expr := "^"
	if base != "" {
		expr += regexp.QuoteMeta(base) + "/"
	}
	if !anchored {
		expr += "(?:.*/)?"
	}
	expr += globExpr(line) + "$"
	re, err := regexp.Compile(expr)
	if err != nil {
		return ignoreRule{}, false
	}
	r.re = re
	return r, true
}

// trimTrailingSpaces drops the spaces git ignores at the end of a line, but
// keeps the ones written as "\ ".
func trimTrailingSpaces(s string) string {
	for strings.HasSuffix(s, " ") {
		if strings.HasSuffix(s, `\ `) && !strings.HasSuffix(s, `\\ `) {
			return s[:len(s)-2] + " "
		}
		s = s[:len(s)-1]
	}
	return s
}

// globExpr turns one git glob into a regular expression, with / as the only
// separator so a * never crosses a folder.
func globExpr(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				i++
				if i+1 < len(p) && p[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := i + 1
			if j < len(p) && (p[j] == '!' || p[j] == '^') {
				j++
			}
			for j < len(p) && p[j] != ']' {
				j += 1 + boolInt(p[j] == '\\')
			}
			if j >= len(p) { // no closing bracket: a literal
				b.WriteString(`\[`)
				continue
			}
			body := p[i+1 : j]
			if strings.HasPrefix(body, "!") {
				body = "^" + body[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(body, `\`, `\\`) + "]")
			i = j
		case '\\':
			if i+1 < len(p) {
				i++
				b.WriteString(regexp.QuoteMeta(string(p[i])))
				continue
			}
			b.WriteString(`\\`)
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ignored reports the last rule that matches, the way git reads a stack of
// ignore files: a later negation brings a file back.
func ignored(rules []ignoreRule, rel string, isDir bool) bool {
	out := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(rel) {
			out = !r.negate
		}
	}
	return out
}
