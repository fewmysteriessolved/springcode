package shellscan

import (
	"path"
	"slices"
	"strings"
)

// wrappers run the command given as their arguments. The value is how many
// other words come before it.
var wrappers = map[string]int{
	"sudo": 0, "doas": 0, "env": 0, "command": 0, "builtin": 0, "exec": 0, "nohup": 0, "nice": 0, "time": 0,
	"timeout": 1, "stdbuf": 0, "xargs": 0, "watch": 0,
	// not among the plan's, but hiding a command the same way
	"genv": 0, "gnohup": 0, "gnice": 0, "gtime": 0, "gtimeout": 1, "gstdbuf": 0, "gxargs": 0,
	"arch": 0, "busybox": 0, "caffeinate": 0, "chroot": 1, "flock": 1, "ionice": 0, "jobs": 0, "pkexec": 0,
	"chrt": 1, "nsenter": 0, "systemd-run": 0, "taskset": 1, "unshare": 0,
	"script": 1, "unbuffer": 0, "xvfb-run": 0, "setsid": 0, "strace": 0, "toybox": 0, "zargs": 0,
	"-": 0, "noglob": 0, "nocorrect": 0, "repeat": 1, // zsh
}

var shells = []string{"sh", "bash", "zsh", "dash", "ash", "ksh", "mksh", "rbash", "fish", "csh", "tcsh"}

// shell is the shell a name stands for, such as bash for bash-5.2, or "".
func shell(b string) string {
	if name := strings.TrimRight(b, "0123456789.-"); slices.Contains(shells, name) {
		return name
	}
	return ""
}

// runsCommands reports whether a call can run a command its arguments give.
func runsCommands(ws []word) bool {
	b := base(ws[0].text)
	if _, ok := wrappers[b]; ok || shell(b) != "" {
		return true
	}
	switch b {
	case "su", "runuser", "sg", "newgrp", "find", "gfind", "fd", "fdfind":
		return true
	}
	return false
}

// precommands are the wrappers that can run a builtin.
var precommands = []string{"command", "builtin", "exec", "-", "noglob", "nocorrect", "repeat"}

// call is the analysis of one simple command.
type call struct {
	s     *scanner
	text  string
	words []word
	inner []string
	todo  []part
	seen  map[partKey]bool // parts done or to do
	spelt map[[2]int]bool
	added map[string]bool // what is in inner
}

// part is words[start:end], which may be run as a command.
type part struct {
	start, end int
	builtin    bool     // builtins are possible
	appends    bool     // arguments are added to it
	replaced   []string // texts in it that are replaced
}

type partKey struct {
	start, end       int
	builtin, appends bool
	replaced         string
}

// spelling adds words[start:end] as another spelling of the call.
func (c *call) spelling(start, end int) {
	if c.spelt[[2]int{start, end}] {
		return
	}
	c.spelt[[2]int{start, end}] = true
	var rest strings.Builder
	for _, w := range c.words[start+1 : end] {
		rest.WriteString(" " + w.text)
	}
	if !c.s.spend(rest.Len()) {
		return
	}
	name := c.words[start]
	c.add(name.text + rest.String())
	if name.literal && name.text != "" {
		c.add(path.Base(name.text) + rest.String())
		c.add(base(name.text) + rest.String())
	}
}

func (c *call) add(spelling string) {
	if spelling == "" || spelling == c.text || c.added[spelling] || !c.s.spend(len(spelling)) {
		return
	}
	c.added[spelling] = true
	c.inner = append(c.inner, spelling)
}

func (c *call) queue(p part) {
	key := partKey{p.start, p.end, p.builtin, p.appends, strings.Join(p.replaced, "\x00")}
	if c.s.spend(1+len(key.replaced)) && !c.seen[key] {
		c.seen[key] = true
		c.todo = append(c.todo, p)
	}
}

