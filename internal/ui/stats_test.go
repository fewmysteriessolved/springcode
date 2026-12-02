package ui

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// The golden screens are in testdata. After a change on purpose, rewrite
// them with: go test ./internal/ui -run TestStatsScreen -update
var update = flag.Bool("update", false, "rewrite the golden files")

var statsNow = time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)

func statsEntries() []usage.Entry {
	var es []usage.Entry
	add := func(daysAgo int, model, sess string, in, cached, out int, est bool) {
		es = append(es, usage.Entry{
			Time: statsNow.AddDate(0, 0, -daysAgo).Add(-time.Hour), Model: model, Session: sess, Kind: "main",
			Input: in, Cached: cached, Output: out, Estimated: est,
		})
	}
	for d := 0; d < 200; d += 3 {
		add(d, "lmonster/qwen3.8-27b", fmt.Sprint("s", d/4), 15000+d*40, 0, 2000+d*5, false)
	}
	for d := 1; d < 120; d += 5 {
		add(d, "openrouter/qwen3-coder", fmt.Sprint("o", d/6), 9000, 6000, 1200, false)
	}
	add(400, "lmonster/qwen3.8-27b", "old", 7000, 0, 700, false) // last year
	for d := 0; d < 9; d++ {
		add(d, "lmonster/muse-glimmer", "m1", 1500, 0, 400, false)
	}
	return es
}

