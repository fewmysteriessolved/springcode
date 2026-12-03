package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// Limits of one webfetch call.
const (
	WebFetchMaxBytes       = 5 * 1024 * 1024
	WebFetchDefaultTimeout = 30
	WebFetchMaxTimeout     = 120
	WebFetchMaxRedirects   = 10
)

const (
	webFetchBrowserUA = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; springcode/1.0"
	webFetchPlainUA   = "springcode"
)

type webFetchTool struct{}

// NewWebFetch returns the webfetch tool.
func NewWebFetch() Tool { return webFetchTool{} }

func (webFetchTool) Name() string { return "webfetch" }

func (webFetchTool) Def() provider.ToolDef { return def("webfetch") }

type webFetchArgs struct {
	URL     string   `json:"url"`
	Format  string   `json:"format"`
	Timeout *float64 `json:"timeout"`
}

// parseWebFetch validates the arguments. The URL is returned as it is
// requested and matched by rules: its fragment is never sent, and would keep
// a rule for the exact URL from matching.
func parseWebFetch(args json.RawMessage) (webFetchArgs, string, time.Duration, error) {
	var a webFetchArgs
	if err := parse(args, &a); err != nil {
		return a, "", 0, err
	}
	switch a.Format {
	case "":
		a.Format = "markdown"
	case "markdown", "text", "html":
	default:
		return a, "", 0, fmt.Errorf("format must be text, markdown or html, not %q", a.Format)
	}
	timeout := time.Duration(WebFetchDefaultTimeout) * time.Second
	if a.Timeout != nil {
		if *a.Timeout <= 0 || *a.Timeout > WebFetchMaxTimeout {
			return a, "", 0, fmt.Errorf("timeout must be above 0 and at most %d seconds", WebFetchMaxTimeout)
		}
		timeout = time.Duration(*a.Timeout * float64(time.Second))
	}
	u, err := checkFetchURL(a.URL)
	return a, u, timeout, err
}

// checkFetchURL drops the fragment and refuses what is not a plain http or
// https URL. Rules match the URL, so https://user@evil.test would slip past a
// rule for https://evil.test/*: credentials are refused.
func checkFetchURL(raw string) (string, error) {
	raw, _, _ = strings.Cut(strings.TrimSpace(raw), "#")
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("URL must use http:// or https://")
	}
	if u.Host == "" {
		return "", errors.New("URL has no host")
	}
	if u.User != nil {
		return "", errors.New("URL must not include credentials")
	}
	return raw, nil
}

func (webFetchTool) Requests(_ Context, args json.RawMessage) ([]permission.Request, error) {
	_, u, _, err := parseWebFetch(args)
	if err != nil {
		return nil, err
	}
	return []permission.Request{{Action: "webfetch", Resources: []string{u}, Save: permission.Site(u)}}, nil
}

func webFetchAccept(format string) string {
	switch format {
	case "text":
		return "text/plain;q=1.0, text/markdown;q=0.9, text/html;q=0.8, */*;q=0.1"
	case "html":
		return "text/html;q=1.0, application/xhtml+xml;q=0.9, text/plain;q=0.8, text/markdown;q=0.7, */*;q=0.1"
	}
	return "text/markdown;q=1.0, text/x-markdown;q=0.9, text/plain;q=0.8, text/html;q=0.7, */*;q=0.1"
}

var errFetchTimeout = errors.New("Request timed out")

