package permission

import (
	"errors"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func rule(action, resource, effect string) Rule {
	return Rule{Action: action, Resource: resource, Effect: effect}
}

func rules(global ...Rule) Rules { return NewRules(new(Mode), Set{Global: global}, nil) }

func manual(global ...Rule) Rules {
	r := rules(global...)
	r.Mode().SetManual(true)
	return r
}

func req(action string, resources ...string) Request {
	return Request{Action: action, Resources: resources}
}

func decide(r Rules, action string, resources ...string) string {
	return r.Decide(req(action, resources...)).Effect
}

func check(t *testing.T, r Rules, action, resource, want string) {
	t.Helper()
	if got := decide(r, action, resource); got != want {
		t.Errorf("%s %q: got %s want %s", action, resource, got, want)
	}
}

type fakeSaver struct {
	rules []Rule
	err   error
}

func (s *fakeSaver) Rules() []Rule { return s.rules }
func (s *fakeSaver) Add(rs []Rule) error {
	if s.err == nil {
		s.rules = append(s.rules, rs...)
	}
	return s.err
}

func TestLastMatchWins(t *testing.T) {
	r := rules(rule("shell", "*", Ask), rule("shell", "git *", Allow), rule("shell", "git push *", Deny))
	check(t, r, "shell", "ls", Ask)
	check(t, r, "shell", "git status", Allow)
	check(t, r, "shell", "git push x", Deny)
	by := r.Decide(req("shell", "git push x")).By
	if by != rule("shell", "git push *", Deny) {
		t.Errorf("By = %+v", by)
	}
	r = NewRules(new(Mode), Set{Global: []Rule{rule("shell", "*", Deny)}, Project: []Rule{rule("shell", "*", Allow)}}, nil)
	check(t, r, "shell", "ls", Allow)
}

func TestDefaults(t *testing.T) {
	for _, c := range []struct{ action, resource, auto, manual string }{
		{"read", "a.go", Allow, Allow},
		{"glob", "**/*.go", Allow, Allow},
		{"grep", "x", Allow, Allow},
		{"list", ".", Allow, Allow},
		{"skill", "s", Allow, Allow},
		{"subagent", "muse", Allow, Allow},
		{"read", ".env", Ask, Ask},
		{"read", "a/.env", Ask, Ask},
		{"read", ".env.local", Ask, Ask},
		{"read", ".env.example", Allow, Allow},
		{"edit", "a.go", Allow, Ask},
		{"write", "a.go", Allow, Ask},
		{"shell", "ls", Allow, Ask},
		{"github_search", "*", Allow, Ask},
		{"external_directory", "/tmp/*", Allow, Ask},
	} {
		check(t, rules(), c.action, c.resource, c.auto)
		check(t, manual(), c.action, c.resource, c.manual)
	}
	// The user's rules go on top in both modes.
	for _, e := range []string{Allow, Ask, Deny} {
		check(t, rules(rule("shell", "*", e)), "shell", "ls", e)
		check(t, manual(rule("shell", "*", e)), "shell", "ls", e)
	}
}

func TestDenyBeatsAskBeatsAllow(t *testing.T) {
	r := rules(rule("shell", "rm *", Deny), rule("shell", "git *", Ask))
	for _, c := range []struct{ a, b, want string }{
		{"ls", "ls", Allow},
		{"ls", "git x", Ask},
		{"git x", "ls", Ask},
		{"git x", "rm x", Deny},
		{"rm x", "ls", Deny},
	} {
		if got := decide(r, "shell", c.a, c.b); got != c.want {
			t.Errorf("one request %q %q: got %s want %s", c.a, c.b, got, c.want)
		}
		if got := r.Decide(req("shell", c.a), req("shell", c.b)).Effect; got != c.want {
			t.Errorf("two requests %q %q: got %s want %s", c.a, c.b, got, c.want)
		}
	}
	d := r.Decide(req("shell", "ls"), req("shell", "ls", "git x"), req("bash", "git y"))
	want := []Request{req("shell", "ls", "git x"), req("shell", "git y")}
	if !reflect.DeepEqual(d.Asks, want) {
		t.Errorf("Asks = %+v", d.Asks)
	}
	if d := r.Decide(req("shell", "ls"), req("shell", "git x"), req("shell", "rm x")); d.By != rule("shell", "rm *", Deny) {
		t.Errorf("By = %+v", d.By)
	}
}

func TestDecideNormalizesAction(t *testing.T) {
	r := rules(rule("edit", "*", Deny))
	check(t, r, "write", "a", Deny)
	// A rule under an old name is not lost either.
	r = NewRules(new(Mode), Set{Global: []Rule{rule("bash", "rm *", Deny)}, Project: []Rule{rule("write", "*", Deny)},
		Switches: map[string]Rule{"task": rule("task", "*", Deny)}}, nil).With([]Rule{rule("bash", "mv *", Deny)})
	check(t, r, "shell", "rm x", Deny)
	check(t, r, "shell", "mv x", Deny)
	check(t, r, "edit", "a", Deny)
	check(t, r, "subagent", "muse", Deny)
}

// An effect nobody knows must not let a call through.
func TestUnknownEffectAsks(t *testing.T) {
	check(t, rules(rule("shell", "*", "alow")), "shell", "ls", Ask)
	r := NewRules(nil, Set{Switches: map[string]Rule{"shell": rule("shell", "*", "")}}, nil)
	check(t, r, "shell", "ls", Ask)
	r.SetSwitch("edit", "x")
	check(t, r, "edit", "a", Ask)
}

func TestDenyOnly(t *testing.T) {
	r := manual(rule("read", "secret", Deny))
	for resource, want := range map[string]string{".env": Allow, "a": Allow, "secret": Deny} {
		q := req("read", resource)
		q.DenyOnly = true
		d := r.Decide(q)
		if d.Effect != want || len(d.Asks) != 0 {
			t.Errorf("%s: %+v", resource, d)
		}
	}
}

func TestGrantSettlesAsk(t *testing.T) {
	r := manual()
	cp := r
	if err := r.Always([]Request{req("write", "a")}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"edit", "write"} {
		check(t, r, a, "other", Allow)
		check(t, cp, a, "other", Allow)
	}
	check(t, r, "shell", "ls", Ask)
	q := req("edit", "a")
	q.NoAlways = true
	if d := r.Decide(q); d.Effect != Ask {
		t.Error("a grant settled a NoAlways request")
	}
	if err := r.Always([]Request{{Action: "shell", NoAlways: true}, {Action: "shell", Inner: true}}); err != nil {
		t.Fatal(err)
	}
	check(t, r, "shell", "ls", Ask)
	r.SetSwitch("write", Ask) // a switch replaces the grant
	check(t, r, "edit", "a", Ask)
}

func TestGrantNeverBeatsDeny(t *testing.T) {
	r := manual(rule("shell", "rm *", Deny))
	if err := r.Always([]Request{req("shell", "ls")}); err != nil {
		t.Fatal(err)
	}
	check(t, r, "shell", "ls", Allow)
	check(t, r, "shell", "rm x", Deny)
}

func TestSavedSettlesAskOnly(t *testing.T) {
	s := &fakeSaver{}
	m := new(Mode)
	m.SetManual(true)
	r := NewRules(m, Set{Global: []Rule{rule("shell", "git push *", Deny)}}, s)
	q := req("shell", "git status")
	q.Save = []string{"git *"}
	if err := r.Always([]Request{q}); err != nil {
		t.Fatal(err)
	}
	if want := []Rule{rule("shell", "git *", Allow)}; !reflect.DeepEqual(s.rules, want) {
		t.Fatalf("saved %v", s.rules)
	}
	check(t, r, "shell", "git log", Allow)
	check(t, r, "shell", "git push x", Deny)
	check(t, r, "shell", "ls", Ask) // saved, so no session grant
	check(t, r.With(nil), "shell", "git log", Allow)
	if decide(r, "shell", "git log", "ls") != Ask {
		t.Error("a saved rule settled another resource")
	}
	q = req("shell", "git x; eval y")
	q.NoAlways = true
	if r.Decide(q).Effect != Ask {
		t.Error("a saved rule settled a NoAlways request")
	}
	s.rules = []Rule{rule("shell", "ls *", Deny)} // only allow counts
	check(t, r, "shell", "ls", Ask)
}

func TestAlwaysSaveFails(t *testing.T) {
	s := &fakeSaver{err: errors.New("disk full")}
	m := new(Mode)
	m.SetManual(true)
	r := NewRules(m, Set{}, s)
	err := r.Always([]Request{req("external_directory", "/x/*"), {Action: "shell", Resources: []string{"ls"}, Save: []string{"ls *"}}})
	if !errors.Is(err, s.err) {
		t.Fatalf("err = %v", err)
	}
	check(t, r, "shell", "ls", Ask)
	check(t, r, "external_directory", "/x/*", Ask)
}

// Without a Saver, an answer that should be saved fails like any save:
// "git commit *" must not become every shell command.
func TestAlwaysSaveWithoutSaver(t *testing.T) {
	r := manual()
	err := r.Always([]Request{req("external_directory", "/x/*"), {Action: "shell", Resources: []string{"ls"}, Save: []string{"ls *"}}})
	if err == nil {
		t.Fatal("no error")
	}
	check(t, r, "shell", "ls", Ask)
	check(t, r, "external_directory", "/x/*", Ask)
}

func TestSwitchPlacement(t *testing.T) {
	for _, global := range [][]Rule{
		{rule("shell", "*", Ask), rule("shell", "rm *", Deny)},
		{rule("shell", "rm *", Deny)},
		{rule("*", "*", Ask), rule("shell", "rm *", Deny), rule("edit", "*", Ask)},
	} {
		r := rules(global...)
		r.SetSwitch("shell", Allow)
		check(t, r, "shell", "ls", Allow)
		check(t, r, "shell", "rm x", Deny)
		r.SetSwitch("bash", Ask)
		check(t, r, "shell", "ls", Ask)
		check(t, r, "shell", "rm x", Deny)
	}
	r := NewRules(new(Mode), Set{Project: []Rule{{"shell", "*", Ask, "p.json"}}}, nil)
	r.SetSwitch("shell", Allow)
	if e, src := r.Switch("shell"); e != Ask || src != "p.json" {
		t.Errorf("Switch = %s %s", e, src)
	}
	r = rules()
	if e, src := r.Switch("bash"); e != Allow || src != "" {
		t.Errorf("default Switch = %s %q", e, src)
	}
}

// Only rules for the whole action count for its row.
func TestSwitchIgnoresPatterns(t *testing.T) {
	r := rules(rule("shell", "?", Deny), rule("shell", "rm *", Deny))
	if e, src := r.Switch("shell"); e != Allow || src != "" {
		t.Errorf("Switch = %s %q", e, src)
	}
	r = NewRules(new(Mode), Set{Global: []Rule{{"*", "**", Ask, "g.json"}, {"shell", "?", Deny, "p.json"}}}, nil)
	if e, src := r.Switch("bash"); e != Ask || src != "g.json" {
		t.Errorf("Switch = %s %q", e, src)
	}
	var zero Rules
	if e, src := zero.With([]Rule{rule("shell", "?", Deny)}).Switch("shell"); e != Ask || src != "" {
		t.Errorf("no rule for the action: Switch = %s %q", e, src)
	}
}

// A deny switch goes after every global rule, so a patterned allow from an
// earlier file does not weaken it.
func TestDenySwitchLast(t *testing.T) {
	r := rules(rule("shell", "*", Ask), rule("shell", "git *", Allow))
	r.SetSwitch("shell", Deny)
	check(t, r, "shell", "git status", Deny)
	check(t, r, "shell", "ls", Deny)
	check(t, r, "edit", "a", Allow)
	r.SetSwitch("shell", Allow)
	check(t, r, "shell", "git status", Allow)
}

// A configured deny for the whole action does not stop a switch set at run
// time, and its patterned rules keep their place.
func TestSetSwitchOverUniversalDeny(t *testing.T) {
	r := rules(rule("shell", "*", Deny), rule("shell", "git *", Allow), rule("shell", "rm *", Deny))
	for _, effect := range []string{Allow, Ask} {
		r.SetSwitch("shell", effect)
		check(t, r, "shell", "ls", effect)
		check(t, r, "shell", "git x", Allow)
		check(t, r, "shell", "rm x", Deny)
		if e, _ := r.Switch("shell"); e != effect {
			t.Errorf("Switch = %s want %s", e, effect)
		}
	}
}

// Of several switches covering an action the most specific one decides, and
// it still leaves patterned rules alone.
func TestWildcardSwitch(t *testing.T) {
	r := NewRules(new(Mode), Set{
		Global: []Rule{rule("shell", "rm *", Deny)},
		Switches: map[string]Rule{"*": rule("*", "*", Deny), "shell": rule("shell", "*", Allow),
			"gh_*": rule("gh_*", "*", Ask)},
	}, nil)
	check(t, r, "shell", "ls", Allow)
	check(t, r, "shell", "rm x", Deny)
	check(t, r, "edit", "a", Deny)
	check(t, r, "gh_search", "*", Ask)
	r = NewRules(new(Mode), Set{Switches: map[string]Rule{"edit": rule("edit", "*", Deny), "write": rule("write", "*", Allow)}}, nil)
	check(t, r, "edit", "a", Deny)
}

func TestWithAppends(t *testing.T) {
	base := rules(rule("shell", "*", Ask))
	r := base.With([]Rule{rule("shell", "*", Deny)}).With([]Rule{rule("shell", "ls *", Allow)})
	check(t, r, "shell", "ls", Allow)
	check(t, r, "shell", "rm x", Deny)
	check(t, base, "shell", "rm x", Ask)
	r.SetSwitch("edit", Deny)
	check(t, base, "edit", "a", Allow)
	base.SetSwitch("read", Deny)
	check(t, r, "read", "a", Allow)
}

func TestWithDropsGrants(t *testing.T) {
	base := manual(rule("read", "*", Deny))
	if err := base.Always([]Request{req("shell", "ls"), req("edit", "a")}); err != nil {
		t.Fatal(err)
	}
	child := base.With(nil)
	check(t, child, "shell", "", Ask)
	check(t, child, "write", "", Ask)
	check(t, child, "read", "", Deny)
	check(t, base, "shell", "", Allow)
	check(t, base, "write", "", Allow)
}

func TestModeSharedAcrossWith(t *testing.T) {
	base := rules()
	child := base.With(nil).With(nil)
	check(t, child, "shell", "ls", Allow)
	base.Mode().SetManual(true)
	check(t, child, "shell", "ls", Ask)
	if child.Mode() != base.Mode() || !child.Mode().Manual() {
		t.Error("mode not shared")
	}
}

func TestInner(t *testing.T) {
	inner := Request{Action: "shell", Resources: []string{"rm x"}, Inner: true}
	for _, c := range []struct {
		r    Rules
		want string
	}{
		{manual(), Allow},
		{manual(rule("shell", "rm *", Ask)), Ask},
		{manual(rule("shell", "rm *", Deny)), Deny},
		{manual(rule("*", "*", Deny)), Allow},
		{manual(rule("shell", "rm *", Deny), rule("shell", "rm x", Allow)), Allow},
		{manual().With([]Rule{rule("shell", "rm *", Deny)}), Deny},
		// A later universal rule overrides a pattern, as for the plain command.
		{manual(rule("shell", "rm *", Deny), rule("shell", "*", Allow)), Allow},
		{manual(rule("shell", "*", Allow), rule("shell", "rm *", Deny)), Deny},
		{manual(rule("shell", "rm *", Ask), rule("*", "* *", Deny)), Allow},
		{manual(rule("shell", "rm *", Deny)).With([]Rule{rule("shell", "*", Ask)}), Allow},
	} {
		if got := c.r.Decide(inner).Effect; got != c.want {
			t.Errorf("got %s want %s", got, c.want)
		}
	}
	s := &fakeSaver{rules: []Rule{rule("shell", "rm *", Allow)}}
	r := NewRules(nil, Set{Global: []Rule{rule("shell", "rm *", Ask)}}, s)
	if err := r.Always([]Request{req("shell", "ls")}); err != nil {
		t.Fatal(err)
	}
	d := r.Decide(inner)
	if d.Effect != Ask || len(d.Asks) != 1 || !d.Asks[0].NoAlways || !d.Asks[0].Inner {
		t.Errorf("grants or saved rules settled an inner request: %+v", d)
	}
	if err := r.Always(d.Asks); err != nil || len(s.rules) != 1 {
		t.Errorf("inner request saved: %v %v", s.rules, err)
	}
}

// A request that names no resource must not slip past the rules.
func TestNoResources(t *testing.T) {
	denied := rules(rule("shell", "*", Deny))
	for _, c := range []struct {
		name string
		r    Rules
		q    Request
		want string
	}{
		{"universal deny", denied, Request{Action: "shell"}, Deny},
		{"empty, not nil", denied, Request{Action: "shell", Resources: []string{}}, Deny},
		{"manual", manual(), Request{Action: "shell"}, Ask},
		{"auto", rules(), Request{Action: "shell"}, Allow},
		{"deny only, denied", denied, Request{Action: "shell", DenyOnly: true}, Deny},
		{"deny only, ask", manual(), Request{Action: "shell", DenyOnly: true}, Allow},
		{"inner", denied, Request{Action: "shell", Inner: true}, Allow},
		{"inner, pattern matching empty text", rules(rule("shell", "", Deny)), Request{Action: "shell", Inner: true}, Allow},
	} {
		d := c.r.Decide(c.q)
		if d.Effect != c.want {
			t.Errorf("%s: got %s want %s", c.name, d.Effect, c.want)
		}
		if (len(d.Asks) == 1) != (c.want == Ask) {
			t.Errorf("%s: Asks = %+v", c.name, d.Asks)
		}
	}
	// It does not weaken the other requests of the call either.
	if d := denied.Decide(req("read", "a"), Request{Action: "shell"}); d.Effect != Deny || d.By != rule("shell", "*", Deny) {
		t.Errorf("two requests: %+v", d)
	}
}

func TestHasDeny(t *testing.T) {
	for _, m := range []Rules{rules(), manual(), rules(rule("edit", "*", Deny)), rules(rule("shell", "*", Ask))} {
		if m.HasDeny("shell") {
			t.Error("HasDeny without a shell deny")
		}
	}
	for _, r := range []Rules{
		rules(rule("shell", "rm *", Deny)),
		rules(rule("*", "foo", Deny)),
		rules().With([]Rule{rule("shell", "rm *", Deny)}),
		NewRules(nil, Set{Project: []Rule{rule("shell", "rm *", Deny)}}, nil),
		NewRules(nil, Set{Switches: map[string]Rule{"shell": rule("shell", "*", Deny)}}, nil),
	} {
		if !r.HasDeny("shell") || !r.HasDeny("bash") {
			t.Error("deny not found")
		}
	}
}

// TestRulesConcurrentSetDecide is run under -race: /config's SetSwitch, a
// mode switch and an "always" grant may come while an agent decides.
func TestRulesConcurrentSetDecide(t *testing.T) {
	r := rules()
	cp := r // copies share the maps, so they must share the lock
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			cp.Decide(req("shell", "ls"), req("edit", "a"))
			cp.HasDeny("shell")
			cp.Switch("shell")
		}
	}()
	for i := 0; i < 1000; i++ {
		r.SetSwitch("shell", Allow)
		_ = r.Always([]Request{req("edit", "a")})
		r.Mode().SetManual(i%2 == 0)
		_ = r.With([]Rule{rule("read", "*", Ask)})
	}
	<-done
	// The zero value still works, and without defaults it asks.
	var zero Rules
	check(t, zero, "shell", "ls", Ask)
	zero.SetSwitch("shell", Deny)
	check(t, zero, "shell", "ls", Deny)
	_ = zero.Always([]Request{req("edit", "a")})
	check(t, zero, "edit", "a", Allow)
	check(t, zero.With(nil), "edit", "a", Ask)
}

