package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/project"
)

// maxFrecency caps the entries kept, as opencode does (newest first).
const maxFrecency = 1000

type frecencyEntry struct {
	Path      string `json:"path"`
	Frequency int    `json:"frequency"`
	LastOpen  int64  `json:"lastOpen"` // unix milliseconds
}

// frecency ranks files for the @ picker like opencode: frequency divided by
// one plus the days since the file was last used. Files are keyed by absolute
// path, one list per user, kept next to the prompt history.
type frecency struct {
	path string
	data map[string]frecencyEntry
}

// loadFrecency reads the list beside configPath; a missing or corrupt file is
// an empty list.
func loadFrecency(configPath string) *frecency {
	f := &frecency{data: map[string]frecencyEntry{}}
	if configPath == "" {
		return f
	}
	f.path = filepath.Join(filepath.Dir(configPath), "frecency.json")
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return f
	}
	var entries []frecencyEntry
	if json.Unmarshal(raw, &entries) != nil {
		return f
	}
	for _, e := range entries {
		if e.Path != "" && e.Frequency > 0 {
			f.data[e.Path] = e
		}
	}
	return f
}

func (f *frecency) score(abs string, now time.Time) float64 {
	e, ok := f.data[abs]
	if !ok {
		return 0
	}
	days := float64(now.UnixMilli()-e.LastOpen) / 86400000
	return float64(e.Frequency) / (1 + max(days, 0))
}

// use records one use of the file at abs and saves; the save error is returned.
func (f *frecency) use(abs string, now time.Time) error {
	e := f.data[abs]
	f.data[abs] = frecencyEntry{abs, e.Frequency + 1, now.UnixMilli()}
	if len(f.data) > maxFrecency {
		list := f.list()
		for _, old := range list[maxFrecency:] {
			delete(f.data, old.Path)
		}
	}
	return f.save()
}

// list is the entries, most recently used first.
func (f *frecency) list() []frecencyEntry {
	out := make([]frecencyEntry, 0, len(f.data))
	for _, e := range f.data {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastOpen != out[j].LastOpen {
			return out[i].LastOpen > out[j].LastOpen
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func (f *frecency) save() error {
	if f.path == "" {
		return nil
	}
	h := promptHistory{path: f.path}
	return h.writeJSON(f.list())
}

// rank moves files with a score to the front by score, descending; the rest
// keep their order.
func (f *frecency) rank(dir string, names []string, now time.Time) []string {
	if f == nil || len(f.data) == 0 {
		return names
	}
	scores := make(map[string]float64, len(names))
	for _, n := range names {
		scores[n] = f.score(filepath.Join(dir, n), now)
	}
	out := append([]string(nil), names...)
	sort.SliceStable(out, func(i, j int) bool { return scores[out[i]] > scores[out[j]] })
	return out
}

// useMentions records the files an @-mention in text names, if they exist.
func (a *app) useMentions(text string) {
	ag := a.deps.Agent
	if ag == nil || ag.Dir == "" || a.frec == nil || a.agentMention(text) {
		return
	}
	for _, m := range project.FileMentions(text) {
		a.useFile(m.Path)
	}
}

// useFile records one use of the file name (relative to the project folder).
func (a *app) useFile(name string) {
	ag := a.deps.Agent
	if ag == nil || ag.Dir == "" || a.frec == nil || name == "" {
		return
	}
	abs := name
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(ag.Dir, name)
	}
	if st, err := os.Lstat(abs); err != nil || st.IsDir() {
		return
	}
	if err := a.frec.use(filepath.Clean(abs), a.now()); err != nil {
		a.note("saving file history: " + err.Error())
	}
}
