package usage

import (
	"reflect"
	"testing"
	"time"
)

func ny(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	return loc
}

func at(loc *time.Location, y int, m time.Month, d, h, mi, s int) time.Time {
	return time.Date(y, m, d, h, mi, s, 0, loc)
}

func e(t time.Time, model string, in, out int) Entry {
	return Entry{Time: t.UTC(), Model: model, Kind: "main", Input: in, Output: out}
}

func requests(st Stats) int {
	n := 0
	for _, m := range st.Models {
		n += m.Requests
	}
	return n
}

func TestSummarizePeriods(t *testing.T) {
	loc := ny(t)
	now := at(loc, 2026, 3, 9, 10, 0, 0) // the day after the spring-forward change
	es := []Entry{
		e(at(loc, 2025, 12, 31, 23, 59, 59), "m", 1, 0), // last year
		e(at(loc, 2026, 1, 1, 0, 0, 0), "m", 1, 0),      // first moment of the year
		e(at(loc, 2026, 2, 7, 23, 59, 59), "m", 1, 0),   // just before Month
		e(at(loc, 2026, 2, 8, 0, 0, 0), "m", 1, 0),      // Month starts here (today-29)
		e(at(loc, 2026, 3, 2, 23, 59, 59), "m", 1, 0),   // just before Week
		e(at(loc, 2026, 3, 3, 0, 0, 0), "m", 1, 0),      // Week starts here (today-6)
		e(at(loc, 2026, 3, 8, 23, 59, 59), "m", 1, 0),   // yesterday, 23h day
		e(at(loc, 2026, 3, 9, 0, 0, 0), "m", 1, 0),      // today's first moment
		e(at(loc, 2026, 3, 9, 23, 59, 59), "m", 1, 0),   // today's last
		e(at(loc, 2026, 3, 10, 0, 0, 0), "m", 1, 0),     // future
	}
	want := map[Period]int{Today: 2, Week: 4, Month: 6, Year: 8, All: 10}
	for p, n := range want {
		st := Summarize(es, p, now)
		if got := requests(st); got != n {
			t.Errorf("period %d: %d requests, want %d", p, got, n)
		}
	}
	st := Summarize(es, Today, now)
	if !st.From.Equal(at(loc, 2026, 3, 9, 0, 0, 0)) || !st.To.Equal(at(loc, 2026, 3, 10, 0, 0, 0)) {
		t.Errorf("today range %v – %v", st.From, st.To)
	}
	if st := Summarize(es, Year, now); !st.From.Equal(at(loc, 2026, 1, 1, 0, 0, 0)) {
		t.Errorf("year from %v", st.From)
	}
	// The day of the change itself is one day of 23 hours.
	on := at(loc, 2026, 3, 8, 12, 0, 0)
	if got := requests(Summarize(es, Today, on)); got != 1 {
		t.Errorf("change day: %d requests, want 1", got)
	}
	// And the day the clocks go back has 25 hours.
	fall := []Entry{
		e(at(loc, 2026, 10, 31, 23, 59, 59), "m", 1, 0),
		e(at(loc, 2026, 11, 1, 0, 30, 0), "m", 1, 0),
		e(time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC), "m", 1, 0), // 01:30 EST, the second 01:30
		e(at(loc, 2026, 11, 1, 23, 59, 59), "m", 1, 0),
		e(at(loc, 2026, 11, 2, 0, 0, 0), "m", 1, 0),
	}
	st = Summarize(fall, Today, at(loc, 2026, 11, 1, 12, 0, 0))
	if requests(st) != 3 || st.ActiveDays != 1 {
		t.Errorf("fall back day: %d requests, %d days", requests(st), st.ActiveDays)
	}
	if st := Summarize(fall, Week, at(loc, 2026, 11, 2, 12, 0, 0)); st.ActiveDays != 3 || st.Streak != 3 {
		t.Errorf("week over the change: days %d streak %d", st.ActiveDays, st.Streak)
	}
}

func TestFutureCountsInAllOnly(t *testing.T) {
	loc := time.UTC
	now := at(loc, 2026, 5, 10, 12, 0, 0)
	es := []Entry{e(at(loc, 2026, 5, 10, 11, 0, 0), "a", 1, 1), e(at(loc, 2027, 1, 1, 0, 0, 0), "a", 10, 10)}
	for _, p := range []Period{Today, Week, Month, Year} {
		if st := Summarize(es, p, now); st.Total != 2 {
			t.Errorf("period %d total %d", p, st.Total)
		}
	}
	st := Summarize(es, All, now)
	if st.Total != 22 || st.ActiveDays != 2 || !st.To.Equal(at(loc, 2026, 5, 11, 0, 0, 0)) {
		t.Errorf("all: %+v (the calendar ends at today)", st)
	}
	if !st.From.Equal(at(loc, 2026, 5, 10, 0, 0, 0)) {
		t.Errorf("all from %v", st.From)
	}
}