func writeUsage(t *testing.T, es []usage.Entry) *usage.Log {
	t.Helper()
	ul := usage.Open(t.TempDir())
	for _, e := range es {
		if err := ul.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	return ul
}

func statsConfig() *config.Config {
	cfg := testConfig()
	p := cfg.Providers["lmonster"]
	p.Models["qwen3.8-27b"] = config.Model{Name: "q", ModelID: "q", Cost: &config.Cost{Input: 1, Output: 3}}
	p.Models["muse-glimmer"] = config.Model{Name: "muse-glimmer", ModelID: "m", Cost: &config.Cost{Input: 0.1, Output: 0.2, CacheRead: 0.01, HasCacheRead: true}}
	cfg.Providers["lmonster"] = p
	cfg.Providers["openrouter"] = config.Provider{ID: "openrouter", Models: map[string]config.Model{"qwen3-coder": {Name: "c", ModelID: "c", Cost: &config.Cost{Input: 2, Output: 4, CacheRead: 0.5, HasCacheRead: true}}}}
	return cfg
}

// statsApp opens the screen on a log with es, at w x h, with the clock fixed.
func statsApp(t *testing.T, es []usage.Entry, cfg *config.Config, w, h int) *app {
	t.Helper()
	m := New(Deps{Config: cfg, Usage: writeUsage(t, es)})
	m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	a := m.(*app)
	a.now = func() time.Time { return statsNow }
	a.finishStats(a.openStats())
	return a
}

// finishStats runs the read command and hands its result to the app.
func (a *app) finishStats(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	a.Update(cmd())
}

func pressKey(a *app, k tea.KeyType) tea.Cmd {
	_, cmd := a.Update(tea.KeyMsg{Type: k})
	return cmd
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (rewrite with -update)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs (rewrite with -update if on purpose)\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestStatsScreen(t *testing.T) {
	for _, sz := range [][2]int{{120, 40}, {80, 24}, {50, 20}} {
		a := statsApp(t, statsEntries(), statsConfig(), sz[0], sz[1])
		v := plain(a.View())
		lines := strings.Split(v, "\n")
		if len(lines) != sz[1] {
			t.Errorf("%dx%d: %d lines", sz[0], sz[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > sz[0] {
				t.Errorf("%dx%d: line of %d columns: %q", sz[0], sz[1], w, l)
			}
			// Check rendered width above; omit invisible right padding from fixtures.
			lines[i] = strings.TrimRight(l, " ")
		}
		golden(t, fmt.Sprintf("stats_%dx%d.txt", sz[0], sz[1]), strings.Join(lines, "\n")+"\n")
	}
}

func TestStatsPeriods(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 120, 40)
	if a.stv.period != usage.Year || !strings.Contains(plain(a.View()), "‹ this year ›") {
		t.Fatalf("opens at %d:\n%s", a.stv.period, plain(a.View()))
	}
	total := func() int { return a.stv.st.Total }
	year := total()
	a.finishStats(pressKey(a, tea.KeyRight))
	if a.stv.period != usage.All || !strings.Contains(plain(a.View()), "‹ all time ›") {
		t.Errorf("right: %d", a.stv.period)
	}
	a.finishStats(pressKey(a, tea.KeyRight)) // the end: stays
	if a.stv.period != usage.All {
		t.Errorf("right at the end moved to %d", a.stv.period)
	}
	if total() <= year {
		t.Errorf("all %d not above year %d", total(), year)
	}
	want := []struct {
		p     usage.Period
		label string
	}{{usage.Year, "this year"}, {usage.Month, "30 days"}, {usage.Week, "7 days"}, {usage.Today, "today"}, {usage.Today, "today"}}
	prev := total()
	for _, w := range want {
		a.finishStats(pressKey(a, tea.KeyLeft))
		if a.stv.period != w.p || !strings.Contains(plain(a.View()), "‹ "+w.label+" ›") {
			t.Fatalf("left: %d, want %d (%s)", a.stv.period, w.p, w.label)
		}
		if total() > prev {
			t.Errorf("%s total %d above the wider period's %d", w.label, total(), prev)
		}
		prev = total()
	}
}

func TestStatsStaleResultIgnored(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 100, 30)
	cmd := pressKey(a, tea.KeyLeft) // month, read in flight
	old := cmd
	cmd = pressKey(a, tea.KeyLeft) // week, newer
	a.finishStats(cmd)
	a.finishStats(old) // the month's result arrives late
	if a.stv.period != usage.Week || !strings.Contains(plain(a.View()), "‹ 7 days ›") {
		t.Errorf("stale result shown:\n%s", plain(a.View()))
	}
	if want := usage.Summarize(nil, usage.Week, statsNow).From; !a.stv.st.From.Equal(want) {
		t.Errorf("the numbers are for %v, want the week from %v", a.stv.st.From, want)
	}
	// A result after the screen closed is dropped without a screen.
	late := pressKey(a, tea.KeyRight)
	pressKey(a, tea.KeyEsc)
	a.finishStats(late)
	if a.stv != nil {
		t.Error("a late result reopened the screen")
	}
}

func TestStatsEmpty(t *testing.T) {
	for _, ul := range []*usage.Log{nil, usage.Open(t.TempDir())} {
		m := New(Deps{Usage: ul})
		m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		a := m.(*app)
		cmd := a.openStats()
		if v := plain(a.View()); !strings.Contains(v, "reading usage…") {
			t.Errorf("while reading:\n%s", v)
		}
		a.finishStats(cmd)
		v := plain(a.View())
		if !strings.Contains(v, "no usage recorded yet (counting started with this version)") || strings.Contains(v, "TOKENS") {
			t.Errorf("empty:\n%s", v)
		}
	}
	// Usage exists, but not in the period: the screen says so and keeps its shape.
	es := []usage.Entry{{Time: statsNow.AddDate(0, 0, -40), Model: "a/b", Kind: "main", Input: 5, Output: 5}}
	a := statsApp(t, es, nil, 100, 30)
	a.finishStats(pressKey(a, tea.KeyLeft))
	if v := plain(a.View()); !strings.Contains(v, "no usage in this period") || strings.Contains(v, "no usage recorded yet") {
		t.Errorf("empty period:\n%s", v)
	}
}

func TestStatsReadError(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "usage.jsonl"), 0o700); err != nil { // a folder where the file should be
		t.Fatal(err)
	}
	m := New(Deps{Usage: usage.Open(dir)})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	a := m.(*app)
	a.finishStats(a.openStats())
	if v := plain(a.View()); !strings.Contains(v, "could not read usage") {
		t.Errorf("error:\n%s", v)
	}
}

