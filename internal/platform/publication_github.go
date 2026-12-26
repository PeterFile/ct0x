package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"agentworkspace/internal/domain"
	"agentworkspace/internal/workspacefs"
)

var (
	githubOID        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	githubID         = regexp.MustCompile(`^[a-zA-Z0-9_/+=-]{1,200}$`)
	errGitHubBinding = errors.New("GitHub 仓库、分支或 PR 与本次任务不符，请核对远端")
)

type githubRef struct {
	Target struct{ OID string }
}

type githubPull struct {
	ID, State, BaseRefName, HeadRefName, HeadRefOID string
	Number                                          int
	IsDraft                                         *bool
	HeadRepository                                  struct{ ID string }
	Mergeable, MergeStateStatus                     string
	ReviewDecision                                  json.RawMessage
	Commits                                         struct {
		Nodes []struct {
			Commit struct {
				OID               string
				StatusCheckRollup json.RawMessage
			}
		}
	}
}

type githubRepository struct {
	ID, NameWithOwner, ViewerPermission                        string
	IsArchived, IsDisabled                                     *bool
	MergeCommitAllowed, SquashMergeAllowed, RebaseMergeAllowed bool
	DefaultBranchRef                                           struct{ Name string }
	Base                                                       githubRef
	Source                                                     json.RawMessage
	PullRequests                                               struct{ Nodes []githubPull }
}

type githubReview struct {
	ID, Thread, Path, Body string
	Line, OriginalLine     int
	Author                 struct{ Login string }
}

type githubSnapshot struct {
	publication domain.WorktreePublication
	pullID      string
	writable    bool
	comments    []githubReview
}

const githubRepositoryQuery = `query Publication($owner:String!, $name:String!, $base:String!, $ref:String!, $branch:String!) {
 repository(owner:$owner,name:$name) {
  id nameWithOwner viewerPermission isArchived isDisabled
  mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
  defaultBranchRef { name }
  base:ref(qualifiedName:$base){target{oid}}
  source:ref(qualifiedName:$ref){target{oid}}
  pullRequests(first:2,headRefName:$branch) {
   nodes {
    number id state headRepository{id} baseRefName headRefName headRefOid
    isDraft mergeable mergeStateStatus reviewDecision
    commits(last:1) { nodes { commit { oid statusCheckRollup { state } } } }
   }
  }
 }
}`

const githubThreadsQuery = `query ReviewThreads($id:ID!,$cursor:String) {
 node(id:$id) {
  ... on PullRequest {
   id headRefOid
   reviewThreads(first:100,after:$cursor) {
    nodes { id isResolved }
    pageInfo { hasNextPage endCursor }
   }
  }
 }
}`

const githubCommentsQuery = `query ReviewComments($id:ID!,$cursor:String) {
 node(id:$id) {
  ... on PullRequestReviewThread {
   id isResolved
   comments(first:50,after:$cursor) {
    nodes { id path line originalLine author { login } body }
    pageInfo { hasNextPage endCursor }
   }
  }
 }
}`

const githubCreateMutation = `mutation CreatePublication($input:CreatePullRequestInput!) {
 createPullRequest(input:$input) { pullRequest { id } }
}`

const githubMergeMutation = `mutation MergePublication($input:MergePullRequestInput!) {
 mergePullRequest(input:$input) { pullRequest { id } }
}`

func githubRequest(ctx context.Context, git *workspacefs.PublicationGit, query string, variables map[string]any, result any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return workspacefs.ErrPublicationRemote
	}
	raw, err := git.GraphQL(ctx, bytes.NewReader(body))
	if err != nil {
		return workspacefs.ErrPublicationRemote
	}
	var response struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if json.Unmarshal(raw, &response) != nil || len(response.Errors) > 0 || len(response.Data) == 0 || string(response.Data) == "null" {
		return workspacefs.ErrPublicationRemote
	}
	if result != nil && json.Unmarshal(response.Data, result) != nil {
		return workspacefs.ErrPublicationRemote
	}
	return nil
}