// A rule for either name of a resource matches it, the last one winning.
func TestAlias(t *testing.T) {
	q := Request{Action: "read", Resources: []string{"/p/s/a"}, Alias: "s/a", DenyOnly: true}
	for _, tc := range []struct {
		rules []Rule
		want  string
	}{
		{[]Rule{{Action: "read", Resource: "/p/s/*", Effect: Deny}}, Deny},
		{[]Rule{{Action: "read", Resource: "*", Effect: Deny}, {Action: "read", Resource: "s/*", Effect: Allow}}, Allow},
		{[]Rule{{Action: "read", Resource: "s/*", Effect: Allow}, {Action: "read", Resource: "/p/*", Effect: Deny}}, Deny},
		{[]Rule{{Action: "read", Resource: "/p/*", Effect: Ask}}, Allow},
	} {
		if got := NewRules(nil, Set{Global: tc.rules}, nil).Decide(q).Effect; got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.rules, got, tc.want)
		}
	}
}

// The alias is a DenyOnly request's; any other is decided on its resources.
func TestAliasDenyOnly(t *testing.T) {
	for _, effect := range []string{Allow, Deny} {
		q := Request{Action: "read", Resources: []string{"/p/s/a"}, Alias: "s/a"}
		r := NewRules(nil, Set{Global: []Rule{
			{Action: "read", Resource: "/p/*", Effect: Ask}, {Action: "read", Resource: "s/*", Effect: effect},
		}}, nil)
		if got := r.Decide(q).Effect; got != Ask {
			t.Errorf("%s for the alias: %s, want ask", effect, got)
		}
	}
}

