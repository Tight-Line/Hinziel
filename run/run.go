// Package run defines a pipeline run: its request, status, persisted state and
// the Store that keeps it. It is data only; the engine lives in internal/engine.
package run

import (
	"context"
	"time"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/forge"
	"github.com/Tight-Line/hinziel/tracker"
)

type ID string

type Request struct {
	Factory     string            `json:"factory"` // set by the Dispatcher a trigger is given
	Ticket      tracker.TicketRef `json:"ticket"`
	RequestedBy string            `json:"requested_by"`    // free-form: "cli:lpapez", "trello:<memberId>"
	Gates       []string          `json:"gates,omitempty"` // step names; override the factory's gates for this run
	// EnvKey is set by `env up` instead of Ticket: the run has no ticket. It
	// provisions the environment the factory would name for a ticket with
	// this key and deploys the target branches to it, and does nothing else.
	EnvKey string `json:"env_key,omitempty"`
	// Iteration asks only for an iteration on the ticket's latest comments
	// (Snapshot.Previous): with no new comments, the run ends without
	// doing anything. Set by triggers that follow a ticket's conversation.
	Iteration bool `json:"iteration,omitempty"`
}

type Status string

const (
	StatusQueued           Status = "queued"
	StatusRunning          Status = "running"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusWaiting          Status = "waiting" // a step waits on someone or something else (core.WaitError)
	StatusNeedsInput       Status = "needs_input"
	StatusSucceeded        Status = "succeeded"
	StatusFailed           Status = "failed"
	StatusCancelled        Status = "cancelled"
)

// Snapshot is the read-only view of a run that triggers and notifiers get.
type Snapshot struct {
	ID          ID              `json:"id"`
	Factory     string          `json:"factory"`
	Status      Status          `json:"status"`
	CurrentStep string          `json:"current_step"`
	Ticket      *tracker.Ticket `json:"ticket,omitempty"`
	// Previous is the ticket's earlier run this one iterates on, when people
	// commented on the ticket after that run finished (agent.Task.Previous).
	Previous ID `json:"previous,omitempty"`
	// AnsweredAt is when the run last continued after waiting for an answer
	// (needs_input); zero if it never asked.
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	// Told is where the run's last question or result was posted: the URLs
	// of change requests, and "" for the ticket.
	Told   []string `json:"told,omitempty"`
	Branch string   `json:"branch,omitempty"` // same name in every repo
	// ChangeRequests has one entry per repo the run changed, keyed by repo name.
	// Repos without changes get no change request.
	ChangeRequests map[string]*forge.ChangeRequest `json:"change_requests,omitempty"`
	Environment    *env.Environment                `json:"environment,omitempty"`
	// EnvironmentDestroyed is when Environment was torn down; zero while it exists.
	EnvironmentDestroyed time.Time `json:"environment_destroyed,omitempty"`
	// Deployments holds the latest deployment per deployer, keyed by deployer name.
	Deployments map[string]*deploy.Deployment `json:"deployments,omitempty"`
	// WaitingFor and WaitUntil say what a waiting run waits for, and when its
	// step is next checked.
	WaitingFor string    `json:"waiting_for,omitempty"`
	WaitUntil  time.Time `json:"wait_until,omitempty"`
	// Actions are the human actions of the run's environment and their progress.
	Actions   []Action  `json:"actions,omitempty"`
	Error     string    `json:"error,omitempty"`
	StartedAt time.Time `json:"started_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Run is the mutable state passed between steps and persisted after each one.
type Run struct {
	Snapshot
	Request Request           `json:"request"`
	Commits map[string]string `json:"commits,omitempty"` // repo name -> pushed head
	// Start is where the ticket's branch stood when the run took it up, by
	// repo; without an entry, the repo had no such branch yet.
	Start   map[string]string `json:"start,omitempty"`
	Outcome *agent.Outcome    `json:"outcome,omitempty"`
	// Answered says that the agent only replied and changed nothing.
	Answered bool `json:"answered,omitempty"`
	// Feedback are the comments that made this run an iteration (Previous).
	Feedback []tracker.Comment `json:"feedback,omitempty"`
	// Approved lists the gates (step names) this run has been approved past.
	Approved []string `json:"approved,omitempty"`
	// Question is what a needs_input run waits to be told, when a component
	// asked with an ID (core.NeedsInputError); nil for the agent's questions.
	Question *Question `json:"question,omitempty"`
	// Answers are given to the step that asked, by question ID, until it
	// passes or asks again.
	Answers map[string]Answer `json:"answers,omitempty"`
	Steps   []StepRecord      `json:"steps"`
	// Activities are what the agent did while it worked, oldest first.
	Activities []Activity `json:"activities,omitempty"`
}

// ActivityDeploy is the agent deploying its change to try it.
const ActivityDeploy = "deploy"

// Activity is a stretch of the agent's work: a deploy, or whatever the agent
// says it's doing, until it does something else.
type Activity struct {
	Name     string    `json:"name,omitempty"` // such as ActivityDeploy; "" = Text says it
	Text     string    `json:"text,omitempty"` // the agent's words, one line
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"` // zero while it goes on
	Failed   bool      `json:"failed,omitempty"`
}

// Action is a human action of the run's environment (env.Action), with its progress.
type Action struct {
	env.Action
	Announced bool `json:"announced,omitempty"` // run.action_required was emitted
	Done      bool `json:"done,omitempty"`      // someone confirmed it (approve)
}

// Question is a question a component asked with an ID.
type Question struct {
	ID   string `json:"id"`
	Step string `json:"step"` // the step that asked, and gets the answer
}

// Answer is a human's answer to a Question.
type Answer struct {
	Step string    `json:"step"`
	Text string    `json:"text"`
	By   string    `json:"by,omitempty"`
	At   time.Time `json:"at"`
}

type StepRecord struct {
	Name     string    `json:"name"`
	Status   string    `json:"status"` // pending|running|waiting|done|skipped|failed
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Error    string    `json:"error,omitempty"`
	// Quiet steps found their work already done, such as provisioning that
	// reuses the ticket's environment, and weren't announced.
	Quiet bool `json:"quiet,omitempty"`
}

// Store persists runs. v1: one JSON file per run under $XDG_STATE_HOME/hinziel.
type Store interface {
	Save(ctx context.Context, r *Run) error
	Load(ctx context.Context, id ID) (*Run, error)
	List(ctx context.Context, f Filter) ([]Snapshot, error)
}

type Filter struct {
	Factory string
	Ticket  *tracker.TicketRef
	EnvKey  string // runs of `env up` with this key
	Status  []Status
	Limit   int
}
