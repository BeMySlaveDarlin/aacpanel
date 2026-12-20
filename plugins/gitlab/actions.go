package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"aacpanel/plugins/sdk"
)

func (p *gitlabPlugin) actionApproveMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		IID     int    `json:"iid"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.ApproveMR(ctx, baseURL, projPath, args.IID); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("approved %s!%d", projPath, args.IID)), nil
}

func (p *gitlabPlugin) actionUnapproveMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		IID     int    `json:"iid"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.UnapproveMR(ctx, baseURL, projPath, args.IID); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("removed approval from %s!%d", projPath, args.IID)), nil
}

func (p *gitlabPlugin) actionCommentMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		IID     int    `json:"iid"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.CreateMRNote(ctx, baseURL, projPath, args.IID, body); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("posted comment on %s!%d", projPath, args.IID)), nil
}

func (p *gitlabPlugin) actionReplyThread(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project      string `json:"project"`
		IID          int    `json:"iid"`
		DiscussionID string `json:"discussion_id"`
		Body         string `json:"body"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	discID := strings.TrimSpace(args.DiscussionID)
	if args.IID <= 0 || discID == "" {
		return nil, fmt.Errorf("iid and discussion_id are required")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return nil, fmt.Errorf("body is required")
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.ReplyMRDiscussion(ctx, baseURL, projPath, args.IID, discID, body); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("replied to discussion %s on %s!%d", discID, projPath, args.IID)), nil
}

func (p *gitlabPlugin) actionRetryPipeline(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project    string `json:"project"`
		PipelineID int64  `json:"pipeline_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.PipelineID <= 0 {
		return nil, fmt.Errorf("pipeline_id must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.RetryPipeline(ctx, baseURL, projPath, args.PipelineID); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("retried failed jobs for %s#%d", projPath, args.PipelineID)), nil
}

func (p *gitlabPlugin) actionMergeMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project            string `json:"project"`
		IID                int    `json:"iid"`
		Squash             bool   `json:"squash"`
		DeleteSourceBranch bool   `json:"delete_source_branch"`
		CommitMessage      string `json:"commit_message"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.MergeMR(ctx, baseURL, projPath, args.IID, args.Squash, args.DeleteSourceBranch, strings.TrimSpace(args.CommitMessage)); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("merged %s!%d", projPath, args.IID)), nil
}

func (p *gitlabPlugin) actionCloseMR(ctx context.Context, rawArgs json.RawMessage) (*sdk.CallResult, error) {
	var args struct {
		Project string `json:"project"`
		IID     int    `json:"iid"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if args.IID <= 0 {
		return nil, fmt.Errorf("iid must be positive")
	}
	projPath, err := validateProjectPath(args.Project)
	if err != nil {
		return nil, err
	}
	baseURL, _, err := resolveBaseURL(p.ctx)
	if err != nil {
		return nil, err
	}
	if err := p.gl.CloseMR(ctx, baseURL, projPath, args.IID); err != nil {
		return nil, err
	}
	p.invalidateProject(projPath)
	return sdk.TextResult(fmt.Sprintf("closed %s!%d", projPath, args.IID)), nil
}
