package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// statsView is the open /stats screen: a snapshot of the usage log, taken
// when it opened or when the period changed (r takes a new one).
type statsView struct {
	period  usage.Period
	scroll  int
	seq     int  // this screen's latest read (numbered by app.statsSeq); older results are dropped
	loading bool // a read is in flight
	st      usage.Stats
	empty   bool  // the log has no entries at all
	err     error // the read failed
}

// statsMsg is the result of one read of the log.
type statsMsg struct {
	seq   int
	st    usage.Stats
	empty bool
	err   error
}

const (
	statsEmpty       = "no usage recorded yet (counting started with this version)"
	statsEmptyPeriod = "no usage in this period"
	statsHint        = "←/→ period · ↑/↓ scroll · r reload · esc back"
	statsMaxWidth    = 110
)

var statsPeriods = []struct {
	p     usage.Period
	label string
}{
	{usage.Today, "today"},
	{usage.Week, "7 days"},
	{usage.Month, "30 days"},
	{usage.Year, "this year"},
	{usage.All, "all time"},
}

func periodLabel(p usage.Period) string {
	for _, e := range statsPeriods {
		if e.p == p {
			return e.label
		}
	}
	return ""
}

// openStats shows the screen at This year and returns the command that
// reads the log.
func (a *app) openStats() tea.Cmd {
	if a.perm != nil || len(a.permQ) > 0 {
		a.note("answer the prompt first")
		return nil
	}
	a.mcpv, a.cfgv, a.dlg, a.menu, a.skv, a.pmv = nil, nil, nil, nil, nil, nil
	a.stv = &statsView{period: usage.Year}
	return a.readStats()
}

// readStats starts a read for the current period. The log is read and
// summarised in the command, never in Update.
func (a *app) readStats() tea.Cmd {
	v := a.stv
	a.statsSeq++
	v.seq = a.statsSeq
	v.loading = true
	seq, p, now, ul := v.seq, v.period, a.now(), a.deps.Usage
	return func() tea.Msg {
		es, err := ul.Read(time.Time{})
		if err != nil {
			return statsMsg{seq: seq, err: err}
		}
		return statsMsg{seq: seq, st: usage.Summarize(es, p, now), empty: len(es) == 0}
	}
}

func (a *app) onStatsMsg(m statsMsg) {
	v := a.stv
	if v == nil || m.seq != v.seq {
		return
	}
	v.loading = false
	v.st, v.empty, v.err = m.st, m.empty, m.err
}

// statsMaxScroll is how far the body can scroll at the current size.
func (a *app) statsMaxScroll() int {
	return max(len(statsBody(a.stv, a.deps.Config, a.width, a.height))-statsBodyRows(a.height), 0)
}

func (a *app) onStatsKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	v := a.stv
	rows := statsBodyRows(a.height)
	maxScroll := a.statsMaxScroll()
	step := func(by int) { v.scroll = max(min(v.scroll+by, maxScroll), 0) }
	shift := 0
	switch m.String() {
	case "esc", "q", "ctrl+c":
		a.stv = nil
	case "left", "h":
		shift = -1
	case "right", "l":
		shift = 1
	case "up", "k":
		step(-1)
	case "down", "j":
		step(1)
	case "pgup":
		step(-max(rows-1, 1))
	case "pgdown":
		step(max(rows-1, 1))
	case "home":
		v.scroll = 0
	case "end":
		v.scroll = maxScroll
	case "r":
		if v.loading {
			return a, nil
		}
		return a, a.readStats()
	}
	if shift != 0 {
		for i, e := range statsPeriods {
			if e.p == v.period && i+shift >= 0 && i+shift < len(statsPeriods) {
				v.period = statsPeriods[i+shift].p
				v.scroll = 0
				return a, a.readStats()
			}
		}
	}
	return a, nil
}

// statsScreen is the whole screen.
func (a *app) statsScreen() string {
	return renderStats(a.stv, a.deps.Config, a.width, a.height)
}

// statsBodyRows is the rows between the title and the hint line.
func statsBodyRows(h int) int { return max(h-2, 0) }

