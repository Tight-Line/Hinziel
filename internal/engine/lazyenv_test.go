package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/notify"
	"github.com/Tight-Line/hinziel/run"
)

func lazyFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.project.Settings.LazyEnvironment = true
	return f
}

func TestLazyEnvironmentIsNotMadeForAnAnswer(t *testing.T) {
	f := lazyFixture(t)
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if task.Environment != nil || !strings.Contains(task.Prompt, "You have no environment yet") {
			t.Errorf("environment %+v, prompt:\n%s", task.Environment, task.Prompt)
		}
		return &agent.Outcome{Reply: "It's exported daily."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if f.env.Ensures() != 0 || len(f.apiDep.Deployed()) != 0 || r.Environment != nil {
		t.Errorf("an answer made an environment: %d ensures, %d deploys", f.env.Ensures(), len(f.apiDep.Deployed()))
	}
	for _, name := range []string{StepProvisionEnvironment, StepDeployBase, StepRetrieve, StepDeploy} {
		if s := f.step(r, name); s.Status != stepSkipped {
			t.Errorf("step %s is %s, want skipped", name, s.Status)
		}
	}
	if got := f.tracker.Comments("T-1"); len(got) != 1 || !strings.HasPrefix(got[0].Body, "It's exported daily.") {
		t.Errorf("comments: %+v", got)
	}
}

func TestLazyEnvironmentOnRequest(t *testing.T) {
	f := lazyFixture(t)
	f.project.Notifiers = []Notifier{{On: append([]notify.EventType{notify.EventRunActivity}, notify.Progress...), Notifier: f.notifier}}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		out, err := Call(ctx, envVar(task, "HINZIEL_SOCKET"), "environment")
		if err != nil || !strings.Contains(out, "created") || !strings.Contains(out, "https://hz-shop-t-1-api.preview.test") {
			t.Errorf("environment: %v %q", err, out)
		}
		if out, err := Call(ctx, envVar(task, "HINZIEL_SOCKET"), "environment"); err != nil || strings.Contains(out, "created") {
			t.Errorf("asking again: %v %q", err, out)
		}
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		if out, err := agentDeploy(ctx, task); err != nil || !strings.Contains(out, "api: deployed") {
			t.Errorf("deploy: %v %q", err, out)
		}
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if f.env.Ensures() != 1 {
		t.Errorf("ensures: %d, want 1", f.env.Ensures())
	}
	// Base, then the agent's deploy; the deploy step had nothing new.
	if got := f.apiDep.Deployed(); len(got) != 2 || got[1].Commit != r.Commits["api"] {
		t.Errorf("deploys: %+v", got)
	}
	if s := f.step(r, StepProvisionEnvironment); s.Status != stepDone {
		t.Errorf("provision step: %s", s.Status)
	}
	if r.CurrentStep != "" || r.Environment == nil {
		t.Errorf("current step %q, environment %+v", r.CurrentStep, r.Environment)
	}
	var started []string
	var deploying []run.Activity
	for _, ev := range f.notifier.Events() {
		if ev.Type == notify.EventRunActivity {
			deploying = append(deploying, ev.Activities[len(ev.Activities)-1])
		}
		if ev.Type == notify.EventRunStepStarted {
			started = append(started, ev.Run.CurrentStep)
		}
	}
	if len(deploying) != 2 || deploying[0].Name != run.ActivityDeploy || !deploying[0].Finished.IsZero() || deploying[1].Finished.IsZero() || deploying[1].Failed {
		t.Errorf("the agent's deploy was announced as %v, want its start and its end", deploying)
	}
	if !strings.Contains(strings.Join(started, " "), "implement provision_environment deploy_base implement") {
		t.Errorf("steps announced: %v", started)
	}
}

func TestLazyEnvironmentForAChangeTheAgentDidntTry(t *testing.T) {
	f := lazyFixture(t)
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if f.env.Ensures() != 1 || r.Environment == nil {
		t.Fatalf("the change got no environment: %d ensures", f.env.Ensures())
	}
	if got := f.apiDep.Deployed(); len(got) != 1 || got[0].Commit != r.Commits["api"] {
		t.Errorf("deploys: %+v", got)
	}
	if body := f.tracker.Comments("T-1")[0].Body; !strings.Contains(body, "https://hz-shop-t-1-api.preview.test") {
		t.Errorf("the result doesn't link the environment: %q", body)
	}

	// The next run on the ticket uses that environment from the start.
	f.tracker.AddComment("T-1", "pm", "And a header row.")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if task.Environment == nil {
			t.Error("the existing environment wasn't given to the agent")
		}
		return &agent.Outcome{Reply: "Tomorrow."}, nil
	}
	if r := f.iterate(); r.Status != run.StatusSucceeded {
		t.Fatalf("iteration: %s %s", r.Status, r.Error)
	}
}

func TestStepsThatDoNothingAreNotAnnounced(t *testing.T) {
	f := lazyFixture(t)
	f.project.Notifiers = []Notifier{{On: notify.Progress, Notifier: f.notifier}}
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "export.go", "package main\n")
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	if r, err := f.start(); err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	announced := func() []string {
		var out []string
		for _, ev := range f.notifier.Events() {
			if ev.Type == notify.EventRunStepStarted {
				out = append(out, ev.Run.CurrentStep)
			}
		}
		return out
	}
	// The first run made the environment at its deploy step: announced.
	if got := strings.Join(announced(), " "); !strings.Contains(got, "deploy provision_environment") {
		t.Errorf("first run announced: %s", got)
	}
	before := len(announced())

	// A round in the same environment, where the agent deploys its change
	// itself: reusing the environment, deploy_base and the final deploy say
	// nothing.
	f.tracker.AddComment("T-1", "pm", "And a header row.")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "header.go", "package main\n")
		if _, err := agentDeploy(ctx, task); err != nil {
			t.Error(err)
		}
		return &agent.Outcome{Summary: "Added CSV export, with a header.", Reply: "Added the header."}, nil
	}
	if r := f.iterate(); r.Status != run.StatusSucceeded {
		t.Fatalf("iteration: %s %s", r.Status, r.Error)
	}
	for _, step := range announced()[before:] {
		if step == StepProvisionEnvironment || step == StepDeployBase || step == StepDeploy {
			t.Errorf("announced %s, which did nothing", step)
		}
	}
}
