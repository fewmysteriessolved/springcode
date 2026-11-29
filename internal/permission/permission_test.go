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