func TestStatsEstimatedMark(t *testing.T) {
	es := statsEntries()
	a := statsApp(t, es, nil, 120, 40)
	if v := plain(a.View()); strings.Contains(v, "~") {
		t.Errorf("a mark without estimates:\n%s", v)
	}
	es = append(es, usage.Entry{Time: statsNow.Add(-time.Hour), Model: "lmonster/muse-glimmer", Session: "m1", Kind: "main", Input: 100, Output: 10, Estimated: true})
	a = statsApp(t, es, nil, 120, 40)
	v := plain(a.View())
	if !strings.Contains(v, "~") {
		t.Fatalf("no mark:\n%s", v)
	}
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "qwen3") && strings.Contains(l, "~") {
			t.Errorf("mark on a model with exact counts: %q", l)
		}
		if strings.Contains(l, "muse-glimmer") && !strings.Contains(l, "~") {
			t.Errorf("no mark on the estimated model: %q", l)
		}
	}
	// The small screen marks the big total too.
	a = statsApp(t, es, nil, 80, 24)
	if v := plain(a.View()); !strings.Contains(v, "~") || !strings.Contains(v, "TOKENS") {
		t.Errorf("80x24:\n%s", v)
	}
}

func TestStatsInMenu(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if v := plain(m.View()); !strings.Contains(v, "stats") || !strings.Contains(v, "usage statistics") {
		t.Fatalf("menu:\n%s", v)
	}
	m = typeText(m, "stats")
	m, cmd := sendKey(m, tea.KeyEnter)
	a := m.(*app)
	if a.menu != nil || a.stv == nil || cmd == nil {
		t.Fatalf("menu %v screen %v cmd %v", a.menu != nil, a.stv != nil, cmd != nil)
	}
	// Both the name and the alias open it from the input.
	for _, name := range []string{"/stats", "/usage"} {
		m, _ = newDialogApp(t, nil)
		m = typeText(m, name)
		m, _ = sendKey(m, tea.KeyEnter)
		m, _ = sendKey(m, tea.KeyEnter)
		if m.(*app).stv == nil {
			t.Errorf("%s did not open the screen", name)
		}
	}
	if len(matchCommands("usage")) != 1 || matchCommands("usage")[0].Desc != "usage statistics" {
		t.Error("alias or description")
	}
}

func TestStatsDoesNotBlock(t *testing.T) {
	// Opening and every key return at once with the read still to run, and
	// a turn that is running goes on.
	ch := make(chan agent.Event)
	a := statsApp(t, statsEntries(), nil, 100, 30)
	a.running, a.events = true, ch
	cmd := a.openStats()
	if cmd == nil || !a.stv.loading {
		t.Fatal("no read command")
	}
	for _, k := range []tea.KeyType{tea.KeyLeft, tea.KeyRight, tea.KeyDown, tea.KeyUp} { // (the screen is still open here)
		if pressKey(a, k) == nil && (k == tea.KeyLeft || k == tea.KeyRight) {
			t.Errorf("%v: no read command", k)
		}
	}
	if !a.running {
		t.Error("the turn stopped")
	}

	if v := plain(a.View()); !strings.Contains(v, "reading usage…") {
		t.Errorf("view:\n%s", v)
	}
	a.Update(agentMsg{ev: agent.TextEvent{Text: "hi"}}) // events still arrive
	cancelled := false
	a.cancel = func() { cancelled = true }
	pressKey(a, tea.KeyEsc)
	if a.stv != nil || !a.running || cancelled || a.cancelled {
		t.Errorf("esc: screen %v running %v cancelled %v", a.stv != nil, a.running, cancelled)
	}
}

func TestStatsKeys(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 100, 14)
	manual := a.manual()
	pressKey(a, tea.KeyShiftTab)
	if a.manual() != manual || a.stv == nil {
		t.Error("shift+tab acted while the screen is open")
	}
	max := a.statsMaxScroll()
	if max == 0 {
		t.Fatal("nothing to scroll at 14 rows")
	}
	for i := 0; i < max+5; i++ {
		pressKey(a, tea.KeyDown)
	}
	if a.stv.scroll != max {
		t.Errorf("scroll %d past %d", a.stv.scroll, max)
	}
	last := plain(a.View())
	if !strings.Contains(last, "lmonster/muse-glimmer") {
		t.Errorf("end of the table not reachable:\n%s", last)
	}
	for i := 0; i < max+5; i++ {
		pressKey(a, tea.KeyUp)
	}
	if a.stv.scroll != 0 {
		t.Errorf("scroll %d", a.stv.scroll)
	}
	// r reads again: a new entry shows.
	before := a.stv.st.Total
	ul := a.deps.Usage
	if err := ul.Append(usage.Entry{Time: statsNow.Add(-time.Minute), Model: "x/y", Kind: "main", Input: 1000, Output: 1}); err != nil {
		t.Fatal(err)
	}
	a.finishStats(a.stepKey("r"))
	if a.stv.st.Total != before+1001 {
		t.Errorf("r: total %d, want %d", a.stv.st.Total, before+1001)
	}
	for _, k := range []string{"q"} {
		a.stepKey(k)
		if a.stv != nil {
			t.Errorf("%s did not close the screen", k)
		}
	}
	a = statsApp(t, nil, nil, 100, 30)
	pressKey(a, tea.KeyEsc)
	if a.stv != nil || a.dialogView() != "" {
		t.Error("esc did not return to the chat")
	}
	a = statsApp(t, nil, nil, 100, 30)
	pressKey(a, tea.KeyCtrlC)
	if a.stv != nil || a.exitArmed {
		t.Error("ctrl+c")
	}
}

