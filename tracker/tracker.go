// Package tracker defines where tickets come from and where progress is
// reported back (Trello, Jira, …). Implementations live in subpackages.
package tracker

import (
	"context"
	"io"
	"time"

	"github.com/Tight-Line/hinziel/core"
)

// Tracker is where tickets come from and where progress is reported.
type Tracker interface {
	Fetch(ctx context.Context, id string) (*Ticket, error)
	Comment(ctx context.Context, id string, msg core.Message) error
}

// Optional capabilities.

// CommentSetter keeps a comment that changes, such as notify/progress's.
type CommentSetter interface {
	// SetComment posts msg on the ticket, or puts it in place of what an
	// earlier call with the same key posted there, by another process too.
	// Trackers don't notify people of the change. A key has only letters,
	// digits and dashes.
	SetComment(ctx context.Context, id, key string, msg core.Message) error
}

type StageMover interface {
	MoveTo(ctx context.Context, id string, stage Stage) error // no-op if stage unmapped
}

type Linker interface {
	AddLink(ctx context.Context, id string, link core.Link) error // idempotent by URL
}

type AttachmentFetcher interface {
	FetchAttachment(ctx context.Context, ticketID string, a Attachment) (io.ReadCloser, error)
}

// ImagePoster stores pictures where a comment on the ticket can show them,
// such as the agent's screenshots (agent.Outcome.Screenshots).
type ImagePoster interface {
	// PostImages returns a URL for each image, in order, or none if the
	// tracker isn't set up to hold pictures.
	PostImages(ctx context.Context, id string, images []Image) ([]string, error)
}

// Image is a picture for ImagePoster.
type Image struct {
	Name string // a file name, unique within the ticket
	Data []byte
}

// Lister lists the tickets that are still open, for a board of them
// (trigger/board). The tickets come without comments or attachments.
type Lister interface {
	List(ctx context.Context) ([]Ticket, error)
}

// DoneChecker lets the daemon tear down a ticket's environment once the
// ticket is done (hinziel.Teardown). A ticket is done when people have put it
// in StageDone, or when it no longer exists or has been archived.
type DoneChecker interface {
	Done(ctx context.Context, id string) (bool, error)
}

// Stage is a lifecycle point that a tracker may reflect (column, status, label).
// Each tracker maps stages to its own concepts via its config.
type Stage string

const (
	StageInProgress Stage = "in_progress"
	StageInReview   Stage = "in_review"
	StageBlocked    Stage = "blocked" // failed or needs input
	// StageDone is reached by people, never by Hinziel: the work is finished
	// (merged, released, verified). DoneChecker reports it.
	StageDone Stage = "done"
)

type TicketRef struct {
	Tracker string `json:"tracker"` // plugin instance name; empty = project default
	ID      string `json:"id"`      // tracker-native id (Trello card id, Jira key)
}

type Ticket struct {
	Ref         TicketRef         `json:"ref"`
	Key         string            `json:"key"` // short human key used in names: "PROJ-123", Trello shortLink
	Title       string            `json:"title"`
	Description string            `json:"description"` // CommonMark (converted by the plugin)
	URL         string            `json:"url"`
	Labels      []string          `json:"labels,omitempty"`
	Comments    []Comment         `json:"comments,omitempty"`
	Attachments []Attachment      `json:"attachments,omitempty"`
	Fields      map[string]string `json:"fields,omitempty"` // checklists, custom fields, rendered as text
}

type Comment struct {
	ID     string    `json:"id,omitempty"` // tracker-native, stable
	Author string    `json:"author"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
	// Mine marks a comment Hinziel posted itself, which is never feedback
	// (agent.Task.Feedback): the factory must not answer itself.
	Mine bool `json:"mine,omitempty"`
	// On is the URL of the change request it was written on, "" for the
	// ticket itself.
	On string `json:"on,omitempty"`
}

type Attachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	MediaType string `json:"media_type"`
	// IsFile marks a file stored in the tracker, which only the tracker's
	// credentials can download, as opposed to a link to somewhere else.
	IsFile bool `json:"is_file,omitempty"`
	// Path is a local copy, set by the engine when it downloads the file
	// for the agent (through AttachmentFetcher).
	Path string `json:"path,omitempty"`
}
