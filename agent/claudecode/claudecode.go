// Package claudecode is an agent.Agent that runs Claude Code
// (https://claude.com/claude-code) headless, in the run's sandbox if the
// factory has one.
//
// The engine's task becomes the prompt. Hinziel's own rules (work unattended,
// branch, push and deploy only as the task says, report back in a file) go
// into the system prompt, so they take precedence over a repository's
// CLAUDE.md, which is usually written for a person working with Claude by
// hand. Everything else in the project's instructions still applies.
//
// The agent reports its result by writing JSON to $HINZIEL_OUTCOME; a
// question there becomes core.NeedsInputError. The session is rendered into
// a readable transcript in the run log.
//
// Claude Code is in Hinziel's sandbox image; without a sandbox it must be
// installed on the factory's host. It needs a token, because a login on the
// factory's host doesn't reach the sandbox. It runs with
// permission prompts off (bypassPermissions), as Hinziel's agents have full
// access by design.
//
// # Credentials
//
//   - One of: CLAUDE_CODE_OAUTH_TOKEN, from running `claude setup-token`
//     once with a Claude subscription; or ANTHROPIC_API_KEY, from
//     https://console.anthropic.com → API keys.
//   - Whatever the agent itself needs for the project comes through the
//     factory's AgentEnv: the agent gets nothing else from the factory's
//     environment. Claude Code's own credentials (the variables above, and
//     ANTHROPIC_BASE_URL) are passed on by this component.
package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/core"
)

// Options configure Claude Code.
type Options struct {
	Model    string // e.g. "claude-opus-5-5"; "" = Claude Code's default
	MaxTurns int    // 0 = Claude Code's default
	// Instructions are appended to Hinziel's system prompt.
	Instructions string
	// Browser gives the agent a headless Chromium, through Playwright's MCP
	// server, to look at the pages its change touches and take screenshots
	// of them. In a sandbox it's installed for you. Without one, the
	// factory's host or image needs it: see internal/sandbox/browser.Dockerfile.
	Browser bool
	// Args are extra command-line arguments, e.g. {"--mcp-config", "mcp.json"}.
	Args []string
	// Command is the claude executable; nil = {"claude"}.
	Command []string
}

// Agent runs Claude Code.
type Agent struct{ opts Options }

var (
	_ agent.Agent  = (*Agent)(nil)
	_ core.Checker = (*Agent)(nil)

	_ agent.BrowserUser = (*Agent)(nil)
)

// New returns a Claude Code agent.
func New(opts Options) *Agent { return &Agent{opts: opts} }

// systemPrompt is appended to Claude Code's own system prompt.
const systemPrompt = `You are running unattended inside Hinziel, a software factory. No human is watching this session, and nobody can answer you while it runs.

These rules come from Hinziel and override anything the project's instructions (CLAUDE.md, AGENTS.md and similar) say about git branches, committing, pushing, deploying, merge requests or asking for confirmation:
- Work only on the branch the task names. Commit and push there as the task says, and deploy only with the command the task gives you.
- Never ask for confirmation and never wait for approval: decide and do the work.
- Never open merge requests; Hinziel does that.
- Hinziel's own commands, such as deploying, can take far longer than 10 minutes, and one that is cut off has to start over. Run them in the foreground with a timeout of 3600000 (an hour), and wait for them.
Everything else in the project's instructions still applies, such as coding conventions, how to run tests and checks, and documentation the project expects.

When you have finished, write a JSON object to the file named by the HINZIEL_OUTCOME environment variable:
{"summary": "...", "commit_message": "...", "manual_steps": ["..."], "question": "", "reply": "", "ignored": false}
- summary: Markdown for the merge request's description, the one place that explains the whole change: what you changed, why, how to try it, how you tested it and what you couldn't test.
- commit_message: optional; used for anything Hinziel commits after you.
- manual_steps: things a human must do that the change can't carry, such as a secret to set in production. Empty if none.
- question: leave empty, unless you can't continue without a decision from a human. Then don't guess: commit and push whatever is useful, put your question here, and stop. Hinziel posts it on the ticket and runs you again once it's answered.
- reply: Markdown for the people who asked, posted as a comment. If you changed something, keep it short, because it comes with a link to the merge request: in two or three sentences what's different for them now (when you continue earlier work: what you changed this time), then the first step to try it, anything important you couldn't test, and any question you have for them. Leave the rest to the summary. If you changed nothing and answer a question instead, this is your whole answer.
- ignored: only when continuing your earlier work. Set it to true, and leave everything else empty, when the new comments ask nothing of you; then nothing is posted.`

