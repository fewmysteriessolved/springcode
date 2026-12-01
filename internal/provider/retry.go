package provider

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Class says what to do about a failed request.
type Class int

const (
	// Fatal is not retried: the request itself or the account is at fault.
	Fatal Class = iota
	// Retryable may work when sent again.
	Retryable
	// Unreachable means this machine has no network path to the server
	// (DNS failure, no route, network down).
	Unreachable
	// Timeout is a request that waited too long.
	Timeout
	// Overflow is a request too large for the model's context.
	Overflow
)

func (c Class) String() string {
	if c < 0 || int(c) >= len(classNames) {
		return "unknown"
	}
	return classNames[c]
}

var classNames = [...]string{"fatal", "retryable", "unreachable", "timeout", "overflow"}

// Error is a failure of the server or of its stream. Msg is the one line
// shown to the user (never containing the API key); Err is the cause, if any.
type Error struct {
	Status     int // HTTP status, 0 for a failure inside a stream
	Msg        string
	RetryAfter time.Duration // the server's wish, 0 when it gave none
	Class      Class
	Err        error
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Err }

// Classify says how err should be handled. A provider.Error carries its own
// class; other errors are transport failures. A cancelled context is not an
// error class: it is Fatal here, and callers check their context first.
func Classify(err error) Class {
	if err == nil {
		return Fatal
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Class
	}
	return classifyTransport(err)
}

// classifyTransport classifies a failure that has no HTTP answer.
func classifyTransport(err error) Class {
	if errors.Is(err, context.Canceled) {
		return Fatal
	}
	var ua x509.UnknownAuthorityError
	var he x509.HostnameError
	var ce x509.CertificateInvalidError
	var ue *url.Error
	msg := err.Error()
	switch {
	case errors.As(err, &ua), errors.As(err, &he), errors.As(err, &ce),
		strings.Contains(msg, "tls: failed to verify certificate"), strings.Contains(msg, "x509:"):
		return Fatal
	case strings.Contains(msg, "invalid header field"):
		return Fatal
	case errors.Is(err, bufio.ErrTooLong):
		return Fatal
	case errors.As(err, &ue) && (ue.Op == "parse" || strings.Contains(ue.Err.Error(), "unsupported protocol scheme") ||
		strings.Contains(ue.Err.Error(), "no Host in request URL")):
		return Fatal
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return Unreachable
	}
	for _, e := range []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN} {
		if errors.Is(err, e) {
			return Unreachable
		}
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return Timeout
	}
	return Retryable
}

// ---- classification of failures the server reported (after opencode) ----

func compileAll(ps ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(ps))
	for i, p := range ps {
		out[i] = regexp.MustCompile(`(?i)` + p)
	}
	return out
}

func setOf(ss ...string) map[string]bool {
	m := map[string]bool{}
	for _, s := range ss {
		m[s] = true
	}
	return m
}

var overflowPatterns = compileAll(
	`prompt is too long`,
	`input is too long for (?:the )?(?:requested|selected) model`,
	`too large for the model'?s configured input limit`,
	`input tokens exceeds? the model'?s? context limit`,
	`exceeded this model context window limit`,
	`exceeds the context window`,
	`exceeds (?:the )?(?:model'?s )?maximum context length(?: of [\d,]+ tokens?|\s*\([\d,]+\))`,
	`input token count.*exceeds the maximum`,
	`number of input tokens exceeds maximum length`,
	`tokens in request more than max tokens allowed`,
	`maximum prompt length is \d+`,
	`reduce the length of the messages`,
	`requested input length \d+ exceeds maximum input length`,
	`maximum context length is \d+ tokens`,
	`exceeds (?:the )?maximum allowed input length of [\d,]+ tokens?`,
	`input(?: \(\d+ tokens\))? is longer than the model'?s context length`,
	`exceeds the limit of \d+`,
	`exceeds the available context size`,
	`greater than the context length`,
	"`inputs` tokens \\+ `max_new_tokens` must be <= \\d+",
	`context window exceeds limit`,
	`context window exceeded`,
	`exceeded model token limit`,
	`context[_ ]length[_ ]exceeded`,
	`context length is only \d+ tokens`,
	`input length.*exceeds.*context length`,
	`prompt (?:too long|exceeds max length|超长)`,
	`too large for model with \d+ maximum context length`,
	`prompt has [\d,]+ tokens?, but the configured context size is [\d,]+ tokens?`,
	`model_context_window_exceeded`,
	`range of input length should be`,
	`too many tokens`,
	`token limit exceeded`,
	`request_too_large`,
)