func TestTotalsCountOnce(t *testing.T) {
	now := at(time.UTC, 2026, 5, 10, 12, 0, 0)
	es := []Entry{
		{Time: now, Model: "a", Kind: "main", Input: 100, Cached: 40, Output: 50, Reasoning: 20},
		{Time: now, Model: "a", Kind: "sub", Input: 10, Cached: 10, Output: 5, Reasoning: 5, Estimated: true},
		{Time: now, Model: "b", Kind: "compact", Input: 1, Output: 1},
	}
	st := Summarize(es, Year, now)
	if st.Total != 167 {
		t.Errorf("total %d, want 167 (cached and reasoning are inside input and output)", st.Total)
	}
	a := st.Models[0]
	want := ModelStats{Model: "a", Requests: 2, Input: 110, Cached: 50, Output: 55, Reasoning: 25, Total: 165, Estimated: true}
	if !reflect.DeepEqual(a, want) {
		t.Errorf("a = %+v\nwant %+v", a, want)
	}
	if st.Models[1].Estimated || !st.Estimated {
		t.Errorf("estimated flags: %+v", st)
	}
}

func TestModelOrder(t *testing.T) {
	now := at(time.UTC, 2026, 5, 10, 12, 0, 0)
	es := []Entry{e(now, "b", 5, 0), e(now, "a", 5, 0), e(now, "z", 9, 0), e(now, "c", 1, 0)}
	var got []string
	for _, m := range Summarize(es, Year, now).Models {
		got = append(got, m.Model)
	}
	if want := []string{"z", "a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

func TestStreak(t *testing.T) {
	loc := ny(t)
	now := at(loc, 2026, 11, 5, 12, 0, 0)
	day := func(m time.Month, d int) Entry { return e(at(loc, 2026, m, d, 9, 0, 0), "m", 1, 1) }
	es := []Entry{
		day(10, 28), day(10, 29), // two
		day(10, 31), day(11, 1), day(11, 2), day(11, 3), // four across the clock change and the month end
		day(11, 5),
		e(at(loc, 2026, 11, 5, 18, 0, 0), "m", 1, 1), // same day twice is one active day
	}
	st := Summarize(es, Year, now)
	if st.Streak != 4 || st.ActiveDays != 7 {
		t.Errorf("streak %d days %d, want 4 and 7", st.Streak, st.ActiveDays)
	}
	if st.Days["2026-11-05"] != 2 || st.Days["2026-11-04"] != 0 {
		t.Errorf("days = %v", st.Days)
	}
	if st := Summarize(nil, Year, now); st.Streak != 0 || st.ActiveDays != 0 || st.Total != 0 || len(st.Models) != 0 {
		t.Errorf("empty: %+v", st)
	}
}

func TestSessionsCountMainOnly(t *testing.T) {
	now := at(time.UTC, 2026, 5, 10, 12, 0, 0)
	mk := func(sess, kind string) Entry {
		return Entry{Time: now, Model: "m", Session: sess, Kind: kind, Input: 1}
	}
	es := []Entry{mk("s1", "main"), mk("s1", "sub"), mk("s1", "main"), mk("s2", "sub"), mk("", "print"), mk("s3", "compact")}
	if st := Summarize(es, Year, now); st.Sessions != 3 {
		t.Errorf("sessions %d, want 3 (s1, s2 with only sub-agent use, s3; no empty ID)", st.Sessions)
	}
}

func TestCalendar(t *testing.T) {
	loc := time.UTC
	from := at(loc, 2026, 5, 6, 0, 0, 0) // a Wednesday
	to := at(loc, 2026, 5, 20, 0, 0, 0)  // exclusive: the last day is the 19th, a Tuesday
	days := map[string]int{"2026-05-07": 1, "2026-05-08": 5, "2026-05-12": 5, "2026-05-19": 9}
	c := NewCalendar(days, from, to, 53)
	if len(c.Weeks) != 3 || c.Clipped {
		t.Fatalf("weeks %d clipped %v", len(c.Weeks), c.Clipped)
	}
	w0 := c.Weeks[0] // Mon 4 May .. Sun 10 May
	if w0[0].Level != -1 || w0[1].Level != -1 || w0[2].Level != 0 || w0[3].Level != 2 || w0[4].Level != 3 {
		t.Errorf("week 0 levels: %+v", w0)
	}
	if c.Weeks[2][1].Level != 4 || c.Weeks[2][2].Level != -1 {
		t.Errorf("last week: %+v", c.Weeks[2])
	}
	if c.Weeks[1][1].Level != 3 || c.Weeks[1][1].Date != "2026-05-12" {
		t.Errorf("week 1: %+v", c.Weeks[1])
	}
	if got := NewCalendar(days, from, to, 2); len(got.Weeks) != 2 || !got.Clipped || got.Weeks[1][1].Date != "2026-05-19" {
		t.Errorf("clipped: %+v", got)
	}
	if got := NewCalendar(days, from, to, 0); len(got.Weeks) != 1 {
		t.Errorf("maxWeeks 0 gives %d weeks", len(got.Weeks))
	}
	if got := NewCalendar(nil, to, from, 5); len(got.Weeks) != 0 {
		t.Errorf("reversed range: %+v", got)
	}
	total := 0
	for _, m := range c.Months {
		total += m.Span
	}
	if total != 3 || c.Months[0].Label != "May" {
		t.Errorf("months %+v", c.Months)
	}
}

// Where local midnight does not exist, time.Date gives the evening before:
// days must be picked by calendar date, not by instant.
func TestDaysWhereMidnightIsSkipped(t *testing.T) {
	cases := []struct {
		zone       string
		y          int
		m          time.Month
		d          int
		noMidnight bool
	}{
		{"America/Havana", 2026, 3, 8, true},
		{"America/Santiago", 2026, 9, 6, true},
		{"America/Asuncion", 2023, 10, 1, true},
		{"Africa/Cairo", 2026, 4, 24, true},
		{"America/New_York", 2026, 3, 8, false},
		{"UTC", 2026, 3, 8, false},
	}
	date := func(t time.Time) string { return t.Format("2006-01-02") }
	for _, c := range cases {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Logf("%s: no tz database", c.zone)
			continue
		}
		day := time.Date(c.y, c.m, c.d, 12, 0, 0, 0, loc)
		want := date(day)
		if got := time.Date(c.y, c.m, c.d, 0, 0, 0, 0, loc); c.noMidnight && date(got) == want {
			t.Logf("%s: midnight exists on %s; the gap is elsewhere", c.zone, want)
		}
		evening := func(daysBefore int) Entry { // 23:30 of the day(s) before
			return e(time.Date(c.y, c.m, c.d-daysBefore, 23, 30, 0, 0, loc), "m", 1, 0)
		}
		onDay := e(time.Date(c.y, c.m, c.d, 6, 0, 0, 0, loc), "m", 1, 0)
		for _, p := range []struct {
			p    Period
			span int
		}{{Today, 0}, {Week, 6}, {Month, 29}} {
			// now is the last day of the period; the period starts on the gap day.
			now := time.Date(c.y, c.m, c.d+p.span, 12, 0, 0, 0, loc)
			st := Summarize([]Entry{evening(1), onDay, evening(0)}, p.p, now)
			if got := requests(st); got != 2 {
				t.Errorf("%s period %d: %d requests, want 2 (the evening before is not in it)", c.zone, p.p, got)
			}
			if date(st.From) != want || date(st.To) != date(time.Date(c.y, c.m, c.d+p.span+1, 12, 0, 0, 0, loc)) {
				t.Errorf("%s period %d: range %v – %v, want from %s", c.zone, p.p, st.From, st.To, want)
			}
			if st.From.Day() != c.d || st.From.Hour() > 3 {
				t.Errorf("%s period %d: From %v is not the start of the day", c.zone, p.p, st.From)
			}
		}
		// The day after the gap: Today holds only that day.
		next := time.Date(c.y, c.m, c.d+1, 12, 0, 0, 0, loc)
		if got := requests(Summarize([]Entry{onDay, evening(0), e(next, "m", 1, 0)}, Today, next)); got != 1 {
			t.Errorf("%s: the day after has %d requests, want 1", c.zone, got)
		}
		// The calendar of Today is that one day.
		st := Summarize([]Entry{onDay}, Today, day)
		cal := NewCalendar(st.Days, st.From, st.To, 5)
		n := 0
		for _, w := range cal.Weeks {
			for _, cell := range w {
				if cell.Level >= 0 {
					n++
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: calendar of one day has %d days", c.zone, n)
		}
	}
}
