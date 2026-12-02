package shellscan

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func texts(r Result) []string {
	var out []string
	for _, c := range r.Commands {
		out = append(out, c.Text)
	}
	return out
}

// analysed scans a command that must not be opaque.
func analysed(t *testing.T, command string) Result {
	t.Helper()
	r := Scan(command)
	if r.Opaque != "" {
		t.Fatalf("%q is opaque: %s", command, r.Opaque)
	}
	return r
}

// only scans a command that must give one Command.
func only(t *testing.T, command string) Command {
	t.Helper()
	r := analysed(t, command)
	if len(r.Commands) != 1 {
		t.Fatalf("%q: commands %q, want one", command, texts(r))
	}
	return r.Commands[0]
}

func TestScanCommands(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{``, nil},
		{`# rm x`, nil},
		{`cd /tmp && rm -rf b`, []string{`cd /tmp`, `rm -rf b`}},
		{`a | b; c &`, []string{`a`, `b`, `c`}},
		{`a || b |& c`, []string{`a`, `b`, `c`}},
		{`echo $(rm x)`, []string{`echo $(rm x)`, `rm x`}},
		{"echo \"`rm x`\"", []string{"echo \"`rm x`\"", `rm x`}},
		{`echo "${a:-$(rm x)}"`, []string{`echo "${a:-$(rm x)}"`, `rm x`}},
		{`for f in *; do rm $f; done`, []string{`rm $f`}},
		{`for f in $(ls); do rm $f; done`, []string{`ls`, `rm $f`}},
		{`while a; do b; done`, []string{`a`, `b`}},
		{`if a; then b; elif c; then d; else e; fi`, []string{`a`, `b`, `c`, `d`, `e`}},
		{`case $x in a) rm y ;; esac`, []string{`rm y`}},
		{`(rm x)`, []string{`rm x`}},
		{`{ rm x; }`, []string{`rm x`}},
		{`! rm x`, []string{`rm x`}},
		{`time rm x`, []string{`rm x`}},
		{`coproc rm x`, []string{`rm x`}},
		{`f() { rm x; }; f`, []string{`rm x`, `f`}},
		{`diff <(rm x) >(rm y)`, []string{`diff <(rm x) >(rm y)`, `rm x`, `rm y`}},
		{`[[ $(rm x) ]]`, []string{`rm x`}},
		{`[[ a =~ (b|$(rm x)) ]]`, []string{`rm x`}},
		{`echo $(( $(rm x) + 1 ))`, []string{`echo $(( $(rm x) + 1 ))`, `rm x`}},
		{`(( $(rm x) ))`, []string{`rm x`}},
		{`echo ${a[$(rm x)]}`, []string{`echo ${a[$(rm x)]}`, `rm x`}},
		{`a[$(rm x)]=1`, []string{`rm x`}},
		{`a=($(rm x))`, []string{`rm x`}},
		{`A=$(rm x)`, []string{`rm x`}},
		{`export A=$(rm x)`, []string{`rm x`}},
		{`A=1`, nil},
		{`export A=1`, nil},
		{`FOO=1 rm x`, []string{`rm x`}},
		{"ls\nrm x", []string{`ls`, `rm x`}},
		{"rm \\\n  x", []string{"rm \\\n  x"}},
		{"cat <<EOF\nrm x\nEOF", []string{`cat`}},
		{"cat <<'EOF'\n$(rm x)\nEOF", []string{`cat`}},
		{"cat <<EOF\n$(rm x)\nEOF", []string{`cat`, `rm x`}},
		{"cat <<EOF | sort; rm y\nrm x\nEOF", []string{`cat`, `sort`, `rm y`}},
		{`cat <<< "$(rm x)"`, []string{`cat`, `rm x`}},
		{`ls > $(rm x)`, []string{`ls`, `rm x`}},
		{`exec > f`, []string{`exec`}},
	} {
		if got := texts(analysed(t, tc.command)); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.command, got, tc.want)
		}
	}
}

