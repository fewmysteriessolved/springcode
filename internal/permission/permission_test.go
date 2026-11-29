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
	if r.Decide("write", "a") != "ask" {
		t.Error("invalid value falls back to default")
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
