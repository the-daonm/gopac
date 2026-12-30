package manager

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// stubHTTP answers requests with respond and starts from empty caches.
func stubHTTP(t *testing.T, respond func(*http.Request) (int, string)) {
	t.Helper()
	reset := func() {
		InvalidateCaches()
		pkgbuildCacheMu.Lock()
		clear(pkgbuildCache)
		pkgbuildCacheMu.Unlock()
	}
	orig := httpClient
	httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		code, body := respond(r)
		return &http.Response{
			StatusCode: code,
			Status:     http.StatusText(code),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})}
	reset()
	t.Cleanup(func() {
		httpClient = orig
		reset()
	})
}

func TestGetPackageDetailsKeepsOrphanFlag(t *testing.T) {
	stubHTTP(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"results":[{"Name":"foo","Version":"1-1"}]}`
	})
	for _, source := range []string{"network", "cache"} {
		p := Package{Name: "foo", IsAUR: true, IsInstalled: true, IsOrphan: true}
		if err := GetPackageDetails(&p); err != nil {
			t.Fatal(err)
		}
		if !p.IsOrphan {
			t.Errorf("orphan flag lost when details come from the %s", source)
		}
	}
	// The flag must come from the caller, not from the cached entry.
	p := Package{Name: "foo", IsAUR: true, IsInstalled: true}
	if err := GetPackageDetails(&p); err != nil {
		t.Fatal(err)
	}
	if p.IsOrphan {
		t.Error("stale orphan flag restored from the cache")
	}
}

func TestGetPackageDetailsReadsAURVotes(t *testing.T) {
	stubHTTP(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"results":[{"Name":"foo","Version":"1-1","NumVotes":42}]}`
	})
	// Installed packages start without any AUR data.
	p := Package{Name: "foo", IsAUR: true, IsInstalled: true}
	if err := GetPackageDetails(&p); err != nil {
		t.Fatal(err)
	}
	if p.Votes != 42 {
		t.Errorf("expected 42 votes, got %d", p.Votes)
	}
}

func TestGetPKGBUILDUsesPackageBase(t *testing.T) {
	const info = `{"results":[{"Name":"foo-headers","PackageBase":"foo","Version":"1-1"}]}`
	tests := []struct {
		name string
		pkg  Package
		rpc  string
		want string // empty when an error is expected
	}{
		{"base known from search", Package{Name: "foo-headers", PackageBase: "foo", IsAUR: true}, "", "pkgbuild of foo"},
		{"base looked up when missing", Package{Name: "foo-headers", IsAUR: true, IsInstalled: true}, info, "pkgbuild of foo"},
		{"no guessing when lookup fails", Package{Name: "foo-headers", IsAUR: true, IsInstalled: true}, `{"results":[]}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubHTTP(t, func(r *http.Request) (int, string) {
				if strings.HasPrefix(r.URL.Path, "/rpc") {
					return http.StatusOK, tt.rpc
				}
				return http.StatusOK, "pkgbuild of " + r.URL.Query().Get("h")
			})
			got, err := GetPKGBUILD(tt.pkg)
			if (err != nil) != (tt.want == "") {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSearchAURReadsPackageBase(t *testing.T) {
	stubHTTP(t, func(*http.Request) (int, string) {
		return http.StatusOK, `{"results":[{"Name":"foo-headers","PackageBase":"foo"}]}`
	})
	pkgs, err := searchAURContext(t.Context(), "foo")
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || pkgs[0].PackageBase != "foo" {
		t.Errorf("package base not read from search results: %+v", pkgs)
	}
}
