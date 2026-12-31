package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/agent/agenttest"
	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/env/envtest"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
	"github.com/Tight-Line/hinziel/tracker/trackertest"
)

const png = "\x89PNG\r\n\x1a\nrest"

type posterTracker struct {
	*trackertest.Fake
	images []tracker.Image
	err    error
}

func (p *posterTracker) PostImages(_ context.Context, id string, images []tracker.Image) ([]string, error) {
	if p.err != nil {
		return nil, p.err
	}
	p.images = append(p.images, images...)
	var urls []string
	for _, img := range images {
		urls = append(urls, "https://pictures.test/"+id+"/"+img.Name)
	}
	return urls, nil
}

func TestScreenshotsAreShownInTheChangeRequest(t *testing.T) {
	f := newFixture(t)
	poster := &posterTracker{Fake: f.tracker}
	f.project.Tracker = poster
	secret := filepath.Join(t.TempDir(), "secret.png")
	os.WriteFile(secret, []byte(png), 0o600)
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		in := func(name string) string { return filepath.Join(task.TempDir, name) }
		os.WriteFile(in("a.png"), []byte(png), 0o600)
		os.WriteFile(in("notes.png"), []byte("TOKEN=x"), 0o600)
		os.Symlink(secret, in("link.png"))
		return &agent.Outcome{Summary: "Added CSV export.", Screenshots: []agent.Screenshot{
			{Path: in("notes.png")}, {Path: in("link.png")}, {Path: secret}, {Path: in("missing.png")},
			{Path: in("a.png"), Caption: "The [new]\nbutton"},
		}}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if len(poster.images) != 1 || string(poster.images[0].Data) != png {
		t.Fatalf("only the picture in the agent's directory may be posted, got %+v", poster.images)
	}
	body := f.api.Input(r.ChangeRequests["api"].ID).Description.Body
	want := "The (new) button\n\n![The (new) button](https://pictures.test/T-1/" + poster.images[0].Name + ")"
	if !strings.Contains(body, want) || strings.Count(body, "![") != 1 {
		t.Errorf("description:\n%s", body)
	}
	if cs := f.tracker.Comments("T-1"); len(cs) != 1 || strings.Contains(cs[0].Body, "![") {
		t.Errorf("the ticket has them too: %+v", cs)
	}
}

func TestScreenshotsThatCantBePostedDontFailTheRun(t *testing.T) {
	f := newFixture(t)
	f.project.Tracker = &posterTracker{Fake: f.tracker, err: errors.New("no room")}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		p := filepath.Join(task.TempDir, "a.png")
		os.WriteFile(p, []byte(png), 0o600)
		return &agent.Outcome{Summary: "Done.", Screenshots: []agent.Screenshot{{Path: p}}}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if body := f.api.Input(r.ChangeRequests["api"].ID).Description.Body; strings.Contains(body, "Screenshots") {
		t.Errorf("description: %s", body)
	}
}

type openerEnv struct{ *envtest.Fake }

func (openerEnv) OpenURL(_ context.Context, e *env.Environment) (string, error) {
	return "https://login.test/" + e.Name + "?otp=s3cret", nil
}

type browsingAgent struct{ *agenttest.Fake }

func (browsingAgent) UsesBrowser() bool { return true }

func TestBrowserLogin(t *testing.T) {
	f := lazyFixture(t)
	f.project.Provisioner = openerEnv{f.env}
	f.project.Agent = browsingAgent{f.agent}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if !strings.Contains(task.Prompt, "$HINZIEL_BIN browser-login") {
			t.Errorf("prompt:\n%s", task.Prompt)
		}
		socket := envVar(task, "HINZIEL_SOCKET")
		if out, err := Call(ctx, socket, "browser-login"); err == nil || !strings.Contains(err.Error(), "no environment yet") {
			t.Errorf("without an environment: %v %q", err, out)
		}
		if _, err := Call(ctx, socket, "environment"); err != nil {
			t.Error(err)
		}
		if out, err := Call(ctx, socket, "browser-login"); err != nil || out != "https://login.test/hz-shop-t-1?otp=s3cret" {
			t.Errorf("login: %v %q", err, out)
		}
		return &agent.Outcome{Reply: "It works."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
}

func TestBrowserLoginNeedsAnOpener(t *testing.T) {
	f := newFixture(t)
	f.project.Agent = browsingAgent{f.agent}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if strings.Contains(task.Prompt, "browser-login") {
			t.Error("the prompt offers a login the environment doesn't have")
		}
		if _, err := Call(ctx, envVar(task, "HINZIEL_SOCKET"), "browser-login"); err == nil {
			t.Error("want an error")
		}
		return &agent.Outcome{Reply: "Fine."}, nil
	}
	if r, err := f.start(); err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %+v", err, r)
	}
}

// An answer has no change request, so its pictures go with it.
func TestScreenshotsOfAnAnswer(t *testing.T) {
	f := newFixture(t)
	f.project.Tracker = &posterTracker{Fake: f.tracker}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		p := filepath.Join(task.TempDir, "a.png")
		os.WriteFile(p, []byte(png), 0o600)
		return &agent.Outcome{Reply: "It's this button.", Screenshots: []agent.Screenshot{{Path: p}}}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if cs := f.tracker.Comments("T-1"); len(cs) != 1 || !strings.HasPrefix(cs[0].Body, "It's this button.") || !strings.Contains(cs[0].Body, "![") {
		t.Errorf("comments: %+v", cs)
	}
}
