// Package agent defines the coding agent that implements a ticket in a
// working tree (Claude Code, OpenHands, …). Implementations live in subpackages.
package agent

import (
	"context"
	"io"
	"os/exec"
	"time"

	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/tracker"
)

// Agent implements the task in the working tree. It works in a loop: edit,
// commit, push to the run branch, `hinziel deploy`, test against the
// environment. It MUST push only to the run branch, and MUST NOT open the
// change request; the engine does that, and commits whatever is left over.
type Agent interface {
	Implement(ctx context.Context, task *Task) (*Outcome, error)
}

type Task struct {
	// Workdir contains one checkout per factory repo (see Repos), all on the
	// run branch. The agent works here and may change any of them.
	Workdir string
	Repos   []Checkout
	Ticket  *tracker.Ticket
	// Environment is provisioned and running the base branch before the agent
	// starts, so it can run, test or click in it while working. Nil if the
	// project has no environment, or makes it only when the agent asks
	// (LazyEnvironment): then `$HINZIEL_BIN environment` makes it.
	Environment *env.Environment
	Prompt      string    // built by the engine from the ticket and the factory's Instructions
	Env         []string  // process environment: whatever access the agent needs, plus HINZIEL_BIN and HINZIEL_RUN_ID for `$HINZIEL_BIN deploy`/`retrieve`
	Log         io.Writer // full agent transcript goes here (run log)
	// Sandbox is the run's container, if the factory has one. An agent
	// component MUST start every process of the agent through it. Nil means
	// the agent's processes run on the factory's host, as the factory's user.
	// Paths in the task are the same inside as outside.
	Sandbox Sandbox
	// TempDir is for the agent component's own files, such as the file the
	// agent reports its outcome in. The agent's processes can reach it.
	TempDir string
	// Previous is what the agent reported when it last finished this
	// ticket, set when this run is an iteration: people commented on the
	// ticket since (Feedback), and the run continues the same branch,
	// environment and change requests. Nil on a ticket's first run.
	Previous *Outcome
	// Feedback are the comments on the ticket since the previous run read
	// it, without Hinziel's own: what this iteration is about. They are
	// in Ticket.Comments too, with the earlier ones.
	Feedback []tracker.Comment
	// Descriptions are the descriptions of the ticket's change requests as
	// they are now, by repo, in an iteration and where the forge can tell.
	// People may have edited them since Previous.Summary was written.
	Descriptions map[string]string
	// OpenTickets are the tracker's other open tickets, without comments,
	// if it can list them (tracker.Lister): the agent isn't to work on them,
	// but one may overlap with this ticket or have to come first.
	OpenTickets []tracker.Ticket
}

// Sandbox runs the agent's processes in the run's container.
type Sandbox interface {
	// Wrap turns cmd, prepared as if for the factory's host, into a command
	// that runs inside, with the same directory, environment and standard
	// streams. Call it before cmd.Start. cmd.Args[0] is looked up inside, so
	// the program need not exist on the host. It starts the sandbox if it
	// isn't running yet.
	Wrap(ctx context.Context, cmd *exec.Cmd) error
}

// BrowserUser is optional: an agent component whose agent has a browser of
// its own to look at the environment with. Its sandbox gets one installed,
// and its prompt says how to log in ($HINZIEL_BIN browser-login).
type BrowserUser interface {
	UsesBrowser() bool
}

// UsesBrowser reports whether a is a BrowserUser that uses one.
func UsesBrowser(a Agent) bool {
	b, ok := a.(BrowserUser)
	return ok && b.UsesBrowser()
}

type sandboxedKey struct{}

// WithSandbox records in ctx, for an agent component's Check, whether the
// factory's agent runs in a sandbox.
func WithSandbox(ctx context.Context, sandboxed bool) context.Context {
	return context.WithValue(ctx, sandboxedKey{}, sandboxed)
}

// InSandbox reports whether ctx is a Check for an agent that runs in a
// sandbox. If not, the programs the agent starts must be on the factory's
// host, and Check should say if they aren't (core.NeedTools).
func InSandbox(ctx context.Context) bool {
	b, _ := ctx.Value(sandboxedKey{}).(bool)
	return b
}

type Checkout struct {
	Name string // repo name from the factory
	Path string // absolute path of the checkout, inside Task.Workdir
}

type Outcome struct {
	Summary       string `json:"summary"`        // markdown; goes into the MR description
	CommitMessage string `json:"commit_message"` // optional; engine template is the fallback
	// ManualSteps are things a human must do that the change itself can't carry
	// (e.g. org settings the Salesforce Metadata API can't deploy, a production
	// secret to set). Listed in the change request and notifications.
	ManualSteps []string `json:"manual_steps,omitempty"`
	// Reply is for the people who asked, on the ticket or where they
	// commented: in short, what changed (in an iteration: this time) and how
	// to try it, or the answer to a question. Summary explains the whole
	// change, for the change request. "" = they get Summary.
	Reply string `json:"reply,omitempty"`
	// Ignored means the feedback asked nothing of the agent (people talking
	// among themselves, a thanks): it changed nothing, and the run ends
	// without posting anything. Only in an iteration.
	Ignored bool `json:"ignored,omitempty"`
	// Screenshots show the change, for the people on the ticket. The engine
	// posts them there if the tracker can hold pictures (tracker.ImagePoster).
	Screenshots []Screenshot `json:"screenshots,omitempty"`
	Usage       Usage        `json:"usage"`
}

// Screenshot is a picture the agent took of its change.
type Screenshot struct {
	Path    string `json:"path"` // a PNG, JPEG or WebP file inside Task.TempDir; the engine posts no other
	Caption string `json:"caption"`
	URL     string `json:"url,omitempty"` // where the tracker shows it, set by the engine
}

type Usage struct {
	InputTokens  int64         `json:"input_tokens"`
	OutputTokens int64         `json:"output_tokens"`
	CostUSD      float64       `json:"cost_usd"`
	Duration     time.Duration `json:"duration"`
}
