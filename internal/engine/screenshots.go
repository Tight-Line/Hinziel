package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
)

const (
	maxScreenshots = 6
	maxScreenshot  = 5 << 20
)

// postScreenshots stores the agent's screenshots with the ticket's tracker,
// for the result's comment. One that can't be posted is left out: it never
// fails a run whose work is done.
func (x *execution) postScreenshots(ctx context.Context) {
	poster, ok := x.p.Tracker.(tracker.ImagePoster)
	if !ok || x.r.Outcome == nil {
		return
	}
	shots := x.r.Outcome.Screenshots
	var images []tracker.Image
	var posted []int // images' indexes in shots
	for i, s := range shots {
		if s.URL != "" {
			continue // by an earlier attempt of this step
		}
		if len(images) == maxScreenshots {
			x.logf(StepPublish, "only the first %d screenshots are posted", maxScreenshots)
			break
		}
		data, ext, err := readScreenshot(x.agentDir(), s.Path)
		if err != nil {
			x.logf(StepPublish, "screenshot %s not posted: %v", filepath.Base(s.Path), err)
			continue
		}
		images = append(images, tracker.Image{Name: fmt.Sprintf("%s-%d%s", x.r.ID, i+1, ext), Data: data})
		posted = append(posted, i)
	}
	if len(images) == 0 {
		return
	}
	urls, err := poster.PostImages(ctx, x.ticketID(), images)
	if err != nil {
		x.logf(StepPublish, "screenshots not posted: %v", err)
		return
	}
	if len(urls) != len(images) {
		return // the tracker isn't set up for pictures
	}
	for i, u := range urls {
		shots[posted[i]].URL = u
	}
	if err := x.save(ctx); err != nil {
		x.logf(StepPublish, "%v", err)
	}
}

// readScreenshot reads a picture the agent left in dir. The agent chose the
// path and may have been misled by a ticket, so nothing outside dir is read,
// through a link either, and nothing that isn't a picture.
func readScreenshot(dir, path string) (data []byte, ext string, err error) {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	if st, err := root.Lstat(rel); err != nil {
		return nil, "", err
	} else if !st.Mode().IsRegular() {
		return nil, "", errors.New("not a file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, maxScreenshot+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxScreenshot {
		return nil, "", fmt.Errorf("larger than %d MB", maxScreenshot>>20)
	}
	switch http.DetectContentType(data) {
	case "image/png":
		return data, ".png", nil
	case "image/jpeg":
		return data, ".jpg", nil
	case "image/webp":
		return data, ".webp", nil
	}
	return nil, "", errors.New("not a PNG, JPEG or WebP picture")
}

var captionText = strings.NewReplacer("[", "(", "]", ")", "\n", " ", "\r", " ", "`", "'")

// screenshots is the part of the result that shows the posted ones.
func screenshots(r *run.Run) string {
	if r.Outcome == nil {
		return ""
	}
	var b strings.Builder
	for _, s := range r.Outcome.Screenshots {
		if s.URL == "" {
			continue
		}
		caption := strings.TrimSpace(captionText.Replace(s.Caption))
		if caption != "" {
			fmt.Fprintf(&b, "%s\n\n", caption)
		}
		fmt.Fprintf(&b, "![%s](%s)\n\n", caption, s.URL)
	}
	if b.Len() == 0 {
		return ""
	}
	return "**Screenshots**\n\n" + b.String()
}