// renderStats draws the screen in exactly h rows of at most w columns.
func renderStats(v *statsView, cfg *config.Config, w, h int) string {
	if w < 1 || h < 1 {
		return ""
	}
	cw := min(w, statsMaxWidth)
	off := strings.Repeat(" ", (w-cw)/2)
	body := statsBody(v, cfg, w, h)
	rows := statsBodyRows(h)
	maxScroll := max(len(body)-rows, 0)
	scroll := max(min(v.scroll, maxScroll), 0)
	out := []string{statsTitle(v.period, cw)}
	for i := 0; i < rows; i++ {
		line := ""
		if scroll+i < len(body) {
			line = body[scroll+i]
		}
		out = append(out, line)
	}
	hints := []string{statsHint, "←/→ period · ↑/↓ scroll · r · esc", "←→ ↑↓ r esc"}
	if scroll < maxScroll {
		hints = append([]string{statsHint + " · ↓ more", statsHint + " ↓"}, hints...)
	}
	hint := hints[len(hints)-1]
	for _, c := range hints {
		if lipgloss.Width(c) <= cw {
			hint = c
			break
		}
	}
	out = append(out, styleDim.Render(truncate(hint, cw)))
	if len(out) > h {
		out = out[:h]
	}
	for i, l := range out {
		if l != "" {
			out[i] = ansi.Truncate(off+l, w, "")
		}
	}
	for len(out) < h {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// statsTitle is the title row: the name on the left, the period on the right.
func statsTitle(p usage.Period, cw int) string {
	right := styleDim.Render("‹ " + periodLabel(p) + " ›")
	rw := lipgloss.Width(right)
	for _, name := range []string{"springcode / stats", "stats"} {
		if lw := len(name); lw+2+rw <= cw {
			return lipgloss.NewStyle().Bold(true).Render(name) + strings.Repeat(" ", cw-lw-rw) + right
		}
	}
	return ansi.Truncate(right, cw, "")
}

// statsBody is the scrolling part of the screen, each row at most cw wide.
func statsBody(v *statsView, cfg *config.Config, w, h int) []string {
	cw := min(w, statsMaxWidth)
	var out []string
	notice := func(s string, style lipgloss.Style) {
		for _, l := range hardwrap(printable(s), cw) {
			out = append(out, center(style.Render(l), cw))
		}
	}
	out = append(out, "")
	switch {
	case v.loading:
		notice("reading usage…", styleDim)
	case v.err != nil:
		notice("could not read usage: "+oneLine(v.err.Error()), styleErr)
	case v.empty:
		notice(statsEmpty, styleDim)
	default:
		out = append(out, statsPoster(v, cfg, w, h)...)
	}
	for i, l := range out {
		out[i] = ansi.Truncate(l, cw, "")
	}
	return out
}

func center(s string, cw int) string {
	return strings.Repeat(" ", max((cw-lipgloss.Width(s))/2, 0)) + s
}

func statsPoster(v *statsView, cfg *config.Config, w, h int) []string {
	cw := min(w, statsMaxWidth)
	st := v.st
	var out []string

	// The total.
	num := compactTokens(st.Total)
	if st.Estimated {
		num = "~" + num
	}
	if big := bigNumber(num, cw); big != nil && h >= 30 {
		for _, l := range big {
			out = append(out, center(l, cw))
		}
		out = append(out, center(styleDim.Render("TOKENS"), cw))
	} else {
		out = append(out, center(lipgloss.NewStyle().Bold(true).Render(num)+" "+styleDim.Render("TOKENS"), cw))
	}
	out = append(out, "")

	// The calendar.
	if w >= 44 && h >= 12 {
		if cal := calendarRows(st, cw); len(cal) > 0 {
			out = append(out, cal...)
			out = append(out, "")
		}
	}

	// Streak, days, sessions.
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	parts := []string{
		plural(st.Streak, "day best streak", "days best streak"),
		plural(st.ActiveDays, "active day", "active days"),
		plural(st.Sessions, "session", "sessions"),
	}
	if line := strings.Join(parts, " · "); lipgloss.Width(line) <= cw {
		out = append(out, center(line, cw))
	} else {
		for _, p := range parts {
			out = append(out, center(p, cw))
		}
	}
	out = append(out, "")

	if st.Requests == 0 {
		out = append(out, center(styleDim.Render(statsEmptyPeriod), cw))
		return out
	}
	return append(out, statsTable(st, cfg, cw)...)
}

// compactTokens writes n as 950, 1.2k, 61k, 610k, 4.8M, 3.1B or 2T: at most
// one decimal, and none from 10 up.
func compactTokens(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	n = min(n, 1e17) // n*10 below must not overflow
	unit := 1
	for i, u := range "kMBT" {
		unit *= 1000
		tenths := (n*10 + unit/2) / unit
		whole := (n + unit/2) / unit
		switch {
		case tenths < 100:
			s := fmt.Sprintf("%d.%d", tenths/10, tenths%10)
			return strings.TrimSuffix(s, ".0") + string(u)
		case whole < 1000 || i == 3:
			return strconv.Itoa(whole) + string(u)
		}
	}
	return strconv.Itoa(n)
}

// money writes a price as $0.42; below one cent, <$0.01.
func money(v float64) string {
	if v > 0 && v < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", v)
}

// modelCost is the cost of a model's counts, and whether the config prices
// the model. Cached tokens are part of the input.
func modelCost(cfg *config.Config, m usage.ModelStats) (float64, bool) {
	if cfg == nil {
		return 0, false
	}
	_, mod, err := cfg.Resolve(m.Model)
	c := mod.Cost
	if err != nil || c == nil {
		return 0, false
	}
	cached := max(min(m.Cached, m.Input), 0)
	read := c.Input
	if c.HasCacheRead {
		read = c.CacheRead
	}
	return (float64(m.Input-cached)*c.Input + float64(cached)*read + float64(m.Output)*c.Output) / 1e6, true
}

var statsGlyphs = map[rune][5]string{
	'0': {"111", "101", "101", "101", "111"},
	'1': {"010", "110", "010", "010", "111"},
	'2': {"111", "001", "111", "100", "111"},
	'3': {"111", "001", "111", "001", "111"},
	'4': {"101", "101", "111", "001", "001"},
	'5': {"111", "100", "111", "001", "111"},
	'6': {"111", "100", "111", "101", "111"},
	'7': {"111", "001", "010", "010", "010"},
	'8': {"111", "101", "111", "101", "111"},
	'9': {"111", "101", "111", "001", "111"},
	'.': {"0", "0", "0", "0", "1"},
	'K': {"101", "110", "100", "110", "101"},
	'M': {"10001", "11011", "10101", "10001", "10001"},
	'B': {"110", "101", "110", "101", "110"},
	'T': {"111", "010", "010", "010", "010"},
	'~': {"00000", "01000", "10101", "00010", "00000"},
}

// bigNumber draws s in block digits, or returns nil when it does not fit.
func bigNumber(s string, cw int) []string {
	var cols [][5]string
	width := -2
	for _, r := range strings.ToUpper(s) {
		g, ok := statsGlyphs[r]
		if !ok {
			return nil
		}
		cols = append(cols, g)
		width += len(g[0])*2 + 2
	}
	if width > cw {
		return nil
	}
	rows := make([]string, 5)
	style := lipgloss.NewStyle().Bold(true)
	for r := range rows {
		var cells []string
		for _, g := range cols {
			cells = append(cells, strings.NewReplacer("1", "██", "0", "  ").Replace(g[r]))
		}
		rows[r] = style.Render(strings.Join(cells, "  "))
	}
	return rows
}

var calendarShades = []lipgloss.Color{palette.Dim, palette.Sienna, palette.Secondary, palette.Accent, palette.Highlight}

// calendarRows is the activity calendar, Monday first, as many weeks as fit.
func calendarRows(st usage.Stats, cw int) []string {
	cal := usage.NewCalendar(st.Days, st.From, st.To, (cw-4)/2)
	if len(cal.Weeks) == 0 {
		return nil
	}
	pad := strings.Repeat(" ", max((cw-4-2*len(cal.Weeks))/2, 0))
	var months strings.Builder
	months.WriteString("    ")
	for _, m := range cal.Months {
		label := m.Label
		if len(label) > m.Span*2 {
			label = ""
		}
		months.WriteString(label + strings.Repeat(" ", m.Span*2-len(label)))
	}
	out := []string{pad + styleDim.Render(strings.TrimRight(months.String(), " "))}
	for d, name := range []string{"M", "T", "W", "T", "F", "S", "S"} {
		var b strings.Builder
		b.WriteString(styleDim.Render(name + "   "))
		for _, week := range cal.Weeks {
			c := week[d]
			switch {
			case c.Level < 0:
				b.WriteString("  ")
			case c.Level == 0:
				b.WriteString(lipgloss.NewStyle().Foreground(calendarShades[0]).Render("· "))
			default:
				b.WriteString(lipgloss.NewStyle().Foreground(calendarShades[c.Level]).Render("■ "))
			}
		}
		out = append(out, pad+b.String())
	}
	if cal.Clipped {
		out = append(out, center(styleDim.Render(fmt.Sprintf("Your last %d weeks", len(cal.Weeks))), cw))
	}
	return out
}

// column sets, widest first; each drops what the one before showed:
// bar, then cached, then requests, then input and output, then the cost.
var statsLadder = []struct{ bar, req, cached, in, out, cost bool }{
	{true, true, true, true, true, true},
	{false, true, true, true, true, true},
	{false, true, false, true, true, true},
	{false, false, false, true, true, true},
	{false, false, false, true, false, true},
	{false, false, false, false, false, true},
	{false, false, false, false, false, false},
}

type statsCol struct {
	head  string
	cells []string
	width int
}

func newCol(head string, cells []string) statsCol {
	c := statsCol{head: head, cells: cells, width: lipgloss.Width(head)}
	for _, s := range cells {
		c.width = max(c.width, lipgloss.Width(s))
	}
	return c
}

func padLeft(s string, w int) string  { return strings.Repeat(" ", max(w-lipgloss.Width(s), 0)) + s }
func padRight(s string, w int) string { return s + strings.Repeat(" ", max(w-lipgloss.Width(s), 0)) }

const maxModelCol = 48

// nameCluster is one character with the zero-width marks that follow it,
// which is never cut apart.
type nameCluster struct {
	s string
	w int
}

func nameClusters(s string) []nameCluster {
	var out []nameCluster
	for _, r := range s {
		rw := ansi.StringWidth(string(r))
		if rw == 0 && len(out) > 0 {
			out[len(out)-1].s += string(r)
			continue
		}
		out = append(out, nameCluster{string(r), rw})
	}
	return out
}

func clustersWidth(cl []nameCluster) int {
	n := 0
	for _, c := range cl {
		n += c.w
	}
	return n
}

func joinClusters(cl []nameCluster) string {
	var b strings.Builder
	for _, c := range cl {
		b.WriteString(c.s)
	}
	return b.String()
}

// cutMiddle shortens s to at most w columns with … in the middle, so that
// the end of a name, where models differ most, stays. A wide character
// that does not fit is left out; the result is never wider than w.
func cutMiddle(s string, w int) string {
	cl := nameClusters(s)
	if clustersWidth(cl) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	rightW := (w - 1) / 2
	leftW := w - 1 - rightW
	k, n := 0, 0
	for k < len(cl) && n+cl[k].w <= leftW {
		n += cl[k].w
		k++
	}
	i, n := len(cl), 0
	for i > k && n+cl[i-1].w <= rightW {
		i--
		n += cl[i].w
	}
	return joinClusters(cl[:k]) + "…" + joinClusters(cl[i:])
}

// windowCut shows s in w columns around cluster p (the first place a name
// differs from its neighbours): … marks what is cut at either end.
func windowCut(cl []nameCluster, p, w int) string {
	if clustersWidth(cl) <= w {
		return joinClusters(cl)
	}
	p = max(min(p, len(cl)-1), 0)
	build := func(start int) (string, int) {
		budget := w
		var out []nameCluster
		prefix := ""
		if start > 0 {
			prefix, budget = "…", budget-1
		}
		end := start
		for end < len(cl) {
			rest := clustersWidth(cl[end:])
			room := budget
			if rest > room { // something stays cut: keep a column for …
				room--
			}
			if cl[end].w > room {
				break
			}
			out = append(out, cl[end])
			budget -= cl[end].w
			end++
		}
		suffix := ""
		if end < len(cl) {
			suffix = "…"
		}
		return prefix + joinClusters(out) + suffix, end
	}
	for start := max(p-w/3, 0); start <= p; start++ {
		if s, end := build(start); end > p {
			return s
		}
	}
	s, _ := build(p)
	return s
}

// fitNames returns the names cut to w columns, different names showing
// differently: a middle cut first; names that then look the same are cut
// around the first place they differ, and any that still match end in
// " #1", " #2" in table order.
func fitNames(names []string, w int) []string {
	out := make([]string, len(names))
	cls := make([][]nameCluster, len(names))
	for i, n := range names {
		out[i] = cutMiddle(n, w)
		cls[i] = nameClusters(n)
	}
	groups := func() [][]int {
		by := map[string][]int{}
		var order []string
		for i, s := range out {
			if _, ok := by[s]; !ok {
				order = append(order, s)
			}
			by[s] = append(by[s], i)
		}
		var g [][]int
		for _, s := range order {
			if len(by[s]) > 1 {
				g = append(g, by[s])
			}
		}
		return g
	}
	for round := 0; round <= len(names); round++ {
		g := groups()
		if len(g) == 0 {
			return out
		}
		for _, grp := range g {
			p := 0
			for ; ; p++ {
				same := true
				for _, i := range grp[1:] {
					a, b := cls[grp[0]], cls[i]
					if p >= len(a) || p >= len(b) || a[p].s != b[p].s {
						same = false
					}
				}
				if !same || p >= len(cls[grp[0]]) {
					break
				}
			}
			for _, i := range grp {
				out[i] = windowCut(cls[i], p, w)
			}
		}
	}
	for _, grp := range groups() {
		for k, i := range grp {
			tag := fmt.Sprintf(" #%d", k+1)
			out[i] = cutMiddle(names[i], max(w-len(tag), 1)) + tag
		}
	}
	return out
}

// statsTable is the per-model table, and the total cost when every model
// has one.
func statsTable(st usage.Stats, cfg *config.Config, cw int) []string {
	ms := st.Models
	names := make([]string, len(ms))
	nat := 5 // "model"
	for i, m := range ms {
		names[i] = printable(m.Model)
		nat = max(nat, lipgloss.Width(names[i]))
	}
	nat = min(nat, maxModelCol)
	var req, in, cached, out, total, cost []string
	costs, priced := make([]float64, len(ms)), 0
	for i, m := range ms {
		req = append(req, compactTokens(m.Requests))
		in = append(in, compactTokens(m.Input))
		c := "–"
		if m.Cached > 0 {
			c = compactTokens(m.Cached)
		}
		cached = append(cached, c)
		out = append(out, compactTokens(m.Output))
		t := compactTokens(m.Total)
		if m.Estimated {
			t = "~" + t
		}
		total = append(total, t)
		s := "–"
		if v, ok := modelCost(cfg, m); ok {
			priced++
			costs[i] = v
			s = money(v)
			if m.Estimated {
				s = "~" + s
			}
		}
		cost = append(cost, s)
	}
	reqC, inC, cachedC := newCol("requests", req), newCol("input", in), newCol("cached", cached)
	outC, totalC, costC := newCol("output", out), newCol("total", total), newCol("cost", cost)
	anyCost := priced > 0

	maxTotal := 0
	for _, m := range ms {
		maxTotal = max(maxTotal, m.Total)
	}

	var rows []string
	for si, set := range statsLadder {
		set.cost = set.cost && anyCost
		var cols []statsCol
		for _, c := range []struct {
			on  bool
			col statsCol
		}{{set.req, reqC}, {set.in, inC}, {set.cached, cachedC}, {set.out, outC}, {true, totalC}, {set.cost, costC}} {
			if c.on {
				cols = append(cols, c.col)
			}
		}
		fixed := 0
		for _, c := range cols {
			fixed += 2 + c.width
		}
		avail := cw - fixed
		last := si == len(statsLadder)-1
		// Names keep their width while the row fits: the bar shrinks to 4
		// cells and goes, then cached and requests go; then a name may be
		// cut, but not below 24 columns before output, then input, then
		// the cost go.
		modelW, barW := nat, 0
		switch {
		case set.bar:
			if barW = min(14, avail-nat-2); barW < 4 {
				continue
			}
		case last:
			modelW = max(min(nat, avail), 1)
		case si >= 3:
			if avail < min(nat, 24) {
				continue
			}
			modelW = min(nat, avail)
		case avail < nat:
			continue
		}
		rows = statsRows(ms, fitNames(names, modelW), cols, modelW, barW, maxTotal)
		break
	}
	if anyCost && priced == len(ms) {
		sum := 0.0
		for _, c := range costs {
			sum += c
		}
		s := money(sum)
		if st.Estimated {
			s = "~" + s
		}
		// Under the cost column, which is the table's last.
		rows = append(rows, "", padLeft(styleDim.Render("total cost ")+s, lipgloss.Width(rows[1])))
	}
	return rows
}

func statsRows(ms []usage.ModelStats, names []string, cols []statsCol, modelW, barW, maxTotal int) []string {
	head := padRight("model", modelW)
	if barW > 0 {
		head += "  " + strings.Repeat(" ", barW)
	}
	for _, c := range cols {
		head += "  " + padLeft(c.head, c.width)
	}
	rows := []string{styleDim.Render(strings.TrimRight(head, " "))}
	barStyle := lipgloss.NewStyle().Foreground(colAccent)
	for i, m := range ms {
		line := padRight(names[i], modelW)
		if barW > 0 {
			n := 0
			if maxTotal > 0 && m.Total > 0 {
				n = max(min(int(float64(m.Total)/float64(maxTotal)*float64(barW)+0.5), barW), 1)
			}
			line += "  " + barStyle.Render(strings.Repeat("█", n)) + strings.Repeat(" ", barW-n)
		}
		for _, c := range cols {
			line += "  " + padLeft(c.cells[i], c.width)
		}
		rows = append(rows, line)
	}
	return rows
}
