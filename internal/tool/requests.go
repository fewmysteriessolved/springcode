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

// ExternalMessage is what the model is told when only external_directory
// deny rules ask for the command to be analysed.
func (e *OpaqueError) ExternalMessage() string {
	return fmt.Sprintf("This command can't be checked against your external_directory deny rules (%s). Rewrite it without eval or other dynamic execution.", e.Reason)
}

// place is where a path argument points. What opens a path and what asks for
// it both use locate, so it has one meaning.
type place struct {
	abs     string
	written string // the path as given when it is ~name, which only a shell knows
}

// locate resolves p against dir ("" means dir itself). ~ and ~/… are the home
// folder; ~name is an ordinary file name here.
func locate(dir, p string) place {
	pl := place{}
	if rest, ok := strings.CutPrefix(p, "~"); ok {
		home, err := os.UserHomeDir()
		if err == nil && (rest == "" || rest[0] == '/') {
			p = home + rest
		} else {
			pl.written = p
		}
	}
	if pl.abs = filepath.Clean(p); !filepath.IsAbs(p) {
		pl.abs = filepath.Join(dir, p)
	}
	return pl
}

// resolve makes p absolute against the working directory.
func resolve(c Context, p string) string { return locate(c.Dir, p).abs }

// folders are the names external_directory rules have for pl's folder when it
// is outside the project. ~name always counts as outside, as it is written.
func (pl place) folders(c Context, isDir bool) []string {
	var out []string
	if pl.written != "" {
		out = append(out, pl.written)
	}
	if c.Project.Inside(pl.abs) {
		return out
	}
	folder := pl.abs
	if !isDir {
		folder = filepath.Dir(folder)
	}
	return append(out, filepath.ToSlash(filepath.Join(folder, "*")))
}

func isDir(abs string) bool {
	st, err := os.Stat(abs)
	return err == nil && st.IsDir()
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

// pathRequests is reqs after the request for the folder of pl, if outside.
func pathRequests(c Context, pl place, reqs ...permission.Request) []permission.Request {
	return external(pl.folders(c, isDir(pl.abs)), reqs...)
}

// fileRequests asks for an action on a file. Inside the project rules know it
// by a relative name; a deny of its absolute name counts as well.
func fileRequests(c Context, pl place, action string, denyOnly bool) []permission.Request {
	rel, abs := c.Project.Resource(pl.abs), filepath.ToSlash(pl.abs)
	reqs := []permission.Request{{Action: action, Resources: []string{rel}, DenyOnly: denyOnly}}
	if rel != abs {
		reqs = append(reqs, permission.Request{Action: action, Resources: []string{abs}, Alias: rel, DenyOnly: true})
	}
	return reqs
}

// editRequests asks for the change of a file, which needs it readable.
func editRequests(c Context, p string) []permission.Request {
	pl := locate(c.Dir, p)
	return pathRequests(c, pl, append(fileRequests(c, pl, "edit", false), fileRequests(c, pl, "read", true)...)...)
}

// shellRequests asks for the folders outside the project a command names, for
// its commands, and for their other spellings.
func shellRequests(c Context, command, workdir string) ([]permission.Request, error) {
	dir := locate(c.Dir, workdir)
	folders := dir.folders(c, true)
	scan := shellscan.Scan(command)
	if scan.Opaque != "" {
		reqs := []permission.Request{{Action: "external_directory", Resources: []string{"*"}, NoAlways: true}}
		if len(folders) > 0 {
			// "*" doesn't meet a deny on the folder it starts in.
			reqs = append(reqs, permission.Request{Action: "external_directory", Resources: folders, NoAlways: true})
		}
		reqs = append(reqs, permission.Request{Action: "shell", Resources: []string{command}, NoAlways: true})
		return nil, &OpaqueError{Reason: scan.Opaque, Requests: reqs}
	}
	for _, p := range scan.Paths {
		pl := locate(dir.abs, p)
		if pl.written != "" {
			folders = append(folders, pl.written) // the shell expands it
			continue
		}
		folders = append(folders, pl.folders(c, isDir(pl.abs))...)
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
	// A saved prefix says nothing of what a variable makes a command do, nor of
	// a file that is written.
	shell.NoAlways = scan.Assigns || scan.Writes
	inner.NoAlways = shell.NoAlways
	reqs := external(folders, shell)
	if len(inner.Resources) > 0 {
		reqs = append(reqs, inner)
	}
	return reqs, nil
}
