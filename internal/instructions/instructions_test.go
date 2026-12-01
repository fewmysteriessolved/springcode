package instructions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/project"
)

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// repo is a project root with a .git folder, and a folder under it.
func repo(t *testing.T, sub ...string) project.Project {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(append([]string{root}, sub...)...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return project.Find(dir)
}

func paths(fs []File) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func load(t *testing.T, l *Loader) ([]File, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return l.Load(ctx)
}

func TestGlobalFirstWins(t *testing.T) {
	p := repo(t)
	g := t.TempDir()
	a := write(t, filepath.Join(g, "a", "AGENTS.md"), "spring")
	write(t, filepath.Join(g, "b", "AGENTS.md"), "open")
	c := write(t, filepath.Join(g, "c", "CLAUDE.md"), "claude")
	files, notes := load(t, &Loader{Global: []string{a, filepath.Join(g, "b", "AGENTS.md"), c}, Project: p})
	eq(t, paths(files), []string{a})
	if files[0].Content != "spring" || len(notes) != 0 {
		t.Fatalf("%+v %v", files, notes)
	}
	// The first that exists: the missing one is passed over.
	files, _ = load(t, &Loader{Global: []string{filepath.Join(g, "none", "AGENTS.md"), filepath.Join(g, "b", "AGENTS.md"), c}, Project: p})
	eq(t, paths(files), []string{filepath.Join(g, "b", "AGENTS.md")})
}

func TestClaudeFallback(t *testing.T) {
	p := repo(t, "pkg")
	root := p.Root
	// root has both: AGENTS.md only. pkg has only CLAUDE.md.
	write(t, filepath.Join(root, "AGENTS.md"), "root agents")
	write(t, filepath.Join(root, "CLAUDE.md"), "root claude")
	write(t, filepath.Join(p.Dir, "CLAUDE.md"), "pkg claude")
	files, _ := load(t, &Loader{Project: p})
	eq(t, paths(files), []string{filepath.Join(p.Dir, "CLAUDE.md"), filepath.Join(root, "AGENTS.md")})
	// The global stand-in.
	g := write(t, filepath.Join(t.TempDir(), ".claude", "CLAUDE.md"), "global claude")
	files, _ = load(t, &Loader{Global: []string{filepath.Join(filepath.Dir(g), "..", "AGENTS.md"), g}, Project: repo(t)})
	eq(t, paths(files), []string{g})
}

func TestExactNames(t *testing.T) {
	p := repo(t)
	write(t, filepath.Join(p.Dir, "agents.md"), "lower")
	write(t, filepath.Join(p.Dir, "claude.md"), "lower")
	files, _ := load(t, &Loader{Project: p})
	if len(files) != 0 {
		t.Fatalf("read %v", paths(files))
	}
	g := t.TempDir()
	write(t, filepath.Join(g, "agents.md"), "lower")
	files, _ = load(t, &Loader{Global: []string{filepath.Join(g, "AGENTS.md")}, Project: p})
	if len(files) != 0 {
		t.Fatalf("global read %v", paths(files))
	}
}

func TestWalkStopsAtRoot(t *testing.T) {
	outer := t.TempDir()
	write(t, filepath.Join(outer, "AGENTS.md"), "above the root")
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "AGENTS.md"), "root")
	dir := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files, _ := load(t, &Loader{Project: project.Find(dir)})
	eq(t, paths(files), []string{filepath.Join(root, "AGENTS.md")})
}

func TestNearestFirst(t *testing.T) {
	p := repo(t, "a", "b")
	g := write(t, filepath.Join(t.TempDir(), "AGENTS.md"), "g")
	r := write(t, filepath.Join(p.Root, "AGENTS.md"), "r")
	m := write(t, filepath.Join(p.Root, "a", "AGENTS.md"), "m")
	n := write(t, filepath.Join(p.Dir, "AGENTS.md"), "n")
	files, _ := load(t, &Loader{Global: []string{g}, Project: p})
	eq(t, paths(files), []string{g, n, m, r})
	want := "Instructions from: " + g + "\ng\n\nInstructions from: " + n + "\nn\n\nInstructions from: " + m + "\nm\n\nInstructions from: " + r + "\nr"
	if got := Render(files); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if Render(nil) != "" {
		t.Fatal("no files, no text")
	}
}