// analyse fills inner, and adds what the call runs to the scan's result.
func (c *call) analyse() {
	c.seen, c.spelt, c.added = map[partKey]bool{}, map[[2]int]bool{}, map[string]bool{}
	c.spelling(0, len(c.words))
	c.queue(part{end: len(c.words), builtin: true})
	for len(c.todo) > 0 && c.s.reason == "" {
		p := c.todo[0]
		c.todo = c.todo[1:]
		c.part(p)
	}
}

func (c *call) part(p part) {
	s, ws := c.s, c.words[p.start:p.end]
	name, args := ws[0], ws[1:]
	if !name.literal || strings.HasPrefix(name.text, "=") || name.contains(p.replaced) {
		s.opaque("a command name that isn't literal")
		return
	}
	if len(name.text) > 1 && name.text[0] == '-' {
		s.opaque("a command name that is a flag") // bash passes `time -f` on
		return
	}
	b := base(name.text)
	if p.builtin {
		c.builtin(b, args)
	}
	if sh := shell(b); sh != "" {
		c.shell(sh, args, p.replaced)
		return
	}
	extra, wrapper := wrappers[b]
	switch b {
	case "{", "}", "do", "then":
		s.opaque("zsh syntax") // reached as `repeat 3 {`
		return
	case "parallel", "at", "batch":
		s.opaque(b + " runs commands built at run time")
		return
	case "su", "runuser", "sg", "newgrp":
		if b == "runuser" && givesUser(args) {
			wrapper = true
			break
		}
		if !c.commandFlag(args, p.replaced) {
			s.opaque(b + " starts a shell that reads commands")
		}
		return
	case "find", "gfind", "fd", "fdfind":
		c.find(b, p)
		return
	}
	if !wrapper {
		return
	}
	text := false // the command is given as text
	switch b {
	case "command":
		if len(args) > 0 && strings.HasPrefix(args[0].text, "-") && strings.ContainsAny(args[0].text, "vV") {
			return // a lookup
		}
	case "env", "genv":
		c.splitString(args, p.replaced)
	case "xargs", "gxargs":
		p.appends = true
		p.replaced = append(slices.Clip(p.replaced), replaceStrings(args)...)
	case "script", "flock":
		text = c.commandFlag(args, p.replaced)
	}
	p.builtin = p.builtin && slices.Contains(precommands, b)
	for i, w := range args {
		if !s.spend(1) {
			return
		}
		if !w.flag() && !w.assignment(b) {
			c.spelling(p.start+1+i, p.end)
		}
	}
	if !c.candidates(b, p, extra) && !text && (p.appends && b != "xargs" && b != "gxargs" || startsShell(b, args)) {
		s.opaque(b + " runs commands it reads")
	}
}

// candidates queues the words after a wrapper that may start its command. A
// word after a flag may be the flag's value, so the search goes on past it. It
// reports whether one surely starts the command.
func (c *call) candidates(b string, p part, extra int) bool {
	afterFlag := false
	skip := false        // the word is the value of xargs -I or -J
	sure, unsure := 0, 0 // words so far that are, or may be, before the command
	for i := p.start + 1; i < p.end; i++ {
		w := c.words[i]
		if !c.s.spend(1) {
			return false
		}
		if skip {
			skip, afterFlag = false, false
			continue
		}
		if b == "xargs" || b == "gxargs" {
			if takesReplaceValue(w) {
				skip = true
				continue
			}
			if replaces(w) {
				afterFlag = false // -I{}, -i and --replace take no word after them
				continue
			}
		}
		if w.flag() {
			// command and builtin have no flags with a value, nor has --.
			afterFlag = b != "command" && b != "builtin" && w.text != "--"
			if b == "xargs" || b == "gxargs" {
				afterFlag = xargsTakesNext(w)
			}
			continue
		}
		if w.assignment(b) {
			afterFlag = false
			continue
		}
		unsureWord := afterFlag || w.maybeAssignment()
		if sure+unsure >= extra {
			next := p
			next.start = i
			c.queue(next)
			if b == "watch" {
				c.joined(next, unsureWord)
			}
			if !unsureWord && sure >= extra {
				return true
			}
		}
		if unsureWord {
			unsure++
		} else {
			sure++
		}
		afterFlag = false
	}
	return false
}

