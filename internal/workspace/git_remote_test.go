package workspace

import "testing"

func TestParseRemoteURL(t *testing.T) {
	cases := []struct {
		raw          string
		wantProvider string
		wantHost     string
		wantRepo     string
	}{
		{"https://github.com/acme/lever.git", "github", "github.com", "acme/lever"},
		{"git" + "@github.com:acme/lever.git", "github", "github.com", "acme/lever"},
		{"ssh://" + "git" + "@github.com/acme/lever", "github", "github.com", "acme/lever"},
		{"https://gitlab.com/group/sub/project.git", "gitlab", "gitlab.com", "group/sub/project"},
		{"git" + "@gitlab.example.com:platform/core/lever.git", "gitlab", "gitlab.example.com", "platform/core/lever"},
		{"ssh://" + "git" + "@gitlab.example.com:2222/platform/core/lever.git", "gitlab", "gitlab.example.com", "platform/core/lever"},
		{"https://gitlab.corp.example.com:8443/platform/core/lever.git", "gitlab", "gitlab.corp.example.com:8443", "platform/core/lever"},
		{"https://github.com:443/acme/lever.git", "github", "github.com", "acme/lever"},
		{"http://gitlab.corp.example.com:80/team/repo.git", "gitlab", "gitlab.corp.example.com", "team/repo"},
		{"http://gitlab.corp.example.com:8080/team/repo.git", "gitlab", "gitlab.corp.example.com:8080", "team/repo"},
		{"https://git.example.com/org/repo.git", "", "git.example.com", "org/repo"},
		{"C:/org/repo", "", "", ""},
		{"not-a-url", "", "", ""},
	}
	for _, tc := range cases {
		got := ParseRemoteURL(tc.raw)
		if got.Provider != tc.wantProvider || got.Host != tc.wantHost || got.Repo != tc.wantRepo {
			t.Errorf("ParseRemoteURL(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, got.Provider, got.Host, got.Repo, tc.wantProvider, tc.wantHost, tc.wantRepo)
		}
	}
}

func TestParseChangeRequestURL(t *testing.T) {
	cases := []struct {
		raw          string
		wantOK       bool
		wantProvider string
		wantHost     string
		wantRepo     string
		wantNumber   int
	}{
		{"https://github.com/acme/lever/pull/418", true, "github", "github.com", "acme/lever", 418},
		{"https://github.com:443/acme/lever/pull/418", true, "github", "github.com", "acme/lever", 418},
		{"https://github.corp.example.com:8443/acme/lever/pull/418", true, "github", "github.corp.example.com:8443", "acme/lever", 418},
		{"https://github.com/acme/lever/pull/418/files", true, "github", "github.com", "acme/lever", 418},
		{"https://gitlab.com/group/sub/lever/-/merge_requests/92", true, "gitlab", "gitlab.com", "group/sub/lever", 92},
		{"https://gitlab.example.com:8443/platform/core/lever/-/merge_requests/418/diffs", true, "gitlab", "gitlab.example.com:8443", "platform/core/lever", 418},
		{"https://gitlab.example.com/platform/core/lever/-/merge_requests/418/diffs", true, "gitlab", "gitlab.example.com", "platform/core/lever", 418},
		{"https://gitlab.example.com/team/repo/merge_requests/12", true, "gitlab", "gitlab.example.com", "team/repo", 12},
		{"https://code.example.org/ee/sub/lever/merge_requests/108", true, "gitlab", "code.example.org", "ee/sub/lever", 108},
		{"https://code.example.org/ee/sub/lever/pull/77", true, "github", "code.example.org", "ee/sub/lever", 77},
		{"https://github.com/acme/lever/issues/10", false, "", "", "", 0},
	}
	for _, tc := range cases {
		prov, host, repo, num, ok := ParseChangeRequestURL(tc.raw)
		if ok != tc.wantOK || prov != tc.wantProvider || host != tc.wantHost || repo != tc.wantRepo || num != tc.wantNumber {
			t.Errorf("ParseChangeRequestURL(%q) = (%v, %q, %q, %q, %d), want (%v, %q, %q, %q, %d)",
				tc.raw, ok, prov, host, repo, num, tc.wantOK, tc.wantProvider, tc.wantHost, tc.wantRepo, tc.wantNumber)
		}
	}
}
