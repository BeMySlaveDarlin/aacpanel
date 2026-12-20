package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"aacpanel/plugins/sdk"
)

func (p *githubPlugin) actionReviewPR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string `json:"repo"`
		Number int    `json:"number"`
		Event  string `json:"event"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 {
		return nil, fmt.Errorf("number must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	event := strings.ToUpper(strings.TrimSpace(args.Event))
	switch event {
	case "APPROVE", "REQUEST_CHANGES", "COMMENT":
	default:
		return nil, fmt.Errorf("event must be APPROVE, REQUEST_CHANGES, or COMMENT")
	}
	body := strings.TrimSpace(args.Body)
	if (event == "REQUEST_CHANGES" || event == "COMMENT") && body == "" {
		return nil, fmt.Errorf("body is required for %s reviews", event)
	}
	if err := p.gh.CreateReview(ctx, owner, name, args.Number, event, body); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	return sdk.TextResult(fmt.Sprintf("submitted %s review on %s#%d", event, args.Repo, args.Number)), nil
}

func (p *githubPlugin) actionCommentPR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string `json:"repo"`
		Number int    `json:"number"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 {
		return nil, fmt.Errorf("number must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	if err := p.gh.CreateIssueComment(ctx, owner, name, args.Number, body); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	return sdk.TextResult(fmt.Sprintf("posted comment on %s#%d", args.Repo, args.Number)), nil
}

func (p *githubPlugin) actionReplyThread(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo      string `json:"repo"`
		Number    int    `json:"number"`
		CommentID int64  `json:"comment_id"`
		Body      string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 || args.CommentID <= 0 {
		return nil, fmt.Errorf("number and comment_id must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	if err := p.gh.ReplyPullComment(ctx, owner, name, args.Number, args.CommentID, body); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	return sdk.TextResult(fmt.Sprintf("replied to review comment %d on %s#%d", args.CommentID, args.Repo, args.Number)), nil
}

func (p *githubPlugin) actionRerunCI(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo       string `json:"repo"`
		RunID      int64  `json:"run_id"`
		FailedOnly bool   `json:"failed_only"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.RunID <= 0 {
		return nil, fmt.Errorf("run_id must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := p.gh.RerunWorkflow(ctx, owner, name, args.RunID, args.FailedOnly); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	scope := "all jobs"
	if args.FailedOnly {
		scope = "failed jobs"
	}
	return sdk.TextResult(fmt.Sprintf("triggered rerun of %s for %s#%d", scope, args.Repo, args.RunID)), nil
}

func (p *githubPlugin) actionMergePR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo        string `json:"repo"`
		Number      int    `json:"number"`
		Method      string `json:"method"`
		CommitTitle string `json:"commit_title"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 {
		return nil, fmt.Errorf("number must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	method := strings.ToLower(strings.TrimSpace(args.Method))
	switch method {
	case "", "merge", "squash", "rebase":
	default:
		return nil, fmt.Errorf("method must be merge, squash, or rebase")
	}
	if err := p.gh.MergePull(ctx, owner, name, args.Number, method, strings.TrimSpace(args.CommitTitle)); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	return sdk.TextResult(fmt.Sprintf("merged %s#%d", args.Repo, args.Number)), nil
}

func (p *githubPlugin) actionClosePR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Repo   string `json:"repo"`
		Number int    `json:"number"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.Number <= 0 {
		return nil, fmt.Errorf("number must be positive")
	}
	owner, name, err := splitRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := p.gh.ClosePull(ctx, owner, name, args.Number); err != nil {
		return nil, err
	}
	p.invalidateRepo(args.Repo)
	return sdk.TextResult(fmt.Sprintf("closed %s#%d", args.Repo, args.Number)), nil
}