func TestGlobalMetOnTheWalkIsUsedOnce(t *testing.T) {
	p := repo(t, "a")
	g := write(t, filepath.Join(p.Root, "AGENTS.md"), "g")
	files, _ := load(t, &Loader{Global: []string{g}, Project: p})
	eq(t, paths(files), []string{g})
}

func TestPatterns(t *testing.T) {
	p := repo(t, "a", "b")
	root := p.Root
	one := write(t, filepath.Join(root, "docs", "one.md"), "1")
	two := write(t, filepath.Join(root, "docs", "deep", "two.md"), "2")
	write(t, filepath.Join(root, "docs", "skip.txt"), "x")
	write(t, filepath.Join(root, "node_modules", "pkg", "n.md"), "n")
	write(t, filepath.Join(root, ".git", "g.md"), "g")
	up := write(t, filepath.Join(root, "RULES.md"), "rules") // found upward from a/b
	home, _ := os.UserHomeDir()
	hm := write(t, filepath.Join(home, "notes", "h.md"), "home")
	abs := write(t, filepath.Join(t.TempDir(), "abs.md"), "abs")

	src := func(ps ...string) []Source {
		var out []Source
		for _, s := range ps {
			out = append(out, Source{Pattern: s})
		}
		return out
	}
	cases := []struct {
		name    string
		sources []Source
		want    []string
	}{
		{"upward", src("RULES.md"), []string{up}},
		{"glob", src("docs/*.md"), []string{one}},
		{"doublestar", src("docs/**/*.md"), []string{two, one}},
		{"home", src("~/notes/*.md"), []string{hm}},
		{"absolute", src(abs), []string{abs}},
		{"absolute glob", src(filepath.Dir(abs) + "/**/*.md"), []string{abs}},
		{"order and once", src("docs/one.md", "RULES.md", "docs/*.md"), []string{one, up}},
		{"braces", src("docs/{one,deep/two}.md"), []string{two, one}},
		{"no match", src("nothing/*.md"), nil},
	}
	for _, c := range cases {
		files, notes := load(t, &Loader{Project: p, Sources: c.sources})
		eq(t, paths(files), c.want)
		if len(notes) != 0 {
			t.Fatalf("%s: %v", c.name, notes)
		}
	}
}

func TestPatternDoesNotLeaveTheRoot(t *testing.T) {
	outer := t.TempDir()
	write(t, filepath.Join(outer, "secret.md"), "secret")
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := project.Find(root)
	files, notes := load(t, &Loader{Project: p, Sources: []Source{{Pattern: "../secret.md"}}})
	if len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "leaves the project") {
		t.Fatalf("%v %v", paths(files), notes)
	}
	// An absolute path is allowed.
	files, _ = load(t, &Loader{Project: p, Sources: []Source{{Pattern: filepath.Join(outer, "secret.md")}}})
	if len(files) != 1 {
		t.Fatal("absolute path refused")
	}
}

func TestGlobLimits(t *testing.T) {
	p := repo(t)
	for i := 0; i < 205; i++ {
		write(t, filepath.Join(p.Root, "many", "f"+strings.Repeat("x", i%3)+string(rune('a'+i%26))+string(rune('a'+i/26))+".md"), "x")
	}
	files, notes := load(t, &Loader{Project: p, Sources: []Source{{Pattern: "many/**/*.md"}}})
	if len(files) != 200 || len(notes) != 1 || !strings.Contains(notes[0], "200") {
		t.Fatalf("%d files, notes %v", len(files), notes)
	}
}

