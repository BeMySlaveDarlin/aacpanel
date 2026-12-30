package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"aacpanel/internal/chat"
	"aacpanel/internal/repo"
)

// A Go file of 450 lines with a block comment across the edge of the first
// window: lines 195 to 205 are a comment, and a lexer handed line 201 alone
// reads it as code.
func longGoFile() []string {
	lines := []string{"package main", ""}
	for len(lines) < 450 {
		n := len(lines) + 1
		switch {
		case n == 195:
			lines = append(lines, "/* the start of a long comment")
		case n > 195 && n < 205:
			lines = append(lines, fmt.Sprintf("   still inside the comment %d", n))
		case n == 205:
			lines = append(lines, "*/")
		default:
			lines = append(lines, fmt.Sprintf("var v%d = %d", n, n))
		}
	}
	return lines
}

func windowOf(all []string, first, count int) *chat.RepoOut {
	end := min(first-1+count, len(all))
	return &chat.RepoOut{
		OID: "oid-long", Path: "main.go", Size: int64(len(strings.Join(all, "\n"))),
		First: first, Lines: all[first-1 : end], More: end < len(all),
	}
}

func wholeOf(all []string, reads *int) func() (*chat.RepoOut, error) {
	return func() (*chat.RepoOut, error) {
		*reads++
		return &chat.RepoOut{OID: "oid-long", Path: "main.go", First: 1, Lines: all}, nil
	}
}

func TestAWindowIsColouredAsPartOfTheWholeFile(t *testing.T) {
	all := longGoFile()
	whole, _ := repo.Paint("main.go", strings.Join(all, "\n"))
	cache := repo.NewCache(4)
	reads := 0

	first, _ := paintWindow(cache, windowOf(all, 1, 200), wholeOf(all, &reads))
	if !reflect.DeepEqual(first, whole[0:200]) {
		t.Fatal("the first window is not the first rows of the whole file")
	}
	second, _ := paintWindow(cache, windowOf(all, 201, 200), wholeOf(all, &reads))
	if !reflect.DeepEqual(second, whole[200:400]) {
		t.Fatal("the second window is not rows 201–400 of the whole file — it came from somewhere else")
	}
	if reflect.DeepEqual(second, first) {
		t.Fatal("the second window was handed the colouring of the first")
	}
	if reads != 1 {
		t.Errorf("the whole file was read %d times; once is enough, the second window is a cache hit", reads)
	}
}

func TestAWindowThatIsTheWholeFileIsNotReadAgain(t *testing.T) {
	all := longGoFile()[:120]
	reads := 0
	lines, name := paintWindow(repo.NewCache(4), windowOf(all, 1, 200), wholeOf(all, &reads))
	if name == "" || len(lines) != len(all) {
		t.Fatalf("a short file came back with %d coloured rows of %d, lexer %q", len(lines), len(all), name)
	}
	if reads != 0 {
		t.Error("a file that fits one window was read a second time")
	}
}

func TestAFileThatMovedBetweenTwoReadsIsNotKept(t *testing.T) {
	all := longGoFile()
	cache := repo.NewCache(4)
	reads := 0
	moved := func() (*chat.RepoOut, error) {
		reads++
		return &chat.RepoOut{OID: "oid-newer", Path: "main.go", First: 1, Lines: all}, nil
	}
	if lines, _ := paintWindow(cache, windowOf(all, 201, 200), moved); lines != nil {
		t.Fatal("a window was coloured from a file under another id")
	}
	paintWindow(cache, windowOf(all, 201, 200), moved)
	if reads != 2 {
		t.Errorf("the whole file was read %d times; a failed read must not be kept and must be tried again", reads)
	}
}

func TestAFilePastTheColouringCeilingStaysText(t *testing.T) {
	all := longGoFile()
	out := windowOf(all, 201, 200)
	out.Size = repo.MaxPaint + 1
	reads := 0
	if lines, _ := paintWindow(repo.NewCache(4), out, wholeOf(all, &reads)); lines != nil {
		t.Error("a window of a file past the ceiling came back coloured")
	}
	if reads != 0 {
		t.Error("a file past the ceiling was read whole for nothing")
	}
}