func (a *app) stepKey(s string) tea.Cmd {
	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	return cmd
}

func TestStatsPermissionClosesIt(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 100, 30)
	a.running = true
	a.openPermission(agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)})
	if a.stv != nil || a.perm == nil {
		t.Fatalf("screen %v perm %v", a.stv != nil, a.perm != nil)
	}
	if !strings.Contains(plain(a.View()), "Allow shell") {
		t.Errorf("prompt not shown:\n%s", plain(a.View()))
	}
	// A late read result does not bring the screen back.
	a.Update(statsMsg{seq: 1})
	if a.stv != nil {
		t.Error("late result reopened it")
	}
}

func TestStatsCost(t *testing.T) {
	now := statsNow.Add(-time.Hour)
	es := []usage.Entry{
		{Time: now, Model: "lmonster/qwen3.8-27b", Kind: "main", Input: 400_000, Output: 100_000},                      // 0.4 + 0.3 = 0.70
		{Time: now, Model: "openrouter/qwen3-coder", Kind: "main", Input: 1_000_000, Cached: 600_000, Output: 100_000}, // 0.4*2 + 0.6*0.5 + 0.1*4 = 1.50
		{Time: now, Model: "lmonster/muse-glimmer", Kind: "main", Input: 10, Output: 10},                               // tiny
	}
	a := statsApp(t, es, statsConfig(), 120, 40)
	v := plain(a.View())
	for _, want := range []string{"$0.70", "$1.50", "<$0.01", "cost", "total cost $2.20"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	// A model without a price shows – and there is no total.
	es = append(es, usage.Entry{Time: now, Model: "gone/model", Kind: "main", Input: 5, Output: 5})
	a = statsApp(t, es, statsConfig(), 120, 40)
	v = plain(a.View())
	if strings.Contains(v, "total cost") || !strings.Contains(v, "$0.70") {
		t.Errorf("total cost with an unpriced model:\n%s", v)
	}
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "gone/model") && !strings.HasSuffix(strings.TrimSpace(l), "–") {
			t.Errorf("unpriced row: %q", l)
		}
	}
	// No price anywhere: no column.
	a = statsApp(t, es, testConfig(), 120, 40)
	if v := plain(a.View()); strings.Contains(v, "cost") || strings.Contains(v, "$") {
		t.Errorf("cost column without prices:\n%s", v)
	}
	a = statsApp(t, es, nil, 120, 40)
	if v := plain(a.View()); strings.Contains(v, "$") {
		t.Errorf("cost with no config:\n%s", v)
	}
}

func TestStatsNarrowDropsColumns(t *testing.T) {
	has := func(w int, words ...string) []bool {
		a := statsApp(t, statsEntries(), nil, w, 29) // short: no block digits
		v := plain(a.View())
		var out []bool
		for _, s := range words {
			out = append(out, strings.Contains(v, s))
		}
		return out
	}
	cols := []string{"█", "cached", "requests", "input", "output", "total"}
	// Wide: everything. Then the bar goes first, then cached, then requests.
	for _, c := range []struct {
		w    int
		want []bool
	}{
		{110, []bool{true, true, true, true, true, true}},
		{64, []bool{false, true, true, true, true, true}},
		{56, []bool{false, false, true, true, true, true}},
		{46, []bool{false, false, false, true, true, true}},
	} {
		got := has(c.w, cols...)
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("width %d, %q present=%v want %v", c.w, cols[i], got[i], c.want[i])
			}
		}
	}
}