func TestEmptyAndOddContent(t *testing.T) {
	p := repo(t, "a", "b", "c", "d")
	write(t, filepath.Join(p.Root, "AGENTS.md"), " \n\t\n")
	write(t, filepath.Join(p.Root, "a", "AGENTS.md"), "ok \xff bad\x00nul\x1b[31m\r\nline\ttab\n")
	files, notes := load(t, &Loader{Project: p})
	if len(files) != 1 || len(notes) != 0 {
		t.Fatalf("%v %v", paths(files), notes)
	}
	if got, want := files[0].Content, "ok � badnul[31m\nline\ttab"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestBigAndOddFiles(t *testing.T) {
	p := repo(t, "a", "b")
	write(t, filepath.Join(p.Root, "AGENTS.md"), strings.Repeat("x", 1<<20+1))
	if err := os.Mkdir(filepath.Join(p.Root, "a", "AGENTS.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.Dir, "AGENTS.md"), strings.Repeat("y", 1<<20))
	files, notes := load(t, &Loader{Project: p})
	if len(files) != 1 || len(files[0].Content) != 1<<20 {
		t.Fatalf("%v", paths(files))
	}
	if len(notes) != 2 || !strings.Contains(notes[0]+notes[1], "too large") || !strings.Contains(notes[0]+notes[1], "not a regular file") {
		t.Fatalf("%v", notes)
	}
	// Once per file and reason.
	_, notes = load(t, &Loader{Project: p})
	_ = notes
}

func TestNotesOnce(t *testing.T) {
	p := repo(t)
	write(t, filepath.Join(p.Root, "AGENTS.md"), strings.Repeat("x", 1<<20+1))
	l := &Loader{Project: p}
	_, n1 := load(t, l)
	_, n2 := load(t, l)
	if len(n1) != 1 || len(n2) != 0 {
		t.Fatalf("%v then %v", n1, n2)
	}
}

func TestEachFileOnce(t *testing.T) {
	p := repo(t, "a")
	r := write(t, filepath.Join(p.Root, "AGENTS.md"), "r")
	link := filepath.Join(p.Dir, "AGENTS.md")
	if err := os.Symlink(r, link); err != nil {
		t.Fatal(err)
	}
	// The same file by the configured list, too.
	files, notes := load(t, &Loader{Project: p, Sources: []Source{{Pattern: "AGENTS.md"}, {Pattern: r}}})
	eq(t, paths(files), []string{link})
	if len(notes) != 0 {
		t.Fatal(notes)
	}
}

func TestLinkOutOfTheProject(t *testing.T) {
	p := repo(t)
	out := write(t, filepath.Join(t.TempDir(), "elsewhere.md"), "secret")
	if err := os.Symlink(out, filepath.Join(p.Root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	files, notes := load(t, &Loader{Project: p})
	if len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "outside the project") {
		t.Fatalf("%v %v", paths(files), notes)
	}
	// A global file may be a link.
	g := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.Symlink(out, g); err != nil {
		t.Fatal(err)
	}
	files, _ = load(t, &Loader{Global: []string{g}, Project: repo(t)})
	if len(files) != 1 {
		t.Fatal("global link refused")
	}
}

func TestFIFO(t *testing.T) {
	p := repo(t)
	if err := mkfifo(filepath.Join(p.Root, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		files, notes := load(t, &Loader{Project: p})
		if len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "not a regular file") {
			t.Errorf("%v %v", paths(files), notes)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited on a FIFO")
	}
}

func serve(t *testing.T, h http.HandlerFunc) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func TestURL(t *testing.T) {
	var gotAuth, gotQuery string
	var mu sync.Mutex
	ok := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			mu.Lock()
			gotAuth, gotQuery = r.Header.Get("Authorization"), r.URL.RawQuery
			mu.Unlock()
		}
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("remote rules"))
		case "/nul":
			w.Write([]byte("a\x00b"))
		case "/big":
			w.Write([]byte(strings.Repeat("x", 1<<20+1)))
		case "/slow":
			time.Sleep(700 * time.Millisecond)
			w.Write([]byte("late"))
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/ftp":
			http.Redirect(w, r, "ftp://example.com/x", http.StatusFound)
		case "/hop":
			http.Redirect(w, r, "/ok", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	p := repo(t)
	l := &Loader{Project: p, timeout: 300 * time.Millisecond, Sources: []Source{
		{Pattern: ok + "/ok?token=secret"}, {Pattern: ok + "/missing?token=secret"}, {Pattern: ok + "/slow"},
		{Pattern: ok + "/nul"}, {Pattern: ok + "/big"}, {Pattern: ok + "/loop"}, {Pattern: ok + "/ftp"}, {Pattern: ok + "/hop"},
		{Pattern: "ftp://example.com/x"},
	}}
	l.Start(context.Background())
	files, notes := load(t, l)
	// /hop redirects to /ok: the text is the same, the path as written.
	eq(t, paths(files), []string{ok + "/ok", ok + "/hop"})
	if files[0].Content != "remote rules" || files[1].Content != "remote rules" {
		t.Fatalf("%+v", files)
	}
	all := strings.Join(notes, "\n")
	for _, want := range []string{"/missing", "404", "/slow", "timed out", "/nul", "/big", "too large", "/loop", "/ftp", "ftp://example.com/x"} {
		if !strings.Contains(all, want) {
			t.Fatalf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all+Render(files), "secret") || strings.Contains(all, "token") {
		t.Fatalf("the query is shown:\n%s", all)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotAuth != "" || gotQuery == "" {
		t.Fatalf("auth %q query %q", gotAuth, gotQuery)
	}
	// Notes come once.
	if _, n := load(t, l); len(n) != 0 {
		t.Fatalf("again: %v", n)
	}
}

func TestURLFetchedOnce(t *testing.T) {
	var n int
	u := serve(t, func(w http.ResponseWriter, r *http.Request) { n++; w.Write([]byte("x")) })
	l := &Loader{Project: repo(t), Sources: []Source{{Pattern: u}}}
	l.Start(context.Background())
	load(t, l)
	load(t, l)
	if n != 1 {
		t.Fatalf("%d fetches", n)
	}
}

func TestURLWaitsBoundedWithoutStart(t *testing.T) {
	u := serve(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("lazy")) })
	files, _ := load(t, &Loader{Project: repo(t), Sources: []Source{{Pattern: u}}})
	if len(files) != 1 {
		t.Fatal("Load fetches when Start was not called")
	}
}

func TestWrittenNamesTheNote(t *testing.T) {
	l := &Loader{Project: repo(t), Sources: []Source{{Pattern: "http://127.0.0.1:1/SECRETVALUE", Written: "{env:URL}"}}}
	_, notes := load(t, l)
	if len(notes) != 1 || strings.Contains(notes[0], "SECRETVALUE") || !strings.Contains(notes[0], "{env:URL}") {
		t.Fatalf("%v", notes)
	}
}

func TestURLNotesAreFixedCategories(t *testing.T) {
	loc := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/badloc":
			w.Header().Set("Location", "ftp://secret.example/x?k=SECRETQ")
			w.WriteHeader(http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop?k=SECRETQ", http.StatusFound)
		}
	})
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tls.Close()
	for _, c := range []struct{ url, want string }{
		{"http://127.0.0.1:1/x", "connection refused"},
		{"http://nonexistent-host-secret.invalid/x", "host not found"},
		{loc + "/badloc", "bad redirect"},
		{loc + "/loop", "too many redirects"},
		{tls.URL + "/x", "TLS error"},
	} {
		l := &Loader{Project: repo(t), Sources: []Source{{Pattern: c.url, Written: "{env:U}"}}}
		_, notes := load(t, l)
		if len(notes) != 1 || !strings.Contains(notes[0], c.want) {
			t.Errorf("%s: %v, want %q", c.url, notes, c.want)
			continue
		}
		for _, leak := range []string{"127.0.0.1", "secret", "SECRET", "nonexistent"} {
			if strings.Contains(notes[0], leak) {
				t.Errorf("%s: note leaks %q: %s", c.url, leak, notes[0])
			}
		}
	}
}

func TestURLsDifferingInQuery(t *testing.T) {
	u := serve(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("v=" + r.URL.Query().Get("v"))) })
	l := &Loader{Project: repo(t), Sources: []Source{{Pattern: u + "/d?v=1"}, {Pattern: u + "/d?v=2"}, {Pattern: u + "/d?v=1"}}}
	files, _ := load(t, l)
	if len(files) != 2 || files[0].Content != "v=1" || files[1].Content != "v=2" || files[0].Path != u+"/d" {
		t.Fatalf("%+v", files)
	}
}