func TestRepoSearchForwardsQueryAndPreservesMatches(t *testing.T) {
	reply := map[string]any{
		"ok": true, "op": "search",
		"repo": map[string]any{
			"root": "/srv/proj", "query": "retry", "path": "pkg", "total": 2, "cut": true,
			"matches": []map[string]any{
				{
					"path": "pkg/a.go", "cut": true,
					"lines": []map[string]any{
						{"line": 12, "text": "func retry() {}"},
						{"line": 40, "text": "return retry()"},
					},
				},
			},
		},
	}
	agent := startAgent(t, reply)
	srv := &Server{chat: chat.New(agent.path)}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/repo/search?cwd=/srv/proj&q=retry&path=pkg", nil)
	srv.apiRepoSearch(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	req := <-agent.got
	if req.Repo == nil || req.Repo.Op != "search" || req.Repo.Cwd != "/srv/proj" || req.Repo.Query != "retry" || req.Repo.Path != "pkg" {
		t.Fatalf("unexpected collector request: %+v", req.Repo)
	}
	var got chat.RepoOut
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode reply: %v: %s", err, w.Body.String())
	}
	if !got.Cut || got.Total != 2 || len(got.Matches) != 1 || got.Matches[0].Path != "pkg/a.go" || !got.Matches[0].Cut ||
		len(got.Matches[0].Lines) != 2 || got.Matches[0].Lines[1].Line != 40 || got.Matches[0].Lines[1].Text != "return retry()" {
		t.Fatalf("search reply lost fields: %+v", got)
	}

	// Plain directory returns noRepo cleanly.
	plainAgent := startAgent(t, map[string]any{"ok": true, "op": "search", "repo": map[string]any{"noRepo": true, "root": "/srv/notes"}})
	plainSrv := &Server{chat: chat.New(plainAgent.path)}
	pw := httptest.NewRecorder()
	plainSrv.apiRepoSearch(pw, httptest.NewRequest(http.MethodGet, "/api/repo/search?cwd=/srv/notes&q=hi", nil))
	if pw.Code != http.StatusOK || !strings.Contains(pw.Body.String(), `"noRepo":true`) {
		t.Fatalf("plain search reply %d: %s", pw.Code, pw.Body.String())
	}
}

func TestRepoFindForwardsFolderScope(t *testing.T) {
	reply := map[string]any{
		"ok": true, "op": "find",
		"repo": map[string]any{"root": "/srv/proj", "query": "mod", "path": "pkg", "paths": []string{"pkg/mod.go"}, "total": 1, "cut": false},
	}
	agent := startAgent(t, reply)
	srv := &Server{chat: chat.New(agent.path)}
	w := httptest.NewRecorder()
	srv.apiRepoFind(w, httptest.NewRequest(http.MethodGet, "/api/repo/find?cwd=/srv/proj&q=mod&path=pkg", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	req := <-agent.got
	if req.Repo == nil || req.Repo.Op != "find" || req.Repo.Query != "mod" || req.Repo.Path != "pkg" {
		t.Fatalf("unexpected collector find request: %+v", req.Repo)
	}
}

func TestRepoFileForwardsTailAndPreservesMode(t *testing.T) {
	reply := map[string]any{
		"ok": true, "op": "blob",
		"repo": map[string]any{
			"rev": "rev1", "path": "run.log", "size": 3000000, "mode": "-rw-r--r--",
			"first": 9801, "total": 10000, "more": false, "cutLines": []int{9801}, "lines": []string{"last line"},
		},
	}
	agent := startAgent(t, reply)
	srv := &Server{chat: chat.New(agent.path), paint: repo.NewCache(4)}
	w := httptest.NewRecorder()
	srv.apiRepoFile(w, httptest.NewRequest(http.MethodGet, "/api/repo/file?cwd=/srv/proj&path=run.log&lines=200&tail=1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	req := <-agent.got
	if req.Repo == nil || !req.Repo.Tail || req.Repo.Lines != 200 || req.Repo.Path != "run.log" {
		t.Fatalf("unexpected collector blob request: %+v", req.Repo)
	}
	var got RepoFile
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode reply: %v: %s", err, w.Body.String())
	}
	if got.Mode != "-rw-r--r--" || got.First != 9801 || got.Total != 10000 || got.Size != 3000000 ||
		len(got.CutLines) != 1 || got.CutLines[0] != 9801 || len(got.Lines) != 1 || got.Lines[0] != "last line" {
		t.Fatalf("file reply lost fields: %+v", got)
	}
}