func readGitHub(ctx context.Context, git *workspacefs.PublicationGit, p domain.WorktreePublication, comments bool) (githubSnapshot, error) {
	var out githubSnapshot
	owner, name, _ := strings.Cut(p.Repository, "/")
	var result struct{ Repository githubRepository }
	if err := githubRequest(ctx, git, githubRepositoryQuery, map[string]any{
		"owner": owner, "name": name, "base": "refs/heads/" + p.Base, "ref": "refs/heads/" + p.Branch, "branch": p.Branch,
	}, &result); err != nil {
		return out, err
	}
	r := result.Repository
	if !githubID.MatchString(r.ID) || !strings.EqualFold(r.NameWithOwner, p.Repository) ||
		(p.RepositoryID != "" && p.RepositoryID != r.ID) || r.DefaultBranchRef.Name == "" ||
		r.DefaultBranchRef.Name == p.Branch || p.Base == p.Branch || !githubOID.MatchString(r.Base.Target.OID) {
		return out, errGitHubBinding
	}
	if r.IsArchived == nil || r.IsDisabled == nil || r.PullRequests.Nodes == nil {
		return out, workspacefs.ErrPublicationRemote
	}
	out.writable = !*r.IsArchived && !*r.IsDisabled && (r.ViewerPermission == "ADMIN" || r.ViewerPermission == "MAINTAIN" || r.ViewerPermission == "WRITE")
	p.RepositoryID = r.ID
	p.RemoteBase = r.Base.Target.OID
	p.RemoteHead = ""
	if string(r.Source) != "null" {
		var ref githubRef
		if json.Unmarshal(r.Source, &ref) != nil || !githubOID.MatchString(ref.Target.OID) {
			return out, workspacefs.ErrPublicationRemote
		}
		p.RemoteHead = ref.Target.OID
	}
	p.CanMerge = false
	if p.PullRequest == 0 && p.RemoteHead != "" && p.RemoteHead != p.Head && p.RemoteHead != p.PublishedHead {
		return out, errGitHubBinding
	}
	if len(r.PullRequests.Nodes) == 0 && p.PullRequest == 0 {
		out.publication = p
		return out, nil
	}
	if len(r.PullRequests.Nodes) != 1 {
		return out, errGitHubBinding
	}
	pr := r.PullRequests.Nodes[0]
	if !githubID.MatchString(pr.ID) || pr.Number <= 0 || (p.PullRequest != 0 && pr.Number != p.PullRequest) ||
		pr.HeadRepository.ID != p.RepositoryID || pr.HeadRefName != p.Branch || pr.BaseRefName != p.Base ||
		!githubOID.MatchString(pr.HeadRefOID) || (p.RemoteHead != pr.HeadRefOID && (pr.State == "OPEN" || p.RemoteHead != "")) {
		return out, errGitHubBinding
	}
	if pr.IsDraft == nil || (pr.State != "OPEN" && pr.State != "MERGED" && pr.State != "CLOSED") ||
		len(pr.Commits.Nodes) != 1 || pr.Commits.Nodes[0].Commit.OID != pr.HeadRefOID {
		return out, workspacefs.ErrPublicationRemote
	}
	commit := pr.Commits.Nodes[0].Commit
	var checks *struct{ State string }
	var review *string
	if json.Unmarshal(commit.StatusCheckRollup, &checks) != nil || json.Unmarshal(pr.ReviewDecision, &review) != nil {
		return out, workspacefs.ErrPublicationRemote
	}
	p.PRState, p.PullRequest, p.MergeState = pr.State, pr.Number, pr.MergeStateStatus
	p.CI, p.Review = "NONE", "NONE"
	if checks != nil {
		p.CI = checks.State
	}
	if review != nil {
		p.Review = *review
	}
	switch p.CI {
	case "NONE", "SUCCESS", "FAILURE", "ERROR", "PENDING", "EXPECTED":
	default:
		return out, workspacefs.ErrPublicationRemote
	}
	switch p.Review {
	case "NONE", "APPROVED", "CHANGES_REQUESTED", "REVIEW_REQUIRED":
	default:
		return out, workspacefs.ErrPublicationRemote
	}
	switch p.MergeState {
	case "BEHIND", "BLOCKED", "CLEAN", "DIRTY", "DRAFT", "HAS_HOOKS", "UNKNOWN", "UNSTABLE":
	default:
		return out, workspacefs.ErrPublicationRemote
	}
	p.MergeMethod = ""
	switch {
	case r.MergeCommitAllowed:
		p.MergeMethod = "MERGE"
	case r.SquashMergeAllowed:
		p.MergeMethod = "SQUASH"
	case r.RebaseMergeAllowed:
		p.MergeMethod = "REBASE"
	}
	out.pullID = pr.ID
	var err error
	p.Unresolved, out.comments, err = githubReviews(ctx, git, pr, comments)
	if err != nil {
		return out, err
	}
	p.CanMerge = out.writable && p.MergeMethod != "" && p.PRState == "OPEN" && !*pr.IsDraft &&
		p.Head == p.RemoteHead && pr.Mergeable == "MERGEABLE" && p.MergeState == "CLEAN" &&
		p.Unresolved == 0 && (p.CI == "SUCCESS" || p.CI == "NONE") && (p.Review == "APPROVED" || p.Review == "NONE")
	if (pr.State == "MERGED" || pr.State == "CLOSED") && pr.HeadRefOID != p.Head {
		return out, errGitHubBinding
	}
	out.publication = p
	return out, nil
}