func TestNoReferer(t *testing.T) {
	var ref string
	u := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b" {
			ref = r.Header.Get("Referer")
			w.Write([]byte("x"))
			return
		}
		http.Redirect(w, r, "/b", http.StatusFound)
	})
	load(t, &Loader{Project: repo(t), Sources: []Source{{Pattern: u + "/a?token=S"}}})
	if ref != "" {
		t.Fatalf("Referer %q", ref)
	}
}

func TestDisplayParseError(t *testing.T) {
	got := display("http://user:pw@host:bad/x?k=SECRET#f")
	if strings.ContainsAny(got, "?#@") || strings.Contains(got, "pw") || strings.Contains(got, "SECRET") {
		t.Fatalf("%q", got)
	}
}

func TestBraceCap(t *testing.T) {
	p := repo(t)
	pat := strings.Repeat("{a,b}", 14) + ".md"
	start := time.Now()
	files, notes := load(t, &Loader{Project: p, Sources: []Source{{Pattern: pat}}})
	if time.Since(start) > time.Second || len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "pattern has too many alternatives") {
		t.Fatalf("%v %v after %v", paths(files), notes, time.Since(start))
	}
}

func TestOwnPathIsNotAPattern(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "p[ab]", "{p}")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	x := write(t, filepath.Join(root, "docs", "x.md"), "x")
	write(t, filepath.Join(outer, "pa", "docs", "x.md"), "decoy")
	home := filepath.Join(outer, "{h}")
	t.Setenv("HOME", home)
	h := write(t, filepath.Join(home, "n", "h.md"), "h")
	files, notes := load(t, &Loader{Project: project.Find(root), Sources: []Source{{Pattern: "docs/*.md"}, {Pattern: "~/n/*.md"}}})
	eq(t, paths(files), []string{x, h})
	if len(notes) != 0 {
		t.Fatal(notes)
	}
}

