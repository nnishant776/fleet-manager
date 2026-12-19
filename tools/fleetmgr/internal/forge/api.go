package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// TokenVariable is the environment variable that holds the token the forge's
// API is asked with. For GitHub, gh's will do:
// export FLEETMGR_FORGE_TOKEN=$(gh auth token).
const TokenVariable = "FLEETMGR_FORGE_TOKEN"

// GitHubAPI is the address of GitHub's API.
const GitHubAPI = "https://api.github.com"

// pageSize is how many deploy keys one page of the list holds: the most a
// Gitea gives by default, and well under GitHub's 100.
const pageSize = 50

// API is the Forge of a forge's HTTP API: GitHub's, or a Gitea's or a
// Forgejo's, which speak the same for what the tools ask. Every call carries
// Token, goes to Base only, and follows no redirect, so the token goes
// nowhere else. A call that changes something goes through Admit first, the
// run's gate: it is approved, and not made in a dry run (run.ErrNotRun).
type API struct {
	// Base is the API's address: GitHubAPI, or a Gitea's or Forgejo's
	// https://host[:port][/path]/api/v1.
	Base string
	// Gitea says the API is a Gitea's or a Forgejo's: it takes its token
	// as "token", and a page's size as limit.
	Gitea  bool
	Token  string
	Client *http.Client
	Admit  func(run.Spec) error
}

var _ Forge = API{}

// Ready says whether there is a token, and an https:// address to send it
// to.
func (self API) Ready(ctx context.Context) error {
	if self.Token == "" {
		return errors.New("no token in " + TokenVariable + " (for GitHub: export " + TokenVariable + "=$(gh auth token))")
	}
	_, err := self.base()
	return err
}

func (self API) base() (*url.URL, error) {
	u, err := url.Parse(self.Base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the forge's API address, %q, is not https://host[/path]", self.Base)
	}
	return u, nil
}

// APIError is an answer the call did not take.
type APIError struct {
	What    string // "POST <address>"
	Status  int
	Message string
}

func (self *APIError) Error() string {
	s := fmt.Sprintf("%s: the forge answered %d %s", self.What, self.Status, http.StatusText(self.Status))
	if self.Message != "" {
		s += ": " + self.Message
	}
	return s
}

// repoPath is the path of the repository's elems under the API, every element
// escaped.
func repoPath(repo Repo, elems ...string) []string {
	return append([]string{"repos", url.PathEscape(repo.Owner), url.PathEscape(repo.Name)}, elems...)
}

// call makes one request to path, escaped elements under the API, with query:
// body, when not nil, is sent as JSON, and a 2xx answer is decoded into out,
// when not nil.
func (self API) call(ctx context.Context, method string, path []string, query url.Values, body, out any) error {
	u, err := self.base()
	if err != nil {
		return err
	}
	u = u.JoinPath(path...)
	u.RawQuery = query.Encode()
	target := u.String()
	what := method + " " + target
	if method != http.MethodGet && self.Admit != nil {
		if err := self.Admit(run.Spec{Name: method, Args: []string{target}, Changes: true}); err != nil {
			return err
		}
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return err
	}
	if self.Gitea {
		req.Header.Set("Authorization", "token "+self.Token)
		req.Header.Set("Accept", "application/json")
	} else {
		req.Header.Set("Authorization", "Bearer "+self.Token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{}
	if self.Client != nil {
		client = *self.Client
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		var doc struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &doc)
		// What a terminal would act on goes, and a long message is cut.
		msg := strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, doc.Message)
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		return &APIError{What: what, Status: res.StatusCode, Message: msg}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("%s: the answer is not what the API gives: %w", what, err)
	}
	return nil
}

// DeployKeys lists the repository's deploy keys, page by page.
func (self API) DeployKeys(ctx context.Context, repo Repo) ([]DeployKey, error) {
	size := "per_page"
	if self.Gitea {
		size = "limit"
	}
	var all []DeployKey
	for page := 1; ; page++ {
		var keys []DeployKey
		query := url.Values{size: {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := self.call(ctx, http.MethodGet, repoPath(repo, "keys"), query, nil, &keys); err != nil {
			return nil, err
		}
		all = append(all, keys...)
		if len(keys) < pageSize {
			return all, nil
		}
	}
}

// AddDeployKey adds key, read-only, titled title.
func (self API) AddDeployKey(ctx context.Context, repo Repo, title, key string) error {
	body := map[string]any{"title": title, "key": key, "read_only": true}
	return self.call(ctx, http.MethodPost, repoPath(repo, "keys"), nil, body, nil)
}

// DeleteDeployKey deletes the deploy key with the id.
func (self API) DeleteDeployKey(ctx context.Context, repo Repo, id int64) error {
	return self.call(ctx, http.MethodDelete, repoPath(repo, "keys", strconv.FormatInt(id, 10)), nil, nil, nil)
}

// DispatchWorkflow starts the workflow on ref. A Gitea or Forgejo too old to
// start one answers 404.
func (self API) DispatchWorkflow(ctx context.Context, repo Repo, workflow, ref string) error {
	err := self.call(ctx, http.MethodPost, repoPath(repo, "actions", "workflows", url.PathEscape(workflow), "dispatches"),
		nil, map[string]any{"ref": ref}, nil)
	if e, ok := errors.AsType[*APIError](err); ok && e.Status == http.StatusNotFound && self.Gitea {
		return fmt.Errorf("%w (a forge older than Gitea 1.23 or Forgejo 10 cannot start a workflow through its API)", err)
	}
	return err
}

// OpenPullRequest opens a pull request from head to base.
func (self API) OpenPullRequest(ctx context.Context, repo Repo, base, head, title, body string) error {
	req := map[string]any{"base": base, "head": head, "title": title, "body": body}
	return self.call(ctx, http.MethodPost, repoPath(repo, "pulls"), nil, req, nil)
}