type githubPage[T any] struct {
	Nodes    []T
	PageInfo struct {
		HasNextPage *bool
		EndCursor   string
	}
}

func githubPages[T any](ctx context.Context, git *workspacefs.PublicationGit, query, id string, extract func(json.RawMessage) (githubPage[T], error), consume func(T) error) error {
	var cursor any
	seen := map[string]bool{}
	for len(seen) < 100 {
		var result struct{ Node json.RawMessage }
		if err := githubRequest(ctx, git, query, map[string]any{"id": id, "cursor": cursor}, &result); err != nil {
			return err
		}
		page, err := extract(result.Node)
		if err != nil {
			return err
		}
		if page.Nodes == nil || page.PageInfo.HasNextPage == nil {
			return workspacefs.ErrPublicationRemote
		}
		for _, item := range page.Nodes {
			if err := consume(item); err != nil {
				return err
			}
		}
		if !*page.PageInfo.HasNextPage {
			return nil
		}
		next := page.PageInfo.EndCursor
		if next == "" || len(next) > 1024 || seen[next] {
			return workspacefs.ErrPublicationRemote
		}
		seen[next] = true
		cursor = next
	}
	return workspacefs.ErrPublicationRemote
}

type githubThread struct {
	ID         string
	IsResolved *bool
}

func githubReviews(ctx context.Context, git *workspacefs.PublicationGit, pr githubPull, include bool) (int, []githubReview, error) {
	var unresolved []string
	threads := map[string]bool{}
	err := githubPages(ctx, git, githubThreadsQuery, pr.ID, func(raw json.RawMessage) (githubPage[githubThread], error) {
		var node struct {
			ID, HeadRefOID string
			ReviewThreads  githubPage[githubThread]
		}
		if json.Unmarshal(raw, &node) != nil || node.ID != pr.ID || node.HeadRefOID != pr.HeadRefOID {
			return node.ReviewThreads, errGitHubBinding
		}
		return node.ReviewThreads, nil
	}, func(thread githubThread) error {
		if thread.IsResolved == nil || !githubID.MatchString(thread.ID) || threads[thread.ID] {
			return workspacefs.ErrPublicationRemote
		}
		threads[thread.ID] = true
		if !*thread.IsResolved {
			unresolved = append(unresolved, thread.ID)
		}
		return nil
	})
	if err != nil || !include {
		return len(unresolved), nil, err
	}
	var comments []githubReview
	size := 0
	for _, id := range unresolved {
		err := githubPages(ctx, git, githubCommentsQuery, id, func(raw json.RawMessage) (githubPage[githubReview], error) {
			var node struct {
				githubThread
				Comments githubPage[githubReview]
			}
			if json.Unmarshal(raw, &node) != nil || node.ID != id || node.IsResolved == nil || *node.IsResolved {
				return node.Comments, errGitHubBinding
			}
			return node.Comments, nil
		}, func(comment githubReview) error {
			size += len(comment.Body) + len(comment.Author.Login) + len(comment.Path)
			if !githubID.MatchString(comment.ID) || comment.Path == "" || size > 8<<20 || len(comments) >= 10000 {
				return workspacefs.ErrPublicationRemote
			}
			comment.Thread = id
			comments = append(comments, comment)
			return nil
		})
		if err != nil {
			return 0, nil, err
		}
	}
	return len(unresolved), comments, nil
}

func (r githubSnapshot) write(ctx context.Context, git *workspacefs.PublicationGit, action domain.PublicationAction) error {
	p := r.publication
	switch action {
	case domain.PublicationPush:
		return git.Push(ctx, p)
	case domain.PublicationCreate:
		return githubRequest(ctx, git, githubCreateMutation, map[string]any{"input": map[string]any{
			"repositoryId": p.RepositoryID, "headRefName": p.Branch, "baseRefName": p.Base, "title": publicationText(p.Title), "draft": false,
		}}, nil)
	case domain.PublicationMerge:
		return githubRequest(ctx, git, githubMergeMutation, map[string]any{"input": map[string]any{
			"pullRequestId": r.pullID, "expectedHeadOid": p.Head, "mergeMethod": p.MergeMethod,
		}}, nil)
	}
	return domain.Invalid
}