var (
	payloadPatterns = compileAll(`request entity too large`, `payload too large`, `request too large`)
	// Throttles that wear an overflow phrase.
	overflowExclusions = compileAll(
		`rate limit`,
		`too many requests`,
		`max[_ ]tokens must be less than`,
		`too many tokens(?: per day)?, please wait`,
	)
	// These two are anchored: they match the bare message or body, not the
	// line shown ("HTTP 400: ...").
	noBodyOverflow = regexp.MustCompile(`(?i)^4(?:00|13)\s*(status code)?\s*\(no body\)`)
	anchoredExcl   = regexp.MustCompile(`(?i)^(throttling error|service unavailable):`)
	// Local servers (LM Studio, llama.cpp) word their overflow their own way;
	// on any 4xx and 500, and in a stream.
	localOverflow = compileAll(`model is loaded with context length of only`, `context size has been exceeded`,
		`exceed_context_size_error`, `prompt too long`)

	quotaCodes = setOf("insufficient_quota", "usage_not_included", "billing_error", "gousagelimiterror",
		"budgetlimiterror", "freeusagelimiterror", "creditlimitexceeded")
	authCodes   = setOf("authentication_error", "permission_error", "permission_denied", "api_key_invalid")
	serverCodes = setOf("api_error", "internal_error", "internalserverexception", "modelstreamerrorexception",
		"overloaded_error", "server_error", "server_is_overloaded", "slow_down", "serviceunavailableexception")
	invalidCodes = setOf("model_not_found", "invalid_prompt", "invalid_request", "invalid_request_error", "validationexception")
	policyCodes  = setOf("content_filter", "content_moderation", "responsibleaipolicyviolation", "content_policy_violation",
		"image_content_policy_violation", "cyber_policy", "refusal", "datainspectionfailed", "moderation_blocked",
		"safety", "prohibited_content", "blocklist", "image_safety", "content_blocked")

	gatewayLabel  = regexp.MustCompile(`^[^:\n]+: \[([A-Za-z0-9_.-]+)\]`)
	authText      = regexp.MustCompile(`(?i)incorrect api key provided`)
	rateLimitText = regexp.MustCompile(`(?i)rate increased too quickly|rate[-_\s]?limit|too[_\s]?many[_\s]?requests`)
	// quotaText is opencode's QUOTA_TEXT without its two look-behinds, which
	// quotaMatch does by hand.
	quotaText = regexp.MustCompile(`(?i)insufficient[-_\s]?(?:quota|balance)|budget exceeded|usage limit|package has expired|plan does not yet include`)
	quotaExc  = regexp.MustCompile(`(?i)quota[-_\s]?exceeded`)
	limitExh  = regexp.MustCompile(`(?i)limit exhausted`)
	tokenPre  = regexp.MustCompile(`(?i)token_$`)
	ratePre   = regexp.MustCompile(`(?i)rate[-_\s]?$`)

	policyText = regexp.MustCompile(`(?i)violating our usage policy|blocked by content filtering policy|content[-_\s]?policy|rejected (?:as a result of our|by the) safety system|detected potentially unsafe or sensitive content|rejected in accordance with our terms of use`)
	serverText = regexp.MustCompile(`(?i)\b(?:try again|(?:please |you can )?retry (?:the |this |your )?request|try (?:the |this |your )?request again|(?:currently |temporarily )?at capacity|overloaded|temporarily unavailable|service[-_\s]?unavailable|(?:server|internal)[-_\s]?error|server (?:is )?busy|provider returned (?:an )?error|resource[-_\s]?exhausted|upstream (?:connect|connection|request)|request buffer limit while retrying upstream)\b`)
)

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// excluded: a throttle that wears an overflow phrase.
func excluded(text string, bare []string) bool {
	if anyMatch(overflowExclusions, text) {
		return true
	}
	for _, b := range bare {
		if anchoredExcl.MatchString(b) {
			return true
		}
	}
	return false
}

func isContextOverflow(text string, bare []string) bool {
	if excluded(text, bare) {
		return false
	}
	if anyMatch(overflowPatterns, text) {
		return true
	}
	for _, b := range bare {
		if noBodyOverflow.MatchString(b) {
			return true
		}
	}
	return false
}

