package lmstudio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const modelsJSON = `{"models":[
 {"key":"meta/muse-glimmer","type":"llm","max_context_length":131072,"loaded_instances":[{"id":"a","config":{"context_length":16384}}]},
 {"key":"other/idle","type":"llm","max_context_length":4096,"loaded_instances":[]}]}`

func TestLoadedParses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/models" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("bad request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		io.WriteString(w, modelsJSON)
	}))
	defer srv.Close()
	got, err := Loaded(context.Background(), srv.URL+"/v1", "k")
	if err != nil {
		t.Fatal(err)
	}
	if !got["meta/muse-glimmer"] || got["other/idle"] || len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestLoadPosts(t *testing.T) {
	var body, path, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, path, method = string(b), r.URL.Path, r.Method
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	if err := Load(context.Background(), srv.URL+"/v1/", "", "meta/muse-glimmer"); err != nil {
		t.Fatal(err)
	}
	if method != "POST" || path != "/api/v1/models/load" || strings.TrimSpace(body) != `{"model":"meta/muse-glimmer"}` {
		t.Fatalf("%s %s %s", method, path, body)
	}
}

func TestNotLMStudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer srv.Close()
	if IsLMStudio(context.Background(), srv.URL+"/v1", "") {
		t.Fatal("generic server should not be LM Studio")
	}
	nf := httptest.NewServer(http.NotFoundHandler())
	defer nf.Close()
	if IsLMStudio(context.Background(), nf.URL, "") {
		t.Fatal("404 should not be LM Studio")
	}
}

func TestIsLMStudioCached(t *testing.T) {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		io.WriteString(w, modelsJSON)
	}))
	defer srv.Close()
	for i := 0; i < 3; i++ {
		if !IsLMStudio(context.Background(), srv.URL+"/v1", "") {
			t.Fatal("want true")
		}
	}
	if n != 1 {
		t.Fatalf("requests=%d, want 1 (cached)", n)
	}
}

func TestTunnel530OneLine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(530)
		io.WriteString(w, "<html><title>x</title></html>")
	}))
	defer srv.Close()
	want := "Cloudflare tunnel error (530): server unreachable"
	if _, err := Loaded(context.Background(), srv.URL, ""); err == nil || err.Error() != want {
		t.Fatalf("Loaded err=%v", err)
	}
	if err := Load(context.Background(), srv.URL, "", "m"); err == nil || err.Error() != want {
		t.Fatalf("Load err=%v", err)
	}
}

func TestLoadNeverCallsUnload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "unload") {
			t.Errorf("unload called: %s", r.URL.Path)
		}
		io.WriteString(w, modelsJSON)
	}))
	defer srv.Close()
	ctx := context.Background()
	Loaded(ctx, srv.URL, "")
	Load(ctx, srv.URL, "", "other/idle")
	IsLMStudio(ctx, srv.URL, "")
}

func TestIsLMStudioRetriesAfter530(t *testing.T) {
	var mu sync.Mutex
	n, down := 0, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		d := down
		mu.Unlock()
		if d {
			w.WriteHeader(530)
			return
		}
		io.WriteString(w, modelsJSON)
	}))
	defer srv.Close()
	ctx := context.Background()
	if IsLMStudio(ctx, srv.URL, "") || IsLMStudio(ctx, srv.URL, "") {
		t.Fatal("down server must report false")
	}
	if n != 2 {
		t.Fatalf("requests=%d, want 2 (530 not cached)", n)
	}
	mu.Lock()
	down = false
	mu.Unlock()
	if !IsLMStudio(ctx, srv.URL, "") {
		t.Fatal("want true once server is back")
	}
}

func TestIsLMStudioCachesDefinitiveNo(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"other shape": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":[]}`) },
		"404":         http.NotFound,
	} {
		t.Run(name, func(t *testing.T) {
			n := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				h(w, r)
			}))
			defer srv.Close()
			for i := 0; i < 3; i++ {
				if IsLMStudio(context.Background(), srv.URL, "") {
					t.Fatal("want false")
				}
			}
			if n != 1 {
				t.Fatalf("requests=%d, want 1 (cached)", n)
			}
		})
	}
}
