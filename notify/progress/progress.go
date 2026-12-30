// Package progress is a notify.Notifier that shows what a run is doing in
// one comment on its ticket, edited as the run goes on: a line for each
// stage it has reached, the last one in progress. It says only what has
// started, never what's to come, because a run finds out on the way what it
// needs: a question gets no environment, for example.
//
// Trackers don't notify anyone of an edit. So this is only for someone who
// looks at the ticket meanwhile; questions, results and failures still need
// comments of their own. The engine posts the first two. Once a question is
// answered, the run goes on in a new comment, below the answer.
//
// A follow-up round (run.Snapshot.Previous) may be set off by people talking
// to each other, so it gets a comment only once it does something other than
// its Minor lines.
//
// The line in progress says for how long, brought up to date every minute, so
// a slow stage doesn't look stuck.
//
// Subscribe it to Events.
//
// # Credentials
//
// None: it posts with the tracker it's given.
package progress

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/notify"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
)

// Events are the ones the notifier needs.
var Events = append(slices.Clone(notify.Progress),
	notify.EventRunActivity, notify.EventRunSucceeded, notify.EventRunFailed, notify.EventRunNeedsInput,
	notify.EventRunWaiting, notify.EventRunAwaitingApproval)

// Line is what the comment says about a step. Steps without one don't show.
type Line struct {
	Step string // the step's name, such as "implement"
	Text string
	// WithEnvironment replaces Text once the run has its environment. With
	// hinziel.Factory.LazyEnvironment the agent may ask for one halfway
	// through a step, which then shows as two lines, before and after. ""
	// = the step has one line, after the environment's.
	WithEnvironment string
	// Activities replaces the text while the agent is busy with one, such
	// as notify.ActivityDeploy.
	Activities map[string]string
	// Minor lines alone aren't worth a comment in a follow-up round.
	Minor bool
}

// Options configure the notifier.
type Options struct {
	Lines []Line
	// The comment's first line, by what the run is doing. "" = a default.
	Working, Asked, Done, Failed string
}

// Notifier keeps the comment.
type Notifier struct {
	tracker tracker.CommentSetter
	opts    Options
	every   time.Duration // how often the time is brought up to date
	now     func() time.Time

	mu    sync.Mutex
	clock map[run.ID]context.CancelFunc // stops the run's updates
}

// maxClock ends the updates of a step that never says it's over.
const maxClock = 6 * time.Hour

var _ notify.Notifier = (*Notifier)(nil)

// New returns a notifier that comments through tr, usually the factory's
// Tracker.
func New(tr tracker.CommentSetter, opts Options) *Notifier {
	for _, d := range []struct {
		field *string
		text  string
	}{
		{&opts.Working, "**I'm on it.** I'll keep this comment up to date."},
		{&opts.Asked, "**I have a question,** in a separate comment."},
		{&opts.Done, "**Done.** My answer is in a separate comment."},
		{&opts.Failed, "**I had to stop.**"},
	} {
		if *d.field == "" {
			*d.field = d.text
		}
	}
	return &Notifier{tracker: tr, opts: opts, every: time.Minute, now: time.Now, clock: map[run.ID]context.CancelFunc{}}
}

// provision is the step that makes the environment. The engine's names
// can't be imported here; the tests check that this is one.
const provision = "provision_environment"

const (
	statusRunning = "running"
	statusDone    = "done"
	statusFailed  = "failed"
)

type entry struct {
	line   Line
	text   string
	status string
	at     time.Time // orders the lines
}

