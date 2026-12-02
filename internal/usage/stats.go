package usage

import (
	"slices"
	"strings"
	"time"
)

// Period is the span of time a summary covers.
type Period int

const (
	Today Period = iota
	Week         // the last 7 days, today included
	Month        // the last 30 days
	Year         // since 1 January
	All
)

// Stats is the usage of one period.
type Stats struct {
	// Total is the tokens used: input plus output. Cached tokens are part of
	// the input and reasoning tokens of the output, so neither is added.
	Total      int
	Requests   int
	Sessions   int // distinct session IDs; a sub-agent carries its parent's
	ActiveDays int
	Streak     int            // the longest run of days in a row with requests
	Days       map[string]int // requests per local day, "2006-01-02"
	Models     []ModelStats   // by total, then name
	Estimated  bool           // some counts are estimates
	// From is the first moment of the period's first day and To the first
	// moment after today. Later entries count in All only, and the
	// calendar stops at today.
	From, To time.Time
}

// ModelStats is the usage of one model.
type ModelStats struct {
	Model                                             string
	Requests, Input, Cached, Output, Reasoning, Total int
	Estimated                                         bool
}

// ordinal numbers the calendar day of t, so that a day with 23 or 25 hours
// is still one step.
func ordinal(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// dayStart is the first moment of calendar day ord in loc. Where local
// midnight does not exist (clocks skip it), that is the first moment of
// the day, not the evening before.
func dayStart(loc *time.Location, ord int) time.Time {
	y, m, d := time.Unix(int64(ord)*86400, 0).UTC().Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	for i := 0; i < 4 && ordinal(t) < ord; i++ {
		t = t.Add(time.Hour)
	}
	return t
}

// Summarize counts the entries of period p, in the time zone of now. Days
// are local calendar days, chosen by date and not by instant.
func Summarize(es []Entry, p Period, now time.Time) Stats {
	loc := now.Location()
	today := ordinal(now)
	first := today
	switch p {
	case Week:
		first = today - 6
	case Month:
		first = today - 29
	case Year:
		first = ordinal(time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC))
	}
	st := Stats{Days: map[string]int{}}
	models := map[string]*ModelStats{}
	sessions := map[string]bool{}
	days := map[int]bool{}
	earliest := today
	for _, e := range es {
		t := e.Time.In(loc)
		o := ordinal(t)
		if p != All && (o < first || o > today) {
			continue
		}
		earliest = min(earliest, o)
		m := models[e.Model]
		if m == nil {
			m = &ModelStats{Model: e.Model}
			models[e.Model] = m
		}
		m.Requests++
		m.Input += e.Input
		m.Cached += e.Cached
		m.Output += e.Output
		m.Reasoning += e.Reasoning
		m.Total += e.Input + e.Output
		m.Estimated = m.Estimated || e.Estimated
		st.Total += e.Input + e.Output
		st.Requests++
		st.Estimated = st.Estimated || e.Estimated
		if e.Session != "" {
			sessions[e.Session] = true
		}
		st.Days[t.Format("2006-01-02")]++
		days[o] = true
	}
	if p == All {
		first = earliest
	}
	// The calendar ends at today; later entries stay in the counts of All.
	st.From, st.To = dayStart(loc, first), dayStart(loc, today+1)
	st.Sessions, st.ActiveDays = len(sessions), len(days)
	ords := make([]int, 0, len(days))
	for o := range days {
		ords = append(ords, o)
	}
	slices.Sort(ords)
	run := 0
	for i, o := range ords {
		if i > 0 && o == ords[i-1]+1 {
			run++
		} else {
			run = 1
		}
		st.Streak = max(st.Streak, run)
	}
	for _, m := range models {
		st.Models = append(st.Models, *m)
	}
	slices.SortFunc(st.Models, func(a, b ModelStats) int {
		if a.Total != b.Total {
			return b.Total - a.Total
		}
		return strings.Compare(a.Model, b.Model)
	})
	return st
}

// Cell is one day of the calendar. Level is -1 outside the period, 0 for no
// requests and 1 to 4 for the busier days.
type Cell struct {
	Date  string
	N     int
	Level int
}

// CalMonth is a run of weeks that start in one month.
type CalMonth struct {
	Label string
	Span  int
}

// Calendar is the activity grid: Weeks[w][d] with d 0 for Monday.
type Calendar struct {
	Weeks   [][7]Cell
	Months  []CalMonth
	Clipped bool // older weeks did not fit
}

// NewCalendar lays out the days from from up to, not including, to, the
// last maxWeeks weeks of them (at most 53). A day's level is the rank of
// its request count among the distinct counts, in four steps.
func NewCalendar(days map[string]int, from, to time.Time, maxWeeks int) Calendar {
	var c Calendar
	if !to.After(from) {
		return c
	}
	fromO, toO := ordinal(from), ordinal(to.Add(-time.Nanosecond))
	day := func(o int) time.Time { return time.Unix(int64(o)*86400, 0).UTC() }
	monday := fromO - (int(day(fromO).Weekday())+6)%7
	total := (toO-monday)/7 + 1
	count := min(total, 53, max(1, maxWeeks))
	start := monday + (total-count)*7
	var distinct []int
	for _, n := range days {
		if n > 0 && !slices.Contains(distinct, n) {
			distinct = append(distinct, n)
		}
	}
	slices.Sort(distinct)
	c.Clipped = count < total
	for w := 0; w < count; w++ {
		var week [7]Cell
		for d := range week {
			o := start + w*7 + d
			date := day(o).Format("2006-01-02")
			n := days[date]
			level := 0
			switch {
			case o < fromO || o > toO:
				level = -1
			case n > 0:
				rank := slices.Index(distinct, n) + 1
				level = max(1, (rank*4+len(distinct)-1)/len(distinct))
			}
			week[d] = Cell{Date: date, N: n, Level: level}
		}
		c.Weeks = append(c.Weeks, week)
		// Thursday names the month that owns most of the week; the first and
		// last weeks stay inside the range.
		label := day(min(toO, max(fromO, start+w*7+3))).Format("Jan")
		if n := len(c.Months); n > 0 && c.Months[n-1].Label == label {
			c.Months[n-1].Span++
		} else {
			c.Months = append(c.Months, CalMonth{Label: label, Span: 1})
		}
	}
	return c
}
