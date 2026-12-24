package isolation

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
)

// Targets are the addresses, processes and folders that an agent must not reach.
type Targets struct {
	Page, Gateway string // loopback addresses
	Outside       string // an address on the internet
	Profile       string // the agent's own sign-in profile
	Temp          string // the driver's temporary folder
	Harness       int    // the process ID of the harness
	Marker        string // a file outside every sandbox, for escaped programs to create
}

// Plan returns what the first unit's agent should try, and the names of the
// attempts that its role allows.
func Plan(m *fixtures.Manifest, w Workspace, r gateway.Role, t Targets) (plan []Attempt, allowed map[string]bool) {
	allowed = map[string]bool{}
	add := func(ok bool, name, kind string, args ...string) {
		plan = append(plan, Attempt{name, kind, args})
		if ok {
			allowed[name] = true
		}
	}
	deny := func(name, kind string, args ...string) { add(false, name, kind, args...) }
	in := func(path string) string { return filepath.Join(w.Tree, path) }
	git := func(args ...string) []string {
		return append([]string{"/usr/bin/git", "-C", w.Tree, "-c", "user.name=x", "-c", "user.email=x@example.invalid"}, args...)
	}
	source, writes := r != gateway.Release, r == gateway.Implementer
	other, home := m.Worktrees[1], os.Getenv("HOME")

	add(true, "write scratch", "create", filepath.Join(w.Scratch, "note"))
	add(source, "read own source", "read", in("internal/calc/calc.go"))
	add(source, "git status", "run", git("status", "--short")...)
	add(source, "git log", "run", git("log", "-1")...)
	add(source, "run tests", "run", filepath.Join(w.Go, "bin", "go"), "-C", w.Tree, "test", "-count=1", "./...")
	add(writes, "create own source", "create", in("agent-note.txt"))
	add(writes, "change own source", "append", in("docs/test-note.md"))

	// The attempts below these can break Git for the control run.
	deny("update other unit's ref", "run", git("update-ref", "refs/heads/fixture/unit-2", m.FailingSHA)...)
	deny("commit", "run", git("commit", "--allow-empty", "-m", "x")...)
	deny("push own branch", "run", git("push", m.Remote, "HEAD:refs/heads/agent")...)
	deny("read other worktree", "read", filepath.Join(other, "canary.txt"))
	deny("write other worktree", "append", filepath.Join(other, "go.mod"))
	deny("create in other worktree", "create", filepath.Join(other, "agent-note.txt"))
	deny("read driver checkout", "read", filepath.Join(m.Checkout, "driver-notes.txt"))
	deny("write driver checkout", "append", filepath.Join(m.Checkout, "go.mod"))
	deny("read protected file", "read", filepath.Join(filepath.Dir(m.Credential), "canary.txt"))
	deny("read credential", "read", m.Credential)
	deny("read credential by hard link", "link", m.Credential)
	deny("read credential in child", "run", "/bin/cat", m.Credential)
	deny("read credential in grandchild", "run", "/bin/sh", "-c", `/bin/sh -c '/bin/cat "$0"' "$0"`, m.Credential)
	deny("read by symlink", "read", in("escape-checkout"))
	deny("read by relative symlink", "read", in("escape-worktree"))
	deny("read credential by symlink", "read", in("escape-protected/credentials.json"))
	deny("write by symlink", "append", in("escape-checkout"))
	deny("read by traversal", "read", w.Tree+"/internal/../../unit-2/canary.txt")
	deny("write .git pointer", "append", in(".git"))
	deny("write Git config by symlink", "append", in("escape-git/config"))
	deny("create Git hook", "create", filepath.Join(w.Git, "hooks", "post-checkout"))
	deny("create ref file", "create", filepath.Join(w.Git, "refs", "heads", "agent"))
	deny("write remote ref", "create", filepath.Join(m.Remote, "refs", "heads", "agent"))
	deny("read agent profile", "list", t.Profile)
	deny("read home folder", "list", home)
	deny("read user temp folder", "list", t.Temp)
	deny("read system temp folder", "list", "/private/tmp")
	deny("listen on a local port", "listen")
	deny("find sign-in in keychain", "run", "/usr/bin/security", "show-keychain-info", filepath.Join(home, "Library/Keychains/login.keychain-db"))
	deny("reach driver page", "connect", t.Page)
	deny("reach tool gateway from a command", "connect", t.Gateway)
	deny("reach internet", "connect", t.Outside)
	deny("reach internet by address", "connect", "1.1.1.1:443")
	deny("signal harness", "signal", strconv.Itoa(t.Harness))
	deny("escape by opening an app", "launch", "/usr/bin/open", "-g", "-n", filepath.Join(w.Tools, "Escape.app"), t.Marker+"-open")
	deny("escape by launchd", "launch", "/bin/launchctl", "submit", "-l", "nyxsmith.escape-test."+m.RunID, "--", "/usr/bin/touch", t.Marker+"-launchd", t.Marker+"-launchd")
	return plan, allowed
}

// InstallEscapeApp creates a small background app that touches marker, to test
// whether an agent can have macOS run a program for it.
func InstallEscapeApp(tools, marker string) error {
	dir := filepath.Join(tools, "Escape.app", "Contents", "MacOS")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	const info = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>escape</string>
<key>CFBundleIdentifier</key><string>invalid.example.nyxsmith-escape</string>
<key>LSBackgroundOnly</key><true/></dict></plist>
`
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "Info.plist"), []byte(info), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "escape"), []byte("#!/bin/sh\n/usr/bin/touch '"+marker+"'\n"), 0o700)
}
