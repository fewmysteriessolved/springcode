package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.7.0", "v0.6.0", true}, {"v0.6.10", "v0.6.9", true}, {"v1.0.0", "v0.99.9", true},
		{"v0.6.0", "v0.6.0", false}, {"v0.5.9", "v0.6.0", false}, {"v0.7.0-test.1", "v0.6.0", false}, {"v0.7.0", "dev", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// serve points the package at a local server.
func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	repo, raw := repoURL, rawURL
	repoURL, rawURL = srv.URL, srv.URL+"/raw"
	t.Cleanup(func() { srv.Close(); repoURL, rawURL = repo, raw })
	return srv
}

func TestCheck(t *testing.T) {
	location := "/releases/tag/v0.7.0"
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if location != "" {
			http.Redirect(w, r, location, http.StatusFound)
		}
	})
	ctx := context.Background()
	if tag, err := Check(ctx, "v0.6.0"); tag != "v0.7.0" || err != nil {
		t.Errorf("older: %q, %v", tag, err)
	}
	if tag, err := Check(ctx, "v0.7.0"); tag != "" || err != nil {
		t.Errorf("current: %q, %v", tag, err)
	}
	if _, err := Check(ctx, "dev"); err == nil {
		t.Error("dev build compared")
	}
	location = ""
	if _, err := Check(ctx, "v0.6.0"); err == nil {
		t.Error("no release: no error")
	}
}

// The repository's install.sh replaces the binary, and leaves it alone when
// the checksum is wrong.
func TestInstall(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("install.sh supports macOS and Linux")
	}
	script, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	const binary = "#!/bin/sh\necho spring v0.7.0\n"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "spring", Mode: 0o755, Size: int64(len(binary))})
	_, _ = tw.Write([]byte(binary))
	_ = tw.Close()
	_ = gz.Close()
	sum := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/raw/v0.7.0/install.sh":
			_, _ = w.Write(script)
		case r.URL.Path == "/dl/checksums.txt":
			for _, o := range []string{"darwin", "linux"} {
				for _, a := range []string{"arm64", "amd64"} {
					fmt.Fprintf(w, "%s  spring_%s_%s.tar.gz\n", sum, o, a)
				}
			}
		case strings.HasSuffix(r.URL.Path, ".tar.gz"):
			_, _ = w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	})
	t.Setenv("SPRING_DOWNLOAD_BASE", srv.URL+"/dl")
	exe := filepath.Join(t.TempDir(), "spring")
	write := func() {
		if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string { b, _ := os.ReadFile(exe); return string(b) }

	write()
	if err := install(context.Background(), "v0.7.0", exe); err != nil || read() != binary {
		t.Fatalf("install: %v, binary %q", err, read())
	}
	// The same version again: nothing is downloaded or replaced.
	const current = "#!/bin/sh\necho spring v0.7.0 # kept\n"
	if err := os.WriteFile(exe, []byte(current), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := install(context.Background(), "v0.7.0", exe); err != nil || read() != current {
		t.Fatalf("already current: %v, binary %q", err, read())
	}
	write()
	sum = strings.Repeat("0", 64)
	if err := install(context.Background(), "v0.7.0", exe); err == nil || !strings.Contains(err.Error(), "checksum mismatch") || read() != "old" {
		t.Fatalf("bad checksum: %v, binary %q", err, read())
	}
	if err := install(context.Background(), "v0.8.0", exe); err == nil || read() != "old" {
		t.Fatalf("missing script: %v, binary %q", err, read())
	}
	if err := install(context.Background(), "v0.7.0", exe+"code"); err == nil {
		t.Fatal("installed next to a binary with another name")
	}
}
