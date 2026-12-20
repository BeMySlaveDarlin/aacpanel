package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"aacpanel/plugins/sdk"
)

type ghSearchSnapshot struct {
	Viewer      string
	PRs         []ghSearchPR
	Repos       []ghSearchRepo
	FailedRepos map[string]error
}

type ghSearchCheckNode struct {
	Typename    string `json:"__typename"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	StartedAt   string `json:"startedAt"`
	CompletedAt string `json:"completedAt"`
	CheckSuite  *struct {
		WorkflowRun *struct {
			DatabaseID int64 `json:"databaseId"`
			Workflow   *struct {
				DatabaseID int64  `json:"databaseId"`
				Name       string `json:"name"`
			} `json:"workflow"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`
	Context   string `json:"context"`
	State     string `json:"state"`
	CreatedAt string `json:"createdAt"`
}

type ghStatusRollup struct {
	State    string `json:"state"`
	Contexts struct {
		Nodes []ghSearchCheckNode `json:"nodes"`
	} `json:"contexts"`
}

type ghSearchPR struct {
	Repo        string
	Number      int
	Title       string
	Draft       bool
	URL         string
	UpdatedAt   string
	HeadRef     string
	BaseRef     string
	Author      string
	Reviewers   []string
	RollupState string
	CheckNodes  []ghSearchCheckNode
}

type ghSearchRepo struct {
	NameWithOwner string
	Branch        string
	CommittedDate string
	CommitAuthor  string
	RollupState   string
	CheckNodes    []ghSearchCheckNode
}

func buildPRSearchQuery(qualifier string, repoList []string) string {
	base := "is:pr is:open " + qualifier
	if len(repoList) == 0 {
		return base
	}
	var b strings.Builder
	b.WriteString(base)
	for _, r := range repoList {
		part := " repo:" + r
		if b.Len()+len(part) > 256 {
			// GitHub legacy search rejects long queries; fall back to unfiltered
			// search for this qualifier and filter returned nodes by repoSet client-side.
			return base
		}
		b.WriteString(part)
	}
	return b.String()
}

func rollupStatusToRunStatus(state string) string {
	switch strings.ToUpper(state) {
	case "SUCCESS":
		return "ok"
	case "FAILURE", "ERROR":
		return "bad"
	case "PENDING", "EXPECTED":
		return "running"
	default:
		return ""
	}
}

func worseRunStatus(a, b string) string {
	rank := map[string]int{"": 0, "skipped": 1, "cancelled": 1, "unknown": 1, "ok": 2, "queued": 3, "running": 4, "bad": 5}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func checkNodeRunStatus(n ghSearchCheckNode) string {
	if strings.EqualFold(n.Typename, "StatusContext") {
		return rollupStatusToRunStatus(n.State)
	}
	st := strings.ToLower(n.Status)
	concl := strings.ToLower(n.Conclusion)
	if st == "" && concl == "" && n.State != "" {
		return rollupStatusToRunStatus(n.State)
	}
	return runStatusOf(st, concl)
}

func rollupToCIRuns(branch, rollupState string, nodes []ghSearchCheckNode, committedAt string, mine bool) []sdk.CIRun {
	if len(nodes) == 0 {
		st := rollupStatusToRunStatus(rollupState)
		if st == "" {
			return nil
		}
		return []sdk.CIRun{{
			WorkflowKey: "rollup",
			Branch:      branch,
			Status:      st,
			CreatedAt:   committedAt,
			UpdatedAt:   committedAt,
			Mine:        mine,
		}}
	}

	type groupedRun struct {
		workflowKey string
		status      string
		at          string
		id          int64
	}
	groups := make(map[int64]*groupedRun)
	var singles []sdk.CIRun
	for _, n := range nodes {
		st := checkNodeRunStatus(n)
		if st == "" {
			continue
		}
		at := n.CompletedAt
		if at == "" {
			at = n.StartedAt
		}
		if at == "" {
			at = n.CreatedAt
		}
		if at == "" {
			at = committedAt
		}
		var runID int64
		wfKey := ""
		if n.CheckSuite != nil && n.CheckSuite.WorkflowRun != nil {
			wr := n.CheckSuite.WorkflowRun
			runID = wr.DatabaseID
			if wr.Workflow != nil {
				if wr.Workflow.DatabaseID > 0 {
					wfKey = fmt.Sprintf("id:%d", wr.Workflow.DatabaseID)
				} else if wr.Workflow.Name != "" {
					wfKey = "name:" + wr.Workflow.Name
				}
			}
		}
		if wfKey == "" {
			switch {
			case n.Name != "":
				wfKey = "check:" + n.Name
			case n.Context != "":
				wfKey = "ctx:" + n.Context
			default:
				wfKey = "rollup"
			}
		}
		if runID > 0 {
			g, ok := groups[runID]
			if !ok {
				groups[runID] = &groupedRun{workflowKey: wfKey, status: st, at: at, id: runID}
				continue
			}
			g.status = worseRunStatus(g.status, st)
			if at > g.at {
				g.at = at
			}
			continue
		}
		singles = append(singles, sdk.CIRun{
			WorkflowKey: wfKey,
			Branch:      branch,
			Status:      st,
			CreatedAt:   at,
			UpdatedAt:   at,
			Mine:        mine,
		})
	}
	out := make([]sdk.CIRun, 0, len(groups)+len(singles))
	for _, g := range groups {
		out = append(out, sdk.CIRun{
			WorkflowKey: g.workflowKey,
			Branch:      branch,
			Status:      g.status,
			CreatedAt:   g.at,
			UpdatedAt:   g.at,
			ID:          g.id,
			Mine:        mine,
		})
	}
	out = append(out, singles...)
	return out
}

// SearchPRsAndChip fetches viewer login, open PRs across repoList, and default
// branch check rollups in a single GraphQL request.
func (c *ghClient) SearchPRsAndChip(ctx context.Context, repoList []string) (*ghSearchSnapshot, error) {
	var varDefs []string
	var repoSelections []string
	vars := map[string]any{
		"qMine":   buildPRSearchQuery("author:@me", repoList),
		"qReview": buildPRSearchQuery("review-requested:@me", repoList),
	}
	varDefs = append(varDefs, "$qMine: String!", "$qReview: String!")
	aliasToRepo := make(map[string]string, len(repoList))
	repoSet := make(map[string]bool, len(repoList))
	for i, full := range repoList {
		owner, name, err := splitRepo(full)
		if err != nil {
			return nil, err
		}
		repoSet[strings.ToLower(full)] = true
		alias := fmt.Sprintf("r%d", i)
		aliasToRepo[alias] = full
		ov := fmt.Sprintf("o%d", i)
		nv := fmt.Sprintf("n%d", i)
		varDefs = append(varDefs, "$"+ov+": String!", "$"+nv+": String!")
		vars[ov] = owner
		vars[nv] = name
		repoSelections = append(repoSelections, fmt.Sprintf(`%s: repository(owner: $%s, name: $%s) {
			nameWithOwner
			defaultBranchRef {
				name
				target {
					... on Commit {
						committedDate
						author { user { login } }
						statusCheckRollup {
							state
							contexts(last: 50) {
								nodes {
									__typename
									... on CheckRun {
										name status conclusion startedAt completedAt
										checkSuite { workflowRun { databaseId workflow { databaseId name } } }
									}
									... on StatusContext { context state createdAt }
								}
							}
						}
					}
				}
			}
		}`, alias, ov, nv))
	}

	query := fmt.Sprintf(`query(%s) {
		viewer { login }
		mine: search(type: ISSUE, first: 50, query: $qMine) {
			nodes { ...prFields }
		}
		review: search(type: ISSUE, first: 50, query: $qReview) {
			nodes { ...prFields }
		}
		%s
	}
	fragment prFields on PullRequest {
		number title isDraft url updatedAt headRefName baseRefName
		author { login }
		repository { nameWithOwner }
		reviewRequests(first: 20) {
			nodes { requestedReviewer { ... on User { login } } }
		}
		commits(last: 1) {
			nodes {
				commit {
					committedDate
					statusCheckRollup {
						state
						contexts(last: 50) {
							nodes {
								__typename
								... on CheckRun {
									name status conclusion startedAt completedAt
									checkSuite { workflowRun { databaseId workflow { databaseId name } } }
								}
								... on StatusContext { context state createdAt }
							}
						}
					}
				}
			}
		}
	}`, strings.Join(varDefs, ", "), strings.Join(repoSelections, "\n"))

	var raw struct {
		Data   map[string]json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Path    []any  `json:"path"`
		} `json:"errors"`
	}
	if err := c.do(ctx, http.MethodPost, "/graphql", map[string]any{
		"query":     query,
		"variables": vars,
	}, &raw); err != nil {
		return nil, err
	}

	snap := &ghSearchSnapshot{
		FailedRepos: make(map[string]error),
	}
	if rawViewer, ok := raw.Data["viewer"]; ok && len(rawViewer) > 0 {
		var v struct {
			Login string `json:"login"`
		}
		if json.Unmarshal(rawViewer, &v) == nil {
			snap.Viewer = v.Login
		}
	}
	if snap.Viewer != "" {
		c.mu.Lock()
		c.viewer = snap.Viewer
		c.mu.Unlock()
	}

	firstNonRepoErr := ""
	for _, ge := range raw.Errors {
		if len(ge.Path) > 0 {
			if alias, ok := ge.Path[0].(string); ok {
				if repo, isRepo := aliasToRepo[alias]; isRepo {
					snap.FailedRepos[repo] = fmt.Errorf("%s", ge.Message)
					continue
				}
			}
		}
		if firstNonRepoErr == "" {
			firstNonRepoErr = ge.Message
		}
	}
	if snap.Viewer == "" {
		if firstNonRepoErr != "" {
			return nil, fmt.Errorf("GitHub GraphQL error: %s", firstNonRepoErr)
		}
		return nil, fmt.Errorf("GitHub GraphQL response missing viewer login")
	}

	seenPR := make(map[string]bool)
	for _, alias := range []string{"mine", "review"} {
		rawSearch, ok := raw.Data[alias]
		if !ok || len(rawSearch) == 0 || string(rawSearch) == "null" {
			continue
		}
		var sr struct {
			Nodes []struct {
				Number      int    `json:"number"`
				Title       string `json:"title"`
				IsDraft     bool   `json:"isDraft"`
				URL         string `json:"url"`
				UpdatedAt   string `json:"updatedAt"`
				HeadRefName string `json:"headRefName"`
				BaseRefName string `json:"baseRefName"`
				Author      *struct {
					Login string `json:"login"`
				} `json:"author"`
				Repository *struct {
					NameWithOwner string `json:"nameWithOwner"`
				} `json:"repository"`
				ReviewRequests struct {
					Nodes []struct {
						RequestedReviewer *struct {
							Login string `json:"login"`
						} `json:"requestedReviewer"`
					} `json:"nodes"`
				} `json:"reviewRequests"`
				Commits struct {
					Nodes []struct {
						Commit struct {
							CommittedDate     string          `json:"committedDate"`
							StatusCheckRollup *ghStatusRollup `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal(rawSearch, &sr); err != nil {
			return nil, fmt.Errorf("decode GitHub GraphQL %s search: %w", alias, err)
		}
		for _, n := range sr.Nodes {
			if n.Number == 0 || n.Repository == nil || n.Repository.NameWithOwner == "" {
				continue
			}
			repoName := n.Repository.NameWithOwner
			if len(repoSet) > 0 && !repoSet[strings.ToLower(repoName)] {
				continue
			}
			key := fmt.Sprintf("%s#%d", strings.ToLower(repoName), n.Number)
			if seenPR[key] {
				continue
			}
			seenPR[key] = true
			pr := ghSearchPR{
				Repo:      repoName,
				Number:    n.Number,
				Title:     n.Title,
				Draft:     n.IsDraft,
				URL:       n.URL,
				UpdatedAt: n.UpdatedAt,
				HeadRef:   n.HeadRefName,
				BaseRef:   n.BaseRefName,
			}
			if n.Author != nil {
				pr.Author = n.Author.Login
			}
			for _, rr := range n.ReviewRequests.Nodes {
				if rr.RequestedReviewer != nil && rr.RequestedReviewer.Login != "" {
					pr.Reviewers = append(pr.Reviewers, rr.RequestedReviewer.Login)
				}
			}
			if len(n.Commits.Nodes) > 0 {
				if roll := n.Commits.Nodes[0].Commit.StatusCheckRollup; roll != nil {
					pr.RollupState = roll.State
					pr.CheckNodes = roll.Contexts.Nodes
				}
			}
			snap.PRs = append(snap.PRs, pr)
		}
	}

	okRepos := 0
	var firstRepoErr error
	for i, full := range repoList {
		alias := fmt.Sprintf("r%d", i)
		rawRepo, exists := raw.Data[alias]
		if !exists || len(rawRepo) == 0 || string(rawRepo) == "null" {
			if _, recorded := snap.FailedRepos[full]; !recorded {
				snap.FailedRepos[full] = fmt.Errorf("repository unavailable")
			}
			if firstRepoErr == nil {
				firstRepoErr = fmt.Errorf("%s: %w", full, snap.FailedRepos[full])
			}
			continue
		}
		var rr struct {
			NameWithOwner    string `json:"nameWithOwner"`
			DefaultBranchRef *struct {
				Name   string `json:"name"`
				Target *struct {
					CommittedDate string `json:"committedDate"`
					Author        *struct {
						User *struct {
							Login string `json:"login"`
						} `json:"user"`
					} `json:"author"`
					StatusCheckRollup *ghStatusRollup `json:"statusCheckRollup"`
				} `json:"target"`
			} `json:"defaultBranchRef"`
		}
		if err := json.Unmarshal(rawRepo, &rr); err != nil {
			snap.FailedRepos[full] = err
			if firstRepoErr == nil {
				firstRepoErr = fmt.Errorf("%s: %w", full, err)
			}
			continue
		}
		okRepos++
		entry := ghSearchRepo{
			NameWithOwner: rr.NameWithOwner,
		}
		if entry.NameWithOwner == "" {
			entry.NameWithOwner = full
		}
		if rr.DefaultBranchRef != nil {
			entry.Branch = rr.DefaultBranchRef.Name
			if rr.DefaultBranchRef.Target != nil {
				entry.CommittedDate = rr.DefaultBranchRef.Target.CommittedDate
				if rr.DefaultBranchRef.Target.Author != nil && rr.DefaultBranchRef.Target.Author.User != nil {
					entry.CommitAuthor = rr.DefaultBranchRef.Target.Author.User.Login
				}
				if rr.DefaultBranchRef.Target.StatusCheckRollup != nil {
					entry.RollupState = rr.DefaultBranchRef.Target.StatusCheckRollup.State
					entry.CheckNodes = rr.DefaultBranchRef.Target.StatusCheckRollup.Contexts.Nodes
				}
			}
		}
		snap.Repos = append(snap.Repos, entry)
	}

	if len(repoList) > 0 && okRepos == 0 && len(snap.PRs) == 0 {
		if firstRepoErr != nil {
			return nil, fmt.Errorf("all %d repositories failed (first: %w)", len(repoList), firstRepoErr)
		}
		return nil, fmt.Errorf("all %d repositories failed", len(repoList))
	}
	return snap, nil
}