func TestRedirectsInText(t *testing.T) {
	for command, want := range map[string]string{
		`rm x > /tmp/o`:        `rm x`,
		`> /tmp/o rm x`:        `rm x`,
		`rm > /tmp/o x`:        `rm > /tmp/o x`,
		`rm x 2>&1 </dev/null`: `rm x`,
	} {
		if got := only(t, command).Text; got != want {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
	if c := only(t, `rm > /tmp/o x`); !slices.Contains(c.Inner, `rm x`) {
		t.Errorf("inner %q lacks the words without the redirect", c.Inner)
	}
}

func TestRedirectWithoutCall(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    Command
		paths   []string
	}{
		{`> main.go`, Command{Text: `> main.go`}, []string{`main.go`}},
		{`>> log`, Command{Text: `>> log`}, []string{`log`}},
		{`< in`, Command{Text: `< in`}, []string{`in`}},
		{`> /etc/x;`, Command{Text: `> /etc/x`}, []string{`/etc/x`}},
		{`>/dev/null`, Command{Text: `>/dev/null`}, nil},
		{`> a 2> b`, Command{Text: `> a 2> b`}, []string{`a`, `b`}},
		{`A=1 > f`, Command{Text: `A=1 > f`}, []string{`f`}},
		{`export A=1 > f`, Command{Text: `export A=1 > f`}, []string{`f`}},
		{`[[ a ]] > f`, Command{Text: `[[ a ]] > f`}, []string{`f`}},
		{"<<EOF\nx\nEOF", Command{Text: `<<EOF`}, nil},
	} {
		c := only(t, tc.command)
		if c.Text != tc.want.Text || c.Save != "" || c.Inner != nil {
			t.Errorf("%q: got %+v, want %+v", tc.command, c, tc.want)
		}
		if got := Scan(tc.command).Paths; !slices.Equal(got, tc.paths) {
			t.Errorf("%q: paths %q, want %q", tc.command, got, tc.paths)
		}
	}
	if got := texts(analysed(t, `> a; rm x`)); !slices.Equal(got, []string{`> a`, `rm x`}) {
		t.Errorf("got %q", got)
	}
	if got := texts(analysed(t, `> $(rm x)`)); !slices.Equal(got, []string{`> $(rm x)`, `rm x`}) {
		t.Errorf("got %q", got)
	}
}

// Commands given as text to something that runs it.
func TestNestedCommands(t *testing.T) {
	for _, command := range []string{
		`sh -c 'rm x; ls'`,
		`bash -c "rm x; ls"`,
		`/bin/zsh -c 'rm x; ls'`,
		`SH -c 'rm x; ls'`,
		`dash -c 'rm x
ls'`,
		`bash -lc 'rm x; ls'`,
		`bash -euo pipefail -c 'rm x; ls' name arg`,
		`bash -o pipefail -c 'rm x; ls'`,
		`bash +x -c 'rm x; ls'`,
		`bash --norc --rcfile f -c 'rm x; ls'`,
		`bash -c -- 'rm x; ls'`,
		`bash -c -x 'rm x; ls'`,
		`bash -c 'sh -c "rm x; ls"'`,
		`sudo sh -c 'rm x; ls'`,
		`sudo -u bob -- sh -c 'rm x; ls'`,
		`env A=1 B=$b sh -c 'rm x; ls'`,
		`timeout -s KILL 5 sh -c 'rm x; ls'`,
		`timeout $t sh -c 'rm x; ls'`,
		`timeout -v 5 sh -c 'rm x; ls'`,
		`timeout --foreground 5 sh -c 'rm x; ls'`,
		`nohup nice -n 5 sh -c 'rm x; ls' &`,
		`find . -name y | xargs -0 -n1 sh -c 'rm x; ls'`,
		`find . -exec sh -c 'rm x; ls' _ {} \;`,
		`find . -exec sudo sh -c 'rm x; ls' _ {} +`,
		`busybox sh -c 'rm x; ls'`,
		`command sh -c 'rm x; ls'`,
		`exec -a name sh -c 'rm x; ls'`,
		`echo $(sh -c 'rm x; ls')`,
		`trap 'rm x; ls' EXIT`,
		`builtin trap -- 'rm x; ls' INT TERM`,
		`watch 'rm x; ls'`,
		`watch -n 2 'rm x; ls'`,
		`env -S 'sh -c "rm x; ls"'`,
		`env -iS 'sh -c "rm x; ls"'`,
		`env --split-string='sh -c "rm x; ls"'`,
		`su -c 'rm x; ls' bob`,
		`su - bob --command='rm x; ls'`,
		`sudo su bob -c 'rm x; ls'`,
		`flock /tmp/l -c 'rm x; ls'`,
		`flock /tmp/l sh -c 'rm x; ls'`,
		`script -q /dev/null sh -c 'rm x; ls'`,
		`setsid sh -c 'rm x; ls'`,
		`noglob sh -c 'rm x; ls'`,
		`- sh -c 'rm x; ls'`,
		`repeat 3 sh -c 'rm x; ls'`,
		// Quoted or odd assignments before the command.
		`sudo "PATH=/x" bash -c 'rm x; ls'`,
		`env 'A=b c' bash -c 'rm x; ls'`,
		`env a.b=1 sh -c 'rm x; ls'`,
		`env "A=$y" sh -c 'rm x; ls'`,
		`env A\=1 sh -c 'rm x; ls'`,
		`env /a=b sh -c 'rm x; ls'`,
		`doas "A=1" sh -c 'rm x; ls'`,
		`env -u b "A=1" sh -c 'rm x; ls'`,
		`sudo env "A=1" sh -c 'rm x; ls'`,
		`busybox env "A=1" sh -c 'rm x; ls'`,
		`flock a=b sh -c 'rm x; ls'`,
		`script a=b sh -c 'rm x; ls'`,
		`repeat 3 A=1 sh -c 'rm x; ls'`,
		// Every -c counts.
		`su -c ls -c 'rm x'`,
		`su -c 'rm x' -c ls`,
		`su -c ls -lc'rm x'`,
		`su -c ls --comm='rm x'`,
		`sg g -c 'rm x; ls'`,
		`runuser -l bob -c 'rm x; ls'`,
		`runuser -u bob -- sh -c 'rm x; ls'`,
		// Other names of shells and wrappers.
		`bash-5.2 -c 'rm x; ls'`,
		`/opt/bin/zsh-5.9 -c 'rm x; ls'`,
		`ksh93 -c 'rm x; ls'`,
		`xvfb-run -a sh -c 'rm x; ls'`,
		`unbuffer sh -c 'rm x; ls'`,
	} {
		got := texts(analysed(t, command))
		if !slices.Contains(got, `rm x`) || !slices.Contains(got, `ls`) {
			t.Errorf("%q: commands %q lack rm x or ls", command, got)
		}
	}
	r := analysed(t, `sh -c 'cat /etc/a > /etc/b'`)
	if !slices.Equal(r.Paths, []string{`/etc/a`, `/etc/b`}) {
		t.Errorf("paths %q", r.Paths)
	}
}

func TestInner(t *testing.T) {
	for _, command := range []string{
		`'rm' x`, `r\m x`, `"r"m x`, `/bin/rm x`, `\rm x`, `rm  x`, "r\\\nm x", `RM x`, `/bin/RM x`,
		`sudo -u bob rm x`, `sudo /bin/rm x`, `sudo 'rm' x`, `doas rm x`, `env A=1 rm x`, `command rm x`,
		`builtin rm x`, `exec rm x`, `nohup rm x`, `nice -n 5 rm x`, `\time -p rm x`, `timeout 5 rm x`,
		`stdbuf -oL rm x`, `xargs rm`, `watch rm x`, `/usr/bin/sudo rm x`, `sudo env A=1 timeout 5 rm $x`,
		`find . -exec rm {} ;`, `find . -exec rm {} \;`, `find . -execdir rm {} +`, `find . -ok rm {} \;`,
		`find . -okdir rm {} \;`, `find . -exec ls {} \; -exec /bin/rm {} \;`, `find . -exec sudo rm {} \;`,
		`sudo find . -exec rm {} \;`, `find a b -delete`, `fd x -x rm`, `fd x --exec-batch rm {}`,
		`setsid rm x`, `caffeinate -i rm x`, `noglob rm x`, `nocorrect rm x`, `- rm x`, `repeat 3 rm x`,
		`gtimeout 5 rm x`, `busybox rm x`, `flock l rm x`, `chroot /mnt rm x`,
		`env -S 'rm x'`, `env '-Srm x'`, `jobs -x rm x`,
		`flock l rm -c x`, `taskset -c 1 rm x`,
		`env "A=1" find . -delete`, `env "A=1" rm x`, `runuser -u bob -- rm -c x`, `runuser --user bob rm x`, `runuser -ubob rm x`,
		`xvfb-run rm x`, `unbuffer rm x`,
	} {
		r := analysed(t, command)
		var all []string
		for _, c := range r.Commands {
			if c.Text == `rm x` {
				all = append(all, c.Text)
			}
			all = append(all, c.Inner...)
		}
		if !slices.ContainsFunc(all, func(s string) bool { return strings.HasPrefix(s+" ", `rm `) }) {
			t.Errorf("%q: no rm in %q", command, all)
		}
	}
	if c := only(t, `runuser -u bob -- git -c a=b push`); !slices.Contains(c.Inner, `git -c a=b push`) {
		t.Errorf("inner %q lacks the program", c.Inner)
	}
	for command, want := range map[string][]string{
		`rm x`:                  nil,
		`rm "$x"`:               nil,
		`echo 'a'`:              {`echo a`},
		`'rm' $x`:               {`rm $x`},
		`/bin/rm x`:             {`rm x`},
		`sudo -u bob rm x`:      {`bob rm x`, `rm x`, `x`},
		`find . -exec rm {} \;`: {`find . -exec rm {} ;`, `rm {}`},
		`find a b -delete`:      {`rm a b`},
		`command -v rm`:         nil,
	} {
		if got := only(t, command).Inner; !slices.Equal(got, want) {
			t.Errorf("%q: inner %q, want %q", command, got, want)
		}
	}
}

// What follows a flag may be its value, so watch's command is uncertain here.
func TestUncertainCommandIsInner(t *testing.T) {
	c := only(t, `watch -d '/bin/rm x; ls'`)
	for _, want := range []string{`/bin/rm x`, `rm x`, `ls`} {
		if !slices.Contains(c.Inner, want) {
			t.Errorf("inner %q lacks %q", c.Inner, want)
		}
	}
}

func TestSave(t *testing.T) {
	for command, want := range map[string]string{
		`git commit -m x`:         `git commit *`,
		`npm run test`:            `npm run test *`,
		`rm -rf x`:                `rm *`,
		`docker compose up -d`:    `docker compose up *`,
		`docker ps`:               `docker ps *`,
		`git remote add origin u`: `git remote add *`,
		`unknown a b`:             `unknown *`,
		`git`:                     `git *`,
		`ls`:                      `ls *`,
		`FOO=1 git push`:          `git push *`,
		`'rm' x`:                  `'rm' *`,
		`rm > /tmp/o x`:           `rm *`,
		`rm *.go`:                 `rm *`,
		`git $x`:                  ``,
		`git "$(ls)"`:             ``,
		`git com*`:                ``,
		`git 'com*'`:              ``,
		`git c?`:                  ``,
		`git {a,b}`:               ``,
		`git 'a b'`:               ``,
		`git a\ b`:                ``,
		`r\m x`:                   ``,
		`'a b' x`:                 ``,
		`'a*' x`:                  ``,
		// A flag doesn't name a command.
		`git -C /x commit`:    ``,
		`git '-C' /x commit`:  ``,
		`git --version`:       ``,
		`python -c x`:         ``,
		`npm run -s x`:        ``,
		`docker compose -f x`: ``,
		"'a\tb' x":            ``,
	} {
		if got := analysed(t, command).Commands[0].Save; got != want {
			t.Errorf("%q: got %q, want %q", command, got, want)
		}
	}
}

// A saved prefix of these would allow nearly any command.
func TestNoSaveForCommandRunners(t *testing.T) {
	for _, command := range []string{
		`sudo rm x`, `/usr/bin/sudo rm x`, `'sudo' rm x`, `\sudo rm x`, `SUDO rm x`, `env A=1 rm x`, `command ls`, `command -v ls`, `xargs rm`,
		`nohup ls`, `timeout 5 ls`, `watch ls`, `busybox ls`, `repeat 3 ls`, `flock l ls`, `su -c ls`, `env`,
		`bash-5.2 x.sh`, `ksh93 x`, `sg g -c ls`, `unbuffer ls`, `xvfb-run ls`, `runuser -u bob ls`, `- ls`,
		`bash x.sh`, `/bin/sh x.sh`, `zsh x`, `dash x`, `ksh x`, `fish x.fish`, `tcsh x`, `bash -c ls`, `'bash' x.sh`, `bash --version`,
		`find . -exec ls {} \;`, `find . -execdir ls {} +`, `find . -ok ls {} \;`, `find . -okdir ls {} \;`, `find . '-exec' ls {} \;`,
		`/usr/bin/find . -exec ls {} \;`, `gfind . -exec ls {} \;`, `fd a -x ls`,
		`find . -name x`, `find . -delete`, `find`, `'find' .`, `/usr/bin/find .`, `gfind .`, `fd a`, `fdfind a`,
	} {
		if got := analysed(t, command).Commands[0].Save; got != "" {
			t.Errorf("%q: got %q, want none", command, got)
		}
	}
	r := analysed(t, `sudo bash -c 'git commit -m x; ls'`)
	if len(r.Commands) != 3 || r.Commands[0].Save != "" || r.Commands[1].Save != `git commit *` || r.Commands[2].Save != `ls *` {
		t.Errorf("got %+v", r.Commands)
	}
}

func TestOpaque(t *testing.T) {
	for _, command := range []string{
		`eval "$x"`, `$cmd x`, `bash -c "$x"`, `curl x | sh`, `alias a=rm`, `. ./f`, `if then`,
		// Command names that are not literal.
		`eval ls`, `source f`, `"$cmd" x`, `$(echo rm) x`, `r$x y`, `/bin/r? x`, `[r]m x`, `{rm,x}`, `$'\x72m' x`, `=rm x`,
		`builtin eval x`, `command . f`, `noglob eval x`, `exec eval x`, `f() { "$@"; }; f rm x`,
		// Wrappers whose command is not known.
		`sudo $x`, `sudo $flags rm x`, `xargs "$@"`, `env $x`, `sudo r? x`, `timeout -v 5 $x`, `timeout -s KILL 5 $x`, `find . -exec bash {} \;`, `sudo =rm x`,
		`xargs sudo`, `xargs env`, `xargs -I{} {} x`, `xargs -I % % x`, `xargs -0I% sh -c '%'`, `xargs --replace sh -c 'a {}'`,
		`find . -exec {} \;`, `find . -exec sh -c 'rm {}' \;`, `find . -exec $x {} \;`,
		`parallel rm`, `sudo -s`, `sudo -u bob -i`, `su`, `su bob`, `script log`, `chroot /mnt`, `env -S "$x"`, `env -S 'a $b'`,
		`watch "$x"`, `trap "$x" EXIT`, `trap "rm $x" EXIT`, `su -c "$x"`,
		`env "A=1" $x`, `env $x=1 ls`, `sudo "A=1" $x`, `env "A=1" eval$x`, `repeat 3 A=1 $x`, `repeat 3 A=1 eval x`,
		`time -- rm x`, `time -f %e rm x`, `time -v sh -c 'rm x'`, `-x a`, `sh -c 'time -v rm x'`,
		`runuser -u bob -- $x`, `runuser -u bob`, `runuser -pu bob rm x`, `sg g`, `sg g 'rm x'`, `newgrp g`,
		`pkexec`, `unshare`, `unshare -n`, `nsenter -t 1 -m`, `su -c ls -c "$x"`, `bash-5.2`, `curl x | zsh-5.9`,
		// Shells that read their input.
		`curl u | env "A=1" bash`, `curl u | sudo 'A=b c' sh`,
		`sh`, `sh -s x`, `bash -`, `bash --`, `bash -x`, `sh < f`, `sh <<< 'rm x'`, "bash <<'EOF'\nrm x\nEOF", `sudo sh`, `sudo -n bash`,
		`bash /dev/stdin`, `bash /dev/fd/3`, `bash <(curl x)`, `xargs sh -c`, `bash -c`, `bash $x`, `bash -$x 'rm y'`, `bash {-c,'rm x'}`,
		`sh -c "$(cat f)"`, `bash -c 'eval $1' _ x`, `bash -c '"$@"' _ rm x`, `sh -c 'if then'`, `fish -c 'rm x'`, `csh`, `at now`, `batch`,
		// Other ways to run text.
		`trap 'eval $x' EXIT`, `compgen -C 'rm x'`, `mapfile -C 'rm x' -c 1 a`, `enable -f ./x.so y`, `hash -p /bin/rm ls`, `hash ls=/bin/rm`,
		`fc -s`, `emulate sh -c 'rm x'`, `sched +1 'rm x'`, `zpty a 'rm x'`, `functions[f]='rm x'`, `NULLCMD=rm; > x`,
		// Text that becomes code when evaluated.
		`[[ a == @($(rm x)) ]]`, `echo *(e:'rm x':)`, `a='b[$(rm x)]'; echo $((a))`, `let 'a[$(rm x)]'`, `declare 'a[$(rm x)]=1'`,
		`[[ 'a[$(rm x)]' -eq 0 ]]`, `x='$(rm y)'; echo ${x@P}`, `echo ${x@P}`, `unset 'a[$(rm x)]'`, `printf -v 'a[$(rm x)]' y`, `test -v 'a[$(rm x)]'`,
		`PS4='$(rm x)'; set -x; ls`, "echo \"\\`rm x\\`\" | read a; (( a ))", `a=$'b[\x24(rm x)]'; (( a ))`,
		`x='a[$(rm y)]'; for ((i=x;i<1;i++)); do ls; done`,
		// Text the parser reads differently from the shell.
		"`r\\\\m x`", "echo \\\r\nrm x", "r\x00m x", "\xff", `repeat 3 { rm x }`, `cat =(rm x)`, `echo ${(e)x}`, `function { rm x; }`, `() { rm x }`,
		`rm x "`, `for f (a) rm x`, `{ rm x }`,
	} {
		r := Scan(command)
		if r.Opaque == "" {
			t.Errorf("%q is not opaque: %+v", command, r)
		}
		if r.Commands != nil || r.Paths != nil {
			t.Errorf("%q: an opaque result has commands or paths: %+v", command, r)
		}
	}
	for _, command := range []string{
		`bash script.sh`, `bash -x script.sh a`, `sh ./$x.sh`, `bash --version`, `sudo bash script.sh`, `fish script.fish`,
		`command -v bash`, `command -V eval`, `xargs grep bash`, `xargs ls -il`, `xargs sed -i s/a/b/`, `env cc -S 'a$b'`, `script -c ls log`, `xargs -0 grep -r .`, `env -i find .`, `sudo -u bob find . -name x`,
		`[ -f x ] && ls`, `[[ -f x ]] && ls`, `grep '$(x)' f`, "git commit -m 'use `x`'", `trap - EXIT`, `trap '' INT`, `trap INT`, `trap -p`,
		`hash -r`, `echo $((i + 1))`, `printf '%s\n' x`, `python -c 'import os'`, `awk '{print $1}' f`, `env`, `sudo -n true`,
		`mkdir -p a/{b,c}`, `exec 3>&1`, `set -euo pipefail`, `timeout "$t" make`, `sudo -u bob ls`,
	} {
		analysed(t, command)
	}
}

func TestPaths(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{`cat /etc/hosts ~/x ../y z > /tmp/o 2>/dev/null`, []string{`/etc/hosts`, `~/x`, `../y`, `/tmp/o`}},
		{`cat a/../../b a..b ..c`, []string{`a/../../b`}},
		{`cat '/etc/a b' "/x" \/y`, []string{`/etc/a b`, `/x`, `/y`}},
		{`rm /etc/*`, []string{`/etc/*`}},
		{`rm /etc/$x/y /v/{a,b} $x/y`, []string{`/etc/`, `/v/`}},
		{`/bin/ls x`, nil},
		{`sudo /bin/ls`, []string{`/bin/ls`}},
		{`cd sub`, []string{`sub`}},
		{`pushd sub && cd -- other`, []string{`sub`, `other`}},
		{`command cd sub`, []string{`sub`}},
		{`cd`, []string{`~`}},
		{`cd -`, nil},
		{`cd "$x"`, nil},
		{`ls a >out 2>&1 >&2 <in >>log &>all >|f <>g 3>&-`, []string{`out`, `in`, `log`, `all`, `f`, `g`}},
		{`ls > /dev/stdout < /dev/tty 2> /dev/stderr; cat /dev/stdin /dev/null`, nil},
		{"cat <<EOF <<< /x\n/y\nEOF", nil},
		{`{ ls; } > /tmp/o`, []string{`/tmp/o`}},
		{`for f in /etc/*; do rm $f; done`, []string{`/etc/*`}},
		{`cat /a /a`, []string{`/a`}},
		{`ls $(cat /etc/x)`, []string{`/etc/x`}},
		{`find /etc -exec cat {} \;`, []string{`/etc`}},
		// The home folder by its variable.
		{`cat $HOME/a ${HOME}/b "$HOME/c d" "${HOME}"/e`, []string{`~/a`, `~/b`, `~/c d`, `~/e`}},
		{`ls $HOME`, []string{`~`}},
		{`ls "$HOME"`, []string{`~`}},
		{`cd $HOME/x > "$HOME/o"`, []string{`~/x`, `~/o`}},
		{`for f in $HOME/*; do ls; done`, []string{`~/*`}},
		{`cat $HOME/a/$x $HOME/{b,c}`, []string{`~/a/`, `~/`}},
		{`ls $HOME$x`, []string{`~`}},
		{`cat '$HOME/a' \$HOME/b a$HOME/c $HOMEX/d ${HOME:-x}/e ${#HOME}/f "x$HOME/g"`, nil},
		// The value of a flag.
		{`a --out=/b -f=/c --x=~/d --y=../e --z=f/../g`, []string{`/b`, `/c`, `~/d`, `../e`, `f/../g`}},
		{`a --x=$HOME/a --y="$HOME/b" "--z=${HOME}/c" '--w=/d'`, []string{`~/a`, `~/b`, `~/c`, `/d`}},
		{`a --out=/b/$x --out=$HOME/c/$x --out=/d/*`, []string{`/b/`, `~/c/`, `/d/*`}},
		{`a --out=b --x=$x --y==/c --z=a..b -- --q of=/d '--s=$HOME/x'`, nil},
	} {
		if got := analysed(t, tc.command).Paths; !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.command, got, tc.want)
		}
	}
}

