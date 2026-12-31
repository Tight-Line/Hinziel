package progress

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tight-Line/hinziel/internal/engine"
	"github.com/Tight-Line/hinziel/notify"
	"github.com/Tight-Line/hinziel/notify/notifytest"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
	"github.com/Tight-Line/hinziel/tracker/trackertest"
)

var options = Options{
	Lines: []Line{
		{Step: engine.StepPrepareWorkspace, Text: "get code", Minor: true},
		{Step: engine.StepProvisionEnvironment, Text: "make env"},
		{Step: engine.StepDeployBase, Text: "deploy base"},
		{Step: engine.StepImplement, Text: "read", WithEnvironment: "change", Minor: true,
			Activities:       map[string]string{run.ActivityDeploy: "try deploy"},
			FailedActivities: map[string]string{run.ActivityDeploy: "refused, fixing"}},
		{Step: engine.StepDeploy, Text: "final deploy"},
	},
	Working: "working", Asked: "asked", Done: "done", Failed: "failed",
}

func TestConformance(t *testing.T) {
	notifytest.Run(t, New(trackertest.NewFake(tracker.Ticket{Key: "HZ-1", Title: "x"}), options))
}

func TestProvisionIsAStep(t *testing.T) {
	if !slices.Contains(engine.Pipeline, provision) {
		t.Errorf("%q isn't one of %v", provision, engine.Pipeline)
	}
}

// at is a time n minutes into the run.
func at(n int) time.Time { return time.Date(2026, 1, 1, 10, n, 0, 0, time.UTC) }

func rec(name, status string, started, finished int) run.StepRecord {
	r := run.StepRecord{Name: name, Status: status, Started: at(started)}
	if status != statusRunning {
		r.Finished = at(finished)
	}
	return r
}

func act(name, text string, started, finished int) run.Activity {
	a := run.Activity{Name: name, Text: text, Started: at(started)}
	if finished > 0 {
		a.Finished = at(finished)
	}
	return a
}

func failed(a run.Activity) run.Activity {
	a.Failed = true
	return a
}