func (webFetchTool) Run(c Context, args json.RawMessage) (Result, error) {
	a, u, timeout, err := parseWebFetch(args)
	if err != nil {
		return Result{}, err
	}
	parent := c.Ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	body, ctype, err := fetch(ctx, c, u, a.Format)
	if err != nil {
		if parent.Err() != nil {
			return Result{}, parent.Err()
		}
		if ctx.Err() != nil {
			return Result{}, errFetchTimeout
		}
		return Result{}, err
	}
	out := body
	if strings.Contains(ctype, "text/html") {
		switch a.Format {
		case "markdown":
			out = HTMLToMarkdownCtx(ctx, body)
		case "text":
			out = HTMLToTextCtx(ctx, body)
		}
	}
	if ctx.Err() != nil {
		if parent.Err() != nil {
			return Result{}, parent.Err()
		}
		return Result{}, errFetchTimeout
	}
	return Result{Output: out, Title: fmt.Sprintf("%s (%s, %s)", u, mimeOf(ctype), humanSize(len(body)))}, nil
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

func mimeOf(ctype string) string {
	m, _, _ := strings.Cut(ctype, ";")
	return strings.ToLower(strings.TrimSpace(m))
}

func isTextMime(m string) bool {
	switch {
	case m == "", strings.HasPrefix(m, "text/"):
		return true
	case m == "application/json", m == "application/xml", m == "application/xhtml+xml", m == "application/javascript":
		return true
	}
	return strings.HasSuffix(m, "+json") || strings.HasSuffix(m, "+xml")
}

// fetch gets u and reads its body, retrying once with the plain agent name
// when Cloudflare asks for a challenge.
func fetch(ctx context.Context, c Context, u, format string) (string, string, error) {
	resp, err := follow(ctx, c, u, format, webFetchBrowserUA)
	if err == nil && resp.StatusCode == http.StatusForbidden && resp.Header.Get("cf-mitigated") == "challenge" {
		resp.Body.Close()
		resp, err = follow(ctx, c, u, format, webFetchPlainUA)
	}
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", "", fmt.Errorf("Request failed with status code %d", resp.StatusCode)
	}
	ctype := resp.Header.Get("Content-Type")
	var sniffed []byte
	if mimeOf(ctype) == "" {
		// No type given: judge by the first bytes.
		br := io.LimitReader(resp.Body, 512)
		sniffed, _ = io.ReadAll(br)
		ctype = http.DetectContentType(sniffed)
	}
	switch m := mimeOf(ctype); {
	case strings.HasPrefix(m, "image/") && m != "image/svg+xml" && m != "image/vnd.fastbidsheet":
		return "", "", fmt.Errorf("Unsupported fetched image content type: %s", m)
	case !isTextMime(m):
		return "", "", fmt.Errorf("Unsupported fetched file content type: %s", m)
	}
	tooLarge := fmt.Errorf("Response too large (exceeds %d byte limit)", WebFetchMaxBytes)
	if resp.ContentLength > WebFetchMaxBytes {
		return "", "", tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(WebFetchMaxBytes+1-len(sniffed))))
	if err != nil {
		return "", "", err
	}
	data = append(sniffed, data...)
	if len(data) > WebFetchMaxBytes {
		return "", "", tooLarge
	}
	return strings.ToValidUTF8(string(data), "�"), ctype, nil
}

var redirectStatuses = map[int]bool{301: true, 302: true, 303: true, 307: true, 308: true}

// follow requests u and follows redirects itself, so each target is checked
// against the permission rules before it is requested.
func follow(ctx context.Context, c Context, u, format, ua string) (*http.Response, error) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for redirects := 0; ; redirects++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", webFetchAccept(format))
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		loc := resp.Header.Get("Location")
		if !redirectStatuses[resp.StatusCode] || loc == "" {
			return resp, nil
		}
		resp.Body.Close()
		if redirects >= WebFetchMaxRedirects {
			return nil, fmt.Errorf("Too many redirects (more than %d)", WebFetchMaxRedirects)
		}
		next, err := req.URL.Parse(loc)
		if err != nil {
			return nil, fmt.Errorf("invalid redirect: %v", err)
		}
		if u, err = checkFetchURL(next.String()); err != nil {
			return nil, err
		}
		if c.CheckURL != nil {
			if err := c.CheckURL(u); err != nil {
				return nil, err
			}
		}
	}
}
