package provider

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"
)

func httpErr(status int, body string) error {
	return newHTTPError(status, http.Header{}, []byte(body), "", time.Unix(1000, 0))
}

func TestClassify(t *testing.T) {
	dnsErr := &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}}}
	refused := &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: &net.OpError{Op: "connect", Err: syscall.ECONNREFUSED}}}
	noRoute := &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}}
	netDown := &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: syscall.ENETDOWN}}
	cases := []struct {
		name string
		err  error
		want Class
	}{
		{"400 plain", httpErr(400, `{"error":{"message":"bad field"}}`), Fatal},
		{"401", httpErr(401, `{"error":{"message":"nope"}}`), Fatal},
		{"403", httpErr(403, `forbidden`), Fatal},
		{"404", httpErr(404, `not found`), Fatal},
		{"409", httpErr(409, `conflict`), Fatal},
		{"408", httpErr(408, `timeout`), Retryable},
		{"425", httpErr(425, `early`), Retryable},
		{"429", httpErr(429, `{"error":{"message":"slow down please"}}`), Retryable},
		{"429 rate limit code", httpErr(429, `{"error":{"code":"rate_limit_exceeded","message":"x"}}`), Retryable},
		{"429 quota code", httpErr(429, `{"error":{"code":"insufficient_quota","message":"x"}}`), Fatal},
		{"429 quota text", httpErr(429, `{"error":{"message":"Quota exceeded for this key"}}`), Fatal},
		{"429 token quota is a throttle", httpErr(429, `{"error":{"message":"token_quota_exceeded"}}`), Retryable},
		{"402", httpErr(402, `pay`), Fatal},
		{"500", httpErr(500, `oops`), Retryable},
		{"502", httpErr(502, `bad gateway`), Retryable},
		{"503", httpErr(503, `<html><title>Unavailable</title></html>`), Retryable},
		{"530", httpErr(530, `tunnel`), Retryable},
		{"413", httpErr(413, `too big`), Overflow},
		{"400 payload", httpErr(400, `{"error":{"message":"Request Entity Too Large"}}`), Overflow},
		{"400 overflow text", httpErr(400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`), Overflow},
		{"400 overflow code", httpErr(400, `{"error":{"code":"context_length_exceeded","message":"x"}}`), Overflow},
		{"429 overflow-looking is throttle", httpErr(429, `{"error":{"message":"too many tokens processed"}}`), Retryable},
		{"too many tokens wait", httpErr(429, `{"error":{"message":"Too many tokens, please wait"}}`), Retryable},
		{"content policy code", httpErr(400, `{"error":{"code":"content_filter","message":"x"}}`), Fatal},
		{"content policy text", httpErr(400, `{"error":{"message":"rejected as a result of our safety system"}}`), Fatal},
		{"auth code", httpErr(400, `{"error":{"code":"api_key_invalid","message":"x"}}`), Fatal},
		{"auth text", httpErr(400, `{"error":{"message":"Incorrect API key provided: sk-..."}}`), Fatal},
		{"stream error server code", streamErrorFor(`{"error":{"message":"x","code":"server_error"}}`), Retryable},
		{"stream error overflow", streamErrorFor(`{"error":{"message":"prompt is too long: 300000 tokens"}}`), Overflow},
		{"stream error quota", streamErrorFor(`{"error":{"message":"x","code":"insufficient_quota"}}`), Fatal},
		{"stream error string rate", streamErrorFor(`{"error":"rate limit reached"}`), Retryable},
		{"stream error unknown", streamErrorFor(`{"error":{"message":"something odd"}}`), Retryable},
		{"unexpected eof", io.ErrUnexpectedEOF, Retryable},
		{"eof", io.EOF, Retryable},
		{"refused", refused, Retryable},
		{"reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, Retryable},
		{"dns", dnsErr, Unreachable},
		{"no route", noRoute, Unreachable},
		{"net down", netDown, Unreachable},
		{"deadline", context.DeadlineExceeded, Timeout},
		{"net timeout", &url.Error{Op: "Post", URL: "http://x", Err: timeoutErr{}}, Timeout},
		{"tls", &url.Error{Op: "Post", URL: "https://x", Err: x509.UnknownAuthorityError{}}, Fatal},
		{"tls hostname", &url.Error{Op: "Post", URL: "https://x", Err: x509.HostnameError{Host: "x", Certificate: &x509.Certificate{}}}, Fatal},
		{"invalid url", &url.Error{Op: "parse", URL: "ht!tp://x", Err: errors.New("first path segment in URL cannot contain colon")}, Fatal},
		{"bad scheme", &url.Error{Op: "Post", URL: "x://y", Err: errors.New(`unsupported protocol scheme "x"`)}, Fatal},
		{"canceled", context.Canceled, Fatal},
		{"unknown", errors.New("weird"), Retryable},
		{"wrapped", fmt.Errorf("outer: %w", httpErr(503, "x")), Retryable},
	}
	for _, c := range cases {
		if got := Classify(c.err); got != c.want {
			t.Errorf("%s: Classify = %v, want %v (%v)", c.name, got, c.want, c.err)
		}
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func streamErrorFor(data string) error {
	var c chunk
	_ = json.Unmarshal([]byte(data), &c)
	return chunkError(c, "")
}

func TestErrorKeepsOneLine(t *testing.T) {
	e := httpErr(500, `{"error":{"message":"a\n b"}}`)
	var pe *Error
	if !errors.As(e, &pe) || pe.Status != 500 || pe.Msg != OneLine(500, []byte(`{"error":{"message":"a\n b"}}`)) || e.Error() != pe.Msg {
		t.Fatalf("%#v", e)
	}
	inner := errors.New("inner")
	if !errors.Is(&Error{Msg: "m", Err: inner}, inner) {
		t.Fatal("Unwrap")
	}
}

func TestBackoffSequence(t *testing.T) {
	var b Backoff
	now := time.Unix(1000, 0)
	err := httpErr(503, "x")
	mid := func() float64 { return 0.5 }
	var got []time.Duration
	for {
		d, ok := b.Next(err, now, mid)
		if !ok {
			break
		}
		got = append(got, d)
	}
	want := []time.Duration{2, 4, 8, 10, 10, 10, 10, 10, 10, 10}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("delay %d = %v, want %v", i, got[i], want[i]*time.Second)
		}
	}
	if n, max := b.Attempt(); n != 10 || max != 10 {
		t.Fatalf("attempt %d/%d", n, max)
	}
	if b.Retries() != 10 {
		t.Fatalf("retries %d", b.Retries())
	}
	// Jitter spans 0.8 to 1.2.
	var lo, hi Backoff
	d, _ := lo.Next(err, now, func() float64 { return 0 })
	if d != 1600*time.Millisecond {
		t.Fatalf("low jitter %v", d)
	}
	d, _ = hi.Next(err, now, func() float64 { return 1 })
	if d != 2400*time.Millisecond {
		t.Fatalf("high jitter %v", d)
	}
	// nil jitter is no jitter; fatal and overflow never retry.
	var n Backoff
	if d, ok := n.Next(err, now, nil); !ok || d != 2*time.Second {
		t.Fatalf("nil jitter %v %v", d, ok)
	}
	for _, e := range []error{httpErr(400, "x"), httpErr(413, "x"), context.Canceled, nil} {
		var f Backoff
		if _, ok := f.Next(e, now, nil); ok {
			t.Fatalf("%v retried", e)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h := func(k, v string) http.Header { return http.Header{k: {v}} }
	cases := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"seconds", h("Retry-After", "30"), 30 * time.Second},
		{"zero", h("Retry-After", "0"), 0},
		{"date", h("Retry-After", now.Add(45*time.Second).Format(http.TimeFormat)), 45 * time.Second},
		{"past date", h("Retry-After", now.Add(-time.Minute).Format(http.TimeFormat)), 0},
		{"ms", h("Retry-After-Ms", "1500"), 1500 * time.Millisecond},
		{"ms beats seconds", http.Header{"Retry-After-Ms": {"250"}, "Retry-After": {"9"}}, 250 * time.Millisecond},
		{"negative", h("Retry-After", "-5"), 0},
		{"negative ms", h("Retry-After-Ms", "-5"), 0},
		{"garbage", h("Retry-After", "soon"), 0},
		{"nan", h("Retry-After", "NaN"), 0},
		{"inf", h("Retry-After", "Inf"), 0},
		{"absurd", h("Retry-After", "99999999999999999999"), 0},
		{"a week", h("Retry-After", "604800"), 0},
		{"cap", h("Retry-After", "7200"), 15 * time.Minute},
		{"cap ms", h("Retry-After-Ms", "7200000"), 15 * time.Minute},
		{"bad ms falls back", http.Header{"Retry-After-Ms": {"x"}, "Retry-After": {"3"}}, 3 * time.Second},
	}
	for _, c := range cases {
		if got := ParseRetryAfter(c.h, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	// It is a minimum, not a replacement, and is capped.
	var b Backoff
	e := &Error{Status: 429, Msg: "x", Class: Retryable, RetryAfter: 40 * time.Second}
	if d, _ := b.Next(e, now, func() float64 { return 0.5 }); d != 40*time.Second {
		t.Fatalf("minimum %v", d)
	}
	e = &Error{Status: 429, Msg: "x", Class: Retryable, RetryAfter: time.Second}
	if d, _ := b.Next(e, now, func() float64 { return 0.5 }); d != 4*time.Second {
		t.Fatalf("below the schedule %v", d)
	}
	e = &Error{Status: 429, Msg: "x", Class: Retryable, RetryAfter: 5 * time.Hour}
	if d, _ := b.Next(e, now, func() float64 { return 0.5 }); d != 15*time.Minute {
		t.Fatalf("cap %v", d)
	}
	e = &Error{Status: 429, Msg: "x", Class: Retryable, RetryAfter: -time.Hour}
	if d, _ := b.Next(e, now, func() float64 { return 0.5 }); d != 10*time.Second {
		t.Fatalf("negative %v", d)
	}
}

func TestUnreachableHour(t *testing.T) {
	err := &url.Error{Op: "Post", URL: "http://x", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}
	mid := func() float64 { return 0.5 }
	var b Backoff
	now := time.Unix(1000, 0)
	var got []time.Duration
	for i := 0; i < 8; i++ {
		d, ok := b.Next(err, now, mid)
		if !ok {
			t.Fatalf("stopped at %d", i)
		}
		got = append(got, d)
		now = now.Add(d)
	}
	want := []time.Duration{2, 4, 8, 16, 30, 30, 30, 30}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("delays %v", got)
		}
	}
	// Not the general allowance: many more than 10, until the hour is over.
	n := 8
	for {
		d, ok := b.Next(err, now, func() float64 { return 1 })
		if !ok {
			break
		}
		if d > 30*time.Second {
			t.Fatalf("gap %v over 30s", d)
		}
		now = now.Add(d)
		n++
		if n > 1000 {
			t.Fatal("never stops")
		}
	}
	if span := now.Sub(time.Unix(1000, 0)); span < 59*time.Minute || span > 62*time.Minute {
		t.Fatalf("stopped after %v", span)
	}
	// The general count is separate: an ordinary error still has all 10.
	ok := 0
	for {
		if _, k := b.Next(httpErr(500, "x"), now, mid); !k {
			break
		}
		ok++
	}
	if ok != 10 {
		t.Fatalf("general retries left %d", ok)
	}
}

func TestTimeoutThree(t *testing.T) {
	var b Backoff
	now := time.Unix(1000, 0)
	n := 0
	for {
		if _, ok := b.Next(context.DeadlineExceeded, now, nil); !ok {
			break
		}
		n++
	}
	if n != 3 {
		t.Fatalf("timeout retries = %d", n)
	}
	// Other failures still retry.
	if _, ok := b.Next(httpErr(500, "x"), now, nil); !ok {
		t.Fatal("500 after timeouts")
	}
}

func sse(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		fmt.Fprintf(w, "data: %s\n\n", l)
	}
}

func readAll(t *testing.T, p Provider) ([]Event, error) {
	t.Helper()
	ch, err := p.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: User, Content: "hi"}}})
	if err != nil {
		return nil, err
	}
	var evs []Event
	for ev := range ch {
		evs = append(evs, ev)
	}
	return evs, evs[len(evs)-1].Err
}

func TestStreamErrors(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  Class
		text  string
	}{
		{"error chunk", []string{`{"error":{"message":"boom","code":"server_error","type":"x"}}`}, Retryable, "boom"},
		{"error string", []string{`{"error":"rate limit reached"}`}, Retryable, "rate limit reached"},
		{"error and choices", []string{`{"choices":[{"delta":{"content":"hi"}}],"error":{"message":"quota","code":"insufficient_quota"}}`}, Fatal, "quota"},
		{"overflow", []string{`{"error":{"message":"prompt is too long"}}`}, Overflow, "prompt is too long"},
		{"bad chunk", []string{`{"choices":[`}, Retryable, "bad stream chunk"},
		{"no finish", []string{`{"choices":[{"delta":{"content":"hi"}}]}`}, Retryable, "stream ended unexpectedly"},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sse(w, c.lines...) }))
		evs, err := readAll(t, NewOpenAI(srv.URL, "", nil))
		srv.Close()
		var pe *Error
		if !errors.As(err, &pe) {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if Classify(err) != c.want || !strings.Contains(pe.Msg, c.text) || pe.Status != 0 {
			t.Errorf("%s: %#v class %v", c.name, pe, Classify(err))
		}
		if c.name == "error and choices" {
			for _, ev := range evs {
				if ev.Kind == TextDelta {
					t.Errorf("%s: text of an error chunk was sent", c.name)
				}
			}
		}
	}
}

func TestStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		http.Error(w, `{"error":{"message":"busy"}}`, 429)
	}))
	defer srv.Close()
	_, err := readAll(t, NewOpenAI(srv.URL, "", nil))
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 429 || pe.RetryAfter != 7*time.Second || pe.Class != Retryable || pe.Msg != "HTTP 429: busy" {
		t.Fatalf("%#v", err)
	}
}

func TestReasonNeverHasKey(t *testing.T) {
	const key = "sk-secret-key-12345"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if r.URL.Query().Get("x") == "" && strings.HasSuffix(r.URL.Path, "/chat/completions") {
			if strings.Contains(r.Header.Get("X-Mode"), "stream") {
				sse(w, `{"error":{"message":"bad `+auth+` and `+key+`"}}`)
				return
			}
		}
		http.Error(w, `{"error":{"message":"invalid key `+key+` / header `+auth+`"}}`, 500)
	}))
	defer srv.Close()
	_, err := readAll(t, NewOpenAI(srv.URL, key, nil))
	if err == nil || strings.Contains(err.Error(), key) || strings.Contains(strings.ToLower(err.Error()), "bearer") {
		t.Fatalf("leaked: %v", err)
	}
	// The same through a stream error chunk.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"error":{"message":"echo `+r.Header.Get("Authorization")+`"}}`)
	}))
	defer srv2.Close()
	_, err = readAll(t, NewOpenAI(srv2.URL, key, nil))
	if err == nil || strings.Contains(err.Error(), key) || strings.Contains(strings.ToLower(err.Error()), "bearer") {
		t.Fatalf("leaked in chunk: %v", err)
	}
}

