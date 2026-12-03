// Package panel holds the sidebar/status-bar extension point: the State the
// UI hands to renderers, the Section and Item interfaces, and their
// registries. It is a leaf package so internal/ui and internal/ui/sections
// can both import it without a cycle.
package panel

import (
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
)

// Speed is the model's generation speed: Live while a request streams (the
// last request's value when idle), Last for the finished request.
type Speed struct {
	Live      int // tok/s shown in the status bar; 0 means nothing yet
	Has       bool
	Think     time.Duration // thinking time of the last request
	TokPerSec float64       // 0 when too short to measure
	Estimated bool
}

// MCPServer is one configured MCP server's state for the sidebar and status
// bar. The UI copies it from mcp.Status; panel stays a leaf package.
type MCPServer struct {
	Name   string
	Kind   string // "stdio" or "remote"
	State  string // "starting", "running", "failed" or "off"
	Reason string // why it failed
	Tools  int
}

// SubAgent is one sub-agent of this session for the sidebar and status bar.
type SubAgent struct {
	Name   string
	Model  string // provider/model it runs on
	State  string // queued, waiting for model, running, done, failed: …, cancelled
	Tokens int
}

// Todo is one entry of the session's todo list; Status is pending,
// in_progress, completed or cancelled.
type Todo struct {
	Content string
	Status  string
}

// State is a snapshot of everything a section or status item may render.
type State struct {
	ProviderName, ModelName string
	Window                  int // context window in tokens; 0 when unknown
	Breakdown               tokens.Breakdown
	Files                   []snapshot.FileStat
	FilesErr                error
	FilesPending            bool // the snapshot baseline is still being taken
	Mode                    string
	Manual                  bool // manual approval mode; else auto
	Busy                    bool
	SessionTitle            string // empty until the first message
	Dir                     string // working directory
	Speed                   Speed
	MCPs                    []MCPServer
	Agents                  []SubAgent // in launch order
	Todos                   []Todo     // the session's todo list; empty when there is none
	OtherRequests           int        // tokens of the summary requests of this session's visible compactions
}

// Section is one block of the sidebar. View returns the body only; the
// sidebar draws the title (none when Title is empty). width is the usable column width.
type Section interface {
	ID() string
	Title() string
	View(s State, width int) string
}

// Item is one segment of the status bar.
type Item interface {
	ID() string
	View(s State) string
}

var (
	mu       sync.RWMutex
	sections = map[string]Section{}
	items    = map[string]Item{}
)

// RegisterSection adds a sidebar section. Registering an ID twice replaces
// the earlier section.
//
// Recipe for a new sidebar section, in one file in internal/ui/sections:
//
//	type clock struct{}
//
//	func (clock) ID() string    { return "clock" }
//	func (clock) Title() string { return "Clock" }
//	func (clock) View(s panel.State, width int) string {
//		return time.Now().Format("15:04")
//	}
//
//	func init() { panel.RegisterSection(clock{}) }
//
// Then list its ID in the sidebar.sections setting of springcode.jsonc
// (for example ["logo", "session", "model", "clock", "context", "files"]).
func RegisterSection(s Section) {
	mu.Lock()
	defer mu.Unlock()
	sections[s.ID()] = s
}

// Sections returns the registered sections for the given IDs, in that order.
// Unknown IDs are skipped.
func Sections(order []string) []Section {
	mu.RLock()
	defer mu.RUnlock()
	var out []Section
	for _, id := range order {
		if s, ok := sections[id]; ok {
			out = append(out, s)
		}
	}
	return out
}

// RegisterItem adds a status bar item. Registering an ID twice replaces it.
func RegisterItem(i Item) {
	mu.Lock()
	defer mu.Unlock()
	items[i.ID()] = i
}

// Items returns the registered items for the given IDs, in that order.
// Unknown IDs are skipped.
func Items(order []string) []Item {
	mu.RLock()
	defer mu.RUnlock()
	var out []Item
	for _, id := range order {
		if i, ok := items[id]; ok {
			out = append(out, i)
		}
	}
	return out
}