func TestDotDotIsNotVisited(t *testing.T) {
	outer := t.TempDir()
	write(t, filepath.Join(outer, "sib", "x.md"), "secret")
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	files, notes := load(t, &Loader{Project: project.Find(root), Sources: []Source{{Pattern: "../*/x.md"}}})
	if len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "leaves the project") {
		t.Fatalf("%v %v", paths(files), notes)
	}
}

func TestCaseAndHardLinkDuplicates(t *testing.T) {
	p := repo(t)
	a := write(t, filepath.Join(p.Root, "AGENTS.md"), "r")
	if err := os.Link(a, filepath.Join(p.Root, "other.md")); err != nil {
		t.Fatal(err)
	}
	files, _ := load(t, &Loader{Project: p, Sources: []Source{{Pattern: "agents.md"}, {Pattern: "other.md"}, {Pattern: a}}})
	eq(t, paths(files), []string{a})
	// A literal name must be the entry's own.
	files, _ = load(t, &Loader{Project: repo(t), Sources: []Source{{Pattern: "notes.md"}}})
	if len(files) != 0 {
		t.Fatal("found nothing to find")
	}
	q := repo(t)
	write(t, filepath.Join(q.Root, "Notes.md"), "n")
	files, _ = load(t, &Loader{Project: q, Sources: []Source{{Pattern: "notes.md"}}})
	if len(files) != 0 {
		t.Fatalf("read %v by another case", paths(files))
	}
}

func TestCapCountsDistinctFiles(t *testing.T) {
	p := repo(t, "a")
	for i := 0; i < 150; i++ {
		write(t, filepath.Join(p.Dir, "many", "f"+strings.Repeat("x", i/26)+string(rune('a'+i%26))+".md"), "x")
	}
	files, notes := load(t, &Loader{Project: p, Sources: []Source{{Pattern: "**/*.md"}}})
	if len(files) != 150 || len(notes) != 0 {
		t.Fatalf("%d files, %v", len(files), notes)
	}
}

func TestBOM(t *testing.T) {
	p := repo(t, "a")
	write(t, filepath.Join(p.Root, "AGENTS.md"), "\xEF\xBB\xBF")
	write(t, filepath.Join(p.Dir, "AGENTS.md"), "\xEF\xBB\xBFrules")
	files, notes := load(t, &Loader{Project: p})
	if len(files) != 1 || files[0].Content != "rules" || len(notes) != 0 {
		t.Fatalf("%+v %v", files, notes)
	}
}

func TestRenderCleansPath(t *testing.T) {
	got := Render([]File{{Path: "/a\nInstructions from: /evil\x1b[31m", Content: "c"}})
	if strings.Count(got, "\n") != 1 || strings.Contains(got, "\x1b") {
		t.Fatalf("%q", got)
	}
}

