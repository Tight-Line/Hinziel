// Package notify defines how people are told about runs (chat, email, ticket
// comments, …). Implementations live in subpackages.
package notify

import (
	"context"
	"time"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/run"
)

// Notifier tells people things. Routing (which events, which audience) is
// part of the factory: one notifier per audience/channel, each with its events.
type Notifier interface {
	Notify(ctx context.Context, ev *Event) error
}

type EventType string

const (
	EventRunStarted          EventType = "run.started"
	EventRunSucceeded        EventType = "run.succeeded"
	EventRunFailed           EventType = "run.failed"
	EventRunNeedsInput       EventType = "run.needs_input"
	EventRunAwaitingApproval EventType = "run.awaiting_approval"
	EventRunActionRequired   EventType = "run.action_required" // one per human action; Event.Action says which
	EventRunWaiting          EventType = "run.waiting"         // a step started waiting on something new
	// EventRunStepStarted: a step of the pipeline started (Run.CurrentStep
	// says which); not for skipped steps. When the agent asks for an
	// environment halfway through a step (Factory.LazyEnvironment), that
	// step is announced again once it goes on. Only notifiers that list it
	// in their events get it, see Progress.
	EventRunStepStarted EventType = "run.step_started"
	// EventRunActivity: the agent started or finished something slow within
	// its step (Event.Activity). Only notifiers that list it get it.
	EventRunActivity EventType = "run.activity"
	// EventEnvironmentDestroyed: a ticket's environment was torn down. Event.Run
	// is the ticket's latest run, with EnvironmentDestroyed set.
	EventEnvironmentDestroyed EventType = "environment.destroyed"
)

// Common event sets for routing notifiers.
var (
	Finished = []EventType{EventRunSucceeded, EventRunFailed}
	Problems = []EventType{EventRunFailed, EventRunNeedsInput, EventRunAwaitingApproval, EventRunActionRequired}
	// Progress is a run's steps as they start, about ten per run. A notifier
	// subscribed to every event (no events listed) doesn't get them: they
	// would flood a chat channel.
	Progress = []EventType{EventRunStepStarted}
)

// ActivityDeploy is the agent deploying its change to try it.
const ActivityDeploy = "deploy"

// Activity is something slow the agent is doing within a step.
type Activity struct {
	Name    string    `json:"name"` // such as ActivityDeploy
	Started time.Time `json:"started"`
}

type Event struct {
	Type    EventType    `json:"type"`
	Run     run.Snapshot `json:"run"`              // structured data for plugins that want it
	Message core.Message `json:"message"`          // engine-rendered default text
	Action  *env.Action  `json:"action,omitempty"` // for run.action_required
	// Steps are the run's steps so far, in the pipeline's order.
	Steps []run.StepRecord `json:"steps,omitempty"`
	// Activity is what the agent is busy with, nil if nothing in particular.
	Activity *Activity `json:"activity,omitempty"`
}