func TestStatsCalendarHidden(t *testing.T) {
	has := func(w, h int) bool {
		a := statsApp(t, statsEntries(), nil, w, h)
		return strings.Contains(plain(a.View()), "\n"+"M   ") || strings.Contains(plain(a.View()), " M   ")
	}
	if !has(120, 40) || !has(44, 30) || !has(80, 12) {
		t.Error("calendar missing where it fits")
	}
	if has(43, 30) || has(120, 11) {
		t.Error("calendar shown under 44 columns or 12 rows")
	}
}

func TestStatsModelNamesAreSafe(t *testing.T) {
	now := statsNow.Add(-time.Hour)
	es := []usage.Entry{
		{Time: now, Model: "evil/\x1b[31mred\x1b]0;title\x07\r\nname\ttab", Kind: "main", Input: 100, Output: 1},
		{Time: now, Model: "wide/" + strings.Repeat("漢字", 40), Kind: "main", Input: 50, Output: 1},
		{Time: now, Model: "bidi/\u202eabc", Kind: "main", Input: 10, Output: 1},
	}
	for _, w := range []int{20, 40, 80, 120} {
		a := statsApp(t, es, nil, w, 40)
		v := a.View()
		if strings.ContainsAny(v, "\x1b\x07\r\t\u202e") {
			t.Errorf("width %d: control characters in:\n%q", w, v)
		}
		for _, l := range strings.Split(v, "\n") {
			if ansi.StringWidth(l) > w {
				t.Errorf("width %d: wide line %q", w, l)
			}
		}
	}
	if v := plain(statsApp(t, es, nil, 120, 40).View()); !strings.Contains(v, "…") {
		t.Errorf("long name not cut with …:\n%s", v)
	}
}

func TestStatsNeverOverflows(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	models := []string{"a/b", "lmonster/qwen3.8-27b", "x/" + strings.Repeat("long", 30), "漢/字字字", "p/\x1b[1m"}
	var es []usage.Entry
	for i := 0; i < 400; i++ {
		es = append(es, usage.Entry{
			Time:  statsNow.Add(-time.Duration(rng.Intn(900*24)) * time.Hour),
			Model: models[rng.Intn(len(models))], Session: fmt.Sprint("s", rng.Intn(30)), Kind: "main",
			Input: rng.Intn(5_000_000), Cached: rng.Intn(1000), Output: rng.Intn(900_000), Estimated: rng.Intn(5) == 0,
		})
	}
	cfg := statsConfig()
	for _, p := range []usage.Period{usage.Today, usage.Week, usage.Month, usage.Year, usage.All} {
		st := usage.Summarize(es, p, statsNow)
		for w := 20; w <= 200; w += 3 {
			for h := 5; h <= 60; h += 5 {
				for _, scroll := range []int{0, 3, 1000} {
					v := &statsView{period: p, st: st, scroll: scroll}
					out := renderStats(v, cfg, w, h)
					lines := strings.Split(out, "\n")
					if len(lines) != h {
						t.Fatalf("%dx%d period %d: %d lines", w, h, p, len(lines))
					}
					for _, l := range lines {
						if ansi.StringWidth(l) > w {
							t.Fatalf("%dx%d period %d: %d columns: %q", w, h, p, ansi.StringWidth(l), l)
						}
					}
				}
			}
		}
	}
	// The other states too.
	for _, v := range []*statsView{{loading: true}, {empty: true}, {err: fmt.Errorf("boom\x1b[2J %s", strings.Repeat("x", 300))}, {}} {
		for w := 20; w <= 200; w += 7 {
			for h := 5; h <= 60; h += 11 {
				for _, l := range strings.Split(renderStats(v, nil, w, h), "\n") {
					if ansi.StringWidth(l) > w {
						t.Fatalf("%dx%d: wide line %q", w, h, l)
					}
				}
			}
		}
	}
}