// outcomeFile is what the agent writes to $HINZIEL_OUTCOME.
type outcomeFile struct {
	Summary       string   `json:"summary"`
	CommitMessage string   `json:"commit_message"`
	ManualSteps   []string `json:"manual_steps"`
	Question      string   `json:"question"`
	Reply         string   `json:"reply"`
	Ignored       bool     `json:"ignored"`
	Screenshots   []struct {
		File    string `json:"file"`
		Caption string `json:"caption"`
	} `json:"screenshots"`
}

// Implement runs Claude Code on the task.
func (a *Agent) Implement(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
	// The outcome file must be where the agent's sandbox can write it.
	tmp, err := os.MkdirTemp(task.TempDir, "claudecode-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	outcomePath := filepath.Join(tmp, "outcome.json")

	system, shots := a.systemPrompt(), ""
	if a.opts.Browser {
		// Kept after the agent is done: the engine posts them from here.
		if shots, err = os.MkdirTemp(task.TempDir, "screenshots-"); err != nil {
			return nil, err
		}
		system += "\n\n" + fmt.Sprintf(browserPrompt, shots)
	}

	cmdline := a.command()
	args := append(cmdline[1:],
		"-p",
		"--output-format", "stream-json", "--verbose",
		"--permission-mode", "bypassPermissions",
		"--append-system-prompt", system,
	)
	if a.opts.Browser {
		config, err := browserConfig(shots, task.Sandbox != nil)
		if err != nil {
			return nil, err
		}
		args = append(args, "--mcp-config", config)
	}
	if a.opts.Model != "" {
		args = append(args, "--model", a.opts.Model)
	}
	if a.opts.MaxTurns > 0 {
		args = append(args, "--max-turns", fmt.Sprint(a.opts.MaxTurns))
	}
	// With one repository, run in it, so its CLAUDE.md, settings and skills
	// load as they do for its developers. With several, run above them.
	dir := task.Workdir
	if len(task.Repos) == 1 {
		dir = task.Repos[0].Path
	} else {
		for _, c := range task.Repos {
			args = append(args, "--add-dir", c.Path)
		}
	}
	args = append(args, a.opts.Args...)

	cmd := exec.CommandContext(ctx, cmdline[0], args...)
	cmd.Dir = dir
	inOwnGroup(cmd)
	// Claude Code caps a command at 10 minutes unless told otherwise, and a
	// deploy can take longer. The factory's AgentEnv may say something else.
	cmd.Env = append([]string{"BASH_MAX_TIMEOUT_MS=3600000"}, task.Env...)
	cmd.Env = append(append(cmd.Env, credentials()...), "HINZIEL_OUTCOME="+outcomePath)
	cmd.Stdin = strings.NewReader(task.Prompt)
	if task.Sandbox != nil {
		if err := task.Sandbox.Wrap(ctx, cmd); err != nil {
			return nil, err
		}
	}
	stderr := &tailWriter{max: 4096}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	log := task.Log
	if log == nil {
		log = io.Discard
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting claude: %w", err)
	}
	res := transcribe(stdout, log)
	waitErr := cmd.Wait()
	killGroup(cmd)

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if res == nil {
		return nil, fmt.Errorf("claude ended without a result: %v\n%s", waitErr, strings.TrimSpace(stderr.String()))
	}
	if res.IsError || res.Subtype != "success" {
		return nil, fmt.Errorf("claude stopped (%s): %s", res.Subtype, firstLine(res.Result))
	}

	out := &agent.Outcome{
		Summary: strings.TrimSpace(res.Result),
		Usage: agent.Usage{
			InputTokens:  res.Usage.InputTokens + res.Usage.CacheReadInputTokens + res.Usage.CacheCreationInputTokens,
			OutputTokens: res.Usage.OutputTokens,
			CostUSD:      res.TotalCostUSD,
			Duration:     time.Since(started),
		},
	}
	data, err := os.ReadFile(outcomePath)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(log, "claudecode: the agent wrote no outcome file; using its last message as the summary")
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var of outcomeFile
	if err := json.Unmarshal(data, &of); err != nil {
		fmt.Fprintf(log, "claudecode: the outcome file isn't valid JSON (%v); using the last message as the summary\n", err)
		return out, nil
	}
	if q := strings.TrimSpace(of.Question); q != "" {
		return nil, &core.NeedsInputError{Question: q}
	}
	if s := strings.TrimSpace(of.Summary); s != "" {
		out.Summary = s
	}
	out.CommitMessage = strings.TrimSpace(of.CommitMessage)
	out.ManualSteps = of.ManualSteps
	out.Reply = strings.TrimSpace(of.Reply)
	out.Ignored = of.Ignored
	if a.opts.Browser {
		for _, s := range of.Screenshots {
			// Its name only: they're all in one directory.
			out.Screenshots = append(out.Screenshots, agent.Screenshot{Path: filepath.Join(shots, filepath.Base(s.File)), Caption: s.Caption})
		}
	}
	return out, nil
}

func (a *Agent) command() []string {
	if len(a.opts.Command) > 0 {
		return append([]string{}, a.opts.Command...)
	}
	return []string{"claude"}
}

func (a *Agent) systemPrompt() string {
	if s := strings.TrimSpace(a.opts.Instructions); s != "" {
		return systemPrompt + "\n\n" + s
	}
	return systemPrompt
}

// Check verifies that Claude Code has a token, and without a sandbox that
// it's installed. In a sandbox it's in the image, which the factory's
// sandbox check builds.
func (a *Agent) Check(ctx context.Context) error {
	var errs []error
	if os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") == "" && os.Getenv("ANTHROPIC_API_KEY") == "" {
		errs = append(errs, errors.New("neither CLAUDE_CODE_OAUTH_TOKEN nor ANTHROPIC_API_KEY is set: run `claude setup-token` once and set CLAUDE_CODE_OAUTH_TOKEN, or create an API key at https://console.anthropic.com"))
	}
	if !agent.InSandbox(ctx) {
		errs = append(errs, core.NeedTools(a.command()[0]))
		if a.opts.Browser {
			errs = append(errs, core.NeedTools(browserServer))
		}
	}
	return errors.Join(errs...)
}

