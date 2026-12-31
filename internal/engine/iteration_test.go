package engine

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/internal/gittest"
	"github.com/Tight-Line/hinziel/notify"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
	"github.com/Tight-Line/hinziel/tracker/trackertest"
)

// firstRun runs T-1 once, with an agent that adds export.go.
func firstRun(t *testing.T, f *fixture) *run.Run {
	t.Helper()
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		commitAndPush(t, checkout(task, "api"), "export.go", "package main // csv\n")
		return &agent.Outcome{Summary: "Added CSV export."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("first run: %v %s %s", err, r.Status, r.Error)
	}
	return r
}

// iterate submits and executes a run that a comment trigger starts.
func (f *fixture) iterate() *run.Run {
	f.t.Helper()
	r, err := f.eng.Submit(f.ctx, run.Request{Factory: "shop", Ticket: tracker.TicketRef{ID: "T-1"}, Iteration: true})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.eng.Execute(f.ctx, r.ID); err != nil {
		f.t.Fatal(err)
	}
	return f.load(r.ID)
}

func TestIterationContinuesTheWorkWithTheNewComments(t *testing.T) {
	f := newFixture(t)
	first := firstRun(t, f)
	deploys := len(f.apiDep.Deployed())
	posted := len(f.tracker.Comments("T-1"))

	// Someone corrects the description, and the next round starts from that.
	in := f.api.Input(first.ChangeRequests["api"].ID)
	in.Description.Body = strings.Replace(in.Description.Body, "Added CSV export.", "Added CSV export, for admins only.", 1)
	if err := f.api.UpdateChangeRequest(f.ctx, first.ChangeRequests["api"], in); err != nil {
		t.Fatal(err)
	}

	f.tracker.AddComment("T-1", "pm", "Please add a header row.")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if task.Previous == nil || task.Previous.Summary != "Added CSV export." {
			t.Errorf("Previous: %+v", task.Previous)
		}
		if len(task.Feedback) != 1 || task.Feedback[0].Body != "Please add a header row." {
			t.Errorf("Feedback: %+v", task.Feedback)
		}
		for _, want := range []string{"Continue ticket T-1", "## New comments", "Please add a header row.", "The merge request of api has this description now", "> Added CSV export, for admins only."} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, task.Prompt)
			}
		}
		// Its own result comment is context, never feedback.
		news := task.Prompt[strings.Index(task.Prompt, "## New comments"):]
		if strings.Contains(news, "ready for review") || strings.Contains(news, "**hinziel:**") {
			t.Errorf("Hinziel's own comment is in the feedback:\n%s", news)
		}
		api := checkout(task, "api")
		if out, err := gittest.Output(api, "log", "--format=%s"); err != nil || !strings.Contains(out, "agent: export.go") {
			t.Errorf("the branch doesn't continue the earlier work: %v %s", err, out)
		}
		commitAndPush(t, api, "header.go", "package main // header\n")
		return &agent.Outcome{Summary: "Added CSV export, with a header row.", Reply: "Added the header row."}, nil
	}
	r := f.iterate()
	if r.Status != run.StatusSucceeded {
		t.Fatalf("iteration: %s %s", r.Status, r.Error)
	}
	if r.Previous != first.ID || r.Branch != first.Branch {
		t.Errorf("Previous %q, branch %q; want %q, %q", r.Previous, r.Branch, first.ID, first.Branch)
	}
	// deploy_base had nothing new to deploy; deploy took the new commit.
	if got := f.apiDep.Deployed()[deploys:]; len(got) != 1 || got[0].Commit != r.Commits["api"] {
		t.Errorf("deploys in the iteration: %+v", got)
	}
	comments := f.tracker.Comments("T-1")[posted:]
	if len(comments) != 1 || !strings.HasPrefix(comments[0].Body, "Added the header row.") || strings.Contains(comments[0].Body, "with a header row") {
		t.Errorf("the ticket should get the reply, not the summary: %+v", comments)
	}
	cr := r.ChangeRequests["api"]
	if cs := f.api.Comments(cr.ID); len(cs) != 0 {
		t.Errorf("nobody commented on the change request, but it got %+v", cs)
	}
	if desc := f.api.Input(cr.ID).Description.Body; !strings.Contains(desc, "Added CSV export, with a header row.") {
		t.Errorf("the change request should describe the whole change: %q", desc)
	}
	if f.tracker.Stage("T-1") != tracker.StageInReview {
		t.Errorf("stage %s", f.tracker.Stage("T-1"))
	}
}