func TestStatsCompact(t *testing.T) {
	for n, want := range map[int]string{0: "0", 950: "950", 999: "999", 1000: "1k", 1234: "1.2k", 9949: "9.9k", 9950: "10k", 61_000: "61k", 610_400: "610k", 999_499: "999k", 999_500: "1M", 4_800_000: "4.8M", 12_345_678: "12M", 3_100_000_000: "3.1B", 2_000_000_000_000: "2T", 1_000_000_000_000_000: "1000T"} {
		if got := compactTokens(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestStatsMoney(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 0.004: "<$0.01", 0.0099: "<$0.01", 0.01: "$0.01", 0.424: "$0.42", 12.345: "$12.35", 1234.5: "$1234.50"} {
		if got := money(v); got != want {
			t.Errorf("%v: %q, want %q", v, got, want)
		}
	}
}

func TestStatsBlockDigits(t *testing.T) {
	line := func(w, h int) string {
		for _, l := range strings.Split(plain(statsApp(t, statsEntries(), nil, w, h).View()), "\n") {
			if strings.Contains(l, "TOKENS") {
				return l
			}
		}
		return ""
	}
	// Block digits: the label stands alone under five rows of blocks.
	if l := strings.TrimSpace(line(120, 40)); l != "TOKENS" {
		t.Errorf("120x40: %q", l)
	}
	// Short or narrow: the number is bold text in front of the label.
	for _, sz := range [][2]int{{120, 29}, {80, 24}, {50, 20}} {
		if l := strings.TrimSpace(line(sz[0], sz[1])); l == "TOKENS" || !strings.HasSuffix(l, " TOKENS") {
			t.Errorf("%dx%d: %q", sz[0], sz[1], l)
		}
	}
}

func TestStatsReopenIgnoresOldResult(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 100, 30)
	old := pressKey(a, tea.KeyLeft) // month, in flight
	pressKey(a, tea.KeyEsc)
	a.finishStats(a.openStats()) // a new screen, year
	cmd := pressKey(a, tea.KeyRight)
	a.finishStats(cmd)
	a.finishStats(old) // the closed screen's result arrives last
	if a.stv.period != usage.All {
		t.Fatalf("period %d", a.stv.period)
	}
	if want := usage.Summarize(statsEntries(), usage.All, statsNow).From; !a.stv.st.From.Equal(want) {
		t.Errorf("all time shows the numbers from %v, want %v", a.stv.st.From, want)
	}
	// And the other order: the old one arrives while the new read is in flight.
	m := New(Deps{Usage: writeUsage(t, statsEntries())})
	b := m.(*app)
	b.now = func() time.Time { return statsNow }
	old = b.openStats()
	pressKey(b, tea.KeyEsc)
	b.openStats()
	b.finishStats(old)
	if !b.stv.loading {
		t.Error("an old result ended the new screen's read")
	}
}

func TestStatsNotOverPermission(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	a.openPermission(agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)})
	if cmd := a.openStats(); cmd != nil || a.stv != nil {
		t.Fatalf("opened over a prompt: cmd %v screen %v", cmd != nil, a.stv != nil)
	}
	last := a.chat.items[len(a.chat.items)-1]
	if last.kind != itemNote || !strings.Contains(last.text, "answer the prompt first") {
		t.Errorf("no note: %+v", last)
	}
	// A prompt that waits in the queue counts too.
	m, _ = newDialogApp(t, nil)
	a = m.(*app)
	a.permQ = append(a.permQ, &permDialog{ev: agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)}})
	if cmd := a.openStats(); cmd != nil || a.stv != nil {
		t.Error("opened with a prompt waiting")
	}
}

func TestStatsRIgnoredWhileReading(t *testing.T) {
	a := statsApp(t, statsEntries(), nil, 100, 30)
	cmd := pressKey(a, tea.KeyLeft)
	seq := a.stv.seq
	if got := a.stepKey("r"); got != nil || a.stv.seq != seq {
		t.Errorf("r while reading started another read")
	}
	a.finishStats(cmd)
	if got := a.stepKey("r"); got == nil {
		t.Error("r after the read did nothing")
	}
}

