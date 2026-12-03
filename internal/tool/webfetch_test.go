package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

func fetchArgs(url string, extra string) json.RawMessage {
	if extra != "" {
		extra = "," + extra
	}
	return json.RawMessage(fmt.Sprintf(`{"url":%q%s}`, url, extra))
}

func runFetch(t *testing.T, c Context, args json.RawMessage) (Result, error) {
	t.Helper()
	if c.Ctx == nil {
		c.Ctx = context.Background()
	}
	return NewWebFetch().Run(c, args)
}

func TestWebFetchMarkdownDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, mdPage)
	}))
	defer srv.Close()
	res, err := runFetch(t, Context{}, fetchArgs(srv.URL, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Output, "# Title\n") || strings.Contains(res.Output, "SECRET") {
		t.Errorf("output %q", res.Output)
	}
	if !strings.Contains(res.Title, srv.URL) || !strings.Contains(res.Title, "text/html") {
		t.Errorf("title %q lacks url or content type", res.Title)
	}
}

func TestWebFetchTextHTMLAndPassthrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/j" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"a":1}`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, mdPage)
	}))
	defer srv.Close()
	res, err := runFetch(t, Context{}, fetchArgs(srv.URL, `"format":"text"`))
	if err != nil || strings.Contains(res.Output, "SECRET") || strings.Contains(res.Output, "<h1>") || !strings.Contains(res.Output, "Title") {
		t.Errorf("text: %q %v", res.Output, err)
	}
	res, err = runFetch(t, Context{}, fetchArgs(srv.URL, `"format":"html"`))
	if err != nil || res.Output != mdPage {
		t.Errorf("html not as is: %q %v", res.Output, err)
	}
	for _, f := range []string{"markdown", "text", "html"} {
		res, err = runFetch(t, Context{}, fetchArgs(srv.URL+"/j", `"format":"`+f+`"`))
		if err != nil || res.Output != `{"a":1}` {
			t.Errorf("json %s: %q %v", f, res.Output, err)
		}
	}
}

func TestWebFetchUnsupportedContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bin" {
			w.Header().Set("Content-Type", "application/pdf")
		} else {
			w.Header().Set("Content-Type", "image/png")
		}
		w.Write([]byte("xx"))
	}))
	defer srv.Close()
	_, err := runFetch(t, Context{}, fetchArgs(srv.URL, ""))
	if err == nil || err.Error() != "Unsupported fetched image content type: image/png" {
		t.Errorf("image: %v", err)
	}
	_, err = runFetch(t, Context{}, fetchArgs(srv.URL+"/bin", ""))
	if err == nil || err.Error() != "Unsupported fetched file content type: application/pdf" {
		t.Errorf("pdf: %v", err)
	}
}

func TestWebFetchTooLarge(t *testing.T) {
	const limit = 5242880
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.URL.Path == "/declared" {
			w.Header().Set("Content-Length", fmt.Sprint(limit+1))
			w.Write([]byte("x"))
			return
		}
		chunk := []byte(strings.Repeat("a", 64*1024))
		for i := 0; i < limit/len(chunk)+2; i++ {
			w.Write(chunk)
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/declared", "/stream"} {
		_, err := runFetch(t, Context{}, fetchArgs(srv.URL+p, ""))
		if err == nil || !strings.Contains(err.Error(), "Response too large (exceeds 5242880 byte limit)") {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestWebFetchTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	_, err := runFetch(t, Context{}, fetchArgs(srv.URL, `"timeout":0.2`))
	if err == nil || err.Error() != "Request timed out" {
		t.Errorf("err %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("did not stop at the timeout")
	}
}

func TestWebFetchTimeoutValidation(t *testing.T) {
	for _, extra := range []string{`"timeout":121`, `"timeout":0`, `"timeout":-1`} {
		_, err := runFetch(t, Context{}, fetchArgs("http://127.0.0.1:1/", extra))
		if err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Errorf("%s: %v", extra, err)
		}
	}
}

func redirectServer(t *testing.T, hops int, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/r%d", &n); err == nil && n < hops {
			http.Redirect(w, r, fmt.Sprintf("/r%d#frag", n+1), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "end")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestWebFetchRedirects(t *testing.T) {
	var hits atomic.Int32
	srv := redirectServer(t, 3, &hits)
	res, err := runFetch(t, Context{}, fetchArgs(srv.URL+"/r0", ""))
	if err != nil || res.Output != "end" || hits.Load() != 4 {
		t.Errorf("3 hops: %q %v hits %d", res.Output, err, hits.Load())
	}
	hits.Store(0)
	srv2 := redirectServer(t, 11, &hits)
	_, err = runFetch(t, Context{}, fetchArgs(srv2.URL+"/r0", ""))
	if err == nil || !strings.Contains(err.Error(), "Too many redirects") {
		t.Errorf("11 hops: %v", err)
	}
	hits.Store(0)
	srv3 := redirectServer(t, 10, &hits)
	if _, err = runFetch(t, Context{}, fetchArgs(srv3.URL+"/r0", "")); err != nil {
		t.Errorf("10 hops should pass: %v", err)
	}
}

func TestWebFetchRedirectChecked(t *testing.T) {
	var denied atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		denied.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "secret")
	}))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/x", http.StatusMovedPermanently)
	}))
	defer src.Close()
	rules := permission.NewRules(nil, permission.Set{Project: []permission.Rule{
		{Action: "webfetch", Resource: target.URL + "/*", Effect: permission.Deny},
	}}, nil)
	c := Context{CheckURL: func(u string) error {
		if rules.Decide(permission.Request{Action: "webfetch", Resources: []string{u}, DenyOnly: true}).Effect == permission.Deny {
			return fmt.Errorf("denied by config")
		}
		return nil
	}}
	_, err := runFetch(t, c, fetchArgs(src.URL, ""))
	if err == nil || !strings.Contains(err.Error(), "denied by config") {
		t.Errorf("err %v", err)
	}
	if denied.Load() != 0 {
		t.Errorf("denied target was requested %d times", denied.Load())
	}
}

