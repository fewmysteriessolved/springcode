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
	path    string // prefix, with ~ for a leading $HOME
	known   bool   // path is the whole word
}

// assignment matches what zsh reads as an assignment.
var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

func (w word) flag() bool { return strings.HasPrefix(w.prefix, "-") }

// assignment reports whether a wrapper surely takes the word as a variable.
// env and sudo take any text with a =, quoted too, but sudo none from a path.
func (w word) assignment(wrapper string) bool {
	switch wrapper {
	case "env", "genv", "sudo", "doas":
		name, _, ok := strings.Cut(w.prefix, "=")
		return ok && name != "" && !strings.Contains(name, "/")
	}
	return false
}

// maybeAssignment reports whether a wrapper may take the word as a variable.
func (w word) maybeAssignment() bool {
	return assignment.MatchString(w.src) || strings.Contains(w.prefix, "/") && strings.Contains(w.prefix, "=")
}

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
	braces := strings.Contains(src, ",") || strings.Contains(src, "..")
	u := unquoter{braces: braces}
	u.parts(w.Parts, false)
	p := unquoter{braces: braces, home: true}
	p.parts(w.Parts, false)
	out := word{src: src, text: src, prefix: u.prefix.String(), plain: !u.expands, path: p.prefix.String(), known: !p.expands}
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
	home    bool // a leading $HOME is ~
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
		case *syntax.ParamExp:
			if u.home && isHome(p) && u.leading() {
				u.prefix.WriteByte('~')
			} else {
				u.expands = true
			}
		default:
			u.expands = true
		}
	}
}

// leading reports whether a word, or a flag's value, starts here.
func (u *unquoter) leading() bool {
	_, value := cutFlag(u.prefix.String())
	return value == ""
}

// cutFlag splits the text --flag=value. Another text is all value.
func cutFlag(text string) (flag, value string) {
	if flag, value, ok := strings.Cut(text, "="); ok && strings.HasPrefix(flag, "-") {
		return flag, value
	}
	return "", text
}

// isHome reports whether p is $HOME or ${HOME}.
func isHome(p *syntax.ParamExp) bool {
	return p.Param != nil && p.Param.Value == "HOME" && !p.Excl && !p.Length && !p.Width && !p.IsSet &&
		p.Index == nil && p.Slice == nil && p.Repl == nil && p.Exp == nil && p.Names == 0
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
