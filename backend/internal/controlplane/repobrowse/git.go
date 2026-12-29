package repobrowse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	gitconfig "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"
)

// Use a private SDK protocol so browser restrictions never change other Git consumers.
func init() { client.InstallProtocol("rockhttps", browserTransport{}) }

type requestAuth struct {
	basic  *githttp.BasicAuth
	client *http.Client
}

func (*requestAuth) Name() string   { return "rock-repository-reader" }
func (*requestAuth) String() string { return "rock-repository-reader (redacted)" }

type browserTransport struct{}

func (browserTransport) NewUploadPackSession(ep *transport.Endpoint, auth transport.AuthMethod) (transport.UploadPackSession, error) {
	a, ok := auth.(*requestAuth)
	if !ok {
		return nil, transport.ErrInvalidAuthMethod
	}
	target := *ep
	target.Protocol = "https"
	target.User = ""
	target.Password = ""
	var basic transport.AuthMethod
	if a.basic != nil {
		basic = a.basic
	}
	return githttp.NewClient(a.client).NewUploadPackSession(&target, basic)
}
func (browserTransport) NewReceivePackSession(*transport.Endpoint, transport.AuthMethod) (transport.ReceivePackSession, error) {
	return nil, transport.ErrAuthorizationFailed
}

type engine struct{ client *http.Client }

