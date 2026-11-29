package permission

import "testing"

func TestPermissionDefaults(t *testing.T) {
	r := NewRules(nil)
	want := map[string]string{"read": "allow", "glob": "allow", "grep": "allow", "list": "allow", "write": "ask", "edit": "ask", "shell": "ask", "other": "ask"}
	for a, w := range want {
		if got := r.Decide(a, "x"); got != w {
			t.Errorf("%s: got %s want %s", a, got, w)
		}
	}
}

func TestPermissionOverride(t *testing.T) {
	r := NewRules(map[string]string{"bash": "allow", "edit": "deny", "write": "bogus"})
	if r.Decide("shell", "ls") != "allow" {
		t.Error("bash should alias shell")
	}
	if r.Decide("edit", "a") != "deny" {
		t.Error("edit deny")
	}
	if r.Decide("write", "a") != "deny" {
		t.Error("invalid write value falls back to the edit rule")
	}
}

func TestEditGovernsWrite(t *testing.T) {
	for _, v := range []string{"allow", "deny"} {
		r := NewRules(map[string]string{"edit": v})
		if r.Decide("write", "a") != v || r.Decide("edit", "a") != v {
			t.Errorf("edit=%s should govern write too", v)
		}
	}
	r := NewRules(map[string]string{"edit": "deny", "write": "allow"})
	if r.Decide("write", "a") != "allow" || r.Decide("edit", "a") != "deny" {
		t.Error("explicit write key must win")
	}
	r = NewRules(nil)
	r.Allow("write")
	if r.Decide("edit", "a") != "allow" {
		t.Error("always on write should cover edit")
	}
}

func TestRulesAllow(t *testing.T) {
	r := NewRules(nil)
	if r.Decide("shell", "ls") != "ask" {
		t.Fatal("shell should ask by default")
	}
	r.Allow("shell")
	if r.Decide("shell", "ls") != "allow" {
		t.Error("shell should be allowed after Allow")
	}
	if r.Decide("write", "x") != "ask" {
		t.Error("other actions unchanged")
	}
	var zero Rules
	zero.Allow("edit")
	if zero.Decide("edit", "x") != "allow" {
		t.Error("Allow on zero Rules")
	}
}

func TestRulesWith(t *testing.T) {
	base := NewRules(map[string]string{"read": "ask"})
	r := base.With(map[string]string{"bash": "allow", "edit": "deny", "bogus": "maybe"})
	if r.Decide("shell", "") != "allow" || r.Decide("edit", "") != "deny" || r.Decide("write", "") != "deny" || r.Decide("read", "") != "ask" {
		t.Error("overlay not applied over the base rules")
	}
	if base.Decide("shell", "") != "ask" || base.Decide("edit", "") != "ask" {
		t.Error("overlay changed the base rules")
	}
	r.Allow("glob")
	base.Allow("shell")
	if r.Decide("shell", "") != "allow" || base.Decide("edit", "") != "ask" {
		t.Error("copies share their map")
	}
	if NewRules(nil).Decide("subagent", "muse") != "allow" {
		t.Error("launching a sub-agent should not ask by default")
	}
}

func TestWithDropsGrants(t *testing.T) {
	base := NewRules(map[string]string{"read": "deny"})
	base.Allow("shell")
	base.Allow("edit")
	child := base.With(nil)
	if child.Decide("shell", "") != "ask" || child.Decide("write", "") != "ask" || child.Decide("read", "") != "deny" {
		t.Error("child should get configured rules only, without grants")
	}
	if base.Decide("shell", "") != "allow" || base.Decide("write", "") != "allow" {
		t.Error("grants lost on the base")
	}
	base.Set("shell", "deny")
	if base.Decide("shell", "") != "deny" {
		t.Error("Set should replace an always grant")
	}
}

func TestSkillAllowedByDefault(t *testing.T) {
	if got := NewRules(nil).Decide("skill", "x"); got != Allow {
		t.Errorf("skill: got %s want allow", got)
	}
}

// TestRulesConcurrentSetDecide is run under -race: /config's Set and an
// "always" grant may change rules while an agent goroutine decides.
func TestRulesConcurrentSetDecide(t *testing.T) {
	r := NewRules(nil)
	cp := r // copies share the maps, so they must share the lock
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			cp.Decide("shell", "ls")
			cp.Decide("edit", "a")
		}
	}()
	for i := 0; i < 1000; i++ {
		r.Set("shell", Allow)
		r.Allow("edit")
		_ = r.With(map[string]string{"read": Ask})
	}
	<-done
	var zero Rules
	zero.Set("shell", Deny) // the zero value still works
	if zero.Decide("shell", "") != Deny {
		t.Error("zero Rules lost a Set")
	}
}