// M4: a deny that a later universal rule for the action overrides doesn't
// count.
func TestHasDenyOverridden(t *testing.T) {
	for name, r := range map[string]Rules{
		"star deny then bash allow": rules(rule("*", "*", Deny), rule("shell", "*", Allow)),
		"deny then ask":             rules(rule("shell", "rm *", Deny), rule("shell", "*", Ask)),
		"deny then pattern star":    rules(rule("shell", "rm *", Deny), rule("sh*", "*", Allow)),
	} {
		if r.HasDeny("shell") {
			t.Errorf("%s: counted", name)
		}
	}
	for name, r := range map[string]Rules{
		"deny after allow":        rules(rule("shell", "*", Allow), rule("shell", "rm *", Deny)),
		"other action's rule":     rules(rule("shell", "rm *", Deny), rule("edit", "*", Allow)),
		"later pattern only":      rules(rule("*", "*", Deny), rule("shell", "ls *", Allow)),
		"later universal on edit": rules(rule("shell", "rm *", Deny), rule("edit", "*", Allow)),
	} {
		if !r.HasDeny("shell") {
			t.Errorf("%s: missed", name)
		}
	}
}

// HasDeny is true iff some resource can decide deny with the configured
// rules, over random sets of up to four rules whose resources are literals
// or "*". With partial globs it may count a shadowed deny but never misses
// one.
func TestHasDenyProperty(t *testing.T) {
	actions := []string{"shell", "*", "sh*", "edit"}
	effects := []string{Allow, Ask, Deny}
	probes := []string{"", "a", "b", "ab", "aa", "bb", "aab", "abb", "ba", "aba", "bab", "bba"}
	for name, resources := range map[string][]string{
		"literals": {"*", "a", "ab", "b"},
		"globs":    {"*", "a", "a*", "*b", "ab", "b"},
	} {
		var all []Rule
		for _, a := range actions {
			for _, r := range resources {
				for _, e := range effects {
					all = append(all, rule(a, r, e))
				}
			}
		}
		rng := rand.New(rand.NewSource(1))
		for n := 0; n < 20000; n++ {
			var set []Rule
			for i := rng.Intn(5); i > 0; i-- {
				set = append(set, all[rng.Intn(len(all))])
			}
			want := false
			for _, p := range probes {
				if by, ok := last(set, "shell", p); ok && by.Effect == Deny {
					want = true
				}
			}
			got := rules(set...).HasDeny("shell")
			if got != want && (name == "literals" || want) {
				t.Fatalf("%s %v: HasDeny %v, a resource decides deny: %v", name, set, got, want)
			}
		}
	}
}

