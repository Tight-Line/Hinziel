package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/notify"
	"github.com/Tight-Line/hinziel/notify/notifytest"
	"github.com/Tight-Line/hinziel/notify/progress"
	"github.com/Tight-Line/hinziel/run"
)

// progressFixture is a fixture with a second notifier that follows the
// run's steps.
func progressFixture(t *testing.T) (*fixture, *notifytest.Fake) {
	f := newFixture(t)
	progress := &notifytest.Fake{}
	f.project.Notifiers = append(f.project.Notifiers, Notifier{On: notify.Progress, Notifier: progress})
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "fix.go", "package main\n")
		return nil, nil
	}
	return f, progress
}

// startedSteps are the steps progress was told about, in order.
func startedSteps(progress *notifytest.Fake) []string {
	var out []string
	for _, ev := range progress.Events() {
		if ev.Type == notify.EventRunStepStarted {
			out = append(out, ev.Run.CurrentStep)
		}
	}
	return out
}

func TestEveryStepThatRunsIsAnnouncedToProgressNotifiers(t *testing.T) {
	f, progress := progressFixture(t)

	r, err := f.start()
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != run.StatusSucceeded {
		t.Fatalf("status %s: %s", r.Status, r.Error)
	}

	var ran []string
	for _, s := range r.Steps {
		if s.Status == stepDone {
			ran = append(ran, s.Name)
		}
	}
	if got := startedSteps(progress); !slices.Equal(got, ran) {
		t.Errorf("announced steps %v, want the ones that ran: %v", got, ran)
	}
	if got := progress.Types(); slices.ContainsFunc(got, func(typ notify.EventType) bool { return typ != notify.EventRunStepStarted }) {
		t.Errorf("a Progress notifier got other events: %v", got)
	}
	if slices.Contains(f.notifier.Types(), notify.EventRunStepStarted) {
		t.Errorf("a notifier with no events listed got step events: %v", f.notifier.Types())
	}

	for _, ev := range progress.Events() {
		if ev.Run.CurrentStep != StepImplement {
			continue
		}
		msg := ev.Message
		if msg.Title != "shop T-1: the agent is working on the change" {
			t.Errorf("title %q", msg.Title)
		}
		if !strings.Contains(msg.Body, "Step 5 of 10") || !strings.Contains(msg.Body, string(r.ID)) {
			t.Errorf("body %q", msg.Body)
		}
	}
}

func TestAResumedStepIsAnnouncedAgain(t *testing.T) {
	f, progress := progressFixture(t)
	f.env.EnsureErrs = []error{errors.New("droplet quota exceeded")}

	r, _ := f.start()
	if r.Status != run.StatusFailed {
		t.Fatalf("status %s", r.Status)
	}
	if got := startedSteps(progress); got[len(got)-1] != StepProvisionEnvironment {
		t.Fatalf("announced %v, want it to end at the failed step", got)
	}
	before := len(startedSteps(progress))

	if err := f.eng.Resume(f.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	after := startedSteps(progress)[before:]
	if len(after) == 0 || after[0] != StepProvisionEnvironment {
		t.Errorf("after resume announced %v, want it to start again at %s", after, StepProvisionEnvironment)
	}
}

// The comment on the ticket that follows a run through a question, its
// answer and an environment the agent asks for.
func TestProgressCommentOverARun(t *testing.T) {
	f := lazyFixture(t)
	f.project.Notifiers = []Notifier{{On: progress.Events, Notifier: progress.New(f.tracker, progress.Options{
		Lines: []progress.Line{
			{Step: StepPrepareWorkspace, Text: "code"},
			{Step: StepImplement, Text: "read", WithEnvironment: "change"},
			{Step: StepProvisionEnvironment, Text: "environment"},
			{Step: StepDeployBase, Text: "base"},
		},
		Working: "working", Asked: "asked", Done: "done",
	})}}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		return nil, &core.NeedsInputError{Question: "Which columns?"}
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusNeedsInput {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}

	f.tracker.AddComment("T-1", "pm", "All of them.")
	var during string
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if _, err := Call(ctx, envVar(task, "HINZIEL_SOCKET"), "environment"); err != nil {
			t.Error(err)
		}
		cs := f.tracker.Comments("T-1")
		during = cs[len(cs)-1].Body
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	if err := f.eng.Resume(f.ctx, r.ID); err != nil {
		t.Fatal(err)
	}

	if want := "working\n\n- ✅ read\n- ✅ environment\n- ✅ base\n- ⏳ change"; during != want {
		t.Errorf("while the agent works:\n%s\nwant:\n%s", during, want)
	}
	// Its first comment, the question, its second comment, the result.
	got := f.tracker.Comments("T-1")
	if len(got) != 4 {
		t.Fatalf("%d comments, want 4: %+v", len(got), got)
	}
	if want := "asked\n\n- ✅ code\n- ⏸️ read"; got[0].Body != want {
		t.Errorf("first comment:\n%s\nwant:\n%s", got[0].Body, want)
	}
	if want := "done\n\n- ✅ read\n- ✅ environment\n- ✅ base\n- ✅ change"; got[2].Body != want {
		t.Errorf("second comment:\n%s\nwant:\n%s", got[2].Body, want)
	}
}

// What the agent says and deploys stays in the comment, a refused deploy too.
func TestAgentsProgressInTheComment(t *testing.T) {
	f := lazyFixture(t)
	f.project.Notifiers = []Notifier{{On: progress.Events, Notifier: progress.New(f.tracker, progress.Options{
		Lines: []progress.Line{{Step: StepImplement, Text: "read", WithEnvironment: "change",
			Activities:       map[string]string{run.ActivityDeploy: "install"},
			FailedActivities: map[string]string{run.ActivityDeploy: "refused"}}},
		Working: "working", Done: "done",
	})}}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if !strings.Contains(task.Prompt, "$HINZIEL_BIN progress") {
			t.Errorf("the agent isn't told how to say what it's doing:\n%s", task.Prompt)
		}
		socket := envVar(task, "HINZIEL_SOCKET")
		say := func(words ...string) {
			t.Helper()
			if _, err := Call(ctx, socket, "progress", words...); err != nil {
				t.Error(err)
			}
		}
		if _, err := Call(ctx, socket, "progress", " <> "); err == nil {
			t.Error("progress with nothing to say must fail")
		}
		say("Comparing", "the reports")
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		f.apiDep.DeployErrs = []error{errors.New("invalid column")}
		if _, err := agentDeploy(ctx, task); err == nil || !strings.Contains(err.Error(), "invalid column") {
			t.Errorf("the refused deploy: %v", err)
		}
		say("Trying it <!-- x -->\nwith @someone " + strings.Repeat("a", 200))
		if _, err := agentDeploy(ctx, task); err != nil {
			t.Error(err)
		}
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	note := "Trying it !-- x -- with someone "
	note += strings.Repeat("a", maxProgress-1-len(note)) + "…"
	want := "done\n\n- ✅ read\n- ✅ Comparing the reports\n- ⚠️ refused\n- ✅ " + note + "\n- ✅ install"
	if got := f.tracker.Comments("T-1")[0].Body; got != want {
		t.Errorf("comment:\n%s\nwant:\n%s", got, want)
	}
}
