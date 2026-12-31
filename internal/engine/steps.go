package engine

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Tight-Line/hinziel/agent"
	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/dns"
	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/forge"
	"github.com/Tight-Line/hinziel/internal/names"
	"github.com/Tight-Line/hinziel/internal/sandbox"
	"github.com/Tight-Line/hinziel/internal/workspace"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
)

func (x *execution) runStep(ctx context.Context, name string) error {
	switch name {
	case StepFetchTicket:
		return x.fetchTicket(ctx)
	case StepPrepareWorkspace:
		return x.prepareWorkspace(ctx)
	case StepProvisionEnvironment:
		return x.provisionEnvironment(ctx)
	case StepDeployBase:
		// Deployers already done are skipped, so going on after a wait
		// doesn't deploy them again.
		_, err := x.deployAll(ctx, true)
		return err
	case StepImplement:
		return x.implement(ctx)
	case StepRetrieve:
		return x.retrieve(ctx)
	case StepFinalizeBranch:
		return x.finalizeBranch(ctx)
	case StepOpenChangeRequest:
		return x.openChangeRequests(ctx)
	case StepDeploy:
		// A lazy environment the agent never asked for: the change gets one.
		if err := x.ensureEnvironment(ctx, false); err != nil {
			return err
		}
		_, err := x.deployAll(ctx, true)
		return err
	case StepPublish:
		return x.publish(ctx)
	}
	return fmt.Errorf("unknown step %q", name)
}

func (x *execution) fetchTicket(ctx context.Context) error {
	t, err := x.p.Tracker.Fetch(ctx, x.r.Request.Ticket.ID)
	if err != nil {
		return err
	}
	x.r.Ticket = t
	if err := x.addReviewComments(ctx); err != nil {
		return err
	}
	if err := x.findFeedback(ctx); err != nil {
		return err
	}
	if x.r.Request.Iteration && len(x.r.Feedback) == 0 {
		return nil // nothing to do: the run ends here
	}
	x.downloadAttachments(ctx)
	x.moveTicket(ctx, tracker.StageInProgress)
	return nil
}

// earlierChangeRequests are the ones the ticket's runs opened, by repo: the
// latest run's, where several did.
func (x *execution) earlierChangeRequests(ctx context.Context) (map[string]*forge.ChangeRequest, error) {
	runs, err := x.e.store.List(ctx, run.Filter{Factory: x.p.Name, Ticket: &x.r.Request.Ticket})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(runs, func(a, b run.Snapshot) int { return a.StartedAt.Compare(b.StartedAt) })
	out := map[string]*forge.ChangeRequest{}
	for _, r := range runs {
		maps.Copy(out, r.ChangeRequests)
	}
	return out, nil
}