// quotaMatch is QUOTA_TEXT: account caps, but not a token or rate throttle.
func quotaMatch(text string) bool {
	if quotaText.MatchString(text) {
		return true
	}
	for _, loc := range quotaExc.FindAllStringIndex(text, -1) {
		if !tokenPre.MatchString(text[:loc[0]]) {
			return true
		}
	}
	for _, loc := range limitExh.FindAllStringIndex(text, -1) {
		if !ratePre.MatchString(text[:loc[0]]) {
			return true
		}
	}
	return false
}

func anyIn(set map[string]bool, codes []string) bool {
	for _, c := range codes {
		if set[c] {
			return true
		}
	}
	return false
}

func hasCode(codes []string, want ...string) bool {
	for _, c := range codes {
		for _, w := range want {
			if c == w {
				return true
			}
		}
	}
	return false
}

// classifyFailure follows opencode's order: overflow, payload too large,
// content policy, quota, authentication, rate limit, server, other 4xx.
// status is 0 for a failure inside a stream; codes are lower case; message
// is the line shown and text everything the server said.
func classifyFailure(status int, codes []string, message, text string, bare []string) Class {
	clientScoped := status == 0 || (status >= 400 && status < 500)
	throttled := status == 429 || hasCode(codes, "throttlingexception")
	if clientScoped && (hasCode(codes, "context_length_exceeded", "model_context_window_exceeded", "request_too_large") ||
		(!throttled && isContextOverflow(text, bare))) {
		return Overflow
	}
	if (clientScoped || status == 500) && !throttled && !excluded(text, bare) &&
		(hasCode(codes, "exceed_context_size_error") || anyMatch(localOverflow, text)) {
		return Overflow
	}
	if status == 413 || anyMatch(payloadPatterns, text) {
		return Overflow
	}
	if anyIn(policyCodes, codes) || (clientScoped && policyText.MatchString(message)) {
		return Fatal
	}
	if status == 402 || anyIn(quotaCodes, codes) || (status == 429 && quotaMatch(text)) {
		return Fatal
	}
	if status == 401 || status == 403 || anyIn(authCodes, codes) || (status == 400 && authText.MatchString(text)) {
		return Fatal
	}
	if status == 429 || rateLimitText.MatchString(text) {
		return Retryable
	}
	for _, c := range codes {
		if strings.Contains(c, "rate_limit") || c == "too_many_requests" || c == "throttlingexception" {
			return Retryable
		}
	}
	if status == 408 || status == 425 || status >= 500 {
		return Retryable
	}
	if status < 400 { // a status that contradicts them keeps server codes and words out
		if (!anyIn(invalidCodes, codes) && serverText.MatchString(text)) || anyIn(serverCodes, codes) {
			return Retryable
		}
		for _, c := range codes {
			if strings.Contains(c, "exhausted") || strings.Contains(c, "unavailable") {
				return Retryable
			}
		}
	}
	if anyIn(invalidCodes, codes) || (status >= 400 && status < 500) {
		return Fatal
	}
	return Retryable // unrecognized failures arrive in unpredictable shapes
}