func TestIterationThatIgnoresTheCommentsEndsQuietly(t *testing.T) {
	f := newFixture(t)
	firstRun(t, f)
	posted := len(f.tracker.Comments("T-1"))

	f.tracker.AddComment("T-1", "pm", "@ana, can you look at this tomorrow?")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		return &agent.Outcome{Ignored: true}, nil
	}
	r := f.iterate()
	if r.Status != run.StatusSucceeded {
		t.Fatalf("status %s %s", r.Status, r.Error)
	}
	for _, name := range []string{StepFinalizeBranch, StepOpenChangeRequest, StepDeploy, StepPublish} {
		if s := f.step(r, name); s.Status != stepSkipped {
			t.Errorf("step %s is %s, want skipped", name, s.Status)
		}
	}
	if got := f.tracker.Comments("T-1")[posted:]; len(got) != 0 {
		t.Errorf("an ignored comment got replies: %+v", got)
	}
	if f.tracker.Stage("T-1") != tracker.StageInReview {
		t.Errorf("stage %s", f.tracker.Stage("T-1"))
	}

	// The next iteration still knows what the work is.
	f.tracker.AddComment("T-1", "pm", "Rename the file to report.csv.")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if task.Previous == nil || task.Previous.Summary != "Added CSV export." {
			t.Errorf("Previous after an ignored run: %+v", task.Previous)
		}
		if len(task.Feedback) != 1 || !strings.Contains(task.Feedback[0].Body, "report.csv") {
			t.Errorf("Feedback: %+v", task.Feedback)
		}
		return &agent.Outcome{Reply: "Nothing to rename: it's already called that."}, nil
	}
	if r := f.iterate(); r.Status != run.StatusSucceeded {
		t.Fatalf("second iteration: %s %s", r.Status, r.Error)
	}
	if got := f.tracker.Comments("T-1")[posted:]; len(got) != 1 || !strings.HasPrefix(got[0].Body, "Nothing to rename") {
		t.Errorf("an answer without changes: %+v", got)
	}
}

func TestIterationWithoutNewCommentsDoesNothing(t *testing.T) {
	f := newFixture(t)
	firstRun(t, f)
	tasks, posted := len(f.agent.Tasks()), len(f.tracker.Comments("T-1"))

	r := f.iterate()
	if r.Status != run.StatusSucceeded || r.Previous == "" {
		t.Fatalf("status %s, previous %q", r.Status, r.Previous)
	}
	if len(f.agent.Tasks()) != tasks || len(f.tracker.Comments("T-1")) != posted {
		t.Error("an iteration with nothing new ran the agent or posted")
	}
}

func TestRunWithoutIterationIgnoresEarlierRunsWithoutComments(t *testing.T) {
	f := newFixture(t)
	firstRun(t, f)
	f.agent.Func = nil // changes nothing: the branch already differs
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	tasks := f.agent.Tasks()
	if last := tasks[len(tasks)-1]; last.Previous != nil || !strings.HasPrefix(last.Prompt, "Implement ticket") {
		t.Errorf("a plain re-run became an iteration: %+v", last.Previous)
	}
}

func TestIterationCanAskAndTheAnswerContinuesIt(t *testing.T) {
	f := newFixture(t)
	first := firstRun(t, f)
	posted := len(f.tracker.Comments("T-1"))

	f.tracker.AddComment("T-1", "pm", "Make it bigger.")
	calls := 0
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		calls++
		if !strings.Contains(task.Prompt, "ask your question instead of building") {
			t.Errorf("the prompt doesn't offer asking:\n%s", task.Prompt)
		}
		if calls == 1 {
			return nil, &core.NeedsInputError{Question: "Bigger: the font, or the number of rows?"}
		}
		var got []string
		for _, c := range task.Feedback {
			got = append(got, c.Body)
		}
		if want := []string{"Make it bigger.", "The font."}; !slices.Equal(got, want) {
			t.Errorf("feedback after the answer: %q, want %q", got, want)
		}
		if task.Previous == nil || task.Previous.Summary != "Added CSV export." {
			t.Errorf("Previous: %+v", task.Previous)
		}
		commitAndPush(t, checkout(task, "api"), "font.go", "package main // big\n")
		return &agent.Outcome{Summary: "Added CSV export, in a bigger font.", Reply: "The font is bigger now."}, nil
	}
	r := f.iterate()
	if r.Status != run.StatusNeedsInput {
		t.Fatalf("status %s %s", r.Status, r.Error)
	}
	if got := f.tracker.Comments("T-1")[posted:]; len(got) != 1 || !strings.Contains(got[0].Body, "the font, or the number of rows") {
		t.Fatalf("question not posted: %+v", got)
	}

	f.tracker.AddComment("T-1", "pm", "The font.")
	if err := f.eng.Resume(f.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if r = f.load(r.ID); r.Status != run.StatusSucceeded || r.Previous != first.ID {
		t.Fatalf("after the answer: %s %s, previous %q", r.Status, r.Error, r.Previous)
	}
	if got := f.tracker.Comments("T-1")[posted:]; len(got) != 2 || !strings.HasPrefix(got[1].Body, "The font is bigger now.") {
		t.Errorf("reply after the answer: %+v", got)
	}
}

