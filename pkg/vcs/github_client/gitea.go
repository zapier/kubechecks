package github_client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v74/github"

	"github.com/zapier/kubechecks/pkg"
	"github.com/zapier/kubechecks/pkg/config"
	"github.com/zapier/kubechecks/pkg/vcs"
)

// GiteaClient talks to Gitea and Forgejo. Their API and webhooks follow GitHub's,
// so only the calls that differ are overridden.
type GiteaClient struct {
	*Client
}

func CreateGiteaClient(ctx context.Context, cfg config.ServerConfig) (*GiteaClient, error) {
	client, err := CreateGithubClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &GiteaClient{client}, nil
}

func giteaAPIURL(cfg config.ServerConfig) string {
	return strings.TrimSuffix(cfg.VcsBaseUrl, "/") + "/api/v1/"
}

func (c *GiteaClient) GetName() string { return "gitea" }

func (c *GiteaClient) ParseHook(ctx context.Context, r *http.Request, body []byte) (vcs.PullRequest, error) {
	if github.WebHookType(r) == "issue_comment" {
		// go-github fails on issue.repository, where Gitea sends the owner as a string
		var event map[string]any
		if err := json.Unmarshal(body, &event); err != nil {
			return nilPr, err
		}
		if issue, ok := event["issue"].(map[string]any); ok {
			delete(issue, "repository")
		}
		var err error
		if body, err = json.Marshal(event); err != nil {
			return nilPr, err
		}
	}
	return c.Client.ParseHook(ctx, r, body)
}

// DownloadArchive uses the head commit: Gitea has no merge commit until the PR is merged.
func (c *GiteaClient) DownloadArchive(_ context.Context, pr vcs.PullRequest) (string, error) {
	return fmt.Sprintf("%srepos/%s/%s/archive/%s.zip", giteaAPIURL(c.cfg), pr.Owner, pr.Name, pr.SHA), nil
}

// TidyOutdatedComments collapses old reports by editing them, Gitea cannot minimize a comment.
func (c *GiteaClient) TidyOutdatedComments(ctx context.Context, pr vcs.PullRequest) error {
	if strings.ToLower(c.cfg.TidyOutdatedCommentsMode) == "delete" {
		return c.Client.TidyOutdatedComments(ctx, pr)
	}

	// Gitea returns all comments of an issue at once
	comments, _, err := c.googleClient.Issues.ListComments(ctx, pr.Owner, pr.Name, pr.CheckID, nil)
	if err != nil {
		return fmt.Errorf("failed listing comments: %w", err)
	}

	title := fmt.Sprintf("Kubechecks %s Report", c.cfg.Identifier)
	for _, comment := range comments {
		// a report starts with its title, a hidden one no longer does
		if !strings.HasPrefix(strings.TrimLeft(comment.GetBody(), "# "), title) {
			continue
		}
		body := fmt.Sprintf("<details>\n<summary><i>OUTDATED: %s</i></summary>\n\n%s\n</details>", title, comment.GetBody())
		hidden := &github.IssueComment{Body: &body}
		if _, _, err := c.googleClient.Issues.EditComment(ctx, pr.Owner, pr.Name, comment.GetID(), hidden); err != nil {
			return fmt.Errorf("failed to hide comment %d: %w", comment.GetID(), err)
		}
	}
	return nil
}

func (c *GiteaClient) PostReviewSuggestions(context.Context, vcs.PullRequest, string, []vcs.ReviewSuggestion) error {
	return errors.New("review suggestions are not supported for gitea")
}

type giteaRepositories struct {
	RepositoriesServices
	api *github.Client
}

// CreateHook sends the hook type, which Gitea requires and go-github leaves out.
func (s giteaRepositories) CreateHook(ctx context.Context, owner, repo string, hook *github.Hook) (*github.Hook, *github.Response, error) {
	hook.Type = pkg.Pointer("gitea")
	req, err := s.api.NewRequest(http.MethodPost, fmt.Sprintf("repos/%s/%s/hooks", owner, repo), hook)
	if err != nil {
		return nil, nil, err
	}
	created := new(github.Hook)
	resp, err := s.api.Do(ctx, req, created)
	return created, resp, err
}