func TestStatsLongNamesStayApart(t *testing.T) {
	now := statsNow.Add(-time.Hour)
	var es []usage.Entry
	for i, n := range []string{"opus-4.5", "sonnet-4.5", "haiku-4.5"} {
		es = append(es, usage.Entry{Time: now, Model: "openrouter/anthropic/claude-" + n, Kind: "main", Input: 1000 * (3 - i), Output: 10})
	}
	for w := 24; w <= 140; w++ {
		a := statsApp(t, es, nil, w, 40)
		var rows []string
		for _, l := range strings.Split(plain(a.View()), "\n") {
			if strings.Contains(l, "openr") {
				rows = append(rows, l)
			}
		}
		if len(rows) != 3 || rows[0] == rows[1] || rows[1] == rows[2] || rows[0] == rows[2] {
			t.Fatalf("width %d: rows %q", w, rows)
		}
		cut := false
		for _, r := range rows {
			cut = cut || strings.Contains(r, "…")
			if strings.Contains(r, "…") && strings.Contains(r, "█") {
				t.Errorf("width %d: a cut name beside a bar: %q", w, r)
			}
		}
		if w >= 80 && cut {
			t.Errorf("width %d: names cut though they fit: %q", w, rows)
		}
		for _, r := range rows {
			if strings.Contains(r, "…") && !strings.Contains(r, "4.5") {
				t.Errorf("width %d: the end of the name was lost: %q", w, r)
			}
		}
	}
}

func TestStatsTotalCostUnderCostColumn(t *testing.T) {
	a := statsApp(t, statsEntries(), statsConfig(), 120, 40)
	var head, total string
	for _, l := range strings.Split(plain(a.View()), "\n") {
		l = strings.TrimRight(l, " ")
		if strings.Contains(l, "requests") {
			head = l
		}
		if strings.Contains(l, "total cost") {
			total = l
		}
	}
	if head == "" || total == "" || ansi.StringWidth(head) != ansi.StringWidth(total) {
		t.Errorf("header and total cost end differently:\n%q\n%q", head, total)
	}
}

func TestStatsHugeCounts(t *testing.T) {
	for _, n := range []int{int(^uint(0) >> 1), 1 << 62, 9_000_000_000_000_000_000} {
		if s := compactTokens(n); s == "" || strings.HasPrefix(s, "-") {
			t.Errorf("%d: %q", n, s)
		}
	}
	st := usage.Stats{Requests: 2, Models: []usage.ModelStats{{Model: "a/b", Requests: 1, Total: int(^uint(0) >> 1)}, {Model: "c/d", Requests: 1, Total: 5}}}
	_ = renderStats(&statsView{period: usage.Year, st: st}, nil, 100, 30) // must not panic
}

