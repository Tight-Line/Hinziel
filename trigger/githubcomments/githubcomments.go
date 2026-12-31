// Package githubcomments is a trigger.Trigger that lets people talk to the
// factory on a GitHub repository's issues, as they would to a colleague.
//
// A comment that @mentions the factory's GitHub user starts a run on its
// issue, e.g. "@hinziel, why does the export skip archived orders?". From
// then on the trigger follows the issue's conversation: once a run has
// finished, every later comment, whoever it's from and with or without the
// mention, starts an iteration (README, "Iteration"), in which the agent
// decides whether it asks for a change, an answer, a question back or
// nothing. A comment that comes in while a run works starts one when that
// run succeeds. Following stops when the issue is closed; a mention starts
// it again. After a run failed, only a mention tries again: the run resumes
// from the step that failed, and once it succeeds the comment itself starts
// an iteration. The comments that start or continue work get an "eyes"
// reaction, not a reply, so a conversation among people isn't interrupted.
// A mention with the word "teardown" destroys the issue's environment
// instead. The user is whoever the token belongs to, unless Options.Mention
// names another, so each installation answers to its own name without
// configuration.
//
// On an issue whose run waits for an answer (needs_input), the next comment
// is the answer, whoever it's from and with or without the mention: to a
// component's question, such as a login, or to the agent's, which reads it
// on the issue. Only a mention with "teardown" still means that.
//
// A comment becomes part of the agent's prompt. Only the repository's
// collaborators can comment on a private repository; on a public one,
// anyone can, so don't use it there.
//
// It polls the repository's issue comments, so it needs no public URL and no
// webhook: it runs anywhere the daemon does, a laptop included. Only
// comments made while it runs count: those from before it started, or from
// while it was stopped, are not picked up. Comments ending in
// tracker/github's Signature are ignored, because Hinziel posts them itself:
// those may come from the same token as a person's.
//
// # Pull requests
//
// What people write on a pull request that Hinziel opened counts as if it
// were on the issue: comments in its conversation, comments on its lines and
// the texts of reviews. It's followed while the pull request is open. Bots
// are ignored there unless they mention the user: CI likes to comment on
// pull requests. Other pull requests are left alone. Replies go where the
// comment was. A review gets no reaction, which GitHub's API doesn't offer.
//
// It replies on the issue only when it can't do what a comment asks (the
// issue's run awaits approval, say). A teardown's success is announced by the
// factory's notifiers (environment.destroyed), as is a teardown for other
// reasons.
//
// # Credentials
//
// The same GITHUB_TOKEN as tracker/github: it reads the repository's issue
// comments and posts the replies, under the token's user. For the comments on
// pull requests it needs Pull requests as well, read and write.
package githubcomments

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/internal/apiclient"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
	ghtracker "github.com/Tight-Line/hinziel/tracker/github"
	"github.com/Tight-Line/hinziel/trigger"
)

type Options struct {
	Repo  string // owner and name, e.g. "acme/app"
	Token string
	// Mention is the GitHub user comments must @mention, without the "@";
	// "" = the token's user.
	Mention string
	// TeardownWord asks for the issue's environment to be destroyed
	// instead; "" = "teardown".
	TeardownWord string
	// Interval between polls; 0 = 30 seconds.
	Interval time.Duration
	// BaseURL of the API; "" = https://api.github.com. For GitHub Enterprise
	// Server it's https://<host>/api/v3.
	BaseURL string
}

// Trigger starts runs from comments on one repository's issues.
type Trigger struct {
	opts     Options
	api      *apiclient.Client
	teardown *regexp.Regexp
	// pending are issues commented on while a run worked, or to retry one
	// that failed: an iteration starts once it succeeds. Kept in memory only, by the poller.
	pending map[string]comment // issue -> the last such comment

	// The newest comment handled, of each kind: they're numbered separately.
	// Used only by the poller.
	issueCursor, lineCursor cursor
	lastReview              int64
	started                 time.Time
	reviewed                map[int]time.Time // pull request -> updated_at when its reviews were read
}

// cursor is where to go on reading a list of comments. `since` filters on
// when a comment was last updated, so it only narrows the listing; the
// comment ID decides what's new, and edits don't count again.
type cursor struct {
	since  time.Time
	lastID int64
}

var (
	_ trigger.Trigger = (*Trigger)(nil)
	_ core.Checker    = (*Trigger)(nil)
)

// pageSize is the most comments one request asks for.
const pageSize = 100

// New returns a comment trigger.
func New(opts Options) *Trigger {
	if opts.TeardownWord == "" {
		opts.TeardownWord = "teardown"
	}
	if opts.Interval == 0 {
		opts.Interval = 30 * time.Second
	}
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	return &Trigger{
		opts:     opts,
		teardown: wordRE(opts.TeardownWord),
		pending:  map[string]comment{},
		reviewed: map[int]time.Time{},
		api: &apiclient.Client{Name: "github", BaseURL: base, Auth: func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+opts.Token)
			r.Header.Set("Accept", "application/vnd.github+json")
			r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}},
	}
}

