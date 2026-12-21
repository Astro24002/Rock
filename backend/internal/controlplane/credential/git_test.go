package credential

import "testing"

func TestGitCredentialIsBoundToHTTPSOrigin(t *testing.T) {
	m := Metadata{Name: "git", Kind: GitHTTPS, Endpoint: "https://git.example.com", Username: "user", Status: "active"}
	for _, test := range []struct {
		url  string
		want bool
	}{
		{"https://git.example.com/acme/repo.git", true},
		{"https://GIT.EXAMPLE.COM:443/acme/repo.git", true},
		{"https://git.example.com:8443/acme/repo.git", false},
		{"https://git.example.com.evil.example/acme/repo.git", false},
		{"https://evil.example/acme/repo.git", false},
		{"http://git.example.com/acme/repo.git", false},
		{"https://user:secret@git.example.com/acme/repo.git", false},
	} {
		if got := MatchesGitRepository(m, test.url); got != test.want {
			t.Errorf("repository %q: got %v, want %v", test.url, got, test.want)
		}
	}
	m.Status = "revoked"
	if MatchesGitRepository(m, "https://git.example.com/acme/repo.git") {
		t.Fatal("revoked credential must not match")
	}
}