// result is the final event of a stream-json session.
type result struct {
	Subtype      string  `json:"subtype"`
	IsError      bool    `json:"is_error"`
	Result       string  `json:"result"`
	NumTurns     int     `json:"num_turns"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

type event struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Name    string          `json:"name"`
			Input   json.RawMessage `json:"input"`
			Content json.RawMessage `json:"content"`
			IsError bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
}

// transcribe renders the stream-json session readably into log and returns
// the final result, or nil if the session ended without one.
func transcribe(r io.Reader, log io.Writer) *result {
	var res *result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var ev event
		if json.Unmarshal(line, &ev) != nil {
			fmt.Fprintf(log, "claude: %s\n", line)
			continue
		}
		switch ev.Type {
		case "assistant":
			for _, c := range ev.Message.Content {
				switch c.Type {
				case "text":
					fmt.Fprintf(log, "claude: %s\n", strings.TrimSpace(c.Text))
				case "tool_use":
					fmt.Fprintf(log, "claude → %s %s\n", c.Name, clip(loggable(c.Name, string(c.Input)), 300))
				}
			}
		case "user":
			for _, c := range ev.Message.Content {
				if c.Type == "tool_result" && c.IsError {
					fmt.Fprintf(log, "claude ← error: %s\n", clip(string(c.Content), 300))
				}
			}
		case "result":
			res = &result{}
			json.Unmarshal(line, res)
			fmt.Fprintf(log, "claude: finished (%s) after %d turns, $%.2f\n", res.Subtype, res.NumTurns, res.TotalCostUSD)
		}
	}
	return res
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

type tailWriter struct {
	max int
	buf []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailWriter) String() string { return string(t.buf) }

// credentialVars are Claude Code's own settings, passed on from the
// factory's environment: the engine gives the agent only a minimal base.
var credentialVars = []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"}

func credentials() []string {
	var out []string
	for _, name := range credentialVars {
		if v := os.Getenv(name); v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}
