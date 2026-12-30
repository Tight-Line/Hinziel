package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/tracker"
)

// fakeGit is a repository's Git data API. Trees are the paths in them.
type fakeGit struct {
	n       int
	refs    map[string]string   // name -> commit
	trees   map[string][]string // tree -> paths
	commits map[string]string   // commit -> tree
	parents map[string][]any
	moved   int // times another run gets in first
}

func (g *fakeGit) id(kind string) string { g.n++; return fmt.Sprintf("%s%d", kind, g.n) }

func (g *fakeGit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	path := strings.TrimPrefix(r.URL.Path, "/repos/acme/app")
	const ref = "hinziel/screenshots"
	switch r.Method + " " + path {
	case "GET ":
		send(map[string]any{"html_url": "https://github.test/acme/app", "default_branch": "main", "has_issues": true})
	case "POST /git/blobs":
		send(map[string]any{"sha": g.id("blob")})
	case "GET /git/ref/heads/" + ref:
		if g.refs[ref] == "" {
			http.Error(w, `{}`, http.StatusNotFound)
			return
		}
		send(map[string]any{"object": map[string]any{"sha": g.refs[ref]}})
	case "POST /git/trees":
		id := g.id("tree")
		if base, _ := in["base_tree"].(string); base != "" {
			g.trees[id] = append(g.trees[id], g.trees[base]...)
		}
		for _, f := range in["tree"].([]any) {
			g.trees[id] = append(g.trees[id], f.(map[string]any)["path"].(string))
		}
		send(map[string]any{"sha": id})
	case "POST /git/commits":
		id := g.id("commit")
		g.commits[id], g.parents[id] = in["tree"].(string), in["parents"].([]any)
		send(map[string]any{"sha": id})
	case "POST /git/refs":
		g.refs[strings.TrimPrefix(in["ref"].(string), "refs/heads/")] = in["sha"].(string)
		send(map[string]any{})
	case "PATCH /git/refs/heads/" + ref:
		if g.moved > 0 {
			g.moved--
			http.Error(w, `{"message":"Update is not a fast forward"}`, http.StatusUnprocessableEntity)
			return
		}
		g.refs[ref] = in["sha"].(string)
		send(map[string]any{})
	default:
		if c, ok := strings.CutPrefix(path, "/git/commits/"); ok && r.Method == "GET" {
			send(map[string]any{"tree": map[string]any{"sha": g.commits[c]}})
			return
		}
		http.Error(w, r.Method+" "+path, http.StatusTeapot)
	}
}

func TestPostImages(t *testing.T) {
	g := &fakeGit{refs: map[string]string{}, trees: map[string][]string{}, commits: map[string]string{}, parents: map[string][]any{}}
	srv := httptest.NewServer(g)
	defer srv.Close()
	post := func(branch, issue, name string) ([]string, error) {
		return New(Options{Repo: "acme/app", Token: "t", BaseURL: srv.URL, ScreenshotsBranch: branch}).
			PostImages(context.Background(), issue, []tracker.Image{{Name: name, Data: []byte("x")}})
	}

	if urls, err := post("", "1", "a.png"); err != nil || urls != nil || g.n != 0 {
		t.Errorf("without a branch: %v %v", urls, err)
	}
	if _, err := post("main", "1", "a.png"); err == nil || g.n != 0 {
		t.Errorf("onto the default branch: %v", err)
	}

	urls, err := post("hinziel/screenshots", "#1", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	first := g.refs["hinziel/screenshots"]
	if want := "https://github.test/acme/app/blob/" + first + "/issue-1/a.png?raw=true"; len(urls) != 1 || urls[0] != want {
		t.Errorf("got %v, want %s", urls, want)
	}
	if len(g.parents[first]) != 0 {
		t.Error("the branch must not share the code's history")
	}

	g.moved = 1
	if _, err := post("hinziel/screenshots", "3", "b.png"); err != nil {
		t.Fatal(err)
	}
	head := g.refs["hinziel/screenshots"]
	if got := g.trees[g.commits[head]]; len(got) != 2 || len(g.parents[head]) != 1 {
		t.Errorf("the second commit must keep the first's pictures: %v, parents %v", got, g.parents[head])
	}
}

func TestCheckRefusesTheDefaultBranchForScreenshots(t *testing.T) {
	srv := httptest.NewServer(&fakeGit{})
	defer srv.Close()
	err := New(Options{Repo: "acme/app", Token: "t", BaseURL: srv.URL, ScreenshotsBranch: "main"}).Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Errorf("got %v", err)
	}
}