// nested quotes command in levels of sh -c.
func nested(command string, levels int) string {
	for range levels {
		command = `sh -c '` + strings.ReplaceAll(command, `'`, `'\''`) + `'`
	}
	return command
}

func TestLimits(t *testing.T) {
	if got := texts(analysed(t, nested(`rm x`, 8))); !slices.Contains(got, `rm x`) {
		t.Errorf("8 levels: %q lacks rm x", got)
	}
	if got := Scan(nested(`rm x`, 9)).Opaque; got != "too deeply nested" {
		t.Errorf("9 levels: opaque %q", got)
	}
	const max = 64 << 10
	if got := Scan("ls " + strings.Repeat("a", max-3)).Opaque; got != "" {
		t.Errorf("64 KB: opaque %q", got)
	}
	if got := Scan("ls " + strings.Repeat("a", max-2)).Opaque; got != "command too long" {
		t.Errorf("over 64 KB: opaque %q", got)
	}
	analysed(t, "sudo apt install"+strings.Repeat(" package-name", 300))
}

// Scan's work and stack stay bounded on inputs built to nest or repeat.
func TestHostileInputs(t *testing.T) {
	const max = 64 << 10
	for _, unit := range []string{
		"(", "$(", "`", "{ ", "if ", "((", "$((", "${x:-", "\"$(", "time ", "! ", "f() ", "case x in x) ", "$[", "a[", "$[a[", "$[']'", "<(", "((~", "((-", "~", "-",
		"sudo ", "sudo -a ", "xargs -I a ", "find -exec ", "env -S ", "watch -a ", "a ", "a;", "\\\n", "'", "\"", "<<E\n", "a | ", "a && ", "{a,", "(')'",
	} {
		for _, prefix := range []string{"", "((", "echo $((", "sudo ", "[[ "} {
			start := time.Now()
			Scan(prefix + strings.Repeat(unit, (max-len(prefix))/len(unit)))
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%q after %q took %s", unit, prefix, d)
			}
		}
	}
}