func TestTodowriteNeverAsks(t *testing.T) {
	check(t, manual(), "todowrite", "*", Allow)
	check(t, rules(), "todowrite", "*", Allow)
	// A deny of either spelling still applies.
	check(t, manual(rule("todo", "*", Deny)), "todowrite", "*", Deny)
}

func TestQuestionNeverAsks(t *testing.T) {
	check(t, manual(), "question", "*", Allow)
	check(t, rules(), "question", "*", Allow)
	check(t, manual(rule("question", "*", Deny)), "question", "*", Deny)
}

func TestSite(t *testing.T) {
	cases := []struct {
		url  string
		want []string
	}{
		{"https://docs.x.test/a/b?q=1", []string{"https://docs.x.test", "https://docs.x.test/*"}},
		{"http://x.test:8080", []string{"http://x.test:8080", "http://x.test:8080/*"}},
		{"HTTPS://X.test?a=1", []string{"HTTPS://X.test", "HTTPS://X.test/*"}},
		{"https://x.test\\evil", []string{"https://x.test", "https://x.test/*"}},
		{"https://ok.test@evil.test/", []string{"https://ok.test@evil.test/"}},
		{"https://*/a", nil},
		{"https://x .test/a", []string{"https://x .test/a"}},
		{"https://x.test/a?b*", []string{"https://x.test", "https://x.test/*"}},
		{"ftp://x.test/a*", nil},
		{"ftp://x.test/a", []string{"ftp://x.test/a"}},
	}
	for _, c := range cases {
		if got := Site(c.url); !slices.Equal(got, c.want) {
			t.Errorf("Site(%q) = %q, want %q", c.url, got, c.want)
		}
	}
}
