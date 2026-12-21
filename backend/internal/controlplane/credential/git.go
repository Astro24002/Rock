package credential

import "net/url"

// A Git credential is restricted to the normalized HTTPS origin registered by its owner.
func MatchesGitRepository(m Metadata, repository string) bool {
	if m.Kind != GitHTTPS || m.Status != "active" {
		return false
	}
	u, err := url.Parse(repository)
	if err != nil || u.User != nil || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	name, username, endpoint := m.Name, m.Username, "https://"+u.Host
	return Normalize(&name, GitHTTPS, &endpoint, &username) == nil && endpoint == m.Endpoint
}