func FuzzScan(f *testing.F) {
	for _, s := range []string{
		``, `cd /tmp && rm -rf b`, `echo $(rm x) <(a) >(b)`, `sh -c 'rm x; ls'`, "cat <<EOF\n$(rm x)\nEOF", "`rm \\`x\\``",
		`sudo -u bob env -S 'A=1 rm x'`, `find . -exec sh -c 'rm "$1"' _ {} \; -delete`, `xargs -0I% sh -c '%'`, `watch -n 2 'rm x'`,
		`trap 'rm x' EXIT`, `[[ a =~ (b|$(rm)) ]]`, `a[$(rm x)]=1 > f`, `> main.go`, `case x in a) b ;; esac`, `${x:-$(rm)}`,
		`su -c`, `bash -euo pipefail -c x`, `flock -c`, `{fd}>&- ''`, `"" x`, `$'\x41' $"a"`, `'' > /dev/null`, "a\\", `declare -a 'x[1]=2'`,
		`time`, `coproc a { b; }`, `for ((;;)); do :; done`, `select x in /a; do b; done`, `let a=1`, `xargs -I`, `env -S`, `cd -- -`,
		`cat $HOME/a --out="${HOME}/b" -f=../c`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		done := make(chan Result, 1)
		go func() { done <- Scan(s) }()
		var r Result
		select {
		case r = <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%q took longer than 2s", s)
		}
		if r.Opaque != "" && (r.Commands != nil || r.Paths != nil) {
			t.Errorf("opaque with commands: %+v", r)
		}
		for _, c := range r.Commands {
			if c.Text == "" {
				t.Errorf("%q: an empty Text", s)
			}
		}
	})
}