var _ = io.EOF

func TestReason(t *testing.T) {
	long := errors.New("x" + strings.Repeat("y", 300))
	if r := []rune(Reason(long)); len(r) != 120 || r[119] != '…' {
		t.Fatalf("len %d", len(r))
	}
	got := Reason(errors.New("a\x1b[31m\r\nb\tc\x00d  e"))
	if got != "a ?[31m b c d e" && got != "a [31m b c d e" {
		t.Fatalf("%q", got)
	}
	for _, c := range got {
		if c < ' ' {
			t.Fatalf("control char in %q", got)
		}
	}
	for _, s := range []string{"Authorization: Bearer sk-abc123", "bad Bearer sk-abc123 token", "authorization=sk-abc123"} {
		if r := Reason(errors.New(s)); strings.Contains(r, "sk-abc123") {
			t.Fatalf("%q leaked in %q", s, r)
		}
	}
	if Reason(nil) != "" {
		t.Fatal("nil")
	}
}

func TestStreamErrorNumericCode(t *testing.T) {
	cases := []struct {
		data   string
		status int
		want   Class
	}{
		{`{"error":{"code":429,"message":"slow down"}}`, 429, Retryable},
		{`{"error":{"code":"429","message":"slow down"}}`, 429, Retryable},
		{`{"error":{"code":402,"message":"pay"}}`, 402, Fatal},
		{`{"error":{"code":401,"message":"no"}}`, 401, Fatal},
		{`{"error":{"code":503,"message":"down"}}`, 503, Retryable},
		{`{"error":{"code":400,"message":"prompt is too long"}}`, 400, Overflow},
		{`{"error":{"code":404,"message":"gone"}}`, 404, Fatal},
		{`{"error":{"code":200,"message":"odd"}}`, 0, Retryable},
		{`{"error":{"code":1234,"message":"odd"}}`, 0, Retryable},
		{`{"error":{"code":429,"message":"x","metadata":{"retry_after":99}}}`, 429, Retryable},
	}
	for _, c := range cases {
		err := streamErrorFor(c.data)
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != c.status || pe.Class != c.want || pe.RetryAfter != 0 {
			t.Errorf("%s: %#v", c.data, err)
		}
	}
}

