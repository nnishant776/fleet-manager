// Package gitea is the forge.Forge of a Gitea or a Forgejo, through its
// HTTP API (/api/v1), with a token: Forgejo's API is Gitea's.
package gitea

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

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// TokenVariable is the environment variable that holds the token.
const TokenVariable = "FLEETMGR_FORGE_TOKEN"

// Forge speaks to the forge at URL, https://host[:port][/path], with Token.
// Admit has each call through the run's gate first, as a command would be:
// a call that changes something is shown and approved, and not made in a
// dry run (run.ErrNotRun). The token is never shown.
type Forge struct {
	URL    string
	Token  string
	Client *http.Client
	Admit  func(run.Spec) error
}

var _ forge.Forge = Forge{}

// Ready says whether there is a token, and an https:// address to send it
// to.
func (self Forge) Ready(ctx context.Context) error {
	if self.Token == "" {
		return errors.New("no token: set " + TokenVariable)
	}
	_, err := self.base()
	return err
}

func (self Forge) base() (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(self.URL, "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the forge's address, %q, is not https://host[/path]", self.URL)
	}
	return u, nil
}

// endpoint is the address of path, which is under /api/v1 of the repository
// when it does not start with /.
func (self Forge) endpoint(repo forge.Repo, path string) (string, error) {
	u, err := self.base()
	if err != nil {
		return "", err
	}
	return u.String() + "/api/v1/repos/" + url.PathEscape(repo.Owner) + "/" + url.PathEscape(repo.Name) + path, nil
}

// Error is an answer the call did not take.
type Error struct {
	What    string // "POST <address>"
	Status  int
	Message string
}

func (self *Error) Error() string {
	s := fmt.Sprintf("%s: the forge answered %d %s", self.What, self.Status, http.StatusText(self.Status))
	if self.Message != "" {
		s += ": " + self.Message
	}
	return s
}

// call makes one request, after the gate has it: body, when not nil, is
// sent as JSON, and an answer with want is decoded into out, when not nil.
func (self Forge) call(ctx context.Context, method string, repo forge.Repo, path string, body, out any, want int) error {
	target, err := self.endpoint(repo, path)
	if err != nil {
		return err
	}
	what := method + " " + target
	if self.Admit != nil {
		if err := self.Admit(run.Spec{Name: method, Args: []string{target}, Changes: method != http.MethodGet}); err != nil {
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
	req.Header.Set("Authorization", "token "+self.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := http.DefaultClient
	if self.Client != nil {
		c = self.Client
	}
	client := *c
	// The token goes to the forge's own address only.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		var doc struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &doc)
		return &Error{What: what, Status: res.StatusCode, Message: printable(doc.Message, 200)}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("%s: the answer is not what the API gives: %w", what, err)
	}
	return nil
}

// printable is s with what a terminal would act on taken out, at most n bytes.
func printable(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// pageSize is how many deploy keys one page of the list holds.
const pageSize = 50

// DeployKeys lists the repository's deploy keys, page by page.
func (self Forge) DeployKeys(ctx context.Context, repo forge.Repo) ([]forge.DeployKey, error) {
	var all []forge.DeployKey
	for page := 1; ; page++ {
		var keys []forge.DeployKey
		path := "/keys?limit=" + strconv.Itoa(pageSize) + "&page=" + strconv.Itoa(page)
		if err := self.call(ctx, http.MethodGet, repo, path, nil, &keys, http.StatusOK); err != nil {
			return nil, err
		}
		all = append(all, keys...)
		if len(keys) < pageSize {
			return all, nil
		}
	}
}

// AddDeployKey adds key, read-only, titled title.
func (self Forge) AddDeployKey(ctx context.Context, repo forge.Repo, title, key string) error {
	body := map[string]any{"title": title, "key": key, "read_only": true}
	return self.call(ctx, http.MethodPost, repo, "/keys", body, nil, http.StatusCreated)
}

// DeleteDeployKey deletes the deploy key with the id.
func (self Forge) DeleteDeployKey(ctx context.Context, repo forge.Repo, id int64) error {
	return self.call(ctx, http.MethodDelete, repo, "/keys/"+strconv.FormatInt(id, 10), nil, nil, http.StatusNoContent)
}

// DispatchWorkflow starts the workflow on ref; a forge too old to start one
// answers 404.
func (self Forge) DispatchWorkflow(ctx context.Context, repo forge.Repo, workflow, ref string) error {
	body := map[string]any{"ref": ref}
	err := self.call(ctx, http.MethodPost, repo, "/actions/workflows/"+url.PathEscape(workflow)+"/dispatches", body, nil, http.StatusNoContent)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound {
		return fmt.Errorf("%w (a forge older than Gitea 1.23 or Forgejo 10 cannot start a workflow through its API)", err)
	}
	return err
}

// OpenPullRequest opens a pull request from head to base.
func (self Forge) OpenPullRequest(ctx context.Context, repo forge.Repo, base, head, title, body string) error {
	req := map[string]any{"base": base, "head": head, "title": title, "body": body}
	return self.call(ctx, http.MethodPost, repo, "/pulls", req, nil, http.StatusCreated)
}
