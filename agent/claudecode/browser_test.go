package claudecode

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/agent"
)

func TestBrowser(t *testing.T) {
	t.Setenv("PLAYWRIGHT_BROWSERS_PATH", "/opt/browsers")
	a, task, log := setup(t, "screenshots", 1)
	a.opts.Browser = true
	task.TempDir = t.TempDir()
	out, err := a.Implement(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Screenshots) != 2 || out.Screenshots[0].Caption != "The new field" {
		t.Fatalf("screenshots %+v", out.Screenshots)
	}
	dir := filepath.Dir(out.Screenshots[0].Path)
	if filepath.Dir(dir) != task.TempDir || out.Screenshots[1].Path != filepath.Join(dir, "passwd") {
		t.Errorf("a screenshot outside the agent's directory: %+v", out.Screenshots)
	}
	args := read(t, log+".args")
	for _, want := range []string{"--mcp-config", `"command":"playwright-mcp"`, `"--output-dir","` + dir + `"`, `"PLAYWRIGHT_BROWSERS_PATH":"/opt/browsers"`, dir + "/new-field.png"} {
		if !strings.Contains(args, want) {
			t.Errorf("no %s in the arguments:\n%s", want, args)
		}
	}
	if text := task.Log.(*strings.Builder).String(); strings.Contains(text, "s3cret") || !strings.Contains(text, "https://org.test/frontdoor.jsp?…") {
		t.Errorf("the log must have the address without its session:\n%s", text)
	}
}

func TestNoBrowser(t *testing.T) {
	a, task, log := setup(t, "ok", 1)
	if _, err := a.Implement(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if args := read(t, log+".args"); strings.Contains(args, "browser") {
		t.Errorf("a browser nobody asked for:\n%s", args)
	}
	if a.UsesBrowser() {
		t.Error("UsesBrowser")
	}
}

func TestCheckNeedsTheBrowserServer(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	t.Setenv("PATH", t.TempDir())
	a := New(Options{Browser: true})
	if err := a.Check(agent.WithSandbox(context.Background(), false)); err == nil || !strings.Contains(err.Error(), browserServer) {
		t.Errorf("without a sandbox: %v", err)
	}
	if err := a.Check(agent.WithSandbox(context.Background(), true)); err != nil {
		t.Errorf("in a sandbox: %v", err)
	}
}