func TestAssigns(t *testing.T) {
	for _, command := range []string{
		`PATH=. ls`, `LD_PRELOAD=./e.so ls`, `GIT_PAGER='rm -rf x' git log`, `export PATH=.`, `PATH=.:$PATH; ls`,
		`ls && export PATH=.`, `sh -c 'A=1 ls'`, `ls $(A=1 cmd)`, "ls `A=1 cmd`", `ls <(A=1 cmd)`, `(A=1)`, `A+=1`, `path=(.)`, `a[1]=x`,
		`export A`, `export`, `declare A=1`, `typeset A`, `local A=1`, `readonly A`, `nameref a=b`, `time A=1 ls`, `! A=1 ls`,
		`f() { A=1; }`, `ls | A=1 wc`, "cat <<X\n$(A=1 ls)\nX", `trap 'A=1' EXIT`, `find . -exec sh -c 'A=1 ls' ';'`,
		`builtin export A=1`, `command export A=1`, `'export' A=1`, `\declare A=1`, `integer A=1`, `float A=1`, `let A=1`, `\let A=1`,
		`((PATH=1))`, `ls $((A+=1))`, `((A++))`, `{PATH}>/dev/null`, `{PATH}>&1 ls`,
		`set -k; ls A=1`, `set -ek`, `set -o keyword`, `set -A path .`, `set +A path .`, `set $x`, `shopt -so keyword`, `shopt -so $x`,
	} {
		if !analysed(t, command).Assigns {
			t.Errorf("%q: no assignment", command)
		}
	}
	for _, command := range []string{
		`ls -la | wc -l`, `echo A=1`, `git log --format=x`, `echo "A=1"`, `((1 + 2))`, `[[ a = b ]]`, `[ a = b ]`,
		`set -euo pipefail; ls`, `shopt -s nullglob`, `echo $A`, `ls > f`, `cat < f`, `for f in a; do ls; done`,
	} {
		if analysed(t, command).Assigns {
			t.Errorf("%q: an assignment", command)
		}
	}
	if r := Scan(`A=1 eval x`); r.Opaque == "" || r.Assigns {
		t.Errorf("%+v", r)
	}
}

