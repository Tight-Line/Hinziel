package claudecode

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
)

// browserServer is the program that drives the agent's browser: Playwright's
// MCP server (npm: @playwright/mcp).
const browserServer = "playwright-mcp"

// browserPrompt tells the agent about its browser; %s is where its
// screenshots go. It needs the full path: the server saves a bare name in the
// directory Claude Code works in, not in --output-dir.
const browserPrompt = `You have a headless browser (the browser MCP tools). Use it only for your environment, and for pages of your own that you run to test the change.
- After your last deploy, look at every page your change shows on, as the people who use it would. Try the change there, not only that the page opens. If a page won't load or won't work in the browser, say so and move on.
- In your summary, say what you checked in the browser, what you saw, and what you couldn't check.
- Take screenshots that show the change. Always give the screenshot tool a full path in %[1]s, such as %[1]s/new-field.png: with only a name, the file lands in the repository and would be committed. List the ones worth showing in the outcome file, at most six, best first: "screenshots": [{"file": "new-field.png", "caption": "one short sentence on what it shows"}]. They go into the merge request's description, or with your reply if you change nothing, where everyone who can read the ticket may see them, so none that show a real person's details, a password or a login link. Leave the list out if the change shows on no page.`

// UsesBrowser reports whether the agent has a browser (Options.Browser).
func (a *Agent) UsesBrowser() bool { return a.opts.Browser }

// browserConfig is the MCP configuration that gives Claude Code its browser,
// saving files in dir.
func browserConfig(dir string, sandboxed bool) (string, error) {
	type server struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env,omitempty"`
	}
	s := server{Command: browserServer, Args: []string{
		"--headless", "--browser", "chromium",
		"--isolated", // a profile of its own, gone afterwards
		// Chromium's own sandbox doesn't work in most containers.
		"--no-sandbox",
		"--viewport-size", "1440x900",
		"--output-dir", dir,
	}}
	// A sandbox's image sets this itself. Without one, the agent gets only
	// a minimal environment, so an image's setting has to be passed on.
	if p := os.Getenv("PLAYWRIGHT_BROWSERS_PATH"); p != "" && !sandboxed {
		s.Env = map[string]string{"PLAYWRIGHT_BROWSERS_PATH": p}
	}
	data, err := json.Marshal(map[string]any{"mcpServers": map[string]server{"browser": s}})
	return string(data), err
}

var urlQuery = regexp.MustCompile(`[?#][^"\s]*`)

// loggable is a tool's input for the run's log. An address the browser opens
// may carry a session, so its query is left out.
func loggable(tool, input string) string {
	if strings.HasPrefix(tool, "mcp__browser__") {
		return urlQuery.ReplaceAllString(input, "?…")
	}
	return input
}