func newEngine(roundTripper http.RoundTripper) *engine {
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	return &engine{client: &http.Client{Transport: limitedTransport{roundTripper}, Timeout: 22 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type limitedTransport struct{ base http.RoundTripper }

func (t limitedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, ErrInvalid
	}
	response, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	limit := int64(32 * 1024 * 1024)
	if r.Method == http.MethodGet {
		limit = 2 * 1024 * 1024
	}
	if response.ContentLength > limit {
		response.Body.Close()
		return nil, ErrLimit
	}
	response.Body = &limitedBody{ReadCloser: response.Body, remaining: limit}
	return response, nil
}

type limitedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		var extra [1]byte
		n, err := b.ReadCloser.Read(extra[:])
		if n > 0 {
			return 0, ErrLimit
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (e *engine) inspect(ctx context.Context, a Access, branch string) (Overview, *git.Repository, *object.Commit, error) {
	result := Overview{Branches: []Branch{}, Commits: []Commit{}}
	u, err := url.Parse(a.Project.RepositoryURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return result, nil, nil, ErrInvalid
	}
	u.Scheme = "rockhttps"
	auth := &requestAuth{client: e.client}
	if len(a.Secret) > 0 {
		auth.basic = &githttp.BasicAuth{Username: a.Username, Password: string(a.Secret)}
		defer func() { auth.basic.Password = "" }()
	}
	remote := git.NewRemote(memory.NewStorage(), &gitconfig.RemoteConfig{Name: "origin", URLs: []string{u.String()}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{Auth: auth, PeelingOption: git.IgnorePeeled})
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		result.Empty = true
		return result, nil, nil, nil
	}
	if err != nil {
		return result, nil, nil, gitError(err)
	}
	for _, ref := range refs {
		if ref.Name().IsBranch() {
			result.Branches = append(result.Branches, Branch{Name: ref.Name().Short(), Commit: ref.Hash().String()})
		}
		if ref.Name() == plumbing.HEAD && ref.Type() == plumbing.SymbolicReference {
			result.DefaultBranch = ref.Target().Short()
		}
	}
	sort.Slice(result.Branches, func(i, j int) bool { return result.Branches[i].Name < result.Branches[j].Name })
	if len(result.Branches) == 0 {
		result.Empty = true
		return result, nil, nil, nil
	}
	if len(result.Branches) > 2000 {
		return result, nil, nil, ErrLimit
	}
	containsBranch := func(name string) bool {
		for _, b := range result.Branches {
			if b.Name == name {
				return true
			}
		}
		return false
	}
	result.MainBranch = result.DefaultBranch
	if !containsBranch(result.MainBranch) {
		result.MainBranch = a.Project.DefaultBranch
	}
	if !containsBranch(result.MainBranch) {
		result.MainBranch = result.Branches[0].Name
	}
	if branch == "" {
		branch = result.MainBranch
	}
	if !containsBranch(branch) {
		return result, nil, nil, ErrNotFound
	}
	store := newLimitedStorage(ctx)
	repo, err := git.CloneContext(ctx, store, nil, &git.CloneOptions{URL: u.String(), Auth: auth, ReferenceName: plumbing.NewBranchReferenceName(branch), SingleBranch: true, NoCheckout: true, Depth: 20, Tags: git.NoTags})
	if err != nil {
		return result, nil, nil, gitError(err)
	}
	head, err := repo.Head()
	if err != nil {
		return result, nil, nil, ErrConnection
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return result, nil, nil, ErrConnection
	}
	result.Branch = branch
	result.Commit = commitSummary(commit)
	if err := e.branchUpdates(ctx, repo, auth, &result, commit); err != nil {
		return result, nil, nil, err
	}
	result.histories = make(map[string]History, len(result.Branches))
	for _, branch := range result.Branches {
		tip, err := repo.CommitObject(plumbing.NewHash(branch.Commit))
		if err != nil {
			return result, nil, nil, ErrConnection
		}
		result.histories[branch.Name] = history(tip)
	}
	selected := result.histories[result.Branch]
	result.Commits, result.HistoryLimited = selected.Commits, selected.Limited
	return result, repo, commit, nil
}

func history(commit *object.Commit) History {
	result := History{Commits: []Commit{}}
	for current := commit; current != nil; {
		result.Commits = append(result.Commits, commitSummary(current))
		if current.NumParents() == 0 {
			break
		}
		if len(result.Commits) == 20 {
			result.Limited = true
			break
		}
		parent, err := current.Parent(0)
		if err != nil {
			result.Limited = true
			break
		}
		current = parent
	}
	return result
}

// Git refs have no update timestamps. Use each branch tip's committer time,
// Fetch every other branch at depth 20 so switching branches uses local history.
func (e *engine) branchUpdates(ctx context.Context, repo *git.Repository, auth transport.AuthMethod, result *Overview, selected *object.Commit) error {
	var specs []gitconfig.RefSpec
	missing := make(map[string]bool)
	for i := range result.Branches {
		b := &result.Branches[i]
		if b.Name == result.Branch {
			b.Commit = selected.Hash.String()
		}
		if b.Name != result.Branch {
			specs = append(specs, gitconfig.RefSpec("+refs/heads/"+b.Name+":refs/remotes/origin/"+b.Name))
			missing[b.Name] = true
		}
	}
	if len(specs) > 0 {
		err := repo.FetchContext(ctx, &git.FetchOptions{RemoteName: "origin", Auth: auth, RefSpecs: specs, Depth: 20, Tags: git.NoTags})
		if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
			return gitError(err)
		}
	}
	for i := range result.Branches {
		b := &result.Branches[i]
		if missing[b.Name] {
			ref, err := repo.Reference(plumbing.ReferenceName("refs/remotes/origin/"+b.Name), true)
			if err != nil {
				return ErrConnection
			}
			b.Commit = ref.Hash().String()
		}
		c, err := repo.CommitObject(plumbing.NewHash(b.Commit))
		if err != nil {
			return ErrConnection
		}
		b.UpdatedAt = c.Committer.When.UTC()
	}
	result.sortBranches()
	return nil
}

func (result *Overview) sortBranches() {
	sort.Slice(result.Branches, func(i, j int) bool {
		a, b := result.Branches[i], result.Branches[j]
		if (a.Name == result.MainBranch) != (b.Name == result.MainBranch) {
			return a.Name == result.MainBranch
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.Name < b.Name
	})
}
func commitSummary(c *object.Commit) Commit {
	message := strings.SplitN(c.Message, "\n", 2)[0]
	if len(message) > 2000 {
		message = message[:2000]
	}
	return Commit{SHA: c.Hash.String(), Message: strings.ToValidUTF8(message, ""), Author: c.Author.Name, CommittedAt: c.Committer.When.UTC()}
}
func gitError(err error) error {
	if errors.Is(err, ErrLimit) {
		return ErrLimit
	}
	if errors.Is(err, transport.ErrAuthenticationRequired) || errors.Is(err, transport.ErrAuthorizationFailed) {
		return ErrAuthentication
	}
	// Never return remote messages, URLs, HTTP bodies, or credentials to API responses/logs.
	return ErrConnection
}
func readPreview(r io.Reader) ([]byte, error) { return io.ReadAll(io.LimitReader(r, 256*1024+1)) }