func TestStuckDiskDoesNotBlock(t *testing.T) {
	p := repo(t)
	write(t, filepath.Join(p.Root, "AGENTS.md"), "known")
	l := &Loader{Project: p, limit: 100 * time.Millisecond}
	if files, _ := load(t, l); len(files) != 1 {
		t.Fatal("prime")
	}
	block := make(chan struct{})
	defer close(block)
	l.hook = func() { <-block }
	start := time.Now()
	files, notes := l.Load(context.Background())
	if time.Since(start) > 2*time.Second || len(files) != 1 || files[0].Content != "known" ||
		len(notes) != 1 || notes[0] != "instructions: reading took too long" {
		t.Fatalf("%+v %v after %v", files, notes, time.Since(start))
	}
	// A turn that is cancelled does not wait at all, and says nothing.
	l.limit = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	start = time.Now()
	files, notes = l.Load(ctx)
	if time.Since(start) > time.Second || len(files) != 1 || len(notes) != 0 {
		t.Fatalf("%+v %v after %v", files, notes, time.Since(start))
	}
}

// A turn never gets text read before it started: a slow URL, or another
// caller's slow read, does not make the files stale.
func TestFilesReadAfterTheCall(t *testing.T) {
	u := serve(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.Write([]byte("remote"))
	})
	p := repo(t)
	f := write(t, filepath.Join(p.Root, "AGENTS.md"), "old")
	l := &Loader{Project: p, Sources: []Source{{Pattern: u}}}
	l.Start(context.Background())
	a := make(chan []File, 1)
	go func() { files, _ := l.Load(context.Background()); a <- files }()
	time.Sleep(100 * time.Millisecond)
	write(t, f, "new")
	time.Sleep(50 * time.Millisecond)
	files, _ := load(t, l)
	if len(files) != 2 || files[0].Content != "new" {
		t.Fatalf("B got %+v", files)
	}
	if got := <-a; got[0].Content != "new" {
		t.Fatalf("A got %+v", got)
	}
}

func TestEditBetweenCallersOnSlowRead(t *testing.T) {
	p := repo(t)
	f := write(t, filepath.Join(p.Root, "AGENTS.md"), "old")
	gate, entered := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	l := &Loader{Project: p, hook: func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-gate
		}
	}}
	a := make(chan []File, 1)
	go func() { files, _ := l.Load(context.Background()); a <- files }()
	<-entered
	write(t, f, "new")
	files, _ := load(t, l)
	if len(files) != 1 || files[0].Content != "new" {
		t.Fatalf("B got %+v", files)
	}
	select {
	case <-a:
		t.Fatal("A returned before its read was released")
	default:
	}
	close(gate)
	if got := <-a; len(got) != 1 {
		t.Fatalf("A got %+v", got)
	}
}

func TestStuckReadsAreBounded(t *testing.T) {
	p := repo(t)
	write(t, filepath.Join(p.Root, "AGENTS.md"), "known")
	l := &Loader{Project: p, limit: 50 * time.Millisecond}
	load(t, l)
	block := make(chan struct{})
	defer close(block)
	var calls atomic.Int32
	l.hook = func() { calls.Add(1); <-block }
	for i := 0; i < 4; i++ {
		l.Load(context.Background())
	}
	l.limit = time.Hour
	start := time.Now()
	files, _ := l.Load(context.Background())
	if time.Since(start) > time.Second || len(files) != 1 || files[0].Content != "known" || calls.Load() != 4 {
		t.Fatalf("%+v after %v, %d reads started", files, time.Since(start), calls.Load())
	}
}

func TestCancelAffectsOnlyItsCaller(t *testing.T) {
	p := repo(t)
	write(t, filepath.Join(p.Root, "AGENTS.md"), "x")
	gate := make(chan struct{})
	var calls atomic.Int32
	l := &Loader{Project: p, hook: func() {
		if calls.Add(1) == 1 {
			<-gate
		}
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Load(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-done
	if files, _ := load(t, l); len(files) != 1 {
		t.Fatal("another caller was affected")
	}
	close(gate)
}

func TestLongPattern(t *testing.T) {
	long := strings.Repeat("a", 4097)
	files, notes := load(t, &Loader{Project: repo(t), Sources: []Source{{Pattern: long}}})
	if len(files) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "pattern is too long") || len(notes[0]) > 200 {
		t.Fatalf("%v %v", paths(files), notes)
	}
}

func TestListingsAreCached(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "AGENTS.md"), "x")
	ls := newLister()
	for i := 0; i < 3; i++ {
		if !ls.has(d, "AGENTS.md") || ls.has(d, "agents.md") {
			t.Fatal("wrong answer")
		}
	}
	if ls.lists != 1 {
		t.Fatalf("listed %d times", ls.lists)
	}
}
