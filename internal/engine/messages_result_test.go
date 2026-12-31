package engine

import (
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/env"
	"github.com/Tight-Line/hinziel/run"
	"github.com/Tight-Line/hinziel/tracker"
)

func TestResultMessageShowsTheProjectsEndpoints(t *testing.T) {
	r := &run.Run{}
	r.Ticket = &tracker.Ticket{Key: "T-1"}
	r.Environment = &env.Environment{Name: "hz-t-1", Endpoints: map[string]string{"org": "https://org.test", "log in": "https://board.test/open"}}
	body := resultMessage(&Project{Endpoints: []Endpoint{{Name: "log in"}}}, r, "").Body
	if !strings.Contains(body, "https://board.test/open") || strings.Contains(body, "https://org.test") {
		t.Errorf("with an endpoint of the project's:\n%s", body)
	}
	if len(r.Environment.Endpoints) != 2 {
		t.Error("the run's own endpoints changed")
	}
	if body := resultMessage(&Project{}, r, "").Body; !strings.Contains(body, "https://org.test") {
		t.Errorf("without one:\n%s", body)
	}
}
