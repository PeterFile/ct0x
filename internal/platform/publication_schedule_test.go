package platform

import (
	"agentworkspace/internal/domain"
	"testing"
)

type publicationPages struct {
	domain.Reader
	pages map[domain.ID][]domain.PublicationRequest
}

func (p publicationPages) ReadyPublicationRequests(after domain.ID) ([]domain.PublicationRequest, error) {
	return p.pages[after], nil
}

func TestPublicationPromptSchedulingIsolation(t *testing.T) {
	request := func(id domain.ID, repos ...domain.ID) domain.PublicationRequest {
		q := domain.PublicationRequest{PublicationAuthority: domain.PublicationAuthority{SourceMessageID: id, TaskID: id, State: domain.PublicationReady}}
		for _, repo := range repos {
			q.Targets = append(q.Targets, domain.PublicationTarget{RepositoryID: repo})
		}
		return q
	}
	queued := request("b", "1", "2", "3", "4")
	pages := publicationPages{pages: map[domain.ID][]domain.PublicationRequest{
		"":  {request("a", "1", "2"), queued},
		"b": {request("c", "1"), request("d", "1")},
	}}
	jobs, err := availablePublications(pages, map[publicationSlot]bool{{"a", "1"}: true}, map[publicationSlot]domain.ID{{"a", "2"}: "a"})
	if err != nil || len(jobs) != 3 || jobs[0].TaskID != "b" || jobs[1].TaskID != "c" || jobs[2].TaskID != "d" {
		t.Fatalf("later page was blocked by an older request: %v %v", jobs, err)
	}
	job := jobs[0]
	queued.Targets[1].Head = "sibling"
	queued.Version++
	if !job.matches(queued) {
		t.Fatal("unrelated head blocked a valid request")
	}
	for _, field := range []string{"source", "task", "attempt", "turn", "assignment", "generation", "withdrawn", "head", "tree", "result"} {
		later := queued
		later.Targets = append([]domain.PublicationTarget(nil), queued.Targets...)
		switch field {
		case "source":
			later.SourceMessageID = "other"
		case "task":
			later.TaskID = "other"
		case "attempt":
			later.AttemptID = "other"
		case "turn":
			later.TurnID = "other"
		case "assignment":
			later.AssignmentID = "other"
		case "generation":
			later.Generation++
		case "withdrawn":
			later.State = domain.PublicationSettled
		case "head":
			later.Targets[0].Head = "other"
		case "tree":
			later.Targets[0].TreeID = "other"
		case "result":
			later.Targets[0].Result = "already handled"
		}
		if job.matches(later) {
			t.Errorf("stale authorization survived %s drift", field)
		}
	}
}

func TestPublicationPromptNamedTargetCannotExpand(t *testing.T) {
	task := domain.Task{ProjectID: "primary", TaskInput: domain.TaskInput{RepositoryIDs: domain.RepositorySelection{"primary", "second"}}}
	named := domain.PublicationRequest{PublicationAuthority: domain.PublicationAuthority{Selected: true, NamedRepositoryID: "second"}, Targets: []domain.PublicationTarget{{RepositoryID: "second", Position: 1}}}
	if !publicationSelectionMatches(task, named) {
		t.Fatal("valid narrowed target rejected")
	}
	named.Targets = append([]domain.PublicationTarget{{RepositoryID: "primary"}}, named.Targets...)
	if publicationSelectionMatches(task, named) {
		t.Fatal("expanded a named instruction")
	}
	named.NamedRepositoryID = ""
	if !publicationSelectionMatches(task, named) {
		t.Fatal("full frozen selection rejected")
	}
	task.RepositoryIDs = domain.RepositorySelection{"second", "primary"}
	if publicationSelectionMatches(task, named) {
		t.Fatal("accepted reordered repositories")
	}
	named.Selected = false
	named.Targets = named.Targets[:1]
	if publicationSelectionMatches(task, named) {
		t.Fatal("selected work fell back to the legacy primary")
	}
}