// addReviewComments adds what's written on the ticket's change requests to
// the ticket's comments, for the forges that can tell.
func (x *execution) addReviewComments(ctx context.Context) error {
	crs, err := x.earlierChangeRequests(ctx)
	if err != nil {
		return err
	}
	for _, cfg := range x.p.Repos {
		reader, ok := cfg.Forge.(forge.ChangeRequestReader)
		if cr := crs[cfg.Name]; ok && cr != nil {
			cs, err := reader.ChangeRequestComments(ctx, cr)
			if err != nil {
				return fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
			x.r.Ticket.Comments = append(x.r.Ticket.Comments, cs...)
		}
	}
	slices.SortStableFunc(x.r.Ticket.Comments, func(a, b tracker.Comment) int { return a.At.Compare(b.At) })
	return nil
}

// descriptions are what the ticket's change requests say now, by repo, for
// the forges that can tell.
func (x *execution) descriptions(ctx context.Context) (map[string]string, error) {
	crs, err := x.earlierChangeRequests(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, cfg := range x.p.Repos {
		reader, ok := cfg.Forge.(forge.ChangeRequestReader)
		if cr := crs[cfg.Name]; ok && cr != nil {
			if out[cfg.Name], err = reader.ChangeRequestDescription(ctx, cr); err != nil {
				return nil, fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
		}
	}
	return out, nil
}

// openTickets are the tracker's other open tickets, if it can list them. The
// agent can do without, so a failure is only logged.
func (x *execution) openTickets(ctx context.Context) []tracker.Ticket {
	l, ok := x.p.Tracker.(tracker.Lister)
	if !ok {
		return nil
	}
	ts, err := l.List(ctx)
	if err != nil {
		x.logf(StepImplement, "listing the other open tickets failed: %v", err)
		return nil
	}
	return slices.DeleteFunc(ts, func(t tracker.Ticket) bool { return t.Ref.ID == x.ticketID() || t.Key == x.r.Ticket.Key })
}

// say posts where the people are who this run works for: on the ticket, or
// in an iteration on what they commented on, change requests included. msg
// gets the URL of the change request it's for, "" for the ticket.
func (x *execution) say(ctx context.Context, msg func(on string) core.Message) error {
	x.r.Told = nil
	on := map[string]bool{}
	for _, c := range x.r.Feedback {
		on[c.On] = true
	}
	if len(on) == 0 || on[""] {
		if err := x.p.Tracker.Comment(ctx, x.ticketID(), msg("")); err != nil {
			return err
		}
		x.r.Told = append(x.r.Told, "")
	}
	crs, err := x.earlierChangeRequests(ctx)
	if err != nil {
		return err
	}
	for _, cfg := range x.p.Repos {
		if cr := crs[cfg.Name]; cr != nil && on[cr.URL] {
			if err := cfg.Forge.CommentChangeRequest(ctx, cr, msg(cr.URL)); err != nil {
				return fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
			x.r.Told = append(x.r.Told, cr.URL)
		}
	}
	return nil
}

// findFeedback makes the run an iteration (README, "Iteration") when the
// ticket's last run succeeded and people have commented since it read the
// ticket: those comments, without Hinziel's own, are the feedback. Comments
// that came in while that run worked count, as it never saw them.
func (x *execution) findFeedback(ctx context.Context) error {
	x.r.Previous, x.r.Feedback, x.r.Told = "", nil, nil
	runs, err := x.e.store.List(ctx, run.Filter{Factory: x.p.Name, Ticket: &x.r.Request.Ticket, Status: []run.Status{run.StatusSucceeded}})
	if err != nil {
		return err
	}
	var prev *run.Snapshot
	for i := range runs {
		if s := &runs[i]; s.ID != x.r.ID && (prev == nil || s.StartedAt.After(prev.StartedAt)) {
			prev = s
		}
	}
	if prev == nil {
		return nil
	}
	p, err := x.e.store.Load(ctx, prev.ID)
	if err != nil {
		return err
	}
	read := p.StartedAt
	for _, s := range p.Steps {
		if s.Name == StepFetchTicket && !s.Finished.IsZero() {
			read = s.Finished
		}
	}
	for _, c := range x.r.Ticket.Comments {
		if !c.Mine && c.At.After(read) {
			x.r.Feedback = append(x.r.Feedback, c)
		}
	}
	if len(x.r.Feedback) > 0 || x.r.Request.Iteration {
		x.r.Previous = p.ID
		x.logf(StepFetchTicket, "iteration on run %s: %d new comments", p.ID, len(x.r.Feedback))
	}
	return nil
}

// previousWork is the ticket's last run before this iteration that did
// something: runs that ignored their feedback, or had none, are passed over.
func (x *execution) previousWork(ctx context.Context) (*run.Run, error) {
	id := x.r.Previous
	for id != "" {
		p, err := x.e.store.Load(ctx, id)
		if err != nil {
			return nil, err
		}
		if p.Outcome != nil && !p.Outcome.Ignored {
			return p, nil
		}
		id = p.Previous
	}
	return nil, nil
}

// maxAttachment is the largest attachment downloaded for the agent.
const maxAttachment = 50 << 20

// downloadAttachments saves the files stored in the tracker to the run's
// directory, where the agent can read them: it has no tracker credentials.
// A file that can't be fetched keeps its URL in the prompt; it never fails
// the run.
func (x *execution) downloadAttachments(ctx context.Context) {
	f, ok := x.p.Tracker.(tracker.AttachmentFetcher)
	if !ok {
		return
	}
	dir := filepath.Join(x.e.store.Dir(x.r.ID), "attachments")
	for i := range x.r.Ticket.Attachments {
		a := &x.r.Ticket.Attachments[i]
		if !a.IsFile {
			continue
		}
		path := filepath.Join(dir, fmt.Sprintf("%02d-%s", i+1, safeFileName(a.Name)))
		if err := download(ctx, f, x.ticketID(), *a, path); err != nil {
			x.logf(StepFetchTicket, "attachment %q not downloaded: %v", a.Name, err)
			continue
		}
		a.Path = path
	}
}

func download(ctx context.Context, f tracker.AttachmentFetcher, ticket string, a tracker.Attachment, path string) error {
	rc, err := f.FetchAttachment(ctx, ticket, a)
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(rc, maxAttachment+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxAttachment {
		err = fmt.Errorf("larger than %d MB", maxAttachment>>20)
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeFileName(name string) string {
	name = strings.Trim(unsafeFileChars.ReplaceAllString(filepath.Base(name), "_"), "._")
	if name == "" {
		return "attachment"
	}
	return name
}

func (x *execution) reposDir() string { return filepath.Join(x.e.store.Dir(x.r.ID), "repos") }

// repo returns the run's checkout of a repo, cloning it on first use.
func (x *execution) repo(ctx context.Context, name string) (*workspace.Repo, error) {
	if ws, ok := x.repos[name]; ok {
		return ws, nil
	}
	cfg, err := x.repoConfig(name)
	if err != nil {
		return nil, err
	}
	remote, err := cfg.Forge.Remote(ctx)
	if err != nil {
		return nil, fmt.Errorf("repo %s: %w", name, err)
	}
	ws, err := workspace.Clone(ctx, remote, filepath.Join(x.reposDir(), name))
	if err != nil {
		return nil, fmt.Errorf("repo %s: %w", name, err)
	}
	x.repos[name] = ws
	return ws, nil
}

func (x *execution) repoConfig(name string) (Repo, error) {
	for _, r := range x.p.Repos {
		if r.Name == name {
			return r, nil
		}
	}
	return Repo{}, fmt.Errorf("unknown repo %q", name)
}

func (x *execution) prepareWorkspace(ctx context.Context) error {
	if envUp(x.r) {
		// No ticket, no branch of its own: the target branches as they are.
		for _, cfg := range x.p.Repos {
			ws, err := x.repo(ctx, cfg.Name)
			if err != nil {
				return err
			}
			if err := ws.CheckoutBranch(ctx, cfg.TargetBranch, "origin/"+cfg.TargetBranch); err != nil {
				return fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
			x.logf(StepPrepareWorkspace, "%s: %s", cfg.Name, cfg.TargetBranch)
		}
		return nil
	}
	if x.r.Branch == "" {
		if f := x.p.Settings.BranchName; f != nil {
			x.r.Branch = f(x.r.Ticket)
		} else {
			x.r.Branch = names.Branch(x.r.Ticket.Key, x.r.Ticket.Title)
		}
	}
	x.r.Start = map[string]string{}
	for _, cfg := range x.p.Repos {
		ws, err := x.repo(ctx, cfg.Name)
		if err != nil {
			return err
		}
		// A branch left by an earlier run for the same ticket is continued.
		start := "origin/" + cfg.TargetBranch
		exists, err := ws.RemoteBranchExists(ctx, x.r.Branch)
		if err != nil {
			return err
		}
		if exists {
			start = "origin/" + x.r.Branch
		}
		// The branch stays local until someone pushes a change to it, so a
		// repo the ticket doesn't touch gets no remote branch, MR or CI run.
		if err := ws.CheckoutBranch(ctx, x.r.Branch, start); err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
		if exists {
			if x.r.Start[cfg.Name], err = ws.Head(ctx); err != nil {
				return err
			}
		}
		x.logf(StepPrepareWorkspace, "%s: branch %s from %s", cfg.Name, x.r.Branch, start)
	}
	return nil
}

func (x *execution) provisionEnvironment(ctx context.Context) error {
	// `env up` names its environment as a ticket with its key would be.
	t, label := x.r.Ticket, "hinziel-ticket"
	if envUp(x.r) {
		t, label = &tracker.Ticket{Key: x.r.Request.EnvKey}, "hinziel-env-up"
	}
	name := names.Env(x.p.Name, t.Key)
	if f := x.p.Settings.EnvName; f != nil {
		name = f(t)
	}
	if err := x.e.tearingDownErr(x.p.Name, name); err != nil {
		return err
	}
	spec := env.Spec{Name: name, Labels: map[string]string{
		"hinziel-factory": x.p.Name,
		label:             t.Key,
		"hinziel-run":     string(x.r.ID),
	}}
	e, err := x.p.Provisioner.Ensure(ctx, spec)
	if err != nil {
		return err
	}
	if err := x.carryState(ctx, e); err != nil {
		return err
	}
	if e.Endpoints == nil {
		e.Endpoints = map[string]string{}
	}
	for _, ep := range x.p.Endpoints {
		u := ep.URL(e)
		e.Endpoints[ep.Name] = u
		if ep.DNS == nil || x.p.DNS == nil {
			continue
		}
		typ, value := ep.DNS(e)
		if typ == "" {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || parsed.Hostname() == "" {
			return fmt.Errorf("endpoint %s: URL %q has no host", ep.Name, u)
		}
		rec := dns.Record{Name: parsed.Hostname(), Type: typ, Value: value}
		if err := x.p.DNS.Ensure(ctx, rec); err != nil {
			return fmt.Errorf("endpoint %s: DNS: %w", ep.Name, err)
		}
		x.logf(StepProvisionEnvironment, "DNS %s %s -> %s", rec.Type, rec.Name, rec.Value)
	}
	if err := x.collectActions(ctx, e); err != nil {
		return err
	}
	x.r.Environment = e
	if err := x.save(ctx); err != nil {
		return err
	}
	x.logf(StepProvisionEnvironment, "environment %s ready", e.Name)
	return x.announceActions(ctx)
}

// carryState adds to e the State the deployers kept about it in earlier
// runs (deploy.Deployment.State): from the run that last changed it, if that
// run's environment is the same one (same ID) and wasn't torn down. What
// Ensure returned wins over what is carried.
func (x *execution) carryState(ctx context.Context, e *env.Environment) error {
	runs, err := x.e.store.List(ctx, run.Filter{Factory: x.p.Name})
	if err != nil {
		return err
	}
	var prev *run.Snapshot
	for i := range runs {
		s := &runs[i]
		if s.Environment == nil || s.Environment.Name != e.Name || s.Environment.ID != e.ID || !s.EnvironmentDestroyed.IsZero() {
			continue
		}
		if prev == nil || s.UpdatedAt.After(prev.UpdatedAt) {
			prev = s
		}
	}
	if prev == nil {
		return nil
	}
	// What it deployed is still there: an iteration doesn't deploy the
	// same commit again.
	if x.r.Deployments == nil && len(prev.Deployments) > 0 {
		x.r.Deployments = map[string]*deploy.Deployment{}
		for k, d := range prev.Deployments {
			x.r.Deployments[k] = d
		}
	}
	for k, v := range prev.Environment.State {
		if _, ok := e.State[k]; ok {
			continue
		}
		if e.State == nil {
			e.State = map[string]string{}
		}
		e.State[k] = v
	}
	return nil
}

// mergeState applies a deployment's State to the environment: an empty
// value deletes the key.
func mergeState(e *env.Environment, state map[string]string) {
	for k, v := range state {
		if v == "" {
			delete(e.State, k)
			continue
		}
		if e.State == nil {
			e.State = map[string]string{}
		}
		e.State[k] = v
	}
}

// deployAll runs every deployer on its repo's current HEAD, which must be
// pushed. With skipDeployed, deployers that already deployed that commit are
// skipped. It returns one line per deployer, for the agent's deploy command.
func (x *execution) deployAll(ctx context.Context, skipDeployed bool) ([]string, error) {
	var report []string
	for _, d := range x.p.Deployers {
		ws, err := x.repo(ctx, d.Repo)
		if err != nil {
			return report, err
		}
		head, err := ws.Head(ctx)
		if err != nil {
			return report, err
		}
		if prev := x.r.Deployments[d.Name]; skipDeployed && prev != nil && prev.Commit == head {
			report = append(report, fmt.Sprintf("%s: %s already deployed", d.Name, short(head)))
			x.logf("", "deploy %s: %s already deployed", d.Name, short(head))
			continue
		}
		pushed, err := ws.IsPushed(ctx)
		if err != nil {
			return report, err
		}
		if !pushed {
			return report, fmt.Errorf("deployer %s: commit %s of repo %s is not pushed", d.Name, short(head), d.Repo)
		}
		wt := filepath.Join(x.e.store.Dir(x.r.ID), "deploy", d.Name)
		if err := ws.Worktree(ctx, wt, head); err != nil {
			return report, err
		}
		branch, err := x.remoteBranch(ctx, ws, d.Repo)
		if err != nil {
			return report, err
		}
		src := &deploy.Source{Repo: d.Repo, Workdir: wt, Branch: branch, Commit: head, Ticket: x.r.Ticket}
		dep, err := d.Deployer.Deploy(ctx, x.r.Environment, src)
		if err != nil {
			return report, fmt.Errorf("deployer %s: %w", d.Name, err)
		}
		if dep.Commit == "" {
			dep.Commit = head
		}
		mergeState(x.r.Environment, dep.State)
		if x.r.Deployments == nil {
			x.r.Deployments = map[string]*deploy.Deployment{}
		}
		x.r.Deployments[d.Name] = dep
		if err := x.save(ctx); err != nil {
			return report, err
		}
		line := fmt.Sprintf("%s: deployed %s", d.Name, short(head))
		if dep.URL != "" {
			line += " -> " + dep.URL
		}
		report = append(report, line)
		x.logf("", "deploy %s", line)
	}
	return report, nil
}

// remoteBranch is the branch a repo's HEAD is deployed from: the run branch
// once it has been pushed, else the target branch it started from.
func (x *execution) remoteBranch(ctx context.Context, ws *workspace.Repo, repo string) (string, error) {
	if x.r.Branch == "" { // env up
		cfg, err := x.repoConfig(repo)
		return cfg.TargetBranch, err
	}
	pushed, err := ws.RemoteBranchExists(ctx, x.r.Branch)
	if err != nil || pushed {
		return x.r.Branch, err
	}
	cfg, err := x.repoConfig(repo)
	return cfg.TargetBranch, err
}

func (x *execution) implement(ctx context.Context) error {
	if err := os.MkdirAll(x.agentDir(), 0o700); err != nil {
		return err
	}
	// What an interrupted agent was doing isn't going on any more.
	x.r.Activities = slices.DeleteFunc(x.r.Activities, func(a run.Activity) bool { return a.Finished.IsZero() })
	srv, err := x.serveSocket(ctx)
	if err != nil {
		return err
	}
	defer srv.close()

	task := &agent.Task{
		Workdir:     x.reposDir(),
		Ticket:      x.r.Ticket,
		Environment: x.r.Environment,
		Log:         x.log,
		TempDir:     x.agentDir(),
		Env: agentEnv(x.p.Settings.AgentEnv,
			"HINZIEL_BIN="+x.e.opts.Bin,
			"HINZIEL_RUN_ID="+string(x.r.ID),
			"HINZIEL_SOCKET="+srv.path,
		),
	}
	for _, cfg := range x.p.Repos {
		task.Repos = append(task.Repos, agent.Checkout{Name: cfg.Name, Path: filepath.Join(x.reposDir(), cfg.Name)})
	}
	var sb *sandbox.Lazy
	if x.p.Sandbox != nil {
		sb = sandbox.NewLazy(x.p.Sandbox, x.sandboxSpec(srv.path))
		task.Sandbox = sb
	}
	task.OpenTickets = x.openTickets(ctx)
	if x.r.Previous != "" {
		p, err := x.previousWork(ctx)
		if err != nil {
			return err
		}
		task.Feedback = x.r.Feedback
		task.Previous = &agent.Outcome{}
		if p != nil && p.Outcome != nil {
			task.Previous = p.Outcome
		}
		if task.Descriptions, err = x.descriptions(ctx); err != nil {
			return err
		}
	}
	task.Prompt = prompt(x.p, x.r, task)

	out, err := x.p.Agent.Implement(ctx, task)
	srv.close() // wait for in-flight deploys before touching run state
	x.endActivity(false)
	if sb != nil {
		if err := sb.Stop(ctx); err != nil {
			x.logf(StepImplement, "%v", err)
		}
	}
	if err != nil {
		return err
	}
	if out == nil {
		out = &agent.Outcome{}
	}
	if x.r.Previous == "" {
		out.Ignored = false // only feedback can be ignored
	}
	x.r.Outcome = out
	return nil
}

func (x *execution) retrievers() []Deployer {
	var out []Deployer
	for _, d := range x.p.Deployers {
		if _, ok := d.Deployer.(deploy.Retriever); ok {
			out = append(out, d)
		}
	}
	return out
}

func (x *execution) retrieve(ctx context.Context) error {
	for _, d := range x.retrievers() {
		ws, err := x.repo(ctx, d.Repo)
		if err != nil {
			return err
		}
		if err := d.Deployer.(deploy.Retriever).Retrieve(ctx, x.r.Environment, ws.Dir); err != nil {
			return fmt.Errorf("deployer %s: retrieve: %w", d.Name, err)
		}
	}
	return nil
}

func (x *execution) finalizeBranch(ctx context.Context) error {
	x.r.Commits = map[string]string{}
	for _, cfg := range x.p.Repos {
		ws, err := x.repo(ctx, cfg.Name)
		if err != nil {
			return err
		}
		if _, err := ws.CommitAll(ctx, commitMessage(x.r)); err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
		if err := ws.Fetch(ctx); err != nil {
			return err
		}
		differs, err := ws.DiffersFrom(ctx, "origin/"+cfg.TargetBranch)
		if err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
		if !differs {
			if err := ws.DeleteRemoteBranch(ctx, x.r.Branch); err != nil {
				return fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
			x.logf(StepFinalizeBranch, "%s: no changes, branch removed", cfg.Name)
			continue
		}
		if err := ws.Push(ctx, x.r.Branch); err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
		head, err := ws.Head(ctx)
		if err != nil {
			return err
		}
		x.r.Commits[cfg.Name] = head
		x.logf(StepFinalizeBranch, "%s: %s pushed", cfg.Name, short(head))
	}
	if err := x.findAnswer(ctx); err != nil {
		return err
	}
	if len(x.r.Commits) == 0 && !x.r.Answered {
		return &core.NeedsInputError{Question: noChangesQuestion(x.r)}
	}
	return nil
}

// findAnswer sets Answered if the agent replied and left every branch where
// it was, with its change request open already. The run then has nothing new
// to deploy or to describe.
func (x *execution) findAnswer(ctx context.Context) error {
	x.r.Answered = false
	if x.r.Outcome == nil || strings.TrimSpace(x.r.Outcome.Reply) == "" {
		return nil
	}
	if len(x.r.Commits) > 0 {
		crs, err := x.earlierChangeRequests(ctx)
		if err != nil {
			return err
		}
		for repo, head := range x.r.Commits {
			if head != x.r.Start[repo] || crs[repo] == nil {
				return nil
			}
		}
	}
	x.r.Answered = true
	return nil
}

func (x *execution) openChangeRequests(ctx context.Context) error {
	if x.r.ChangeRequests == nil {
		x.r.ChangeRequests = map[string]*forge.ChangeRequest{}
	}
	for _, cfg := range x.p.Repos {
		if _, changed := x.r.Commits[cfg.Name]; !changed {
			continue
		}
		cr, err := cfg.Forge.OpenChangeRequest(ctx, x.changeRequestInput(cfg, false))
		if err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
		x.r.ChangeRequests[cfg.Name] = cr
		if err := x.save(ctx); err != nil {
			return err
		}
		x.logf(StepOpenChangeRequest, "%s: %s", cfg.Name, cr.URL)
	}
	if len(x.r.ChangeRequests) < 2 {
		return nil
	}
	// Several repos: link every change request to the others.
	for _, cfg := range x.p.Repos {
		cr, ok := x.r.ChangeRequests[cfg.Name]
		if !ok {
			continue
		}
		if u, ok := cfg.Forge.(forge.ChangeRequestUpdater); ok {
			if err := u.UpdateChangeRequest(ctx, cr, x.changeRequestInput(cfg, true)); err != nil {
				return fmt.Errorf("repo %s: %w", cfg.Name, err)
			}
			continue
		}
		if err := cfg.Forge.CommentChangeRequest(ctx, cr, relatedMessage(x.r, cfg.Name)); err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
	}
	return nil
}

// changeRequestInput describes the change request of one repo as the run
// stands now; with related, it links the run's other change requests.
func (x *execution) changeRequestInput(cfg Repo, related bool) forge.ChangeRequestInput {
	in := forge.ChangeRequestInput{
		SourceBranch: x.r.Branch,
		TargetBranch: cfg.TargetBranch,
		Title:        x.r.Ticket.Key + ": " + x.r.Ticket.Title,
		Description:  changeRequestMessage(x.r),
		Draft:        x.p.Settings.DraftChangeRequests,
	}
	if related {
		rel := relatedMessage(x.r, cfg.Name)
		in.Description.Body += "\n\n" + rel.Body
		in.Description.Links = append(in.Description.Links, rel.Links...)
	}
	return in
}

func (x *execution) publish(ctx context.Context) error {
	x.postScreenshots(ctx) // first: the descriptions show them
	for _, cfg := range x.p.Repos {
		cr, ok := x.r.ChangeRequests[cfg.Name]
		if !ok {
			continue
		}
		// The description explains the whole change. It was written when the
		// change request was opened, by an earlier run perhaps, and human
		// actions confirmed since then would still show as pending.
		in := x.changeRequestInput(cfg, len(x.r.ChangeRequests) > 1)
		var err error
		if u, ok := cfg.Forge.(forge.ChangeRequestUpdater); ok {
			err = u.UpdateChangeRequest(ctx, cr, in)
		} else {
			err = cfg.Forge.CommentChangeRequest(ctx, cr, in.Description)
		}
		if err != nil {
			return fmt.Errorf("repo %s: %w", cfg.Name, err)
		}
	}
	if err := x.say(ctx, func(on string) core.Message { return resultMessage(x.p, x.r, on) }); err != nil {
		return err
	}
	if l, ok := x.p.Tracker.(tracker.Linker); ok {
		for _, link := range publishMessage(x.r).Links {
			if err := l.AddLink(ctx, x.ticketID(), link); err != nil {
				x.logf(StepPublish, "adding link to the ticket failed: %v", err)
			}
		}
	}
	x.moveTicket(ctx, tracker.StageInReview)
	return nil
}

func short(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