func TestFirstRunThatOnlyAnswersSucceedsAndIsFollowed(t *testing.T) {
	f := newFixture(t)
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if !strings.Contains(task.Prompt, "only asks a question") {
			t.Errorf("the prompt doesn't offer answering:\n%s", task.Prompt)
		}
		return &agent.Outcome{Summary: "Looked at the export.", Reply: "The export is daily, at midnight."}, nil
	}
	r, err := f.start()
	if err != nil || r.Status != run.StatusSucceeded {
		t.Fatalf("%v %s %s", err, r.Status, r.Error)
	}
	if len(r.ChangeRequests) != 0 || f.api.BranchExists(r.Branch) {
		t.Errorf("an answer opened change requests %+v or left a branch", r.ChangeRequests)
	}
	for _, name := range []string{StepOpenChangeRequest, StepDeploy} {
		if s := f.step(r, name); s.Status != stepSkipped {
			t.Errorf("step %s is %s, want skipped", name, s.Status)
		}
	}
	got := f.tracker.Comments("T-1")
	if len(got) != 1 || !strings.HasPrefix(got[0].Body, "The export is daily, at midnight.") || strings.Contains(got[0].Body, "Could you clarify") || got[0].Title != "" {
		t.Fatalf("the ticket should get the answer: %+v", got)
	}

	// A follow-up is an iteration that knows the answer, and may change things.
	f.tracker.AddComment("T-1", "pm", "Make it hourly, then.")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if !strings.Contains(task.Prompt, "> The export is daily, at midnight.") || len(task.Feedback) != 1 {
			t.Errorf("iteration after an answer:\n%s", task.Prompt)
		}
		commitAndPush(t, checkout(task, "api"), "cron.go", "package main // hourly\n")
		return &agent.Outcome{Summary: "The export runs hourly.", Reply: "It's hourly now."}, nil
	}
	if r := f.iterate(); r.Status != run.StatusSucceeded || len(r.ChangeRequests) != 1 {
		t.Fatalf("iteration: %s %s, change requests %+v", r.Status, r.Error, r.ChangeRequests)
	}
}