func TestWrites(t *testing.T) {
	for _, command := range []string{
		`echo x > f`, `echo x >f`, `echo x >> f`, `echo x >| f`, `echo x &> f`, `echo x &>> f`, `echo x <> f`, `echo x >& f`,
		`echo x 1> f`, `echo x 2>> f`, `echo x 2>| f`, `echo x 3<> f`, `> f`, `echo x > $f`, `echo x > "$f"`, `echo x >& $f`,
		`echo x > $(echo /dev/null)`, `echo x > /dev/nul?`, `echo x > /dev/{null,f}`, `echo x > >(cat)`, `echo x >! f`,
		`echo x > /dev/null > f`, `echo x > f 2>&1`, `(echo x) > f`, `{ echo x; } > f`, `f() { ls; } > f`, `sh -c 'echo x > f'`,
		`ls $(echo x > f)`, "ls `echo x > f`", `ls | cat > f`, `tee >(cat > f)`, "cat <<X > f\nx\nX", "cat <<X\n$(ls > f)\nX",
		`find . -exec sh -c 'echo x > f' ';'`, `if a; then b > f; fi`, `echo x > ./dev/null`, `echo x > /dev/sda`,
		`[[ a ]] > f`, `A=1 > f`, `export A > f`,
	} {
		if !analysed(t, command).Writes {
			t.Errorf("%q: no write", command)
		}
	}
	for _, command := range []string{
		`ls`, `ls -la | wc -l`, `ls |& wc`, `ls > /dev/null`, `ls >/dev/null 2>&1`, `ls &> /dev/null`, `ls &>> /dev/null`, `ls >> '/dev/null'`,
		`ls >| /dev/null`, `ls > /dev/stdout`, `ls 2> /dev/stderr`, `ls > /dev/tty`, `ls >& /dev/null`, `ls <> /dev/tty`,
		`ls 2>&1`, `ls >&2`, `ls 3>&-`, `ls 2>&1-`, `ls < f`, `ls <&3`, `cat <<< x`, "cat <<X\nx > f\nX", `echo "> f"`, `ls <(wc)`,
	} {
		if analysed(t, command).Writes {
			t.Errorf("%q: a write", command)
		}
	}
}

