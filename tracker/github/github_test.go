package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/tracker"
	"github.com/Tight-Line/hinziel/tracker/trackertest"
)

// fakeGitHub serves the slice of the GitHub API this package uses, for one
// repository: issue 1, pull request 2 and issue 3, which is closed.
type fakeGitHub struct {
	mu       sync.Mutex
	issues   map[int]map[string]any
	comments map[int][]map[string]any
	labels   []string // the repository's
	noIssues bool
	// The project: acme's number 7, a Status field. items maps an issue's
	// node ID to its item; status, an item to its option's name.
	options []string
	items   map[string]string
	status  map[string]string
}

func newFakeGitHub() *fakeGitHub {
	f := &fakeGitHub{
		issues: map[int]map[string]any{
			1: {"number": 1, "title": "Add CSV export", "body": "Users want **CSV**.", "state": "open",
				"html_url": "https://github.test/acme/app/issues/1", "labels": []any{map[string]any{"name": "backend"}}},
			2: {"number": 2, "title": "A pull request", "state": "open", "html_url": "https://github.test/acme/app/pull/2",
				"labels": []any{}, "pull_request": map[string]any{"url": "x"}},
			3: {"number": 3, "title": "Old", "state": "closed", "html_url": "https://github.test/acme/app/issues/3", "labels": []any{}},
		},
		comments: map[int][]map[string]any{},
		labels:   []string{"backend", "hinziel: working", "hinziel: review", "blocked", "done"},
		options:  []string{"Backlog", "Ready", "In progress", "In review", "Done"},
		items:    map[string]string{},
		status:   map[string]string{},
	}
	for n, is := range f.issues {
		is["node_id"] = "I_" + strconv.Itoa(n)
	}
	for i := range 150 {
		f.comments[1] = append(f.comments[1], map[string]any{
			"id": i + 1, "user": map[string]any{"login": "ana"}, "body": "comment " + strconv.Itoa(i), "created_at": "2026-10-20T10:00:00Z",
		})
	}
	return f
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer ghp-test" {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		return
	}
	const repo = "/repos/acme/app"
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	page := func(items []map[string]any) []map[string]any {
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		p, _ := strconv.Atoi(r.URL.Query().Get("page"))
		lo, hi := min((p-1)*per, len(items)), min(p*per, len(items))
		return items[lo:hi]
	}

	switch path := r.URL.Path; {
	case path == "/graphql" && r.Method == "POST":
		send(f.graphql(body))
	case path == repo:
		send(map[string]any{"has_issues": !f.noIssues})
	case path == repo+"/issues" && r.Method == "GET":
		var out []map[string]any
		for n := len(f.issues) + 10; n > 0; n-- { // newest first
			if is, ok := f.issues[n]; ok && is["state"] == r.URL.Query().Get("state") {
				out = append(out, is)
			}
		}
		send(page(out))
	case path == repo+"/labels":
		var out []map[string]any
		for _, l := range f.labels {
			out = append(out, map[string]any{"name": l})
		}
		send(page(out))
	case strings.HasPrefix(path, repo+"/issues/comments/") && r.Method == "PATCH":
		for _, cs := range f.comments {
			for _, c := range cs {
				if fmt.Sprint(c["id"]) == strings.TrimPrefix(path, repo+"/issues/comments/") {
					c["body"] = body["body"]
					send(c)
					return
				}
			}
		}
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	case strings.HasPrefix(path, repo+"/issues/"):
		rest := strings.SplitN(strings.TrimPrefix(path, repo+"/issues/"), "/", 3)
		n, _ := strconv.Atoi(rest[0])
		is, ok := f.issues[n]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		switch {
		case len(rest) == 1 && r.Method == "GET":
			send(is)
		case len(rest) == 2 && rest[1] == "comments" && r.Method == "GET":
			send(page(f.comments[n]))
		case len(rest) == 2 && rest[1] == "comments" && r.Method == "POST":
			c := map[string]any{"id": 1000*n + len(f.comments[n]), "user": map[string]any{"login": "hinziel"}, "body": body["body"]}
			f.comments[n] = append(f.comments[n], c)
			send(c)
		case len(rest) == 2 && rest[1] == "labels" && r.Method == "POST":
			for _, l := range body["labels"].([]any) {
				is["labels"] = append(is["labels"].([]any), map[string]any{"name": l})
			}
			send(is["labels"])
		case len(rest) == 3 && rest[1] == "labels" && r.Method == "DELETE":
			labels := is["labels"].([]any)
			i := slices.IndexFunc(labels, func(l any) bool { return l.(map[string]any)["name"] == rest[2] })
			if i < 0 {
				http.Error(w, `{"message":"Label does not exist"}`, http.StatusNotFound)
				return
			}
			is["labels"] = slices.Delete(labels, i, i+1)
			send(is["labels"])
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

// graphql answers the three operations project.go sends.
func (f *fakeGitHub) graphql(body map[string]any) map[string]any {
	q, _ := body["query"].(string)
	vars, _ := body["variables"].(map[string]any)
	fail := func(msg string) map[string]any {
		return map[string]any{"errors": []any{map[string]any{"message": msg}}}
	}
	switch {
	case strings.Contains(q, "repositoryOwner"):
		if vars["owner"] != "acme" {
			return fail("Could not resolve to a User with the login of '" + vars["owner"].(string) + "'.")
		}
		var project any // null: no such project
		if vars["number"] == float64(7) {
			field := map[string]any{}
			if vars["field"] == "Status" {
				var opts []any
				for i, o := range f.options {
					opts = append(opts, map[string]any{"id": "O_" + strconv.Itoa(i), "name": o})
				}
				field = map[string]any{"id": "F_status", "options": opts}
			}
			project = map[string]any{"id": "P_7", "field": field}
		}
		return map[string]any{"data": map[string]any{"repositoryOwner": map[string]any{"projectV2": project}}}
	case strings.Contains(q, "addProjectV2ItemById"):
		c := vars["content"].(string)
		if _, ok := f.items[c]; !ok {
			f.items[c] = "PVTI_" + c
		}
		return map[string]any{"data": map[string]any{"addProjectV2ItemById": map[string]any{"item": map[string]any{"id": f.items[c]}}}}
	case strings.Contains(q, "updateProjectV2ItemFieldValue"):
		i, _ := strconv.Atoi(strings.TrimPrefix(vars["option"].(string), "O_"))
		if vars["project"] != "P_7" || vars["field"] != "F_status" || i >= len(f.options) {
			return fail("bad update")
		}
		f.status[vars["item"].(string)] = f.options[i]
		return map[string]any{"data": map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": vars["item"]}}}}
	}
	return fail("unknown operation")
}

// column is the issue's column on the project, "" if it isn't on it.
func (f *fakeGitHub) column(n int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status[f.items["I_"+strconv.Itoa(n)]]
}

func (f *fakeGitHub) issueLabels(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, l := range f.issues[n]["labels"].([]any) {
		out = append(out, l.(map[string]any)["name"].(string))
	}
	return out
}

var stages = map[tracker.Stage]string{
	tracker.StageInProgress: "hinziel: working",
	tracker.StageInReview:   "hinziel: review",
	tracker.StageBlocked:    "blocked",
	tracker.StageDone:       "done",
}

func newTestTracker(t *testing.T, opts Options) (*Tracker, *fakeGitHub) {
	f := newFakeGitHub()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	opts.Repo, opts.Token, opts.BaseURL = "acme/app", "ghp-test", srv.URL
	return New(opts), f
}

func TestConformance(t *testing.T) {
	tr, _ := newTestTracker(t, Options{Stages: stages})
	trackertest.Run(t, tr, "1")
}

func TestFetch(t *testing.T) {
	tr, _ := newTestTracker(t, Options{})
	ctx := context.Background()
	for _, id := range []string{"1", "#1", " https://github.com/acme/app/issues/1 "} {
		tk, err := tr.Fetch(ctx, id)
		if err != nil {
			t.Fatalf("Fetch(%q): %v", id, err)
		}
		if tk.Ref.ID != "1" || tk.Key != "#1" || tk.Title != "Add CSV export" || tk.Description != "Users want **CSV**." ||
			tk.URL != "https://github.test/acme/app/issues/1" || !slices.Equal(tk.Labels, []string{"backend"}) {
			t.Errorf("Fetch(%q) = %+v", id, tk)
		}
		if len(tk.Comments) != 150 || tk.Comments[0].Body != "comment 0" || tk.Comments[149].Author != "ana" || tk.Comments[0].At.IsZero() {
			t.Errorf("Fetch(%q): %d comments, want all 150 in order", id, len(tk.Comments))
		}
	}
	for _, id := range []string{"2", "https://github.com/other/app/issues/1", "abc", "0", "9"} {
		if _, err := tr.Fetch(ctx, id); err == nil {
			t.Errorf("Fetch(%q) must fail", id)
		}
	}
}

func TestList(t *testing.T) {
	tr, f := newTestTracker(t, Options{})
	for n := 4; n <= 104; n++ { // past one page
		f.issues[n] = map[string]any{"number": n, "title": "Issue " + strconv.Itoa(n), "state": "open", "labels": []any{}}
	}
	tks, err := tr.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The pull request (2) and the closed issue (3) are left out.
	if len(tks) != 102 || tks[0].Key != "#104" || tks[101].Ref.ID != "1" || tks[101].Title != "Add CSV export" ||
		!slices.Equal(tks[101].Labels, []string{"backend"}) || tks[101].Comments != nil {
		t.Errorf("List = %d tickets, first %+v, last %+v", len(tks), tks[0], tks[len(tks)-1])
	}
}

func TestCommentIsTruncated(t *testing.T) {
	tr, fake := newTestTracker(t, Options{})
	if err := tr.Comment(context.Background(), "#3", core.Message{Body: strings.Repeat("é", maxComment+10)}); err != nil {
		t.Fatal(err)
	}
	got := fake.comments[3][0]["body"].(string)
	if n := len([]rune(got)); n != maxComment || !strings.HasSuffix(got, "…(truncated)\n\n"+Signature) {
		t.Errorf("comment of %d characters, ending %q", n, got[len(got)-20:])
	}
}

func TestMoveTo(t *testing.T) {
	tr, fake := newTestTracker(t, Options{Stages: stages})
	ctx := context.Background()
	for _, s := range []tracker.Stage{tracker.StageInProgress, tracker.StageBlocked, tracker.StageInProgress, tracker.StageInReview} {
		if err := tr.MoveTo(ctx, "1", s); err != nil {
			t.Fatalf("MoveTo(%s): %v", s, err)
		}
	}
	if got := fake.issueLabels(1); !slices.Equal(got, []string{"backend", "hinziel: review"}) {
		t.Errorf("labels %q", got)
	}
	if err := tr.MoveTo(ctx, "1", tracker.StageInReview); err != nil {
		t.Fatal(err)
	}
	if got := fake.issueLabels(1); len(got) != 2 {
		t.Errorf("moving to the same stage again must not add a label: %q", got)
	}
}

var columns = map[tracker.Stage]string{
	tracker.StageInProgress: "in progress", // matched leniently
	tracker.StageInReview:   "In review",
}

func TestMoveToMovesOnTheBoard(t *testing.T) {
	tr, fake := newTestTracker(t, Options{Stages: stages, Project: &Project{Owner: "acme", Number: 7, Columns: columns}})
	ctx := context.Background()
	if err := tr.MoveTo(ctx, "1", tracker.StageInProgress); err != nil {
		t.Fatal(err)
	}
	if got := fake.column(1); got != "In progress" {
		t.Errorf("column %q after in_progress, want the issue added and in In progress", got)
	}
	if got := fake.issueLabels(1); !slices.Contains(got, "hinziel: working") {
		t.Errorf("the label must still be set: %q", got)
	}
	if err := tr.MoveTo(ctx, "1", tracker.StageInReview); err != nil {
		t.Fatal(err)
	}
	if got := fake.column(1); got != "In review" {
		t.Errorf("column %q after in_review", got)
	}
	// A stage with a label but no column moves the label only.
	if err := tr.MoveTo(ctx, "1", tracker.StageBlocked); err != nil {
		t.Fatal(err)
	}
	if got, labels := fake.column(1), fake.issueLabels(1); got != "In review" || !slices.Contains(labels, "blocked") {
		t.Errorf("after blocked: column %q, labels %q", got, labels)
	}
	if len(fake.items) != 1 {
		t.Errorf("the issue must be added once: %v", fake.items)
	}
}

func TestBoardOnlyWithoutLabels(t *testing.T) {
	tr, fake := newTestTracker(t, Options{Project: &Project{Owner: "acme", Number: 7, Columns: columns}})
	if err := tr.MoveTo(context.Background(), "1", tracker.StageInReview); err != nil {
		t.Fatal(err)
	}
	if got, labels := fake.column(1), fake.issueLabels(1); got != "In review" || len(labels) != 1 {
		t.Errorf("column %q, labels %q", got, labels)
	}
}

func TestCheckBoard(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		p    Project
		want string // in the error; "" = no error
	}{
		{Project{Owner: "acme", Number: 7, Columns: columns}, ""},
		{Project{Owner: "acme", Number: 7, Columns: map[tracker.Stage]string{tracker.StageBlocked: "Stuck"}}, `no option "Stuck" (stage blocked) (it has: Backlog, Done, In progress, In review, Ready)`},
		{Project{Owner: "acme", Number: 8, Columns: columns}, "no project 8 of acme"},
		{Project{Owner: "acme", Number: 7, Field: "Phase", Columns: columns}, `no single-select field "Phase"`},
		{Project{Owner: "nobody", Number: 7, Columns: columns}, "Could not resolve"},
		{Project{Owner: "acme", Columns: columns}, "Owner and Number"},
	} {
		tr, _ := newTestTracker(t, Options{Project: &c.p})
		err := tr.Check(ctx)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: check = %v, want %q", c.p, err, c.want)
		}
		if c.want != "" {
			stage := tracker.StageInReview
			if _, ok := c.p.Columns[tracker.StageBlocked]; ok {
				stage = tracker.StageBlocked
			}
			if err := tr.MoveTo(ctx, "1", stage); err == nil {
				t.Errorf("%+v: MoveTo must fail too", c.p)
			}
		}
	}
}

func TestEnterpriseGraphQLURL(t *testing.T) {
	for base, want := range map[string]string{
		"":                         "https://api.github.com",
		"https://ghe.test/api/v3":  "https://ghe.test/api",
		"https://ghe.test/api/v3/": "https://ghe.test/api",
	} {
		if got := New(Options{BaseURL: base}).gql.BaseURL; got != want {
			t.Errorf("BaseURL %q: GraphQL at %q+/graphql, want %q", base, got, want)
		}
	}
}

func TestDone(t *testing.T) {
	tr, _ := newTestTracker(t, Options{Stages: stages})
	ctx := context.Background()
	for id, want := range map[string]bool{"1": false, "3": true, "9": true} {
		if done, err := tr.Done(ctx, id); err != nil || done != want {
			t.Errorf("Done(%s) = %v, %v; want %v", id, done, err, want)
		}
	}
	tr.MoveTo(ctx, "1", tracker.StageDone)
	if done, err := tr.Done(ctx, "1"); err != nil || !done {
		t.Errorf("an issue with the done label must be done: %v, %v", done, err)
	}
}

func TestCheck(t *testing.T) {
	tr, fake := newTestTracker(t, Options{Stages: stages})
	ctx := context.Background()
	if err := tr.Check(ctx); err != nil {
		t.Fatal(err)
	}
	bad := New(Options{Repo: "acme/app", Token: "wrong", BaseURL: tr.api.BaseURL})
	if err := bad.Check(ctx); err == nil {
		t.Error("a bad token must fail the check")
	}
	missing := New(Options{Repo: "acme/app", Token: "ghp-test", BaseURL: tr.api.BaseURL,
		Stages: map[tracker.Stage]string{tracker.StageBlocked: "Stuck"}})
	if err := missing.Check(ctx); err == nil || !strings.Contains(err.Error(), `"Stuck"`) || !strings.Contains(err.Error(), "blocked") {
		t.Errorf("a missing label must be named, with the repository's: %v", err)
	}
	fake.noIssues = true
	if err := tr.Check(ctx); err == nil || !strings.Contains(err.Error(), "issues turned off") {
		t.Errorf("issues turned off must fail the check: %v", err)
	}
}

// TestIntegration runs the conformance suite against a real GitHub issue. It
// posts a comment on it, so use a sandbox repository.
func TestIntegration(t *testing.T) {
	if os.Getenv("HINZIEL_IT_GITHUB") == "" {
		t.Skip("set HINZIEL_IT_GITHUB=1, GITHUB_TOKEN, GITHUB_TEST_REPO and GITHUB_TEST_ISSUE (and GITHUB_API_URL for Enterprise Server)")
	}
	tr := New(Options{Repo: os.Getenv("GITHUB_TEST_REPO"), Token: os.Getenv("GITHUB_TOKEN"), BaseURL: os.Getenv("GITHUB_API_URL")})
	trackertest.Run(t, tr, os.Getenv("GITHUB_TEST_ISSUE"))
}

func TestSetCommentAfterARestart(t *testing.T) {
	fake := newFakeGitHub()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	opts := Options{Repo: "acme/app", Token: "ghp-test", BaseURL: srv.URL}
	ctx := context.Background()
	set := func(tr *Tracker, key, body string) {
		t.Helper()
		if err := tr.SetComment(ctx, "1", key, core.Message{Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	first := New(opts)
	set(first, "r1", "Working.")
	set(first, "r1-2", "Another.")
	// A new process finds the comment, on the issue's second page.
	set(New(opts), "r1", "Done.")

	got := fake.comments[1][150:]
	if len(got) != 2 {
		t.Fatalf("%d comments, want 2: %v", len(got), got)
	}
	if body := got[0]["body"].(string); !strings.HasPrefix(body, "Done.") || !strings.HasSuffix(body, Signature) {
		t.Errorf("first comment: %q", body)
	}
	if body := got[1]["body"].(string); !strings.HasPrefix(body, "Another.") {
		t.Errorf("another key's comment changed: %q", body)
	}

	// Someone deletes it: it isn't posted again.
	fake.mu.Lock()
	fake.comments[1] = fake.comments[1][:150]
	fake.mu.Unlock()
	set(first, "r1", "Done.")
	if n := len(fake.comments[1]); n != 150 {
		t.Errorf("a deleted comment came back: %d comments", n)
	}
}