// bodyCodes are the error codes of a decoded JSON body, lower case.
func bodyCodes(v any) []string {
	var out []string
	add := func(x any) {
		switch s := x.(type) {
		case string:
			out = append(out, strings.ToLower(s))
		case float64:
			out = append(out, strconv.FormatFloat(s, 'f', -1, 64))
		}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	add(obj["code"])
	add(obj["error_type"])
	if e, ok := obj["error"].(map[string]any); ok {
		add(e["code"])
		add(e["type"])
		add(e["status"])
		add(e["error_type"])
		if ds, ok := e["details"].([]any); ok {
			for _, d := range ds {
				if m, ok := d.(map[string]any); ok {
					add(m["reason"])
				}
			}
		}
		if in, ok := e["innererror"].(map[string]any); ok {
			add(in["code"])
		}
		if md, ok := e["metadata"].(map[string]any); ok {
			add(md["error_type"])
		}
	}
	return out
}

func codesOf(raw []byte, message string) []string {
	var v any
	var codes []string
	if json.Unmarshal(raw, &v) == nil {
		codes = bodyCodes(v)
	}
	if m := gatewayLabel.FindStringSubmatch(message); m != nil {
		codes = append(codes, strings.ToLower(m[1]))
	}
	return codes
}

// ---- building errors ----

var (
	authHeaderRe = regexp.MustCompile(`(?i)authorization\s*[:=]?\s*(?:bearer\s+)?\S+`)
	bearerRe     = regexp.MustCompile(`(?i)bearer\s+\S+`)
)

// redact removes the API key (as is and escaped for a URL) and any
// Authorization header or bearer token from s. A key shorter than 8
// characters is not looked for in text: it would hit ordinary words.
func redact(s, key string) string {
	if len(key) >= 8 {
		for _, k := range []string{key, url.QueryEscape(key), url.PathEscape(key)} {
			s = strings.ReplaceAll(s, k, "***")
		}
	}
	s = authHeaderRe.ReplaceAllString(s, "***")
	return bearerRe.ReplaceAllString(s, "***")
}

// bareOf are the message and the body as the server wrote them, for the
// patterns that must match from their start.
func bareOf(body []byte) []string {
	out := []string{strings.TrimSpace(string(body))}
	var v struct {
		Message string `json:"message"`
		Error   any    `json:"error"`
	}
	if json.Unmarshal(body, &v) == nil {
		switch e := v.Error.(type) {
		case string:
			out = append(out, e)
		case map[string]any:
			if m, ok := e["message"].(string); ok {
				out = append(out, m)
			}
		}
		if v.Message != "" {
			out = append(out, v.Message)
		}
	}
	return out
}

// newHTTPError is the Error for a non-200 answer. It is classified on what
// the server said; only what is stored and shown is redacted.
func newHTTPError(status int, h http.Header, body []byte, key string, now time.Time) error {
	raw := OneLine(status, body)
	msg := OneLine(status, []byte(redact(string(body), key)))
	class := classifyFailure(status, codesOf(body, raw), raw, raw+"\n"+string(body), bareOf(body))
	if (status == 400 || status == 413) && len(strings.TrimSpace(string(body))) == 0 {
		class = Overflow // opencode: a bare "400 (no body)" is an overflow
	}
	return &Error{Status: status, Msg: redact(msg, key), RetryAfter: ParseRetryAfter(h, now), Class: class}
}

// emptyValue is a stream chunk's "error" that says nothing: null, false,
// "", {} or [].
func emptyValue(raw json.RawMessage) bool {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return len(raw) == 0
	}
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return strings.TrimSpace(x) == ""
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

// chunkError is the Error of a stream chunk that carries an "error" (an
// object or a string); nil when it has none. A numeric code from 400 to 599
// is the status, as OpenRouter sends it.
func chunkError(c chunk, key string) error {
	raw := c.Error
	if emptyValue(raw) {
		return nil
	}
	var msg string
	var codes []string
	status := 0
	var obj struct {
		Message string          `json:"message"`
		Code    json.RawMessage `json:"code"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		msg = obj.Message
		status = numericStatus(obj.Code)
		codes = codesOf([]byte(`{"error":`+string(raw)+`}`), "")
	} else {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			msg = s
		} else {
			msg = string(raw)
		}
	}
	shownMsg := shown(msg, key, 200)
	msg = strings.Join(strings.Fields(msg), " ")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200])
	}
	if msg == "" {
		msg = "stream error"
	}
	codes = append(codes, codesOf(nil, msg)...)
	class := classifyFailure(status, codes, msg, msg+"\n"+string(raw), []string{msg})
	if shownMsg == "" {
		shownMsg = "stream error"
	}
	return &Error{Status: status, Msg: shownMsg, Class: class}
}

// shown is server text made fit to show: redacted first, then cut, so a key
// can't straddle the cut, and on one line.
func shown(s, key string, limit int) string {
	s = strings.Join(strings.Fields(redact(s, key)), " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit])
	}
	return s
}

// numericStatus is a stream error's code when it is a number (or a numeric
// string) from 400 to 599. 0 else.
func numericStatus(raw json.RawMessage) int {
	var n int
	if json.Unmarshal(raw, &n) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0
		}
		v, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return 0
		}
		n = v
	}
	if n < 400 || n > 599 {
		return 0
	}
	return n
}

// streamBroke wraps a failure of reading the stream.
func streamBroke(err error, key string) error {
	if err == nil {
		return nil
	}
	var pe *Error
	if errors.As(err, &pe) {
		return err
	}
	return &Error{Msg: redact(err.Error(), key), Class: classifyTransport(err), Err: err}
}

// ---- Retry-After ----

const (
	maxRetryAfter    = 15 * time.Minute
	absurdRetryAfter = 24 * time.Hour
)

// ParseRetryAfter reads the server's wish from retry-after-ms, then
// Retry-After (seconds or an HTTP date). Negative, unparsable and absurd
// values (over a day) give 0; the rest is capped at 15 minutes.
func ParseRetryAfter(h http.Header, now time.Time) time.Duration {
	if v := strings.TrimSpace(h.Get("Retry-After-Ms")); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil {
			return retryDur(ms / 1000)
		}
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if s, err := strconv.ParseFloat(v, 64); err == nil {
		return retryDur(s)
	}
	if t, err := http.ParseTime(v); err == nil {
		return retryDur(t.Sub(now).Seconds())
	}
	return 0
}

func retryDur(sec float64) time.Duration {
	if math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec > absurdRetryAfter.Seconds() {
		return 0
	}
	return min(time.Duration(sec*float64(time.Second)), maxRetryAfter)
}

// ---- backoff ----

const (
	maxRetries    = 10
	maxTimeouts   = 3
	unreachWindow = time.Hour
	unreachGapMax = 30 * time.Second
	generalGapMax = 10 * time.Second
	firstDelay    = 2 * time.Second
)

// Backoff decides the waits between the attempts of one request. Use a
// fresh one for each request.
type Backoff struct {
	retries, timeouts int // the general allowance spent
	unreach           int
	firstUnreach      time.Time
	attempt, limit    int // of the last Next
}

// Next says how long to wait before sending err's request again, or false
// when it must not be sent again: a fatal or overflow error, or no attempts
// left. Delays are 2, 4, 8, then 10 s; at most 10 retries; timeouts at most
// 3; when the network is unreachable 2 s doubling to 30 s for an hour, on a
// count of its own. jitter returns [0,1) and scales the wait by 0.8 to 1.2;
// nil means no jitter. A server's Retry-After is a minimum, capped at 15
// minutes.
func (b *Backoff) Next(err error, now time.Time, jitter func() float64) (time.Duration, bool) {
	if err == nil {
		return 0, false
	}
	factor := 1.0
	if jitter != nil {
		factor = 0.8 + 0.4*min(max(jitter(), 0), 1)
	}
	class := Classify(err)
	switch class {
	case Retryable, Timeout:
		if b.retries >= maxRetries || (class == Timeout && b.timeouts >= maxTimeouts) {
			return 0, false
		}
		d := min(firstDelay<<b.retries, generalGapMax)
		d = time.Duration(float64(d) * factor)
		var pe *Error
		if errors.As(err, &pe) && pe.RetryAfter > 0 {
			d = max(d, min(pe.RetryAfter, maxRetryAfter))
		}
		b.retries++
		if class == Timeout {
			b.timeouts++
		}
		b.attempt, b.limit = b.retries, maxRetries
		if class == Timeout {
			b.attempt, b.limit = b.timeouts, maxTimeouts
		}
		return d, true
	case Unreachable:
		if b.unreach == 0 {
			b.firstUnreach = now
		} else if now.Sub(b.firstUnreach) > unreachWindow {
			return 0, false
		}
		d := min(firstDelay<<min(b.unreach, 5), unreachGapMax)
		d = min(time.Duration(float64(d)*factor), unreachGapMax)
		b.unreach++
		b.attempt, b.limit = b.unreach, 0
		return d, true
	}
	return 0, false
}

// Attempt is the number of the retry Next allowed last and how many the
// allowance has (max is 0 while the network is unreachable: no fixed number).
func (b *Backoff) Attempt() (n, max int) { return b.attempt, b.limit }

// Retries is how many retries Next has allowed so far.
func (b *Backoff) Retries() int { return b.retries + b.unreach }

// Reason is err as one short line for the retry row: control characters
// and runs of space cleaned, never an Authorization header or bearer token,
// at most 120 characters.
func Reason(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, redact(err.Error(), ""))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		// Not in the middle of a "***" marker.
		s = strings.TrimRight(string(r[:119]), "*") + "…"
	}
	return s
}
