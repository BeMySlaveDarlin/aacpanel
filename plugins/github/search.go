package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"aacpanel/plugins/sdk"
)

// snapshotScope orders how much of a GraphQL snapshot a caller reads. A cached
// snapshot at a broader scope serves narrower callers with no extra request.
type snapshotScope uint8

const (
	scopeBranches snapshotScope = iota + 1
	scopePRs
	scopeChip
)

type ghSearchSnapshot struct {
	Scope       snapshotScope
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
	Assignees   []string
	Labels      []string
	Milestone   string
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

// maxSearchLen is the longest query GitHub's issue search accepts.
const maxSearchLen = 256

// buildPRSearchQuery joins one search within maxSearchLen: the lead
// qualifier, the token qualifiers, the repositories, and the text, in that
// order. A qualifier or the text that does not fit is left out and reported,
// for the plugin to check on the nodes. The repositories go in whole or not
// at all, as part of them would hide the pull requests of the rest; the nodes
// are kept to the repositories after the search either way.
func buildPRSearchQuery(lead string, quals, repoList []string, text string) (query string, qualCut, textCut bool) {
	var b strings.Builder
	b.WriteString("is:pr is:open")
	put := func(part string) {
		b.WriteString(" ")
		b.WriteString(part)
	}
	fits := func(part string) bool { return b.Len()+1+len(part) <= maxSearchLen }
	if lead != "" {
		put(lead)
	}
	for _, q := range quals {
		if fits(q) {
			put(q)
		} else {
			qualCut = true
		}
	}
	if len(repoList) > 0 {
		if repos := "repo:" + strings.Join(repoList, " repo:"); fits(repos) {
			put(repos)
		}
	}
	if text != "" {
		if fits(text) {
			put(text)
		} else {
			textCut = true
		}
	}
	return b.String(), qualCut, textCut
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

// prSearch is one aliased issue search of a snapshot request.
type prSearch struct {
	alias    string
	variable string
	query    string
}

// prFilterFields are the pull request fields only filter tokens read; the
// snapshot of the chip and the default view goes without them.
const prFilterFields = `
		assignees(first: 10) { nodes { login } }
		labels(first: 20) { nodes { name } }
		milestone { title }`

// SearchPRsAndChip fetches viewer login, the viewer's open PRs and those
// awaiting their review across repoList, and default branch check rollups in
// a single GraphQL request.
func (c *ghClient) SearchPRsAndChip(ctx context.Context, repoList []string) (*ghSearchSnapshot, error) {
	return c.SearchPRs(ctx, repoList, planPRSearches(minePRSet, repoList).searches, false, scopeChip)
}

// SearchPRs fetches viewer login, the nodes of searches across repoList
// merged without duplicates, and repository checks in a single GraphQL
// request. scope selects the fields read (scopeBranches for run author
// matching, scopePRs for pull request rows, scopeChip for full check contexts
// and default branch rollups); repository aliases stay present in every scope
// so total-failure detection works uniformly. filterFields adds assignees,
// labels, and milestones to pull request nodes.
func (c *ghClient) SearchPRs(ctx context.Context, repoList []string, searches []prSearch, filterFields bool, scope snapshotScope) (*ghSearchSnapshot, error) {
	var varDefs []string
	var repoSelections []string
	searchSelections := make([]string, 0, len(searches))
	vars := make(map[string]any, len(searches)+2*len(repoList))
	for _, s := range searches {
		vars[s.variable] = s.query
		varDefs = append(varDefs, "$"+s.variable+": String!")
		searchSelections = append(searchSelections, fmt.Sprintf(`%s: search(type: ISSUE, first: 50, query: $%s) {
			nodes { ...prFields }
		}`, s.alias, s.variable))
	}
	extraFields := ""
	if filterFields && scope >= scopePRs {
		extraFields = prFilterFields
	}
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
		if scope == scopeChip {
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
		} else {
			repoSelections = append(repoSelections, fmt.Sprintf(`%s: repository(owner: $%s, name: $%s) {
			nameWithOwner
		}`, alias, ov, nv))
		}
	}

	var prFields string
	switch scope {
	case scopeBranches:
		prFields = `
		number headRefName
		author { login }
		repository { nameWithOwner }`
	case scopePRs:
		prFields = fmt.Sprintf(`
		number title isDraft url updatedAt headRefName baseRefName
		author { login }
		repository { nameWithOwner }
		reviewRequests(first: 20) {
			nodes { requestedReviewer { ... on User { login } } }
		}%s
		commits(last: 1) {
			nodes {
				commit {
					statusCheckRollup {
						state
					}
				}
			}
		}`, extraFields)
	default:
		prFields = fmt.Sprintf(`
		number title isDraft url updatedAt headRefName baseRefName
		author { login }
		repository { nameWithOwner }
		reviewRequests(first: 20) {
			nodes { requestedReviewer { ... on User { login } } }
		}%s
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
		}`, extraFields)
	}

	query := fmt.Sprintf(`query(%s) {
		viewer { login }
		%s
		%s
	}
	fragment prFields on PullRequest {%s
	}`, strings.Join(varDefs, ", "), strings.Join(searchSelections, "\n\t\t"), strings.Join(repoSelections, "\n"), prFields)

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
		Scope:       scope,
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
	for _, search := range searches {
		alias := search.alias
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
				Assignees struct {
					Nodes []struct {
						Login string `json:"login"`
					} `json:"nodes"`
				} `json:"assignees"`
				Labels struct {
					Nodes []struct {
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"labels"`
				Milestone *struct {
					Title string `json:"title"`
				} `json:"milestone"`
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
			for _, a := range n.Assignees.Nodes {
				if a.Login != "" {
					pr.Assignees = append(pr.Assignees, a.Login)
				}
			}
			for _, l := range n.Labels.Nodes {
				if l.Name != "" {
					pr.Labels = append(pr.Labels, l.Name)
				}
			}
			if n.Milestone != nil {
				pr.Milestone = n.Milestone.Title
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
