package github_client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zapier/kubechecks/pkg/config"
)

// newGiteaClient returns a client for a fake server that answers with responses
// and records request bodies, both keyed by "METHOD /path".
func newGiteaClient(t *testing.T, cfg config.ServerConfig, responses map[string]string) (*GiteaClient, map[string]string) {
	t.Helper()
	requests := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		response, ok := responses[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		requests[key] = string(body)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)

	cfg.VcsType = "gitea"
	cfg.VcsBaseUrl = server.URL + "/"
	cfg.VcsToken = "token"
	cfg.VcsUsername = "bot"
	cfg.VcsEmail = "bot@example.com"
	client, err := CreateGiteaClient(context.Background(), cfg)
	require.NoError(t, err)
	return client, requests
}

func TestGitea_CreateHook(t *testing.T) {
	const path = "POST /api/v1/repos/zapier/kubechecks/hooks"
	client, requests := newGiteaClient(t, config.ServerConfig{}, map[string]string{path: `{"id": 1}`})

	err := client.CreateHook(context.Background(), "zapier/kubechecks", "https://example.com/hook", "secret")
	require.NoError(t, err)

	var hook map[string]any
	require.NoError(t, json.Unmarshal([]byte(requests[path]), &hook))
	assert.Equal(t, "gitea", hook["type"])
	assert.Equal(t, []any{"pull_request", "issue_comment"}, hook["events"])
}

func TestGitea_ParseHook(t *testing.T) {
	const body = `{"action": "synchronized", "pull_request": {"number": 7,
		"base": {"ref": "main"},
		"head": {"ref": "feature", "sha": "abc123", "repo": {
			"name": "kubechecks", "full_name": "zapier/kubechecks", "owner": {"login": "zapier"}}}}}`
	mac := hmac.New(sha256.New, []byte("secret"))
	mac.Write([]byte(body))

	r := httptest.NewRequest(http.MethodPost, "/hooks/gitea/project", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-GitHub-Event", "pull_request")
	r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))

	client, _ := newGiteaClient(t, config.ServerConfig{}, nil)
	payload, err := client.VerifyHook(r, "secret")
	require.NoError(t, err)
	pr, err := client.ParseHook(context.Background(), r, payload)
	require.NoError(t, err)
	assert.Equal(t, 7, pr.CheckID)

	archive, err := client.DownloadArchive(context.Background(), pr)
	require.NoError(t, err)
	assert.Equal(t, client.cfg.VcsBaseUrl+"api/v1/repos/zapier/kubechecks/archive/abc123.zip", archive)
}

func TestGitea_ParseHook_Comment(t *testing.T) {
	const body = `{"action": "created", "comment": {"body": "kubechecks again"},
		"issue": {"number": 7, "repository": {"owner": "zapier"}},
		"repository": {"name": "kubechecks", "owner": {"login": "zapier"}}}`
	r := httptest.NewRequest(http.MethodPost, "/hooks/gitea/project", nil)
	r.Header.Set("X-GitHub-Event", "issue_comment")

	client, _ := newGiteaClient(t, config.ServerConfig{ReplanCommentMessage: "kubechecks again"}, map[string]string{
		"GET /api/v1/repos/zapier/kubechecks/pulls/7": `{"number": 7, "head": {"sha": "abc123", "repo": {"owner": {"login": "zapier"}}}}`,
	})
	pr, err := client.ParseHook(context.Background(), r, []byte(body))
	require.NoError(t, err)
	assert.Equal(t, "abc123", pr.SHA)
}

func TestGitea_TidyOutdatedComments(t *testing.T) {
	const comments = `[
		{"id": 1, "body": "# Kubechecks  Report\nold"},
		{"id": 2, "body": "<details>\n<summary><i>OUTDATED: Kubechecks  Report</i></summary>\n\nolder\n</details>"},
		{"id": 3, "body": "> # Kubechecks  Report\n\nlooks good"}]`
	const list = "GET /api/v1/repos/zapier/kubechecks/issues/7/comments"
	const edit = "PATCH /api/v1/repos/zapier/kubechecks/issues/comments/1"
	client, requests := newGiteaClient(t, config.ServerConfig{}, map[string]string{list: comments, edit: `{}`})

	require.NoError(t, client.TidyOutdatedComments(context.Background(), testPR))
	assert.Len(t, requests, 2, "only the visible report is edited")
	assert.Contains(t, requests[edit], "OUTDATED: Kubechecks  Report")
}