// Notify brings the run's comment up to date, and keeps the time in it so
// while the run works.
func (n *Notifier) Notify(ctx context.Context, ev *notify.Event) error {
	if ev.Run.Ticket == nil || ev.Run.Ticket.Ref.ID == "" || !slices.Contains(Events, ev.Type) {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if stop := n.clock[ev.Run.ID]; stop != nil {
		stop()
		delete(n.clock, ev.Run.ID)
	}
	if ev.Type == notify.EventRunStepStarted || ev.Type == notify.EventRunActivity {
		// The agent's request, which ctx may belong to, can end before.
		clock, stop := context.WithTimeout(context.WithoutCancel(ctx), maxClock)
		n.clock[ev.Run.ID] = stop
		go n.tick(clock, *ev)
	}
	return n.update(ctx, ev)
}

func (n *Notifier) tick(ctx context.Context, ev notify.Event) {
	t := time.NewTicker(n.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n.mu.Lock()
		// Stopped while it waited for the lock: a newer event has written.
		if ctx.Err() == nil {
			n.update(ctx, &ev) // the next one makes up for a failure
		}
		n.mu.Unlock()
	}
}

func (n *Notifier) update(ctx context.Context, ev *notify.Event) error {
	r := &ev.Run
	head, current := n.opts.Working, "⏳"
	switch ev.Type {
	case notify.EventRunStepStarted, notify.EventRunActivity:
	case notify.EventRunNeedsInput:
		head, current = n.opts.Asked, "⏸️"
	case notify.EventRunSucceeded:
		head = n.opts.Done
	case notify.EventRunFailed:
		head, current = n.opts.Failed, "❌"
	default: // parked: the comment stays as it is
		return nil
	}

	entries := n.entries(ev)
	followUp := r.Previous != "" && r.AnsweredAt.IsZero()
	if len(entries) == 0 || followUp && !slices.ContainsFunc(entries, func(e entry) bool { return !e.line.Minor }) {
		return nil
	}
	var b strings.Builder
	b.WriteString(head + "\n")
	for _, e := range entries {
		icon := "✅"
		switch {
		case e.status == statusRunning:
			icon = current
		case e.status == statusFailed && ev.Type == notify.EventRunNeedsInput:
			icon = current // the step that asked
		case e.status == statusFailed:
			icon = "❌"
		}
		b.WriteString("\n- " + icon + " " + e.text)
		if m := int(n.now().Sub(e.at).Minutes()); e.status == statusRunning && m > 0 {
			fmt.Fprintf(&b, " · %d min", m)
		}
	}
	key := string(r.ID)
	if !r.AnsweredAt.IsZero() {
		key += "-" + strconv.FormatInt(r.AnsweredAt.UnixMilli(), 10)
	}
	return n.tracker.SetComment(ctx, r.Ticket.Ref.ID, key, core.Message{Body: b.String()})
}

// entries are the comment's lines, in the order the run got to them.
func (n *Notifier) entries(ev *notify.Event) []entry {
	ran := func(s run.StepRecord) bool {
		return s.Status == statusRunning || s.Status == statusDone || s.Status == statusFailed
	}
	// When making the environment started; zero without one.
	var made time.Time
	for _, s := range ev.Steps {
		if s.Name == provision && ran(s) && s.Status != statusFailed {
			made = s.Started
		}
	}

	var out []entry
	for _, s := range ev.Steps {
		i := slices.IndexFunc(n.opts.Lines, func(l Line) bool { return l.Step == s.Name })
		if i < 0 || !ran(s) || s.Quiet || s.Started.Before(ev.Run.AnsweredAt) {
			continue
		}
		l := n.opts.Lines[i]
		e := entry{line: l, text: l.Text, status: s.Status, at: s.Started}
		running := s.Status == statusRunning
		switch {
		case made.IsZero() || s.Name == provision || !running && made.After(s.Finished):
			// It did without an environment.
		case !made.After(s.Started):
			e.text = cmp.Or(l.WithEnvironment, l.Text)
		default:
			// The environment was made halfway through this step.
			if l.WithEnvironment != "" {
				out = append(out, entry{line: l, text: l.Text, status: statusDone, at: s.Started})
				e.text = l.WithEnvironment
			}
			if running && ev.Run.CurrentStep != s.Name {
				continue // it goes on once the environment is there
			}
			for _, in := range ev.Steps {
				if ran(in) && in.Started.After(s.Started) && (running || !in.Finished.After(s.Finished)) && in.Finished.After(e.at) {
					e.at = in.Finished
				}
			}
		}
		if a := ev.Activity; a != nil && running && l.Activities[a.Name] != "" {
			e.text = l.Activities[a.Name]
			if a.Started.After(e.at) {
				e.at = a.Started
			}
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b entry) int { return a.at.Compare(b.at) })
	return out
}