func TestFinishedAnswerEndsCleanly(t *testing.T) {
	text := delta("done")
	fin := `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
	cases := []struct {
		name  string
		lines []string
		cut   bool
	}{
		{"bad chunk", []string{text, fin, `{"choices":[`}, false},
		{"error chunk", []string{text, fin, `{"error":{"message":"boom","code":"server_error"}}`}, false},
		{"connection cut", []string{text, fin}, true},
		{"no DONE", []string{text, fin}, false},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, l := range c.lines {
				fmt.Fprintf(w, "data: %s\n\n", l)
			}
			if c.cut {
				w.(http.Flusher).Flush()
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
			}
		}))
		evs, err := readAll(t, NewOpenAI(srv.URL, "", nil))
		srv.Close()
		if err != nil {
			t.Errorf("%s: finished answer failed: %v", c.name, err)
		}
		got := ""
		for _, ev := range evs {
			if ev.Kind == TextDelta {
				got += ev.Text
			}
		}
		if got != "done" {
			t.Errorf("%s: text %q", c.name, got)
		}
	}
}

func TestKeyNeverShown(t *testing.T) {
	const key = "sk/ab+cd=efghij"
	for _, body := range []string{
		strings.Repeat("x", 190) + key + " tail",
		"echo " + url.QueryEscape(key),
		"echo " + url.PathEscape(key),
	} {
		e := newHTTPError(500, http.Header{}, []byte(body), key, time.Unix(0, 0))
		if strings.Contains(e.Error(), "ab+cd") || strings.Contains(e.Error(), url.QueryEscape(key)) || strings.Contains(e.Error(), url.PathEscape(key)) {
			t.Errorf("leaked: %q", e.Error())
		}
	}
	// A key in the URL never shows in a transport error.
	_, err := NewOpenAI("http://127.0.0.1:1/"+url.PathEscape(key), key, nil).Stream(context.Background(), Request{Model: "m"})
	if err == nil || strings.Contains(err.Error(), "ab+cd") || strings.Contains(err.Error(), url.PathEscape(key)) {
		t.Fatalf("transport error: %v", err)
	}
	if Classify(err) != Retryable {
		t.Fatalf("class %v", Classify(err))
	}
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatal("not a provider.Error")
	}
	// Short keys are not replaced in text.
	e := newHTTPError(500, http.Header{}, []byte("abc went wrong"), "abc", time.Unix(0, 0))
	if !strings.Contains(e.Error(), "abc went wrong") {
		t.Fatalf("short key replaced: %q", e.Error())
	}
	// Classification reads the raw text; only what is shown is redacted.
	k2 := "maximum context length is 5 tokens"
	e = newHTTPError(400, http.Header{}, []byte(`{"error":{"message":"`+k2+`"}}`), k2, time.Unix(0, 0))
	if Classify(e) != Overflow || strings.Contains(e.Error(), "maximum context") {
		t.Fatalf("%v %q", Classify(e), e.Error())
	}
}

func TestClassifyMore(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want Class
	}{
		{"lm studio", httpErr(400, `{"error":{"message":"Trying to keep the first 8000 tokens ... model is loaded with context length of only 4096 tokens"}}`), Overflow},
		{"llama.cpp", httpErr(400, `{"error":{"message":"the request exceeds the available context size","type":"exceed_context_size_error"}}`), Overflow},
		{"context size exceeded 500", httpErr(500, `{"error":{"message":"Context size has been exceeded."}}`), Overflow},
		{"code only 500", httpErr(500, `{"error":{"code":"exceed_context_size_error","message":"x"}}`), Overflow},
		{"in stream", streamErrorFor(`{"error":{"message":"Context size has been exceeded."}}`), Overflow},
		{"prompt too long 500", httpErr(500, `{"error":{"message":"prompt too long"}}`), Overflow},
		{"throttle excluded", httpErr(500, `{"error":{"message":"rate limit: context size has been exceeded"}}`), Retryable},
		{"anchored exclusion on the bare message", httpErr(400, `{"error":{"message":"Service Unavailable: prompt is too long"}}`), Fatal},
		{"empty body 400", httpErr(400, ""), Overflow},
		{"empty body 413", httpErr(413, ""), Overflow},
		{"no body text", httpErr(400, "400 status code (no body)"), Overflow},
		{"invalid header", &url.Error{Op: "Post", URL: "http://x", Err: errors.New(`net/http: invalid header field value for "Authorization"`)}, Fatal},
	}
	for _, c := range cases {
		if got := Classify(c.err); got != c.want {
			t.Errorf("%s: %v, want %v (%v)", c.name, got, c.want, c.err)
		}
	}
}

func TestTimeoutAttemptOfThree(t *testing.T) {
	var b Backoff
	b.Next(context.DeadlineExceeded, time.Unix(0, 0), nil)
	b.Next(context.DeadlineExceeded, time.Unix(0, 0), nil)
	if n, max := b.Attempt(); n != 2 || max != 3 {
		t.Fatalf("%d/%d", n, max)
	}
}

func TestEmptyErrorValueIsNoError(t *testing.T) {
	for _, v := range []string{`null`, `false`, `""`, `{}`, `[]`} {
		if err := streamErrorFor(`{"error":` + v + `,"choices":[]}`); err != nil {
			t.Errorf("error %s: %v", v, err)
		}
	}
}

// leaks reports a run of 6 or more characters of any form of the key in s.
func leaks(s, key string) string {
	for _, form := range []string{key, url.QueryEscape(key), url.PathEscape(key)} {
		for i := 0; i+6 <= len(form); i++ {
			if strings.Contains(s, form[i:i+6]) {
				return form[i : i+6]
			}
		}
	}
	return ""
}

func TestKeyNeverShownAtAnyOffset(t *testing.T) {
	const key = "sk/ab+cd=efghijklmn"
	for off := 0; off <= 260; off++ {
		pre := strings.Repeat("x", off)
		for _, form := range []string{key, url.QueryEscape(key), url.PathEscape(key)} {
			text := pre + form + " tail"
			q, _ := json.Marshal(text)
			errs := map[string]error{
				"http object": newHTTPError(400, http.Header{}, []byte(`{"error":{"message":`+string(q)+`}}`), key, time.Unix(0, 0)),
				"http text":   newHTTPError(500, http.Header{}, []byte(text), key, time.Unix(0, 0)),
				"http html":   newHTTPError(502, http.Header{}, []byte("<html><title>"+text+"</title></html>"), key, time.Unix(0, 0)),
				"stream obj":  streamErrorForKey(`{"error":{"message":`+string(q)+`}}`, key),
				"stream str":  streamErrorForKey(`{"error":`+string(q)+`}`, key),
			}
			for name, err := range errs {
				var pe *Error
				if !errors.As(err, &pe) {
					t.Fatalf("%s: %v", name, err)
				}
				row := Reason(err)
				final := fmt.Errorf("%w after 10 retries", err).Error()
				for what, s := range map[string]string{"Msg": pe.Msg, "Error": err.Error(), "row": row, "final": final} {
					if l := leaks(s, key); l != "" {
						t.Fatalf("offset %d %s %s leaks %q in %q", off, name, what, l, s)
					}
				}
			}
		}
	}
}

func TestReasonCutKeepsMarkerWhole(t *testing.T) {
	for off := 100; off <= 125; off++ {
		e := &Error{Msg: strings.Repeat("x", off) + "***" + " tail"}
		r := Reason(e)
		if strings.HasSuffix(strings.TrimSuffix(r, "…"), "*") && !strings.Contains(r, "***") {
			t.Fatalf("offset %d: marker cut into %q", off, r[len(r)-8:])
		}
	}
}

func streamErrorForKey(data, key string) error {
	var c chunk
	_ = json.Unmarshal([]byte(data), &c)
	return chunkError(c, key)
}
