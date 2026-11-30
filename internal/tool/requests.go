package tool

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/shellscan"
)

// OpaqueError is a shell command that can't be analysed. Requests are what it
// asks when no deny rule needs it analysed; Error tells the model it is
// refused when one does.
type OpaqueError struct {
	Reason   string
	Requests []permission.Request
}

func (e *OpaqueError) Error() string {
	return fmt.Sprintf("This command can't be checked against your shell deny rules (%s). Rewrite it without eval or other dynamic execution.", e.Reason)
}

// resolve makes p absolute against the working directory ("" means the
// directory itself).
func resolve(c Context, p string) string { return resolveFrom(c.Dir, p) }

func resolveFrom(dir, p string) string {
	p, _ = expandHome(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// expandHome expands ~ and ~/…. It reports false for ~name, which only a shell
// knows, and returns it as it is.
func expandHome(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "~")
	if !ok {
		return p, true
	}
	home, err := os.UserHomeDir()
	if err != nil || rest != "" && rest[0] != '/' {
		return p, false
	}
	return home + rest, true
}

// outside is the folder of p, relative to dir, as external_directory rules
// name it. It is "" inside the project.
func outside(c Context, dir, p string) string {
	if _, ok := expandHome(p); !ok {
		return p
	}
	abs := resolveFrom(dir, p)
	if st, err := os.Stat(abs); err == nil && st.IsDir() {
		return outsideDir(c, abs, abs)
	}
	return outsideDir(c, abs, filepath.Dir(abs))
}

func outsideDir(c Context, abs, folder string) string {
	if c.Project.Inside(abs) {
		return ""
	}
	return filepath.ToSlash(filepath.Join(folder, "*"))
}

// external is the request for folders outside the project, followed by reqs.
func external(folders []string, reqs ...permission.Request) []permission.Request {
	if folders = unique(folders); len(folders) == 0 {
		return reqs
	}
	return append([]permission.Request{{Action: "external_directory", Resources: folders}}, reqs...)
}

// unique drops empty and repeated texts. It is never nil.
func unique(texts []string) []string {
	out := []string{}
	for _, t := range texts {
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// pathRequests asks for the folder of p when it is outside, then for each
// action on p.
func pathRequests(c Context, p, action string, readDeny bool) []permission.Request {
	res := []string{c.Project.Resource(resolve(c, p))}
	reqs := []permission.Request{{Action: action, Resources: res}}
	if readDeny {
		reqs = append(reqs, permission.Request{Action: "read", Resources: res, DenyOnly: true})
	}
	return external([]string{outside(c, c.Dir, p)}, reqs...)
}

// shellRequests asks for the folders outside the project a command names, for
// its commands, and for their other spellings.
func shellRequests(c Context, command, workdir string) ([]permission.Request, error) {
	dir := resolve(c, workdir)
	at := workdir // ~name
	if _, ok := expandHome(workdir); ok {
		at = outsideDir(c, dir, dir)
	}
	scan := shellscan.Scan(command)
	if scan.Opaque != "" {
		reqs := []permission.Request{{Action: "external_directory", Resources: []string{"*"}, NoAlways: true}}
		if at != "" {
			// "*" doesn't meet a deny on this folder.
			reqs = append(reqs, permission.Request{Action: "external_directory", Resources: []string{at}, NoAlways: true})
		}
		reqs = append(reqs, permission.Request{Action: "shell", Resources: []string{command}, NoAlways: true})
		return nil, &OpaqueError{Reason: scan.Opaque, Requests: reqs}
	}
	folders := []string{at}
	for _, p := range scan.Paths {
		folders = append(folders, outside(c, dir, p))
	}
	// Save is never nil: "always" for a command without a prefix must not
	// become a grant for every command.
	shell := permission.Request{Action: "shell"}
	inner := permission.Request{Action: "shell", Inner: true}
	for _, cmd := range scan.Commands {
		shell.Resources = append(shell.Resources, cmd.Text)
		shell.Save = append(shell.Save, cmd.Save)
		inner.Resources = append(inner.Resources, cmd.Inner...)
	}
	if len(shell.Resources) == 0 {
		shell.Resources = []string{command}
	}
	shell.Save = unique(shell.Save)
	reqs := external(folders, shell)
	if len(inner.Resources) > 0 {
		reqs = append(reqs, inner)
	}
	return reqs, nil
}
