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
		{name: "project wins", global: `{"approval": "manual"}`, project: `{"approval": "auto"}`, want: "auto"},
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
