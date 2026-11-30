package permission

import (
	"reflect"
	"runtime"
	"testing"
)

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		s, pattern string
		want       bool
	}{
		{"rm -rf x", "rm *", true},
		{"rm", "rm *", true},
		{"rmdir x", "rm *", false},
		{"a/b/.env", "*.env", true},
		{".env", "*.env", true},
		{"a\nb", "*", true},
		{"a.b", "a?b", true},
		{"axb", "a.b", false},
		{"", "*", true},
		{"", "* *", true},
		{"a/b/c", "a/*/c", true},
		{"a/b/c/d", "a/*/c", false},
		{"aéb", "a?b", true},
		{"ab", "a?b", false},
		{`a\b`, "a/b", true},
		{"a/b", `a\b`, true},
		{"xrm y", "rm *", false},
		{"abcbcd", "a*bcd", true},
		{"git push", "git push * *", false},
		{"git push a", "git push * *", true},
		{"git push ", "git push * *", true},
		{"A", "a", false},
	} {
		if got := Match(c.s, c.pattern, false); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.s, c.pattern, got)
		}
	}
	if !Match("Sub/.ENV", "sub/*.env", true) {
		t.Error("ignoreCase did not ignore case")
	}
}

func TestNormalizeAction(t *testing.T) {
	for in, want := range map[string]string{
		"bash": "shell", "write": "edit", "patch": "edit", "apply_patch": "edit",
		"task": "subagent", "edit": "edit", "github_search": "github_search", "*": "*",
	} {
		if got := NormalizeAction(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestExpandHome(t *testing.T) {
	for _, c := range []struct{ action, resource, want string }{
		{"read", "~", "/h"},
		{"read", "$HOME", "/h"},
		{"edit", "~/x/*", "/h/x/*"},
		{"external_directory", "$HOME/x", "/h/x"},
		{"read", "~bob/x", "~bob/x"},
		{"read", "$HOMER", "$HOMER"},
		{"read", "a/~/x", "a/~/x"},
		{"shell", "~/bin/x *", "~/bin/x *"},
	} {
		got := ExpandHome(Rule{Action: c.action, Resource: c.resource, Effect: Deny, Source: "f"}, "/h")
		if want := (Rule{c.action, c.want, Deny, "f"}); got != want {
			t.Errorf("got %+v want %+v", got, want)
		}
	}
}

func TestRuleError(t *testing.T) {
	var err error = &RuleError{File: "a.json", Line: 3, Key: "permission.bash", Msg: "bad effect"}
	if got := err.Error(); got != "a.json:3: permission.bash: bad effect" {
		t.Errorf("got %q", got)
	}
}

func TestUniversal(t *testing.T) {
	for p, want := range map[string]bool{
		"*": true, "**": true, "* *": true, "** *": true,
		"": false, " *": false, "* ": false, "*.env": false, "?": false, "* * *": false, "rm *": false,
	} {
		if got := universal(p); got != want {
			t.Errorf("universal(%q) = %v", p, got)
		}
	}
}

func TestIgnoreCase(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("file rules ignore case on macOS only")
	}
	r := rules(rule("read", "secret/*", Deny), rule("edit", "secret/*", Deny),
		rule("external_directory", "/opt/*", Deny), rule("shell", "rm *", Deny))
	for _, a := range []string{"read", "edit"} {
		if got := decide(r, a, "Secret/x"); got != Deny {
			t.Errorf("%s: %s", a, got)
		}
	}
	if got := decide(r, "external_directory", "/OPT/x"); got != Deny {
		t.Errorf("external_directory: %s", got)
	}
	if got := decide(r, "shell", "RM x"); got != Allow {
		t.Errorf("shell must keep case: %s", got)
	}
}

func TestFromMap(t *testing.T) {
	got := FromMap(map[string]string{"shell": "bogus", "read": Ask, "bash": Deny, "*": Allow})
	want := []Rule{rule("*", "*", Allow), rule("shell", "*", Deny), rule("read", "*", Ask)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	// Both govern edit: the stricter one applies, whichever sorts last.
	for _, m := range []map[string]string{{"edit": Deny, "write": Allow}, {"edit": Allow, "write": Deny}} {
		if got := FromMap(m); !reflect.DeepEqual(got, []Rule{rule("edit", "*", Deny)}) {
			t.Errorf("%v: got %v", m, got)
		}
	}
}
