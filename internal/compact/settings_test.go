package compact

import "testing"

func TestCeiling(t *testing.T) {
	cases := []struct {
		name   string
		window int
		buf    string
		want   int
	}{
		// unset: max(15%, 16000), at most 40% of the window
		{"8k unset", 8000, "", 4800},
		{"32k unset", 32000, "", 19200},
		{"128k unset", 128000, "", 108800},
		{"1M unset", 1000000, "", 850000},
		// percent
		{"percent", 128000, "20%", 102400},
		{"decimal percent", 8000, "12.5%", 7000},
		{"percent capped", 128000, "90%", 76800},
		{"percent capped small", 8000, "50%", 4800},
		// tokens
		{"tokens", 128000, "30000", 98000},
		{"tokens capped", 32000, "30000", 19200},
		{"zero tokens", 128000, "0", 128000},
		{"tokens as large as the window are ignored", 128000, "128000", 108800},
		{"tokens above the window are ignored", 128000, "200000", 108800},
		{"tokens above the window, small", 8000, "20000", 4800},
		// not understood: as unset
		{"word", 128000, "big", 108800},
		{"100 percent", 128000, "100%", 108800},
		{"0 percent", 128000, "0%", 108800},
		{"negative", 128000, "-5", 108800},
		// unknown window
		{"unknown", 0, "", 0},
		{"unknown with buffer", 0, "20%", 0},
		{"negative window", -1, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Ceiling(c.window, Settings{Auto: true, Buffer: c.buf}); got != c.want {
				t.Errorf("Ceiling(%d, %q) = %d, want %d", c.window, c.buf, got, c.want)
			}
		})
	}
}

func TestDue(t *testing.T) {
	s := Settings{Auto: true}
	if Due(19199, 32000, s) {
		t.Error("below the ceiling")
	}
	if !Due(19200, 32000, s) || !Due(30000, 32000, s) {
		t.Error("at or above the ceiling")
	}
	if Due(1e9, 0, s) {
		t.Error("an unknown window is never due")
	}
	if Due(31000, 32000, Settings{Auto: false}) {
		t.Error("auto off")
	}
}

func TestKept(t *testing.T) {
	s := Settings{Keep: 15000}
	if got := s.Kept(128000); got != 15000 {
		t.Errorf("128k: %d", got)
	}
	if got := s.Kept(32000); got != 8000 {
		t.Errorf("32k: %d, want a quarter of the window", got)
	}
	if got := s.Kept(0); got != 15000 {
		t.Errorf("unknown window: %d", got)
	}
	if got := (Settings{}).Kept(128000); got != 0 {
		t.Errorf("keep nothing: %d", got)
	}
}

func TestDefaults(t *testing.T) {
	if d := Defaults(); !d.Auto || d.Keep != 15000 || d.Buffer != "" {
		t.Errorf("%+v", d)
	}
}
