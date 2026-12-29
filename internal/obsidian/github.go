package obsidian

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sync"
	"time"

	"github.com/yurifrl/swt/internal/core"
	"github.com/yurifrl/swt/internal/httpx"
)

var validRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// GitHub delivers each recording as a commit to the vault's repository, so no
// Obsidian app or plugin has to be running.
type GitHub struct {
	repo   url.URL // {api}/repos/{owner}/{name}
	folder string
	token  string
	zone   *time.Location

	mu      sync.Mutex
	checked time.Time
}

func NewGitHub(api, repo, folder, token string, zone *time.Location) (*GitHub, error) {
	u, err := endpointURL(api)
	if err != nil {
		return nil, errors.New("invalid SWT_GITHUB_API")
	}
	if !validRepo.MatchString(repo) {
		return nil, errors.New("invalid vault repository")
	}
	if token == "" {
		return nil, errors.New("missing SWT_GITHUB_TOKEN")
	}
	folder, err = cleanFolder(folder)
	if err != nil {
		return nil, err
	}
	u.Path = path.Join(u.Path, "repos", repo)
	return &GitHub{repo: *u, folder: folder, token: token, zone: zone}, nil
}

func (g *GitHub) request(ctx context.Context, endpoint, method, accept string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid GitHub request")
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "swt")
	return do(req)
}

// Ready checks that the token can write to the repository. Probes come every few
// seconds, so a success is trusted for a minute.
func (g *GitHub) Ready(ctx context.Context) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.checked) < time.Minute {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := g.request(ctx, g.repo.String(), http.MethodGet, "application/vnd.github+json", nil)
	var repo struct{ Permissions struct{ Push bool } }
	if err != nil || json.Unmarshal(data, &repo) != nil || !repo.Permissions.Push {
		return false
	}
	g.checked = time.Now()
	return true
}

func (g *GitHub) Publish(ctx context.Context, j core.Job) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	name, marker, body := note(j, g.zone)
	u := g.repo
	u.Path = path.Join(u.Path, "contents", g.folder, name)
	payload, err := json.Marshal(map[string]string{"message": "swt: add " + name, "content": base64.StdEncoding.EncodeToString(body)})
	if err != nil {
		return errors.New("cannot encode recording for the vault")
	}
	// Without a sha GitHub only creates, so an existing note is never replaced.
	_, err = g.request(ctx, u.String(), http.MethodPut, "application/vnd.github+json", payload)
	if !httpx.IsStatus(err, 422) {
		return err
	}
	// 422 is what an existing file gets, e.g. after a lost response.
	existing, readErr := g.request(ctx, u.String(), http.MethodGet, "application/vnd.github.raw+json", nil)
	if httpx.IsStatus(readErr, 404) {
		return err
	}
	if readErr != nil {
		return readErr
	}
	if !bytes.HasPrefix(existing, []byte("---\n"+marker+"\n")) {
		return errors.New("vault path occupied by another note")
	}
	return nil
}