// takesReplaceValue reports whether an xargs word is -I or -J (alone, or
// last in a group like -0I) so that the next word is its value. With the
// value attached (-I{}) or for --replace, the word is complete.
func takesReplaceValue(w word) bool {
	if !w.literal || !w.flag() || strings.HasPrefix(w.text, "--") {
		return false
	}
	at := strings.IndexAny(w.text, "IJ")
	return at > 0 && at == len(w.text)-1
}

// xargsTakesNext reports whether the word after the xargs flag w may be its
// value: not for flags without one, nor for a value attached (-P4, --max-procs=4).
// What isn't known counts as taking one.
func xargsTakesNext(w word) bool {
	if !w.literal || !w.flag() {
		return true
	}
	if strings.HasPrefix(w.text, "--") {
		switch name, _, attached := strings.Cut(w.text, "="); {
		case attached:
			return false
		case slices.Contains([]string{"--null", "--verbose", "--no-run-if-empty", "--interactive", "--exit", "--open-tty",
			"--show-limits", "--help", "--version", "--replace"}, name):
			return false
		}
		return true
	}
	for i := 1; i < len(w.text); i++ {
		switch w.text[i] {
		case '0', 'p', 'r', 't', 'x', 'o':
		case 'i', 'e', 'l': // an optional value is attached
			return false
		case 'I', 'J', 'P', 'n', 'L', 's', 'a', 'd', 'E':
			return i == len(w.text)-1 // else attached
		default:
			return true
		}
	}
	return false
}

// replaces reports whether an xargs word is a complete replace flag.
func replaces(w word) bool {
	if !w.literal || !w.flag() {
		return false
	}
	if strings.HasPrefix(w.text, "--") {
		return strings.HasPrefix(w.text, "--replace")
	}
	return strings.IndexAny(w.text, "IJi") > 0
}

// options is how many of a wrapper's arguments may belong to itself.
func options(b string, args []word) int {
	afterFlag := false
	for i, w := range args {
		if !w.flag() && !w.assignment(b) && !w.maybeAssignment() && !afterFlag {
			return i
		}
		afterFlag = w.flag()
	}
	return len(args)
}

// startsShell reports whether a wrapper without a command runs a shell.
func startsShell(b string, args []word) bool {
	switch b {
	case "script", "chroot", "pkexec", "unshare", "nsenter", "runuser":
		return true
	case "sudo", "doas":
		return slices.ContainsFunc(args, func(w word) bool {
			if strings.HasPrefix(w.text, "--") {
				return w.text == "--shell" || w.text == "--login"
			}
			return w.flag() && strings.ContainsAny(w.text, "si")
		})
	}
	return false
}

// givesUser reports whether runuser has -u, and so a program to run.
func givesUser(args []word) bool {
	return slices.ContainsFunc(args[:options("runuser", args)], func(w word) bool {
		return strings.HasPrefix(w.text, "-u") || w.text == "--user" || strings.HasPrefix(w.text, "--user=")
	})
}

// replaceStrings are the texts an xargs replaces in its command.
func replaceStrings(args []word) []string {
	var out []string
	for i, w := range args[:options("xargs", args)] {
		var rest string
		if long, ok := strings.CutPrefix(w.text, "--replace"); ok {
			rest = strings.TrimPrefix(long, "=")
		} else if at := strings.IndexAny(w.text, "IiJ"); w.flag() && !strings.HasPrefix(w.text, "--") && at > 0 {
			rest = w.text[at+1:]
			if rest == "" && w.text[at] != 'i' && i+1 < len(args) {
				rest = args[i+1].text
			}
		} else {
			continue
		}
		if rest == "" {
			rest = "{}"
		}
		out = append(out, rest)
	}
	return out
}