// wordRE matches w as a whole word, in any case. GitHub logins have dashes,
// so a dash continues a word: "@hinziel" doesn't match "@hinziel-bot".
func wordRE(w string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^\w-])` + regexp.QuoteMeta(w) + `($|[^\w-])`)
}

type comment struct {
	ID          int64     `json:"id"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"` // …/issues/<n>#issuecomment-…, or …/pull/<n>#… on a pull request
	CreatedAt   time.Time `json:"created_at"`
	SubmittedAt time.Time `json:"submitted_at"` // a review's, instead of CreatedAt
	User        struct {
		Login string `json:"login"`
		Type  string `json:"type"` // "User" or "Bot"
	} `json:"user"`

	reactions string // the API's path for reacting to it; "" = it can't be
}

// page is the address of the issue or pull request the comment is on.
func (c *comment) page() string {
	u, _, _ := strings.Cut(c.HTMLURL, "#")
	return u
}

// place is that issue's or pull request's number. Both have a conversation
// under /issues/<n> in the API.
func (c *comment) place() string { return c.page()[strings.LastIndex(c.page(), "/")+1:] }

func (c *comment) onPullRequest() bool { return strings.Contains(c.page(), "/pull/") }

func (t *Trigger) repoPath() string { return "/repos/" + t.opts.Repo }

// Check verifies the token and that the repository's comments can be read.
func (t *Trigger) Check(ctx context.Context) error {
	if err := core.NeedSettings(map[string]string{"Repo": t.opts.Repo, "Token": t.opts.Token}); err != nil {
		return err
	}
	if _, err := t.mention(ctx); err != nil {
		return err
	}
	for _, list := range []string{issueComments, lineComments} {
		if _, err := t.newest(ctx, list); err != nil {
			return err
		}
	}
	return nil
}

// The lists of all comments of a repository, below its path in the API.
const (
	issueComments = "/issues/comments" // conversations, of pull requests too
	lineComments  = "/pulls/comments"
)

// Start looks up the user comments must mention and the newest comment so
// far, then polls in the background until ctx is done.
func (t *Trigger) Start(ctx context.Context, d trigger.Dispatcher, _ *http.ServeMux) error {
	who, err := t.mention(ctx)
	if err != nil {
		return err
	}
	// Comments up to the newest one now don't count.
	t.started = time.Now().Truncate(time.Second)
	if t.issueCursor, err = t.newest(ctx, issueComments); err != nil {
		return err
	}
	if t.lineCursor, err = t.newest(ctx, lineComments); err != nil {
		return err
	}
	mention := wordRE("@" + who)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(t.opts.Interval):
			}
			if err := t.poll(ctx, d, mention); err != nil && ctx.Err() == nil {
				log.Printf("githubcomments: %s: %v (trying again in %s)", t.opts.Repo, err, t.opts.Interval)
			}
		}
	}()
	return nil
}

// poll handles every new comment, oldest first within each kind. One that
// fails isn't tried again, but those after it are, on the next poll.
func (t *Trigger) poll(ctx context.Context, d trigger.Dispatcher, mention *regexp.Regexp) error {
	return errors.Join(
		t.pollList(ctx, d, mention, issueComments, &t.issueCursor),
		t.pollList(ctx, d, mention, lineComments, &t.lineCursor),
		t.pollReviews(ctx, d, mention),
		t.startPending(ctx, d),
	)
}

func (t *Trigger) pollList(ctx context.Context, d trigger.Dispatcher, mention *regexp.Regexp, list string, cur *cursor) error {
	var all []comment
	for page := 1; ; page++ {
		var cs []comment
		q := url.Values{
			"sort": {"created"}, "direction": {"asc"}, "since": {cur.since.UTC().Format(time.RFC3339)},
			"per_page": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)},
		}
		if err := t.api.Do(ctx, http.MethodGet, t.repoPath()+list, q, nil, &cs); err != nil {
			return err
		}
		all = append(all, cs...)
		if len(cs) < pageSize {
			break
		}
	}
	for _, c := range all {
		if c.ID <= cur.lastID {
			continue
		}
		cur.since, cur.lastID = c.CreatedAt, c.ID
		c.reactions = fmt.Sprintf("%s%s/%d/reactions", t.repoPath(), list, c.ID)
		if err := t.handle(ctx, d, mention, c); err != nil {
			return err
		}
	}
	return nil
}

