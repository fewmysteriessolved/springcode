package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestApprovalKey(t *testing.T) {
	for _, tc := range []struct{ name, oc, global, project, want string }{
		{name: "default", want: "auto"},
		{name: "global", global: `{"approval": "manual"}`, want: "manual"},
		{name: "project can't loosen", global: `{"approval": "manual"}`, project: `{"approval": "auto"}`, want: "manual"},
		{name: "project auto, global auto", global: `{"approval": "auto"}`, project: `{"approval": "auto"}`, want: "auto"},
		{name: "project only", project: `{ /* careful */ "approval": "manual"}`, want: "manual"},
		{name: "not from opencode", oc: `{"approval": "manual"}`, want: "auto"},
		{name: "not checked in opencode", oc: `{"approval": 1}`, global: `{"approval": "manual"}`, want: "manual"},
	} {
		for _, src := range []string{SourceBoth, SourceOpencode, SourceSpringcode} {
			o, _ := srcEnv(t, tc.oc, tc.global)
			o.Source = src
			if tc.project != "" {
				writeFile(t, filepath.Join(o.ProjectDir, "springcode.jsonc"), tc.project)
			}
			_, sp, err := LoadAll(o)
			if err != nil || sp.Approval != tc.want {
				t.Errorf("%s, %s: %q, %v; want %q", tc.name, src, sp.Approval, err, tc.want)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, `{"approval": "manual"}`)
	if sp, err := LoadSpring(path); err != nil || sp.Approval != "manual" {
		t.Errorf("LoadSpring: %q, %v", sp.Approval, err)
	}
}

func TestBadApprovalFatal(t *testing.T) {
	for _, val := range []string{`"ask"`, `"Manual"`, `""`, `true`, `null`, `["auto"]`, `{"mode": "auto"}`,
		`"nope", "approval": "auto"`} {
		for _, src := range []string{SourceBoth, SourceOpencode, SourceSpringcode} {
			for _, project := range []bool{false, true} {
				o, _ := srcEnv(t, ocFile, "")
				o.Source = src
				path := o.SpringGlobal
				if project {
					path = filepath.Join(o.ProjectDir, "springcode.json")
				}
				writeFile(t, path, "{\n  \"approval\": "+val+"\n}")
				_, _, err := LoadAll(o)
				if err == nil || !strings.HasPrefix(err.Error(), path+":2: approval") {
					t.Errorf("%s in %s, %s: %v", val, filepath.Base(path), src, err)
				}
			}
		}
	}
}

// I6: a project file may only tighten approval, with a note when it tried.
func TestProjectApprovalOnlyTightens(t *testing.T) {
	o, _ := srcEnv(t, "", `{"approval": "manual"}`)
	proj := filepath.Join(o.ProjectDir, "springcode.jsonc")
	writeFile(t, proj, `{"approval": "auto"}`)
	cfg, sp, err := LoadAll(o)
	if err != nil || sp.Approval != "manual" {
		t.Fatalf("%q %v", sp.Approval, err)
	}
	want := proj + `: approval "auto" ignored; a project file can only set "manual"`
	found := false
	for _, n := range cfg.Notes {
		found = found || n == want
	}
	if !found {
		t.Errorf("notes %q\nwant %q", cfg.Notes, want)
	}
	// Auto in the global file and manual in the project: manual, no note.
	o, _ = srcEnv(t, "", `{"approval": "auto"}`)
	writeFile(t, filepath.Join(o.ProjectDir, "springcode.jsonc"), `{"approval": "manual"}`)
	cfg, sp, err = LoadAll(o)
	if err != nil || sp.Approval != "manual" || len(cfg.Notes) != 0 {
		t.Errorf("%q %v %q", sp.Approval, err, cfg.Notes)
	}
}
