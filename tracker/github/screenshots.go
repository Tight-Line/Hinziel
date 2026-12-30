package github

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/Tight-Line/hinziel/internal/apiclient"
	"github.com/Tight-Line/hinziel/tracker"
)

func errDefaultBranch(b string) error {
	return fmt.Errorf("ScreenshotsBranch %q is the repository's default branch: give the screenshots one of their own", b)
}

type gitObject struct {
	SHA string `json:"sha"`
}

// PostImages commits the images to the ScreenshotsBranch, under
// issue-<number>/, and returns addresses that show them in a comment to
// anyone signed in who can read the repository.
func (t *Tracker) PostImages(ctx context.Context, id string, images []tracker.Image) ([]string, error) {
	branch := t.opts.ScreenshotsBranch
	if branch == "" || len(images) == 0 {
		return nil, nil
	}
	n, err := t.number(id)
	if err != nil {
		return nil, err
	}
	var repo struct {
		HTMLURL       string `json:"html_url"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := t.api.Do(ctx, http.MethodGet, t.repoPath(), nil, nil, &repo); err != nil {
		return nil, err
	}
	if branch == repo.DefaultBranch {
		return nil, errDefaultBranch(branch)
	}

	git := t.repoPath() + "/git"
	var files []map[string]string
	for _, img := range images {
		var blob gitObject
		body := map[string]string{"content": base64.StdEncoding.EncodeToString(img.Data), "encoding": "base64"}
		if err := t.api.Do(ctx, http.MethodPost, git+"/blobs", nil, body, &blob); err != nil {
			return nil, fmt.Errorf("screenshot %s: %w", img.Name, err)
		}
		files = append(files, map[string]string{
			"path": "issue-" + n + "/" + path.Base(img.Name), "mode": "100644", "type": "blob", "sha": blob.SHA,
		})
	}

	// Another run may commit to the branch meanwhile: then GitHub refuses
	// to move it, and the commit is made again on top of the other's.
	var commit string
	for try := 0; ; try++ {
		commit, err = t.commitFiles(ctx, git, branch, "Screenshots for #"+n, files)
		if err == nil {
			break
		}
		if try == 3 || !apiclient.IsStatus(err, http.StatusUnprocessableEntity, http.StatusConflict) {
			return nil, fmt.Errorf("branch %s: %w", branch, err)
		}
	}
	var urls []string
	for _, f := range files {
		urls = append(urls, repo.HTMLURL+"/blob/"+commit+"/"+f["path"]+"?raw=true")
	}
	return urls, nil
}

// commitFiles adds files to branch in one commit, creating the branch, with
// nothing else in it, if there's none.
func (t *Tracker) commitFiles(ctx context.Context, git, branch, message string, files []map[string]string) (string, error) {
	segments := strings.Split(branch, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	name := "heads/" + strings.Join(segments, "/")

	tree := map[string]any{"tree": files}
	parents := []string{}
	var ref struct {
		Object gitObject `json:"object"`
	}
	err := t.api.Do(ctx, http.MethodGet, git+"/ref/"+name, nil, nil, &ref)
	exists := err == nil
	if err != nil && !apiclient.IsStatus(err, http.StatusNotFound) {
		return "", err
	}
	if exists {
		var head struct {
			Tree gitObject `json:"tree"`
		}
		if err := t.api.Do(ctx, http.MethodGet, git+"/commits/"+ref.Object.SHA, nil, nil, &head); err != nil {
			return "", err
		}
		tree["base_tree"] = head.Tree.SHA
		parents = append(parents, ref.Object.SHA)
	}
	var newTree, commit gitObject
	if err := t.api.Do(ctx, http.MethodPost, git+"/trees", nil, tree, &newTree); err != nil {
		return "", err
	}
	if err := t.api.Do(ctx, http.MethodPost, git+"/commits", nil,
		map[string]any{"message": message, "tree": newTree.SHA, "parents": parents}, &commit); err != nil {
		return "", err
	}
	if exists {
		err = t.api.Do(ctx, http.MethodPatch, git+"/refs/"+name, nil, map[string]any{"sha": commit.SHA, "force": false}, nil)
	} else {
		err = t.api.Do(ctx, http.MethodPost, git+"/refs", nil, map[string]string{"ref": "refs/heads/" + branch, "sha": commit.SHA}, nil)
	}
	return commit.SHA, err
}
