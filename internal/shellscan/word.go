package shellscan

import (
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// word is one word of a call.
type word struct {
	src     string // as written
	text    string // unquoted; src unless plain
	plain   bool   // text is known: nothing expands but perhaps a glob
	literal bool   // plain, and no glob either
	prefix  string // the known text before the first expansion
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

func (w word) flag() bool       { return strings.HasPrefix(w.prefix, "-") }
func (w word) assignment() bool { return assignment.MatchString(w.src) }

// contains reports whether the word has one of subs in it.
func (w word) contains(subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(w.text, sub) {
			return true
		}
	}
	return false
}

func newWord(w *syntax.Word, src string) word {
	u := unquoter{braces: strings.Contains(src, ",") || strings.Contains(src, "..")}
	u.parts(w.Parts, false)
	out := word{src: src, text: src, prefix: u.prefix.String(), plain: !u.expands}
	if out.plain {
		out.text = out.prefix
		out.literal = !u.glob || src == "["
	}
	return out
}

// unquoter collects a word's text up to its first expansion.
type unquoter struct {
	prefix  strings.Builder
	braces  bool // an unquoted { may start a brace expansion
	expands bool
	glob    bool
}

func (u *unquoter) parts(parts []syntax.WordPart, quoted bool) {
	for _, part := range parts {
		if u.expands {
			return
		}
		switch p := part.(type) {
		case *syntax.Lit:
			u.lit(p.Value, quoted)
		case *syntax.SglQuoted:
			value := p.Value
			if p.Dollar {
				// The escapes of $'...' are not decoded.
				value, _, u.expands = strings.Cut(value, `\`)
			}
			u.prefix.WriteString(value)
		case *syntax.DblQuoted:
			if p.Dollar {
				u.expands = true // only bash drops the $
				return
			}
			u.parts(p.Parts, true)
		default:
			u.expands = true
		}
	}
}

func (u *unquoter) lit(s string, quoted bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && (!quoted || strings.IndexByte("$`\"\\", s[i+1]) >= 0):
			i++
			c = s[i]
		case quoted:
		case c == '{' && u.braces:
			u.expands = true
			return
		case c == '*' || c == '?' || c == '[':
			u.glob = true
		}
		u.prefix.WriteByte(c)
	}
}