// What people write on the merge request is feedback, and the answer goes
// there and nowhere else.
func TestIterationOnMergeRequestComments(t *testing.T) {
	f := newFixture(t)
	cr := firstRun(t, f).ChangeRequests["api"]
	onTicket, onCR := len(f.tracker.Comments("T-1")), len(f.api.Comments(cr.ID))

	f.api.AddComment(cr, "ana", "Why CSV?")
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if len(task.Feedback) != 1 || task.Feedback[0].Body != "Why CSV?" || !strings.Contains(task.Prompt, "**ana** (on the merge request "+cr.URL+"):") {
			t.Errorf("feedback %+v, prompt:\n%s", task.Feedback, task.Prompt)
		}
		return &agent.Outcome{Reply: "Because Excel opens it."}, nil
	}
	if r := f.iterate(); r.Status != run.StatusSucceeded {
		t.Fatalf("%s %s", r.Status, r.Error)
	}
	if got := f.api.Comments(cr.ID)[onCR:]; len(got) != 1 || !strings.HasPrefix(got[0].Body, "Because Excel opens it.") {
		t.Errorf("on the merge request: %+v", got)
	}
	if got := f.tracker.Comments("T-1")[onTicket:]; len(got) != 0 {
		t.Errorf("the ticket got it too: %+v", got)
	}

	if desc := f.api.Input(cr.ID).Description.Body; !strings.Contains(desc, "Added CSV export.") {
		t.Errorf("the answer replaced the description: %q", desc)
	}

	// Its own reply is no feedback. A question is asked where the comment
	// was, and answered there.
	onCR = len(f.api.Comments(cr.ID))
	f.api.AddComment(cr, "ana", "Make it bigger.")
	calls := 0
	f.agent.Func = func(ctx context.Context, task *agent.Task) (*agent.Outcome, error) {
		if calls++; calls == 1 {
			if len(task.Feedback) != 1 {
				t.Errorf("feedback: %+v", task.Feedback)
			}
			return nil, &core.NeedsInputError{Question: "The font?"}
		}
		if len(task.Feedback) != 2 || task.Feedback[1].Body != "Yes." {
			t.Errorf("feedback after the answer: %+v", task.Feedback)
		}
		commitAndPush(t, checkout(task, "api"), "font.go", "package main // big\n")
		return &agent.Outcome{Summary: "CSV export, bigger.", Reply: "It's bigger now."}, nil
	}
	r := f.iterate()
	if r.Status != run.StatusNeedsInput {
		t.Fatalf("%s %s", r.Status, r.Error)
	}
	if evs := eventsOf(f, notify.EventRunNeedsInput); len(evs) != 1 || !slices.Equal(evs[0].Run.Told, []string{cr.URL}) {
		t.Errorf("the notifiers aren't told where the question is: %+v", evs)
	}
	if got := f.api.Comments(cr.ID)[onCR:]; len(got) != 1 || !strings.Contains(got[0].Body, "The font?") || len(f.tracker.Comments("T-1")) != onTicket {
		t.Errorf("the question: %+v", got)
	}
	f.api.AddComment(cr, "ana", "Yes.")
	if err := f.eng.Resume(f.ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if r = f.load(r.ID); r.Status != run.StatusSucceeded || r.ChangeRequests["api"].URL != cr.URL {
		t.Errorf("after the answer: %s %s %+v", r.Status, r.Error, r.ChangeRequests)
	}
	if got := f.api.Comments(cr.ID)[onCR:]; len(got) != 2 || !strings.HasPrefix(got[1].Body, "It's bigger now.") || strings.Contains(got[1].Body, "CSV export, bigger.") ||
		!strings.Contains(got[1].Body, "- api: in the description above") || strings.Contains(got[1].Body, cr.URL) {
		t.Errorf("the change: %+v", got)
	}
	if len(f.tracker.Comments("T-1")) != onTicket {
		t.Errorf("the ticket got it too: %+v", f.tracker.Comments("T-1")[onTicket:])
	}
	if desc := f.api.Input(cr.ID).Description.Body; !strings.Contains(desc, "CSV export, bigger.") {
		t.Errorf("description: %q", desc)
	}

	// Asked in both places, answered in both.
	onTicket, onCR = len(f.tracker.Comments("T-1")), len(f.api.Comments(cr.ID))
	f.api.AddComment(cr, "ana", "How big?")
	f.tracker.AddComment("T-1", "pm", "How big is it?")
	f.agent.Func = func(context.Context, *agent.Task) (*agent.Outcome, error) {
		return &agent.Outcome{Reply: "14 points."}, nil
	}
	if r := f.iterate(); !slices.Equal(r.Told, []string{"", cr.URL}) {
		t.Errorf("told %q", r.Told)
	}
	if a, b := len(f.tracker.Comments("T-1"))-onTicket, len(f.api.Comments(cr.ID))-onCR; a != 1 || b != 1 {
		t.Errorf("%d answers on the ticket and %d on the merge request, want one each", a, b)
	}
}

func TestTheAgentKnowsTheOtherOpenTickets(t *testing.T) {
	f := newFixture(t)
	f.project.Tracker = trackertest.NewFake(
		tracker.Ticket{Key: "T-1", Title: "Add CSV export"},
		tracker.Ticket{Key: "T-2", Title: "Reports", Description: strings.Repeat("ž", maxExcerpt) + "THE END"},
		tracker.Ticket{Key: "T-3", Title: "No text"},
	)
	firstRun(t, f)
	task := f.agent.Tasks()[0]
	if len(task.OpenTickets) != 2 || !strings.Contains(task.Prompt, "**T-2: Reports**\n> ž") || !strings.Contains(task.Prompt, "**T-3: No text**") ||
		strings.Contains(task.Prompt, "THE END") || strings.Contains(task.Prompt, "**T-1: ") {
		t.Errorf("%d other tickets, prompt:\n%s", len(task.OpenTickets), task.Prompt)
	}
}
