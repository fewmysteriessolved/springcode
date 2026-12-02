// Package shellscan breaks a shell command into the parts permission rules are
// checked against. It guards against mistakes, it is not a sandbox: what it
// can't analyse it reports as opaque.
package shellscan

import (
	"path"
	"slices"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

// Command is one command that would run. Save is the pattern an "always"
// answer saves, "" for a command that must not be offered one. Inner holds
// other spellings of it, such as `rm x` for `sudo rm x`.
type Command struct {
	Text, Save string
	Inner      []string
}

// Result is what a shell command would run, in order, and the paths it names.
// Assigns tells that it sets or declares variables somewhere, and Writes that
// it redirects output to a file: either does more than its commands say.
// Opaque is the reason it can't be analysed, and then the rest is empty.
type Result struct {
	Commands []Command
	Paths    []string
	Assigns  bool
	Writes   bool
	Opaque   string
}

const (
	maxLength  = 64 << 10 // bytes of a command
	maxLevels  = 8        // commands within the text of commands
	maxNesting = 500      // brackets within brackets, to bound the parser's stack
	maxWork    = 4 << 20  // roughly the bytes written while scanning
)

// Scan analyses a command as bash reads it. Bash is also right for sh and,
// where it parses, close enough for zsh.
func Scan(command string) (result Result) {
	s := &scanner{}
	defer func() {
		if recover() != nil {
			s.opaque("it can't be parsed")
		}
		if s.reason != "" {
			result = Result{Opaque: s.reason}
		}
	}()
	s.script(command)
	if s.code && s.evaluates {
		s.opaque("text evaluated as code")
	}
	return s.result
}

type scanner struct {
	result Result
	reason string // of the first opaque part
	level  int
	work   int
	// Arithmetic and some builtins run the substitutions in a variable's value.
	code      bool // a quoted text has a substitution
	evaluates bool // something evaluates a value
}

func (s *scanner) opaque(reason string) {
	if s.reason == "" {
		s.reason = reason
	}
}

// spend counts work and reports whether scanning may go on.
func (s *scanner) spend(n int) bool {
	s.work += n
	if s.work > maxWork {
		s.opaque("too many words")
	}
	return s.reason == ""
}

// nestsTooDeep reports on brackets roughly: it counts quoted ones too.
func nestsTooDeep(src string) bool {
	depth := 0
	for i := range len(src) {
		switch src[i] {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth = max(depth-1, 0)
		}
		if depth > maxNesting {
			return true
		}
	}
	return false
}

// script scans the text of a script.
func (s *scanner) script(src string) {
	switch {
	case len(src) > maxLength:
		s.opaque("command too long")
	case s.level > maxLevels || nestsTooDeep(src):
		s.opaque("too deeply nested")
	case strings.ContainsAny(src, "\r\x00"):
		s.opaque("it contains control characters") // the parser skips them
	}
	if !s.spend(len(src)) {
		return
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		s.opaque("it can't be parsed")
		return
	}
	s.level++
	syntax.Walk(file, func(n syntax.Node) bool {
		if s.reason != "" {
			return false
		}
		s.node(src, n)
		return true
	})
	s.level--
}

func span(src string, from, to syntax.Pos) string {
	return src[from.Offset():to.Offset()]
}

func words(src string, ws []*syntax.Word) []word {
	out := make([]word, len(ws))
	for i, w := range ws {
		out[i] = newWord(w, span(src, w.Pos(), w.End()))
	}
	return out
}

func (s *scanner) node(src string, n syntax.Node) {
	switch n := n.(type) {
	case *syntax.Stmt:
		if len(n.Redirs) > 0 && runsNothing(n.Cmd) {
			end := n.Redirs[len(n.Redirs)-1].Word.End()
			if n.Cmd != nil && n.Cmd.End().After(end) {
				end = n.Cmd.End()
			}
			s.result.Commands = append(s.result.Commands, Command{Text: span(src, n.Position, end)})
		}
	case *syntax.CallExpr:
		if len(n.Args) > 0 {
			s.call(span(src, n.Args[0].Pos(), n.Args[len(n.Args)-1].End()), words(src, n.Args))
		}
	case *syntax.Redirect:
		s.redirect(src, n)
	case *syntax.WordIter:
		for _, w := range words(src, n.Items) {
			s.path(w)
		}
	case *syntax.CmdSubst:
		// Backquotes take one level of backslashes away first.
		if n.Backquotes && strings.Contains(span(src, n.Left, n.Right), `\`) {
			s.opaque("a backslash in backquotes")
		}
	default:
		s.evaluation(n)
	}
}

// runsNothing reports whether a statement has no command of its own and no
// statements inside.
func runsNothing(c syntax.Command) bool {
	switch c := c.(type) {
	case nil, *syntax.DeclClause, *syntax.LetClause, *syntax.TestClause, *syntax.ArithmCmd:
		return true
	case *syntax.CallExpr:
		return len(c.Args) == 0
	}
	return false
}

func (s *scanner) call(text string, ws []word) {
	for _, w := range ws[1:] {
		s.path(w)
	}
	at := len(s.result.Commands)
	s.result.Commands = append(s.result.Commands, Command{Text: text, Save: save(ws)})
	c := call{s: s, text: text, words: ws}
	c.analyse()
	s.result.Commands[at].Inner = c.inner
}

// save is the pattern that covers a call and others starting like it.
func save(ws []word) string {
	if runsCommands(ws) {
		return ""
	}
	raw := make([]string, min(len(ws), maxArity))
	for i := range raw {
		raw[i] = ws[i].src
	}
	raw = prefix(raw)
	for i, w := range ws[:len(raw)] {
		if i > 0 && strings.HasPrefix(w.text, "-") {
			return "" // a flag doesn't name a command
		}
		// Rules read * and ? as wildcards and \ as /.
		if !w.literal || w.text == "" || strings.ContainsAny(w.text+w.src, `*?[\`) || strings.ContainsFunc(w.text, unicode.IsSpace) {
			return ""
		}
	}
	return strings.Join(raw, " ") + " *"
}

func (s *scanner) redirect(src string, r *syntax.Redirect) {
	if r.N != nil && strings.HasPrefix(r.N.Value, "{") {
		s.result.Assigns = true // {name}> sets name to the descriptor
	}
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return
	}
	w := newWord(r.Word, span(src, r.Word.Pos(), r.Word.End()))
	if r.Op == syntax.DplIn || r.Op == syntax.DplOut {
		if strings.Trim(w.src, "0123456789-") == "" {
			return // a file descriptor
		}
	}
	switch r.Op {
	case syntax.RdrIn, syntax.DplIn:
	default:
		if !w.literal || !slices.Contains([]string{"/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty"}, w.text) {
			s.result.Writes = true
		}
	}
	s.target(w)
}

// target adds a word that is always a path.
func (s *scanner) target(w word) {
	if w.known && w.path != "" {
		s.addPath(w.path)
		return
	}
	s.path(w)
}

// path adds a word, or a flag's value, when it reads as a path that may leave
// the folder. Of one with expansions, that is the folder before the first.
func (s *scanner) path(w word) {
	_, p := cutFlag(w.path)
	if slash := strings.LastIndexByte(p, '/'); !w.known && (slash >= 0 || !strings.HasPrefix(p, "~")) {
		p = p[:slash+1]
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || slices.Contains(strings.Split(p, "/"), "..") {
		s.addPath(p)
	}
}

func (s *scanner) addPath(p string) {
	switch p {
	case "/dev/null", "/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/tty":
		return
	}
	// The same few paths repeat; many different ones use up the budget.
	if s.spend(1+len(s.result.Paths)/16) && !slices.Contains(s.result.Paths, p) {
		s.result.Paths = append(s.result.Paths, p)
	}
}

// evaluation looks for text that runs as code when its value is used.
func (s *scanner) evaluation(n syntax.Node) {
	switch n := n.(type) {
	case *syntax.Lit:
		s.quoted(strings.ReplaceAll(n.Value, `\`, ""))
	case *syntax.SglQuoted:
		s.quoted(n.Value)
		if n.Dollar {
			for _, escape := range []string{`\x`, `\u`, `\U`, `\0`, `\1`} {
				s.code = s.code || strings.Contains(n.Value, escape)
			}
		}
	case *syntax.ExtGlob:
		// Its pattern is not parsed, and zsh can run code from it.
		s.opaque("an extended glob")
	case *syntax.ArithmExp, *syntax.ArithmCmd, *syntax.LetClause, *syntax.CStyleLoop:
		s.evaluates = true
	case *syntax.DeclClause:
		s.result.Assigns = true
	case *syntax.BinaryArithm:
		s.result.Assigns = s.result.Assigns || n.Op == syntax.Assgn || n.Op >= syntax.AddAssgn && n.Op <= syntax.PowAssgn
	case *syntax.UnaryArithm:
		s.result.Assigns = s.result.Assigns || n.Op == syntax.Inc || n.Op == syntax.Dec
	case *syntax.ParamExp:
		if n.Exp != nil && n.Exp.Op == syntax.OtherParamOps && n.Exp.Word != nil && n.Exp.Word.Lit() == "P" {
			s.opaque("a value expanded as a prompt")
		}
		s.evaluates = s.evaluates || n.Excl || n.Index != nil || n.Slice != nil
	case *syntax.Assign:
		s.assign(n)
	case *syntax.BinaryTest:
		if n.Op >= syntax.TsEql && n.Op <= syntax.TsGtr {
			s.evaluates = true
		}
	case *syntax.UnaryTest:
		s.evaluates = s.evaluates || n.Op == syntax.TsVarSet
	}
}

func (s *scanner) quoted(text string) {
	if strings.Contains(text, "$(") || strings.Contains(text, "${") || strings.Contains(text, "`") {
		s.code = true
	}
}

func (s *scanner) assign(a *syntax.Assign) {
	s.result.Assigns = true
	s.evaluates = s.evaluates || a.Index != nil || a.Naked && a.Name == nil
	if a.Name == nil {
		return
	}
	switch a.Name.Value {
	case "PS4":
		s.evaluates = true
	case "functions", "dis_functions", "aliases", "galiases", "saliases", "dis_aliases", "dis_galiases", "dis_saliases",
		"commands", "options", "NULLCMD", "READNULLCMD": // what zsh runs
		if !a.Naked {
			s.opaque("a command defined by an assignment")
		}
	}
}

// base is the name a command is looked up by. Lower case, since macOS file
// names ignore case.
func base(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToLower(path.Base(name))
}