// pollReviews handles the texts of new reviews. GitHub lists reviews only
// by pull request, so it reads those of the open ones that changed.
func (t *Trigger) pollReviews(ctx context.Context, d trigger.Dispatcher, mention *regexp.Regexp) error {
	var prs []struct {
		Number  int       `json:"number"`
		Updated time.Time `json:"updated_at"`
	}
	q := url.Values{"state": {"open"}, "sort": {"updated"}, "direction": {"desc"}, "per_page": {strconv.Itoa(pageSize)}}
	if err := t.api.Do(ctx, http.MethodGet, t.repoPath()+"/pulls", q, nil, &prs); err != nil {
		return err
	}
	var all []comment
	for _, pr := range prs {
		if pr.Updated.Before(t.started) || pr.Updated.Equal(t.reviewed[pr.Number]) {
			continue
		}
		for page := 1; ; page++ {
			var cs []comment
			q := url.Values{"per_page": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
			if err := t.api.Do(ctx, http.MethodGet, fmt.Sprintf("%s/pulls/%d/reviews", t.repoPath(), pr.Number), q, nil, &cs); err != nil {
				return err
			}
			all = append(all, cs...)
			if len(cs) < pageSize {
				break
			}
		}
		// Times are in seconds: another review may come within this one.
		if time.Since(pr.Updated) > time.Minute {
			t.reviewed[pr.Number] = pr.Updated
		}
	}
	slices.SortFunc(all, func(a, b comment) int { return cmp.Compare(a.ID, b.ID) })
	for _, c := range all {
		if c.ID <= t.lastReview || c.SubmittedAt.Before(t.started) { // a draft's time is zero
			continue
		}
		t.lastReview = c.ID
		if strings.TrimSpace(c.Body) == "" {
			continue // an approval, or only comments on lines
		}
		if err := t.handle(ctx, d, mention, c); err != nil {
			return err
		}
	}
	return nil
}

// handle does what one new comment asks for.
func (t *Trigger) handle(ctx context.Context, d trigger.Dispatcher, mention *regexp.Regexp, c comment) error {
	if strings.HasSuffix(strings.TrimSpace(c.Body), ghtracker.Signature) {
		return nil
	}
	mentioned := mention.MatchString(c.Body)
	issue := c.place()
	if c.onPullRequest() {
		if c.User.Type == "Bot" && !mentioned {
			return nil
		}
		ticket, err := d.TicketOf(ctx, c.page())
		if err != nil || ticket == nil {
			return err
		}
		issue = ticket.ID
	}
	if mentioned && t.teardown.MatchString(c.Body) {
		return t.tearDown(ctx, d, issue, c)
	}
	answered, err := t.answer(ctx, d, issue, c, strings.TrimSpace(mention.ReplaceAllString(c.Body, "$1$2")))
	if err != nil || answered {
		return err
	}
	return t.converse(ctx, d, issue, c, mentioned)
}

// converse handles a comment that answers no question: a mention starts
// work on the issue, and on an issue being followed any comment continues
// it, now or when the run working on it ends.
func (t *Trigger) converse(ctx context.Context, d trigger.Dispatcher, issue string, c comment, mentioned bool) error {
	latest, err := d.Latest(ctx, tracker.TicketRef{ID: issue})
	if err != nil {
		return err
	}
	switch {
	case latest == nil || latest.Status == run.StatusCancelled:
		if !mentioned {
			return nil
		}
		return t.start(ctx, d, issue, c)
	case latest.Status == run.StatusSucceeded:
		if !mentioned {
			if open, err := t.open(ctx, c.place()); err != nil || !open {
				return err
			}
		}
		if err := t.iterate(ctx, d, issue, c); err != nil {
			return err
		}
	case latest.Status == run.StatusQueued || latest.Status == run.StatusRunning || latest.Status == run.StatusWaiting:
		t.pending[issue] = c
	case latest.Status == run.StatusFailed:
		if !mentioned { // people talking about the failure
			return nil
		}
		if _, err := d.Resume(ctx, tracker.TicketRef{ID: issue}, "github:"+c.User.Login); err != nil {
			return t.reply(ctx, c, fmt.Sprintf("@%s, I couldn't try again: %v", c.User.Login, err))
		}
		// The run may be past the step that reads the issue, so it wouldn't
		// see what the comment says besides "try again".
		t.pending[issue] = c
	default: // awaiting approval: someone has to look first
		if !mentioned {
			return nil
		}
		return t.start(ctx, d, issue, c) // which says why it can't
	}
	return t.react(ctx, c, "eyes")
}

// open reports whether the issue or pull request is open: a closed one
// isn't followed.
func (t *Trigger) open(ctx context.Context, number string) (bool, error) {
	var is struct {
		State string `json:"state"`
	}
	if err := t.api.Do(ctx, http.MethodGet, t.repoPath()+"/issues/"+number, nil, nil, &is); err != nil {
		return false, err
	}
	return is.State == "open", nil
}

// startPending starts the iterations that waited for a run to end.
func (t *Trigger) startPending(ctx context.Context, d trigger.Dispatcher) error {
	var errs []error
	for issue, c := range t.pending {
		latest, err := d.Latest(ctx, tracker.TicketRef{ID: issue})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		switch {
		case latest == nil:
			delete(t.pending, issue)
		case latest.Status == run.StatusSucceeded:
			delete(t.pending, issue)
			errs = append(errs, t.iterate(ctx, d, issue, c))
		case latest.Status == run.StatusQueued || latest.Status == run.StatusRunning || latest.Status == run.StatusWaiting:
		default: // it stopped: whoever deals with that starts the next one
			delete(t.pending, issue)
		}
	}
	return errors.Join(errs...)
}

// iterate submits a run that continues the issue's work. It replies only
// if that fails: the result is the reply.
func (t *Trigger) iterate(ctx context.Context, d trigger.Dispatcher, issue string, c comment) error {
	_, err := d.Submit(ctx, run.Request{Ticket: tracker.TicketRef{ID: issue}, RequestedBy: "github:" + c.User.Login, Iteration: true})
	if err == nil {
		return nil
	}
	return t.reply(ctx, c, fmt.Sprintf("@%s, I couldn't pick up your comment: %v", c.User.Login, err))
}

// react puts a reaction on a comment, to show it was seen.
func (t *Trigger) react(ctx context.Context, c comment, content string) error {
	if c.reactions == "" {
		return nil
	}
	return t.api.Do(ctx, http.MethodPost, c.reactions, nil, map[string]string{"content": content}, nil)
}

// start submits a first run for the issue, and replies only if it can't.
func (t *Trigger) start(ctx context.Context, d trigger.Dispatcher, issue string, c comment) error {
	_, err := d.Submit(ctx, run.Request{Ticket: tracker.TicketRef{ID: issue}, RequestedBy: "github:" + c.User.Login})
	if err != nil {
		return t.reply(ctx, c, fmt.Sprintf("@%s, I couldn't start: %v", c.User.Login, err))
	}
	return t.react(ctx, c, "eyes")
}

// answer passes the comment on to the issue's run as its answer, and reports
// whether a run was waiting for one. When none is, the comment gets no reply.
func (t *Trigger) answer(ctx context.Context, d trigger.Dispatcher, issue string, c comment, text string) (bool, error) {
	_, err := d.Answer(ctx, tracker.TicketRef{ID: issue}, text, "github:"+c.User.Login)
	if errors.Is(err, trigger.ErrNoQuestion) {
		return false, nil
	}
	reply := fmt.Sprintf("Thanks, @%s. I'll carry on from here.", c.User.Login)
	if err != nil {
		reply = fmt.Sprintf("@%s, I couldn't take that answer: %v", c.User.Login, err)
	}
	return true, t.reply(ctx, c, reply)
}

// tearDown destroys the issue's environment, and replies only if that fails.
func (t *Trigger) tearDown(ctx context.Context, d trigger.Dispatcher, issue string, c comment) error {
	_, err := d.Teardown(ctx, tracker.TicketRef{ID: issue}, "github:"+c.User.Login)
	if err == nil {
		return nil
	}
	return t.reply(ctx, c, fmt.Sprintf("@%s, I couldn't tear down the environment: %v", c.User.Login, err))
}

// reply comments where c is.
func (t *Trigger) reply(ctx context.Context, c comment, text string) error {
	return t.api.Do(ctx, http.MethodPost, t.repoPath()+"/issues/"+c.place()+"/comments",
		nil, map[string]string{"body": text + "\n\n" + ghtracker.Signature}, nil)
}

// mention returns Options.Mention, or the token's user.
func (t *Trigger) mention(ctx context.Context) (string, error) {
	var me struct {
		Login string `json:"login"`
	}
	if err := t.api.Do(ctx, http.MethodGet, "/user", nil, nil, &me); err != nil {
		return "", err
	}
	if t.opts.Mention != "" {
		return strings.TrimPrefix(t.opts.Mention, "@"), nil
	}
	return me.Login, nil
}

// newest is the cursor after the newest comment there is.
func (t *Trigger) newest(ctx context.Context, list string) (cursor, error) {
	var cs []comment
	q := url.Values{"sort": {"created"}, "direction": {"desc"}, "per_page": {"1"}}
	if err := t.api.Do(ctx, http.MethodGet, t.repoPath()+list, q, nil, &cs); err != nil {
		return cursor{}, fmt.Errorf("%s of %s: %w", strings.TrimPrefix(list, "/"), t.opts.Repo, err)
	}
	cur := cursor{since: time.Now().Add(-time.Minute)}
	if len(cs) > 0 {
		cur.lastID = cs[0].ID
		if cs[0].CreatedAt.Before(cur.since) {
			cur.since = cs[0].CreatedAt
		}
	}
	return cur, nil
}