func TestWebFetchRefusesBadURLs(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "ftp://x.test/a", "http://user:pw@x.test/", "http://user@x.test/", "not a url", ""} {
		_, err := runFetch(t, Context{}, fetchArgs(u, ""))
		if err == nil {
			t.Errorf("%q accepted", u)
		}
		if _, err := NewWebFetch().Requests(Context{}, fetchArgs(u, "")); err == nil {
			t.Errorf("%q: Requests accepted it", u)
		}
	}
}

func TestWebFetchCloudflareRetry(t *testing.T) {
	var uas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uas = append(uas, r.UserAgent())
		if r.UserAgent() != "springcode" {
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "through")
	}))
	defer srv.Close()
	res, err := runFetch(t, Context{}, fetchArgs(srv.URL, ""))
	if err != nil || res.Output != "through" || len(uas) != 2 {
		t.Fatalf("%q %v %v", res.Output, err, uas)
	}
	if !strings.Contains(uas[0], "Mozilla/5.0") || !strings.Contains(uas[0], "springcode") {
		t.Errorf("first UA %q", uas[0])
	}
}

func TestWebFetchPlain403NotRetried(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := runFetch(t, Context{}, fetchArgs(srv.URL, ""))
	if err == nil || !strings.Contains(err.Error(), "403") || n.Load() != 1 {
		t.Errorf("err %v hits %d", err, n.Load())
	}
}

func TestWebFetchHeadersAndFragment(t *testing.T) {
	var gotPath, gotAccept, gotLang string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAccept, gotLang = r.URL.RequestURI(), r.Header.Get("Accept"), r.Header.Get("Accept-Language")
		w.Header().Set("Content-Type", "text/plain")
	}))
	defer srv.Close()
	want := map[string]string{
		"markdown": "text/markdown;q=1.0, text/x-markdown;q=0.9, text/plain;q=0.8, text/html;q=0.7, */*;q=0.1",
		"text":     "text/plain;q=1.0, text/markdown;q=0.9, text/html;q=0.8, */*;q=0.1",
		"html":     "text/html;q=1.0, application/xhtml+xml;q=0.9, text/plain;q=0.8, text/markdown;q=0.7, */*;q=0.1",
	}
	for f, accept := range want {
		if _, err := runFetch(t, Context{}, fetchArgs(srv.URL+"/p?q=1#section", `"format":"`+f+`"`)); err != nil {
			t.Fatal(err)
		}
		if gotAccept != accept || gotLang != "en-US,en;q=0.9" || gotPath != "/p?q=1" {
			t.Errorf("%s: accept %q lang %q path %q", f, gotAccept, gotLang, gotPath)
		}
	}
	reqs, err := NewWebFetch().Requests(Context{}, fetchArgs("https://x.test/a#frag", ""))
	if err != nil || len(reqs) != 1 || reqs[0].Resources[0] != "https://x.test/a" {
		t.Errorf("requests %+v %v", reqs, err)
	}
}

func TestWebFetchPermission(t *testing.T) {
	reqs, err := NewWebFetch().Requests(Context{}, fetchArgs("https://docs.x.test/a/b?q=1", ""))
	if err != nil || len(reqs) != 1 || reqs[0].Action != "webfetch" {
		t.Fatalf("%+v %v", reqs, err)
	}
	var mode permission.Mode
	manual := permission.NewRules(&mode, permission.Set{}, nil)
	if d := manual.Decide(reqs...); d.Effect != permission.Allow {
		t.Errorf("auto mode: %v", d.Effect)
	}
	mode.SetManual(true)
	d := manual.Decide(reqs...)
	if d.Effect != permission.Ask || len(d.Asks) != 1 {
		t.Fatalf("manual mode: %+v", d)
	}
	if got := d.Asks[0].Save; len(got) != 2 || got[0] != "https://docs.x.test" || got[1] != "https://docs.x.test/*" || !d.Asks[0].CanAlways() {
		t.Errorf("save %v", got)
	}
	deny := permission.NewRules(nil, permission.Set{Project: []permission.Rule{{Action: "webfetch", Resource: "https://docs.x.test/*", Effect: permission.Deny}}}, nil)
	if deny.Decide(reqs...).Effect != permission.Deny {
		t.Error("deny rule did not block")
	}
}

func TestWebFetchSniffsMissingContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil // no sniffing by the server
		if r.URL.Path == "/png" {
			w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
			return
		}
		fmt.Fprint(w, "<html><body><h1>Hi</h1></body></html>")
	}))
	defer srv.Close()
	_, err := runFetch(t, Context{}, fetchArgs(srv.URL+"/png", ""))
	if err == nil || !strings.Contains(err.Error(), "Unsupported fetched image content type: image/png") {
		t.Errorf("png: %v", err)
	}
	res, err := runFetch(t, Context{}, fetchArgs(srv.URL+"/t", ""))
	if err != nil || res.Output != "# Hi" {
		t.Errorf("html: %q %v", res.Output, err)
	}
}
