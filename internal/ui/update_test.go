package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// updateApp has a checker that answers tag, err and records installs.
func updateApp(t *testing.T, tag string, err error) (*app, *[]string) {
	t.Helper()
	var installed []string
	return sized(t, Deps{Spring: spring(), Version: "v0.6.0", Run: noTurn,
		CheckUpdate:   func(context.Context) (string, error) { return tag, err },
		InstallUpdate: func(_ context.Context, tag string) error { installed = append(installed, tag); return nil },
	}, 140, 30), &installed
}

// slashUpdate runs /update up to the check's answer.
func slashUpdate(a *app) {
	a.updateCmd()
	a.Update(a.checkUpdate(false)())
}

func TestUpdateHintAtStart(t *testing.T) {
	a, _ := updateApp(t, "v0.7.0", nil)
	a.Update(a.checkUpdate(true)())
	if !strings.Contains(plain(a.View()), updateHint) || a.updv != nil {
		t.Fatalf("want only the hint:\n%s", plain(a.View()))
	}
	if h := strings.Count(a.View(), "\n") + 1; h != 30 {
		t.Errorf("view is %d rows, want 30", h)
	}
	for _, c := range []struct {
		tag string
		err error
	}{{"", nil}, {"", errors.New("offline")}} {
		a, _ := updateApp(t, c.tag, c.err)
		before := len(a.chat.items)
		a.Update(a.checkUpdate(true)())
		if strings.Contains(plain(a.View()), updateHint) || len(a.chat.items) != before {
			t.Errorf("%v: the check at start must stay silent", c)
		}
	}
}

func TestUpdatePopup(t *testing.T) {
	a, installed := updateApp(t, "v0.7.0", nil)
	slashUpdate(a)
	for _, want := range []string{"v0.6.0 → v0.7.0", "> Update", "Cancel"} {
		if !strings.Contains(plain(a.View()), want) {
			t.Fatalf("pop-up lacks %q:\n%s", want, plain(a.View()))
		}
	}
	a.Update(kp("down"))
	a.Update(kp("enter")) // Cancel
	if a.updv != nil || len(*installed) != 0 || a.updating {
		t.Fatalf("cancel: open %v, installed %v", a.updv != nil, *installed)
	}

	slashUpdate(a)
	_, cmd := a.onKey(kp("enter"))
	a.Update(cmd())
	if len(*installed) != 1 || (*installed)[0] != "v0.7.0" || !strings.Contains(lastNote(a), "restart") {
		t.Fatalf("installed %v, note %q", *installed, lastNote(a))
	}
	if strings.Contains(plain(a.View()), updateHint) {
		t.Error("hint still shown after the update")
	}
	if a.updateCmd() != nil || !strings.Contains(lastNote(a), "restart") {
		t.Error("a second /update must only ask for a restart")
	}
}

func TestUpdateResults(t *testing.T) {
	a, _ := updateApp(t, "", nil)
	slashUpdate(a)
	if !strings.Contains(lastNote(a), "newest version") {
		t.Errorf("note %q", lastNote(a))
	}
	a, _ = updateApp(t, "", errors.New("offline"))
	slashUpdate(a)
	if lastNote(a) != "update check failed: offline" {
		t.Errorf("note %q", lastNote(a))
	}
	// Someone typing meanwhile keeps the keyboard.
	a, _ = updateApp(t, "v0.7.0", nil)
	a.updateCmd()
	typed(a, "hello")
	a.Update(a.checkUpdate(false)())
	if a.updv != nil || a.newVersion == "" {
		t.Error("the pop-up interrupted typing")
	}
	a, _ = updateApp(t, "v0.7.0", nil)
	a.Update(updatedMsg{"v0.7.0", errors.New("disk full")})
	if lastNote(a) != "update failed: disk full" || a.updated != "" {
		t.Errorf("note %q", lastNote(a))
	}
}

func TestUpdateCheckSetting(t *testing.T) {
	path := springFile(t, "")
	checks := 0
	a := sized(t, Deps{Spring: spring(), SpringPath: path,
		CheckUpdate: func(context.Context) (string, error) { checks++; return "", nil }}, 140, 40)
	if a.startUpdateCheck() != nil {
		t.Error("off, but it checks")
	}
	a.openConfig()
	a.toggleUpdateCheck()
	if at(readJSON(t, path), "updateCheck") != true || !strings.Contains(plain(a.View()), "Check for updates") {
		t.Errorf("not saved or shown:\n%s", plain(a.View()))
	}
	if cmd := a.startUpdateCheck(); cmd == nil || cmd() != (updateMsg{auto: true}) || checks != 1 {
		t.Error("on, but it does not check")
	}
}