// joined scans the words of a watch command, which it hands to sh -c. What
// may only be a flag's value counts as a spelling.
func (c *call) joined(p part, unsure bool) {
	ws := c.words[p.start:p.end]
	if unsure && strings.Trim(ws[0].text, "0123456789.") == "" {
		return
	}
	texts := make([]string, len(ws))
	for i, w := range ws {
		if !w.plain || w.contains(p.replaced) {
			c.s.opaque("a command text that isn't literal")
			return
		}
		texts[i] = w.text
	}
	if !c.s.spend(len(ws)) {
		return
	}
	at := len(c.s.result.Commands)
	c.s.script(strings.Join(texts, " "))
	if unsure {
		for _, found := range c.s.result.Commands[at:] {
			c.add(found.Text)
			for _, spelling := range found.Inner {
				c.add(spelling)
			}
		}
		c.s.result.Commands = c.s.result.Commands[:at]
	}
}

// run scans a word that is handed to a shell.
func (c *call) run(w word, replaced []string) {
	if !w.literal || w.contains(replaced) {
		c.s.opaque("a command text that isn't literal")
		return
	}
	c.s.script(w.text)
}

// builtin handles what only the shell itself runs.
func (c *call) builtin(b string, args []word) {
	s := c.s
	hasFlag := func(letters string) bool {
		return slices.ContainsFunc(args, func(w word) bool { return w.flag() && strings.ContainsAny(w.text, letters) })
	}
	hasArg := func(sub string) bool {
		return slices.ContainsFunc(args, func(w word) bool { return strings.Contains(w.text, sub) })
	}
	switch b {
	case "eval", "source", ".", "alias", "compgen", "emulate", "fc", "sched", "zpty":
		s.opaque(b + " runs commands that aren't visible")
	case "enable":
		if hasFlag("f") {
			s.opaque("enable loads a builtin")
		}
	case "hash":
		if hasFlag("p") || hasArg("=") {
			s.opaque("hash gives a command another meaning")
		}
	case "mapfile", "readarray":
		s.evaluates = true
		if hasFlag("C") {
			s.opaque(b + " runs a callback")
		}
	case "trap":
		c.trap(args)
	case "cd", "chdir", "pushd":
		c.cd(b, args)
	case "let", "read", "unset", "getopts", "wait", "integer", "float", "declare", "typeset", "local", "export", "readonly":
		s.evaluates = true
		s.result.Assigns = s.result.Assigns || declares(b)
	case "nameref", "private":
		s.result.Assigns = true
	case "set", "shopt":
		s.result.Assigns = s.result.Assigns || slices.ContainsFunc(args, func(w word) bool { return setsVariables(b, w) })
	case "printf", "print":
		s.evaluates = s.evaluates || hasFlag("v")
	case "test", "[":
		for _, w := range args {
			switch w.text {
			case "-v", "-t", "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
				s.evaluates = true
			}
		}
	}
}

func declares(b string) bool {
	switch b {
	case "let", "integer", "float", "declare", "typeset", "local", "export", "readonly":
		return true
	}
	return false
}

// setsVariables reports whether an argument of set or shopt may be the option
// that takes any name=value argument as a variable, or zsh's set -A.
func setsVariables(b string, w word) bool {
	if !w.literal || w.text == "keyword" {
		return true
	}
	return b == "set" && (strings.HasPrefix(w.text, "-") || strings.HasPrefix(w.text, "+")) && strings.ContainsAny(w.text, "kA")
}

func (c *call) trap(args []word) {
	if len(args) > 0 && args[0].text == "--" {
		args = args[1:]
	}
	if len(args) == 0 || args[0].flag() && args[0].literal {
		return
	}
	if !args[0].literal {
		c.s.opaque("a command text that isn't literal")
		return
	}
	// A first word that is a signal number, or alone, resets a trap.
	if len(args) > 1 && strings.Trim(args[0].text, "0123456789") != "" {
		c.s.script(args[0].text)
	}
}