// TestStatsNamesProperty draws model sets that share prefixes, suffixes,
// both, or differ only in the middle (ASCII, wide and combining
// characters) and renders them at every width from 20 to 200. It checks
// that no row is wider than the terminal, that no number is clipped (the
// numbers are parsed back from each row), and that different names never
// render identically. The draw is deterministic (fixed seed, 9 sets per
// width), which keeps the run near a second.
func TestStatsNamesProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	alphabets := [][]string{
		{"a", "b"},
		{"a", "b", "c", "d", "e", "f", "g", "-", ".", "/", "1", "2", "3"},
		{"漢", "字", "a", "b"},
		{"é", "ä", "o", "n"},
	}
	word := func(al []string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = al[rng.Intn(len(al))]
		}
		return out
	}
	names := func() []string {
		al := alphabets[rng.Intn(len(alphabets))]
		n := 2 + rng.Intn(5)
		shape := rng.Intn(4)
		base := word(al, 1+rng.Intn(60))
		seen := map[string]bool{}
		var out []string
		for tries := 0; len(out) < n && tries < 50; tries++ {
			var c []string
			switch shape {
			case 0: // shared prefix
				c = append(append([]string{}, base[:len(base)/2]...), word(al, 1+rng.Intn(30))...)
			case 1: // shared suffix
				c = append(word(al, 1+rng.Intn(30)), base[len(base)/2:]...)
			case 2: // both
				c = append(append(append([]string{}, base[:len(base)/3]...), word(al, 1+rng.Intn(8))...), base[len(base)/3:]...)
			default: // differ in one place in the middle
				c = append([]string{}, base...)
				c[rng.Intn(len(c))] = []string{"x", "y", "z", "q"}[rng.Intn(4)]
				if tries == 0 {
					c = base
				}
			}
			s := strings.Join(c, "")
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		return out
	}
	for w := 20; w <= 200; w++ {
		for k := 0; k < 9; k++ {
			ns := names()
			if len(ns) < 2 {
				continue
			}
			st := usage.Stats{}
			for i, n := range ns {
				m := usage.ModelStats{Model: n, Requests: 1 + rng.Intn(9999), Input: rng.Intn(999_000), Cached: rng.Intn(2) * rng.Intn(500), Output: rng.Intn(99_000)}
				m.Total = m.Input + m.Output + (len(ns)-i)*1_000_000
				st.Models = append(st.Models, m)
				st.Requests += m.Requests
				st.Total += m.Total
			}
			lines := strings.Split(plain(renderStats(&statsView{period: usage.Year, st: st}, nil, w, 60)), "\n")
			var head []string
			hi := -1
			for i, l := range lines {
				if f := strings.Fields(l); len(f) > 1 && f[0] == "model" && f[len(f)-1] == "total" {
					head, hi = f[1:], i
				}
			}
			if hi < 0 || hi+len(ns) >= len(lines) {
				t.Fatalf("w=%d %q: no table:\n%s", w, ns, strings.Join(lines, "\n"))
			}
			cell := func(m usage.ModelStats, h string) string {
				switch h {
				case "requests":
					return compactTokens(m.Requests)
				case "input":
					return compactTokens(m.Input)
				case "cached":
					if m.Cached == 0 {
						return "–"
					}
					return compactTokens(m.Cached)
				case "output":
					return compactTokens(m.Output)
				}
				return compactTokens(m.Total)
			}
			shown := map[string]string{}
			for i, m := range st.Models {
				row := strings.TrimRight(lines[hi+1+i], " ")
				if ansi.StringWidth(lines[hi+1+i]) > w {
					t.Fatalf("w=%d: row wider than the terminal: %q", w, lines[hi+1+i])
				}
				f := strings.Fields(row)
				if len(f) < len(head)+1 {
					t.Fatalf("w=%d: row %q has no %v", w, row, head)
				}
				nums := f[len(f)-len(head):]
				for j, h := range head {
					if nums[j] != cell(m, h) {
						t.Fatalf("w=%d: %s is %q, want %q in %q (names %q)", w, h, nums[j], cell(m, h), row, ns)
					}
				}
				name := strings.TrimSpace(row) // the name is what is left after the numbers
				for range head {
					name = strings.TrimSpace(name[:strings.LastIndex(name, " ")+1])
				}
				if prev, dup := shown[name]; dup {
					t.Fatalf("w=%d: %q and %q both show as %q\n%s", w, prev, m.Model, name, strings.Join(lines[hi:hi+1+len(ns)], "\n"))
				}
				shown[name] = m.Model
			}
		}
	}
}

func TestStatsWideNameKeepsNumbers(t *testing.T) {
	st := usage.Stats{Requests: 1, Total: 1500, Models: []usage.ModelStats{{Model: "漢漢漢漢漢漢a字", Requests: 1, Input: 1000, Output: 500, Total: 1500}}}
	for w := 20; w <= 60; w++ {
		lines := strings.Split(plain(renderStats(&statsView{period: usage.Year, st: st}, nil, w, 30)), "\n")
		found := false
		for _, l := range lines {
			if strings.Contains(l, "漢") {
				found = true
				if ansi.StringWidth(l) > w || !strings.HasSuffix(strings.TrimRight(l, " "), "1.5k") {
					t.Errorf("w=%d: %q", w, l)
				}
			}
		}
		if !found {
			t.Fatalf("w=%d: no row", w)
		}
	}
}

func TestFitNamesKeepsTheDifference(t *testing.T) {
	names := []string{"anthropic/claude-3.5-sonnet", "anthropic/claude-3.7-sonnet"}
	for w := 8; w <= 40; w++ {
		got := fitNames(names, w)
		if got[0] == got[1] {
			t.Errorf("w=%d: both %q", w, got[0])
		}
		for i, g := range got {
			if ansi.StringWidth(g) > w {
				t.Errorf("w=%d: %q is too wide", w, g)
			}
			if w >= 16 && !strings.Contains(g, []string{"5", "7"}[i]) {
				t.Errorf("w=%d: %q hides the digit that differs", w, g)
			}
		}
	}
	// Identical after cleaning: numbered in table order.
	got := fitNames([]string{"same name here", "same name here"}, 10)
	if got[0] == got[1] || !strings.HasSuffix(got[0], " #1") || !strings.HasSuffix(got[1], " #2") {
		t.Errorf("%q", got)
	}
}