func hasInner(c Command, want string) bool {
	for _, in := range c.Inner {
		if in == want {
			return true
		}
	}
	return false
}

// I5: xargs -I and its relatives give the command that follows.
func TestXargsReplaceFlags(t *testing.T) {
	for command, want := range map[string]string{
		`xargs -I{} rm {}`:             "rm {}",
		`xargs -I {} rm {}`:            "rm {}",
		`xargs -n 1 -I % rm %`:         "rm %",
		`xargs -J % rm %`:              "rm %",
		`xargs --replace=X rm X`:       "rm X",
		`xargs --replace rm {}`:        "rm {}",
		`find . | xargs -0 -I{} rm {}`: "rm {}",
		`xargs -L1 -I% rm %`:           "rm %",
	} {
		c := analysed(t, command).Commands
		found := false
		for _, cm := range c {
			found = found || hasInner(cm, want)
		}
		if !found {
			t.Errorf("%q: no %q in %v", command, want, c)
		}
	}
	for _, command := range []string{`xargs -I{} {} x`, `xargs -I {} {} x`, `xargs -I % % x`} {
		if Scan(command).Opaque == "" {
			t.Errorf("%q should stay opaque", command)
		}
	}
}

// M8: fd's -x and -X in a cluster and with an attached command.
func TestFdExecForms(t *testing.T) {
	for _, command := range []string{`fd -Hx rm`, `fd -HX rm`, `fd --exec=rm`, `fd --exec-batch=rm`, `fd --exec rm`, `fd -x rm`, `fdfind -HIx rm {}`} {
		found := false
		for _, cm := range analysed(t, command).Commands {
			found = found || hasInner(cm, "rm") || hasInner(cm, "rm {}")
		}
		if !found {
			t.Errorf("%q: %v", command, analysed(t, command).Commands)
		}
	}
	if Scan(`fd --exec=$x`).Opaque == "" {
		t.Error("a command that is not literal stays opaque")
	}
}