func (c *call) cd(b string, args []word) {
	options := true
	for _, w := range args {
		switch {
		case options && w.text == "--":
			options = false
		case w.text == "-":
			return
		case options && w.flag():
		default:
			if b != "pushd" || !strings.HasPrefix(w.text, "+") {
				c.s.target(w)
			}
			return
		}
	}
	if b != "pushd" {
		c.s.addPath("~")
	}
}

// shell handles a call of a shell: the text of -c is scanned, a script's file
// is not read, and commands from elsewhere are opaque.
func (c *call) shell(b string, args []word, replaced []string) {
	s := c.s
	foreign := b == "fish" || b == "csh" || b == "tcsh"
	text, input := false, false
	i := 0
options:
	for ; i < len(args); i++ {
		w := args[i]
		switch {
		case !w.literal && !text && w.prefix != "" && w.prefix[0] != '-' && w.prefix[0] != '+':
			break options // a script
		case !w.literal:
			s.opaque("arguments of " + b + " that aren't literal")
			return
		case w.contains(replaced):
			s.opaque("arguments of " + b + " that aren't literal")
			return
		case w.text == "--version" || w.text == "--help":
			return
		case w.text == "--" || w.text == "-":
			i++
			break options
		case w.text == "--rcfile" || w.text == "--init-file" || w.text == "--emulate":
			i++
		case w.text == "--command" || strings.HasPrefix(w.text, "--command="):
			text = true
		case strings.HasPrefix(w.text, "--"):
		case w.flag() || strings.HasPrefix(w.text, "+"):
			letters := w.text[1:]
			if at := strings.IndexAny(letters, "oO"); at >= 0 {
				// bash takes the next word, zsh the rest of this one
				if at < len(letters)-1 {
					s.opaque("options of " + b + " that can't be read")
					return
				}
				i++
			}
			text = text || w.flag() && strings.Contains(letters, "c")
			input = input || w.flag() && strings.Contains(letters, "s")
		default:
			break options
		}
	}
	switch {
	case text && foreign:
		s.opaque("the syntax of " + b)
	case text && i < len(args):
		c.run(args[i], replaced)
	case input || i >= len(args) || fromInput(args[i]):
		s.opaque("a shell that reads commands from its input")
	}
}

// fromInput reports whether a script is really an open file.
func fromInput(w word) bool {
	p := path.Clean("/" + w.text)
	return p == "/dev/stdin" || p == "/dev/tty" || strings.HasPrefix(p, "/dev/fd/") || strings.HasPrefix(p, "/proc/")
}

// commandFlag scans the texts of -c flags and reports whether there are any.
func (c *call) commandFlag(args []word, replaced []string) bool {
	found := false
	for i, w := range args {
		if !w.flag() {
			continue
		}
		flag, rest, attached := strings.Cut(w.text, "=")
		if strings.HasPrefix(flag, "--") {
			// long flags can be shortened
			if len(flag) < len("--c") || !strings.HasPrefix("--command", flag) && !strings.HasPrefix("--session-command", flag) {
				continue
			}
		} else if at := strings.IndexByte(w.text, 'c'); at > 0 {
			rest = w.text[at+1:]
			attached = rest != ""
		} else {
			continue
		}
		value := w
		value.text = rest
		if !attached {
			if i+1 >= len(args) {
				continue
			}
			value = args[i+1]
		}
		c.run(value, replaced)
		found = true
	}
	return found
}

