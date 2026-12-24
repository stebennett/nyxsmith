package fakegithub

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

func postForm(t *testing.T, address string, v url.Values) string {
	t.Helper()
	res, err := http.PostForm(address, v)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDeviceSignInGivesANewTokenOnlyOnceApproved(t *testing.T) {
	t.Parallel()
	e := setup(t)
	s, base := e.gh, e.url
	poll := func() string {
		return postForm(t, base+"/login/oauth/access_token", url.Values{"device_code": {"device"}})
	}
	if got := postForm(t, base+"/login/device/code", nil); !strings.Contains(got, `"user_code"`) {
		t.Fatalf("device code = %s", got)
	}
	if got := poll(); !strings.Contains(got, "authorization_pending") {
		t.Errorf("before a decision: %s", got)
	}
	s.Decide(Denied)
	if got := poll(); !strings.Contains(got, "access_denied") {
		t.Errorf("denied: %s", got)
	}
	s.Decide(Approved)
	if got := poll(); !strings.Contains(got, `"access_token":"gho_`) {
		t.Errorf("approved: %s", got)
	}
	req, _ := http.NewRequest("GET", base+repo, nil)
	req.Header.Set("Authorization", "Bearer test-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("the old token still works: %d", res.StatusCode)
	}
}

func TestGitOverHTTPNeedsTheToken(t *testing.T) {
	t.Parallel()
	e := setup(t)
	push := func(user string) error {
		_, err := gitcmd.Run(t.Context(), e.work, "push", "-q", strings.Replace(e.url, "://", "://"+user, 1)+"/org/sandbox.git", "HEAD:refs/heads/topic")
		return err
	}
	if push("") == nil || push("x:wrong@") == nil {
		t.Error("pushed without the token")
	}
	if err := push("x:test-token@"); err != nil {
		t.Fatal(err)
	}
	e.gh.Revoke()
	if push("x:test-token@") == nil {
		t.Error("pushed with a revoked token")
	}
}