func innerOf(t *testing.T, command string) []string {
	t.Helper()
	var out []string
	for _, cm := range analysed(t, command).Commands {
		out = append(out, cm.Inner...)
	}
	return out
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Residual 5: flags of xargs after -I that take no further word, or have
// their value attached, don't hide the command.
func TestXargsFlagsAfterReplace(t *testing.T) {
	for _, command := range []string{
		`xargs -IX -P4 rm X`, `xargs -I X -0 -t -r -P4 -n1 rm X`, `xargs -I{} -0 rm {}`, `xargs -I% -P4 rm %`,
		`xargs -IX -n1 rm X`, `xargs -I X -P4 rm X`, `xargs -P4 -IX rm X`, `xargs -IX -n 1 rm X`, `xargs -0tr -IX rm X`,
		`xargs -IX --max-procs=4 rm X`, `xargs -IX --null rm X`,
	} {
		r := Scan(command)
		if r.Opaque != "" {
			t.Errorf("%q is opaque: %s", command, r.Opaque)
			continue
		}
		found := false
		for _, cm := range r.Commands {
			found = found || hasInner(cm, "rm X") || hasInner(cm, "rm {}") || hasInner(cm, "rm %")
		}
		if !found {
			t.Errorf("%q: %+v", command, r.Commands)
		}
	}
	// A value in its own word is still a value.
	if got := innerOf(t, `xargs -P 4 rm x`); !contains(got, "rm x") {
		t.Errorf("-P 4: %v", got)
	}
}

// Residual 5: fd's -t and -e take a value; -x and -X may have the command
// attached.
func TestFdFlagValues(t *testing.T) {
	for _, command := range []string{`fd -tx foo`, `fd -ex foo`, `fd -e x foo`, `fd -Hex foo`, `fd -E x foo`} {
		for _, in := range innerOf(t, command) {
			if in == "foo" || in == "x" || in == "x foo" {
				t.Errorf("%q: %q taken as a command (%v)", command, in, innerOf(t, command))
			}
		}
	}
	for _, command := range []string{`fd -xrm`, `fd -x=rm`, `fd '--exec=rm'`, `fd "--exec=rm"`, `fd -Hxrm`, `fd -Xrm`, `fd '--exec-batch=rm'`, `fd -x rm`, `fd -e x -x rm`} {
		if got := innerOf(t, command); !contains(got, "rm") {
			t.Errorf("%q: %v", command, got)
		}
	}
	if Scan(`fd -x$x`).Opaque == "" || Scan(`fd --exec=$x`).Opaque == "" {
		t.Error("a command that is not literal stays opaque")
	}
}