func TestLongCommentDropsTheOldest(t *testing.T) {
	tr := trackertest.NewFake(tracker.Ticket{Key: "T-1", Title: "Export"})
	ev := &notify.Event{Type: notify.EventRunSucceeded, Run: run.Snapshot{ID: "r1", Ticket: &tracker.Ticket{Ref: tracker.TicketRef{ID: "T-1"}}},
		Steps: []run.StepRecord{rec(engine.StepImplement, statusDone, 0, 50)}}
	for i := range maxLines + 4 {
		ev.Activities = append(ev.Activities, act("", fmt.Sprint("note ", i), i+1, i+1))
	}
	if err := New(tr, options).Notify(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(tr.Comments("T-1")[0].Body, "\n")
	if len(lines) != maxLines+3 || lines[2] != "- … 5 earlier steps" || lines[3] != "- ✅ note 4" {
		t.Errorf("%d lines: %q", len(lines), lines)
	}
}

func TestComment(t *testing.T) {
	prepared := rec(engine.StepPrepareWorkspace, statusDone, 0, 1)
	quiet := rec(engine.StepProvisionEnvironment, statusDone, 1, 1)
	quiet.Quiet = true
	for _, tc := range []struct {
		name     string
		typ      notify.EventType
		current  string
		previous run.ID
		answered time.Time
		steps    []run.StepRecord
		acts     []run.Activity
		now      time.Time
		want     string
	}{
		{name: "start", current: engine.StepPrepareWorkspace,
			steps: []run.StepRecord{rec(engine.StepPrepareWorkspace, statusRunning, 0, 0), {Name: engine.StepImplement, Status: "pending"}},
			want:  "working\n\n- ⏳ get code"},
		{name: "making the environment halfway", current: engine.StepProvisionEnvironment,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusRunning, 3, 0), rec(engine.StepImplement, statusRunning, 2, 0)},
			want:  "working\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ⏳ make env"},
		{name: "back to the step", current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepDeployBase, statusDone, 4, 6), rec(engine.StepImplement, statusRunning, 2, 0)},
			want:  "working\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ✅ deploy base · 2 min\n- ⏳ change"},
		{name: "the agent deploys", typ: notify.EventRunActivity, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusRunning, 2, 0)},
			acts:  []run.Activity{act("", "trying the form", 5, 6), act(run.ActivityDeploy, "", 6, 0)}, now: at(11),
			want: "working\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ✅ trying the form · 1 min\n- ⏳ try deploy · 5 min"},
		{name: "after a refused deploy", typ: notify.EventRunActivity, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusRunning, 2, 0)},
			acts:  []run.Activity{failed(act(run.ActivityDeploy, "", 4, 9))}, now: at(11),
			want: "working\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ⚠️ refused, fixing · 5 min\n- ⏳ change · 2 min"},
		{name: "the agent says what it does before there's an environment", typ: notify.EventRunActivity, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepImplement, statusRunning, 2, 0)},
			acts:  []run.Activity{act("", "comparing reports", 4, 0)}, now: at(6),
			want: "working\n\n- ✅ get code · 1 min\n- ✅ read\n- ⏳ comparing reports · 2 min"},
		{name: "a question after activities", typ: notify.EventRunNeedsInput, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepImplement, statusFailed, 2, 5)},
			acts:  []run.Activity{act("", "comparing reports", 4, 5)},
			want:  "asked\n\n- ✅ get code · 1 min\n- ✅ read\n- ⏸️ comparing reports · 1 min"},
		{name: "a question after a deploy", typ: notify.EventRunNeedsInput, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusFailed, 2, 10)},
			acts:  []run.Activity{act(run.ActivityDeploy, "", 4, 9)},
			want:  "asked\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ✅ try deploy · 5 min\n- ⏸️ change · 1 min"},
		{name: "done with activities", typ: notify.EventRunSucceeded,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusDone, 2, 12), rec(engine.StepDeploy, statusDone, 12, 12)},
			acts:  []run.Activity{act(run.ActivityDeploy, "", 4, 9), act("", "trying the form", 9, 12)},
			want:  "done\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ✅ try deploy · 5 min\n- ✅ trying the form · 3 min\n- ✅ final deploy"},
		{name: "activities from before the answer", typ: notify.EventRunActivity, current: engine.StepImplement, answered: at(20),
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusRunning, 21, 0)},
			acts:  []run.Activity{act("", "old", 5, 6), act("", "new", 22, 0)}, now: at(22),
			want: "working\n\n- ⏳ new"},
		{name: "a follow-up where the agent only says something", typ: notify.EventRunActivity, current: engine.StepImplement, previous: "r0",
			steps: []run.StepRecord{prepared, quiet, rec(engine.StepImplement, statusRunning, 2, 0)},
			acts:  []run.Activity{act("", "reading the comments", 3, 0)}},
		{name: "a follow-up that deploys", typ: notify.EventRunActivity, current: engine.StepImplement, previous: "r0",
			steps: []run.StepRecord{prepared, quiet, rec(engine.StepImplement, statusRunning, 2, 0)},
			acts:  []run.Activity{act("", "reading the comments", 3, 4), act(run.ActivityDeploy, "", 4, 0)}, now: at(4),
			want: "working\n\n- ✅ get code · 1 min\n- ✅ reading the comments · 1 min\n- ⏳ try deploy"},
		{name: "the environment couldn't be made", current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusFailed, 3, 4), rec(engine.StepImplement, statusRunning, 2, 0)},
			want:  "working\n\n- ✅ get code · 1 min\n- ⏳ read\n- ❌ make env · 1 min"},
		{name: "done", typ: notify.EventRunSucceeded,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepDeployBase, statusDone, 4, 6), rec(engine.StepImplement, statusDone, 2, 9), rec(engine.StepDeploy, statusDone, 10, 11)},
			want:  "done\n\n- ✅ get code · 1 min\n- ✅ read · 1 min\n- ✅ make env · 1 min\n- ✅ deploy base · 2 min\n- ✅ change · 3 min\n- ✅ final deploy · 1 min"},
		{name: "environment made for the final deploy", typ: notify.EventRunSucceeded,
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 11, 12), rec(engine.StepImplement, statusDone, 2, 9), rec(engine.StepDeploy, statusDone, 10, 14)},
			want:  "done\n\n- ✅ get code · 1 min\n- ✅ read · 7 min\n- ✅ make env · 1 min\n- ✅ final deploy · 2 min"},
		{name: "an answer needs no environment", typ: notify.EventRunSucceeded,
			steps: []run.StepRecord{prepared, {Name: engine.StepProvisionEnvironment, Status: "skipped"}, rec(engine.StepImplement, statusDone, 2, 9)},
			want:  "done\n\n- ✅ get code · 1 min\n- ✅ read · 7 min"},
		{name: "question", typ: notify.EventRunNeedsInput, current: engine.StepImplement,
			steps: []run.StepRecord{prepared, rec(engine.StepImplement, statusFailed, 2, 3)},
			want:  "asked\n\n- ✅ get code · 1 min\n- ⏸️ read · 1 min"},
		{name: "after the answer", current: engine.StepImplement, answered: at(20),
			steps: []run.StepRecord{prepared, rec(engine.StepProvisionEnvironment, statusDone, 3, 4), rec(engine.StepImplement, statusRunning, 21, 0)},
			want:  "working\n\n- ⏳ change"},
		{name: "failure", typ: notify.EventRunFailed, current: engine.StepDeploy,
			steps: []run.StepRecord{prepared, rec(engine.StepDeploy, statusFailed, 2, 3)},
			want:  "failed\n\n- ✅ get code · 1 min\n- ❌ final deploy · 1 min"},
		{name: "follow-up that may be people talking", typ: notify.EventRunSucceeded, previous: "r0",
			steps: []run.StepRecord{prepared, quiet, rec(engine.StepImplement, statusDone, 2, 3)}},
		{name: "follow-up that takes a while", current: engine.StepDeploy, previous: "r0",
			steps: []run.StepRecord{prepared, quiet, rec(engine.StepImplement, statusDone, 2, 3), rec(engine.StepDeploy, statusRunning, 4, 0)},
			want:  "working\n\n- ✅ get code · 1 min\n- ✅ change · 1 min\n- ⏳ final deploy"},
		{name: "follow-up after an answer", current: engine.StepImplement, previous: "r0", answered: at(20),
			steps: []run.StepRecord{prepared, quiet, rec(engine.StepImplement, statusRunning, 21, 0)},
			want:  "working\n\n- ⏳ change"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := trackertest.NewFake(tracker.Ticket{Key: "T-1", Title: "Export"})
			ev := &notify.Event{Type: tc.typ, Steps: tc.steps, Activities: tc.acts, Run: run.Snapshot{
				ID: "r1", CurrentStep: tc.current, Previous: tc.previous, AnsweredAt: tc.answered,
				Ticket: &tracker.Ticket{Ref: tracker.TicketRef{ID: "T-1"}},
			}}
			if ev.Type == "" {
				ev.Type = notify.EventRunStepStarted
			}
			n := New(tr, options)
			n.now = func() time.Time { return tc.now }
			if err := n.Notify(t.Context(), ev); err != nil {
				t.Fatal(err)
			}
			got := ""
			if cs := tr.Comments("T-1"); len(cs) > 0 {
				got = cs[0].Body
			}
			if got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestTimeIsKeptUpToDate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := trackertest.NewFake(tracker.Ticket{Key: "T-1", Title: "Export"})
		n := New(tr, options)
		ev := &notify.Event{Type: notify.EventRunStepStarted, Run: run.Snapshot{
			ID: "r1", CurrentStep: engine.StepDeploy, Ticket: &tracker.Ticket{Ref: tracker.TicketRef{ID: "T-1"}},
		}, Steps: []run.StepRecord{{Name: engine.StepDeploy, Status: statusRunning, Started: time.Now()}}}
		// The request the event came from ends; the time goes on.
		ctx, cancel := context.WithCancel(t.Context())
		if err := n.Notify(ctx, ev); err != nil {
			t.Fatal(err)
		}
		cancel()
		expect := func(want string) {
			t.Helper()
			if cs := tr.Comments("T-1"); len(cs) != 1 || cs[0].Body != want {
				t.Errorf("comments %+v, want one: %q", cs, want)
			}
		}
		expect("working\n\n- ⏳ final deploy")
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()
		expect("working\n\n- ⏳ final deploy · 3 min")

		done := *ev
		done.Type = notify.EventRunSucceeded
		done.Steps = []run.StepRecord{{Name: engine.StepDeploy, Status: statusDone, Started: ev.Steps[0].Started, Finished: time.Now()}}
		if err := n.Notify(t.Context(), &done); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		expect("done\n\n- ✅ final deploy · 3 min")
	})
}

func TestSaysWhereTheReplyIs(t *testing.T) {
	const pr = "https://forge.test/pull/2"
	for want, told := range map[string][]string{
		"see it in a new comment below":              {""},
		"see it on " + pr:                            {pr},
		"see it in a new comment below and on " + pr: {"", pr},
		"see it in a separate comment":               nil,
	} {
		for _, typ := range []notify.EventType{notify.EventRunNeedsInput, notify.EventRunSucceeded} {
			tr := trackertest.NewFake(tracker.Ticket{Key: "T-1", Title: "Export"})
			o := options
			o.Asked, o.Done = "see it "+Where, "see it "+Where
			ev := &notify.Event{Type: typ, Steps: []run.StepRecord{rec(engine.StepImplement, statusDone, 0, 1)},
				Run: run.Snapshot{ID: "r1", Told: told, Ticket: &tracker.Ticket{Ref: tracker.TicketRef{ID: "T-1"}}}}
			if err := New(tr, o).Notify(t.Context(), ev); err != nil {
				t.Fatal(err)
			}
			if got, _, _ := strings.Cut(tr.Comments("T-1")[0].Body, "\n"); got != want {
				t.Errorf("%s, told %q: %q, want %q", typ, told, got, want)
			}
		}
	}
}
