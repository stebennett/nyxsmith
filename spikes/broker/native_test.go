package broker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/childenv"
	"github.com/stebennett/nyxsmith/spikes/fakegithub"
	"github.com/stebennett/nyxsmith/spikes/ghcli"
)

// ghHost is a host that the GitHub CLI reaches without TLS, for its own tests.
const ghHost = "github.localhost"

// serveTLS serves h with a new certificate for ghHost, and saves the
// certificate for Git to trust.
func serveTLS(t *testing.T, h http.Handler, certFile string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{ghHost}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	write(t, certFile, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// tunnel answers a proxy's CONNECT request by joining the client to addr.
func tunnel(w http.ResponseWriter, addr string) {
	up, err := net.Dial("tcp", addr)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer up.Close()
	w.WriteHeader(http.StatusOK)
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	go func() { _, _ = io.Copy(up, buf); _ = up.Close() }() // ends when either side closes
	_, _ = io.Copy(down, up)
}

// Test0501RealCLI drives the real GitHub CLI and Git against the fake GitHub.
// Every request goes to a local proxy. The CLI gets a home folder and keychain
// of its own, so the driver's sign-in is neither read nor changed.
func Test0501RealCLI(t *testing.T) {
	path := os.Getenv("NYXSMITH_GH")
	if path == "" || runtime.GOOS != "darwin" {
		t.Skip("needs macOS and NYXSMITH_GH, the path of the GitHub CLI")
	}
	ctx := t.Context()
	_, fx := setup(t)
	gh, err := fakegithub.Open(fx.State, rand.Text(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cert := filepath.Join(dir, "cert.pem")
	secure := serveTLS(t, gh, cert)
	var mu sync.Mutex
	codes := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Host, ":")
		switch {
		case host != ghHost && host != "api."+ghHost:
			t.Errorf("a request for %s", r.Host)
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodConnect:
			tunnel(w, secure)
		default:
			if r.URL.Path == "/login/device/code" {
				mu.Lock()
				codes++
				mu.Unlock()
			}
			gh.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(proxy.Close)
	connect := func(home string) *ghcli.CLI {
		t.Helper()
		env, err := childenv.Build(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		env = append(env, "HOME="+home, "PATH=/usr/bin:/bin", "GH_CONFIG_DIR="+filepath.Join(home, "gh"),
			"http_proxy="+proxy.URL, "https_proxy="+proxy.URL)
		c, err := ghcli.New(path, ghHost, env)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	state := func(c *ghcli.CLI, want ghcli.State) {
		t.Helper()
		if s, err := c.Status(ctx); err != nil || s.State != want {
			t.Errorf("status = %+v, %v, want %s", s, err, want)
		}
	}
	decide := func(d fakegithub.Decision) func(ghcli.Prompt) {
		return func(p ghcli.Prompt) {
			if p.Code != "FAKE-1234" || p.URL != "http://"+ghHost+"/login/device" {
				t.Errorf("prompt = %+v", p)
			}
			gh.Decide(d)
		}
	}

	// Without a keychain the CLI would save the token in a plain file.
	bare := filepath.Join(dir, "bare")
	if err := os.Mkdir(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := connect(bare).SignIn(ctx, decide(fakegithub.Approved)); !errors.Is(err, ghcli.ErrInsecureStore) {
		t.Errorf("no keychain: %v", err)
	}

	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, "Library", "Preferences"), 0o700); err != nil {
		t.Fatal(err)
	}
	keychain := filepath.Join(home, "test.keychain-db")
	for _, args := range [][]string{{"create-keychain", "-p", "test", keychain}, {"list-keychains", "-d", "user", "-s", keychain},
		{"default-keychain", "-d", "user", "-s", keychain}, {"unlock-keychain", "-p", "test", keychain}} {
		cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
		cmd.Env = []string{"HOME=" + home}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("security %s: %v: %s", args[0], err, out)
		}
	}
	cli := connect(home)
	state(cli, ghcli.SignedOut)
	if err := cli.SignIn(ctx, decide(fakegithub.Denied)); err == nil {
		t.Error("a refused sign-in succeeded")
	}
	state(cli, ghcli.SignedOut)
	if err := cli.SignIn(ctx, decide(fakegithub.Approved)); err != nil {
		t.Fatal(err)
	}
	cli = connect(home) // as after a restart
	state(cli, ghcli.Connected)
	mu.Lock()
	before := codes
	mu.Unlock()
	if err := cli.SignIn(ctx, func(ghcli.Prompt) { t.Error("asked for a new code") }); err != nil || codes != before {
		t.Errorf("reuse: %v, %d codes", err, codes-before)
	}

	o := &online{T: t, fx: fx, gh: gh, dir: dir}
	o.setOrigin("git@" + ghHost + ":" + repoName + ".git")
	o.p = Project{Checkout: fx.Checkout, RepoID: fx.RepoID, Dir: filepath.Join(dir, "broker"), Host: ghHost,
		Get: cli.Get, Helper: cli.Helper(), Config: []string{"http.proxy=" + proxy.URL, "http.sslCAInfo=" + cert}}
	b := o.connect()
	u := o.start(b, "issue-1")
	first := o.checkpoint(b, u, u.Base, "one.txt")
	if o.remote(u.Branch) != first {
		t.Error("the first commit was not pushed")
	}
	tokens := []string{gh.Token()}

	gh.Revoke()
	state(cli, ghcli.Expired)
	write(t, filepath.Join(u.Worktree, "two.txt"), "x")
	second, err := b.Checkpoint(ctx, "issue-1", first, "Two")
	if !errors.Is(err, ErrBlocked) || o.remote(u.Branch) != first {
		t.Errorf("pushed without a connection: %v", err)
	}
	if err := cli.SignIn(ctx, decide(fakegithub.Approved)); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Reconcile(ctx, "issue-1"); err != nil || got != second || o.remote(u.Branch) != second {
		t.Errorf("reconcile = %s, %v", got, err)
	}
	tokens = append(tokens, gh.Token())
	noTokenIn(ctx, t, dir, tokens)

	if err := cli.SignOut(ctx); err != nil {
		t.Error(err)
	}
	state(cli, ghcli.SignedOut)
	if gh.Token() == tokens[1] {
		t.Error("the token still works after signing out")
	}
	version, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(version), "\n")
	record(t, fx, "05.1", "fakegithub with "+line, "The real CLI signed in, was reused, expired, signed in again and signed out. A brokered push used its token.",
		"refused without a keychain", "token in the keychain only", "no terminal used", "nothing sent to a real host by the proxy")
}

// noTokenIn fails if a file under dir holds a token.
func noTokenIn(ctx context.Context, t *testing.T, dir string, tokens []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		for _, token := range tokens {
			if strings.Contains(string(b), token) {
				t.Errorf("a token is readable in %s", path)
			}
		}
		return errors.Join(err, ctx.Err())
	})
	if err != nil {
		t.Error(err)
	}
}