// splitString scans the text of env's -S flag, which holds further arguments.
func (c *call) splitString(args []word, replaced []string) {
	for i, w := range args[:options("env", args)] {
		if !w.flag() {
			continue
		}
		rest, ok := strings.CutPrefix(w.text, "--split-string")
		if ok {
			rest = strings.TrimPrefix(rest, "=")
		} else if at := strings.IndexByte(w.text, 'S'); at > 0 && strings.Trim(w.text[1:at], "0iv") == "" {
			rest, ok = w.text[at+1:], true
		}
		if !ok {
			continue
		}
		following := args[i+1:]
		value := w
		value.text = rest
		if rest == "" {
			if len(following) == 0 {
				return
			}
			value, following = following[0], following[1:]
		}
		// env expands ${NAME} and has escapes of its own.
		if !value.literal || strings.ContainsAny(value.text, `$\`) {
			c.s.opaque("a command text that isn't literal")
			return
		}
		text := "env " + value.text
		for _, f := range following {
			text += " " + f.src
			if !c.s.spend(len(text) / 16) {
				return
			}
		}
		value.text = text
		c.run(value, replaced)
		return
	}
}

// find handles the commands find and fd run on what they find.
func (c *call) find(b string, p part) {
	isFd := strings.HasPrefix(b, "fd")
	flags := []string{"-exec", "-execdir", "-ok", "-okdir"}
	for i := p.start + 1; i < p.end; i++ {
		if !c.s.spend(1) {
			return
		}
		w := c.words[i]
		first := i + 1 // where the command starts
		bare := false  // the flag has no command attached
		if isFd {
			exec, n := fdExec(w.prefix)
			if exec {
				v := w
				switch {
				case w.plain && len(w.text) > n:
					v.text, v.src, v.prefix = w.text[n:], w.text[n:], w.prefix[n:]
				case !w.plain && len(w.src) > n && strings.HasPrefix(w.src, w.prefix[:n]):
					// What is attached is not known.
					v.text, v.src, v.prefix, v.literal = w.src[n:], w.src[n:], w.prefix[n:], false
				case !w.plain && len(w.src) > n:
					c.s.opaque("a command text that isn't literal")
					return
				case strings.HasSuffix(w.prefix[:n], "="):
					// --exec= with nothing after it
					v.text, v.src, v.prefix, v.literal = "", "", "", false
				default:
					bare = true
				}
				if !bare {
					// The command's first word is attached to the flag: it
					// takes the flag's place, and is checked as a name would be.
					v.literal = v.literal && v.text != ""
					c.words[i] = v
					first = i
				}
			}
		}
		switch {
		case first == i || bare && i+1 < p.end || !isFd && slices.Contains(flags, w.text) && i+1 < p.end:
			end := first
			if first == i {
				end = i + 1
			}
			for end < p.end && c.words[end].text != ";" && (c.words[end].text != "+" || c.words[end-1].text != "{}") {
				end++
			}
			if end == first {
				continue
			}
			c.spelling(first, end)
			next := part{start: first, end: end, appends: p.appends, replaced: append(slices.Clip(p.replaced), "{}")}
			c.queue(next)
		case w.text == "-delete" && !isFd:
			c.add(c.deletes(p))
		}
	}
}

// fdExec reports whether the word with this prefix is an fd flag that runs a
// command (-x, -X, --exec, --exec-batch, alone or last in a cluster like -Hx),
// and how many bytes of the prefix are the flag, with an = after it. A short
// flag that takes a value (-t, -e, ...) takes the rest of its cluster.
func fdExec(prefix string) (exec bool, n int) {
	if strings.HasPrefix(prefix, "--") {
		for _, name := range []string{"--exec", "--exec-batch"} {
			if prefix == name {
				return true, len(name)
			}
			if strings.HasPrefix(prefix, name+"=") {
				return true, len(name) + 1
			}
		}
		return false, 0
	}
	if len(prefix) < 2 || prefix[0] != '-' {
		return false, 0
	}
	for i := 1; i < len(prefix); i++ {
		switch ch := prefix[i]; {
		case ch == 'x' || ch == 'X':
			n = i + 1
			if n < len(prefix) && prefix[n] == '=' {
				n++
			}
			return true, n
		case strings.IndexByte("dteEcjSo", ch) >= 0:
			return false, 0 // the rest is its value
		case ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9':
		default:
			return false, 0
		}
	}
	return false, 0
}

// deletes is what find -delete does, as rm.
func (c *call) deletes(p part) string {
	text := "rm"
	for _, w := range c.words[p.start+1 : p.end] {
		if w.flag() || w.text == "!" || w.text == "(" || !c.s.spend(len(w.text)) {
			break
		}
		text += " " + w.text
	}
	return text
}
