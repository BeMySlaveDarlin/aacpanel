package chat

import (
	"context"
	"errors"
)

// ErrNoRepo is what an older collector answers with: it knows nothing of
// repositories and returns a feed. Saying so beats handing back an empty
// listing, which reads as "this project has no files".
var ErrNoRepo = errors.New("the collector on the host does not read repositories yet")

// RepoReq asks the agent for one thing about a repository. Everything the
// panel knows about a working tree arrives through here, because the service
// has no rights on the host and git runs only in the agent.
type RepoReq struct {
	Op    string `json:"op"`
	Cwd   string `json:"cwd"`
	Path  string `json:"path,omitempty"`
	Base  string `json:"base,omitempty"`
	Rev   string `json:"rev,omitempty"`
	Layer string `json:"layer,omitempty"`
	Hash  string `json:"hash,omitempty"`
	First int    `json:"first,omitempty"`
	Lines int    `json:"lines,omitempty"`
	Tail  bool   `json:"tail,omitempty"`
	Query string `json:"query,omitempty"`
}

// RepoSearchLine is one matching line returned by content search.
type RepoSearchLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// RepoSearchFile groups matching lines for one file.
type RepoSearchFile struct {
	Path  string           `json:"path"`
	Lines []RepoSearchLine `json:"lines"`
	Cut   bool             `json:"cut,omitempty"`
}

// RepoChange is one file this branch changed.
type RepoChange struct {
	Path   string `json:"path"`
	Layer  string `json:"layer"`
	Add    int    `json:"add"`
	Delete int    `json:"delete"`
	Status string `json:"status,omitempty"`
}

// RepoEntry is one name inside a directory of the working tree.
type RepoEntry struct {
	Name      string `json:"name"`
	Dir       bool   `json:"dir"`
	Untracked bool   `json:"untracked,omitempty"`
}

// RepoBranch is a branch of the repository and what it points at.
type RepoBranch struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream,omitempty"`
}

// RepoTree is one worktree of the repository.
type RepoTree struct {
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"`
}

// RepoOut is every field the agent may answer a repo request with. One shape
// for all six operations: the alternative is six replies that differ in a
// field each, and a reader has to know which is which before reading it.
// A list that is empty is an answer — "nothing changed", "the directory is
// empty" — and it travels as an empty list. Left to omitempty it does not
// travel at all, and a reader counting its length finds nothing to count: the
// screen dies mid-draw, leaves what it had drawn standing, and every redraw
// after it piles another one on top.
type RepoOut struct {
	// A window asked for under a revision the repository has moved past. The
	// screen asks again under the revision named here rather than drawing a
	// diff stitched out of two states.
	Stale bool   `json:"stale,omitempty"`
	Rev   string `json:"rev,omitempty"`

	// A directory that is not a repository at all. Not a failure: a project
	// can be a shelf of notes or a stand. Its files are still read — the tree,
	// a file and a search answer off the disk — and what belongs to a branch
	// answers with this instead, so the screen leaves the branch out rather
	// than showing it what git shouted.
	NoRepo bool `json:"noRepo,omitempty"`

	Root      string       `json:"root,omitempty"`
	Branch    string       `json:"branch,omitempty"`
	Branches  []RepoBranch `json:"branches"`
	Worktrees []RepoTree   `json:"worktrees"`

	Base     string       `json:"base,omitempty"`
	BaseFrom string       `json:"baseFrom,omitempty"`
	Head     string       `json:"head,omitempty"`
	Files    []RepoChange `json:"files"`

	Path    string      `json:"path,omitempty"`
	Entries []RepoEntry `json:"entries"`

	// The names a search matched. Never omitted when empty: a screen reading
	// the length of what is missing dies in the middle of drawing.
	Query   string           `json:"query,omitempty"`
	Paths   []string         `json:"paths"`
	Matches []RepoSearchFile `json:"matches"`

	Total int  `json:"total,omitempty"`
	Cut   bool `json:"cut,omitempty"`
	// A search of a directory git does not keep walks the disk under a
	// ceiling, and one that stopped at it did not look everywhere. Typing more
	// of the name narrows what was found, not what was walked, so the screen
	// says which of the two cut the list.
	Partial bool `json:"partial,omitempty"`

	// The id of a blob: what a coloured copy of it is cached under.
	OID      string   `json:"oid,omitempty"`
	Size     int64    `json:"size,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	First    int      `json:"first,omitempty"`
	Lines    []string `json:"lines,omitempty"`
	CutLines []int    `json:"cutLines,omitempty"`
	More     bool     `json:"more,omitempty"`
	Binary   bool     `json:"binary,omitempty"`
	TooBig   bool     `json:"tooBig,omitempty"`

	Committed    string `json:"committed,omitempty"`
	CommittedCut bool   `json:"committedCut,omitempty"`
	Worktree     string `json:"worktree,omitempty"`
	WorktreeCut  bool   `json:"worktreeCut,omitempty"`

	Hash    string `json:"hash,omitempty"`
	Author  string `json:"author,omitempty"`
	At      string `json:"at,omitempty"`
	Subject string `json:"subject,omitempty"`
	Session string `json:"session,omitempty"`
	// The conversation a commit was written in, when its trailer leads to one.
	Conversation *RepoConversation `json:"conversation,omitempty"`

	// Which commit last wrote each line of a window, empty for a line nobody
	// has committed; and each of those commits once.
	Blame   []string              `json:"blame,omitempty"`
	Commits map[string]RepoCommit `json:"commits,omitempty"`
}

// RepoCommit is who wrote a commit, when, what it says it did, and the
// address of the conversation it names.
type RepoCommit struct {
	Author  string `json:"author"`
	At      string `json:"at"`
	Subject string `json:"subject"`
	Session string `json:"session,omitempty"`
}

// RepoConversation is the conversation a commit was written in: its uuid, its
// name, and whether its session is alive.
type RepoConversation struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Live bool   `json:"live"`
}

// Repo asks the agent one question about a repository.
func (c *Client) Repo(ctx context.Context, req RepoReq) (*RepoOut, error) {
	reply, err := c.Feed(ctx, Req{Repo: &req})
	if err != nil {
		return nil, err
	}
	if reply.Repo == nil {
		return nil, ErrNoRepo
	}
	return reply.Repo, nil
}
