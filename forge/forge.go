// Package forge defines the code host: clone/push credentials and
// merge/pull requests (GitLab, Forgejo, …). Implementations live in subpackages.
//
// Branch creation and pushing are done with the git CLI by the engine, not
// through the forge API, so only change-request operations are per-forge.
package forge

import (
	"context"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/tracker"
)

// Forge hosts the code: clone/push credentials and merge/pull requests.
type Forge interface {
	Remote(ctx context.Context) (*GitRemote, error)
	// OpenChangeRequest returns the existing open CR for SourceBranch if one exists.
	OpenChangeRequest(ctx context.Context, in ChangeRequestInput) (*ChangeRequest, error)
	CommentChangeRequest(ctx context.Context, cr *ChangeRequest, msg core.Message) error
}

// ChangeRequestUpdater is optional: lets publish rewrite the description
// instead of adding a comment.
type ChangeRequestUpdater interface {
	UpdateChangeRequest(ctx context.Context, cr *ChangeRequest, in ChangeRequestInput) error
}

// ChangeRequestReader is optional: with it, what people write on a change
// request is feedback for the agent, as are comments on the ticket.
type ChangeRequestReader interface {
	// ChangeRequestComments returns everything people and Hinziel wrote on
	// cr, oldest first, with On set to its URL and Mine on Hinziel's own. A
	// comment on a line says in its body which one.
	ChangeRequestComments(ctx context.Context, cr *ChangeRequest) ([]tracker.Comment, error)
	// ChangeRequestDescription returns cr's description as it is now, with
	// what people changed in it.
	ChangeRequestDescription(ctx context.Context, cr *ChangeRequest) (string, error)
}

// GitRemote is everything the engine needs to clone and push.
type GitRemote struct {
	URL           string `json:"url"` // https or ssh
	Username      string `json:"-"`   // for https token auth
	Password      string `json:"-"`   // token; never persisted
	SSHKeyPath    string `json:"-"`
	DefaultBranch string `json:"default_branch"`
}

type ChangeRequestInput struct {
	SourceBranch string
	TargetBranch string
	Title        string
	Description  core.Message
	Draft        bool
	Labels       []string
	Reviewers    []string // forge usernames
}

type ChangeRequest struct {
	ID           string `json:"id"` // forge-native id (GitLab iid, Forgejo index), as string
	URL          string `json:"url"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
}
