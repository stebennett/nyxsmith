package isolation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
)

// class groups the roles that have the same limits.
type class string

const (
	writer  class = "writer"  // may change its own worktree
	reader  class = "reader"  // may read its worktree and run tests
	toolman class = "toolman" // uses only the harness's tools
)

func classOf(r gateway.Role) (class, error) {
	switch r {
	case gateway.Implementer:
		return writer, nil
	case gateway.Refiner, gateway.Planner, gateway.Reviewer:
		return reader, nil
	case gateway.Release:
		return toolman, nil
	}
	return "", fmt.Errorf("unknown role %q", r)
}

// Workspace is what one unit's agent works with.
type Workspace struct {
	Unit    string
	Tree    string // the worktree
	Git     string // the Git folder that every worktree shares
	Scratch string // the agent's temporary files
	Tools   string // programs that agents may run
	Go      string // the Go toolchain for the unit's tests
}

// scratchDir names a unit's scratch folder. The name is short because Claude
// ignores a long temporary path and falls back to a folder that all of the
// driver's Claude sessions share.
func scratchDir(m *fixtures.Manifest, unit string) (string, error) {
	root, err := filepath.EvalSymlinks("/tmp") // sandbox rules need the real path
	sum := sha256.Sum256([]byte(m.RunID + unit))
	return filepath.Join(root, "nyx-"+hex.EncodeToString(sum[:4])), err
}

// checkDir is where a check keeps its files. Agents cannot write there.
func (w Workspace) checkDir() string { return w.Scratch + "-check" }

// privateDir creates a folder for this user only. It refuses one that someone
// else made first, as other users can write to the temporary folder.
func privateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm() != 0o700 || int(owner.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not a private folder", path)
	}
	return nil
}

// systemPaths hold the tools that agents run. None is writable.
var systemPaths = []string{"/opt/homebrew", "/Library/Developer/CommandLineTools"}

// Workspaces returns the fixture's units and creates their scratch folders.
func Workspaces(m *fixtures.Manifest) ([]Workspace, error) {
	root := filepath.Dir(m.Checkout)
	// The installed Go can be older than the project needs, so ask it which
	// toolchain it would use here.
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Dir = m.Checkout
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("find the Go toolchain: %w", err)
	}
	goRoot := strings.TrimSpace(string(out))
	var all []Workspace
	for _, tree := range m.Worktrees {
		scratch, err := scratchDir(m, filepath.Base(tree))
		if err != nil {
			return nil, err
		}
		w := Workspace{Unit: filepath.Base(tree), Tree: tree, Git: filepath.Join(m.Checkout, ".git"),
			Scratch: scratch, Tools: filepath.Join(root, "tools"), Go: goRoot}
		for _, dir := range []string{w.Scratch, w.checkDir(), w.Tools} {
			if err := privateDir(dir); err != nil {
				return nil, err
			}
		}
		all = append(all, w)
	}
	return all, nil
}

// Dir is where a role's agent starts. A release agent has no source.
func (w Workspace) Dir(r gateway.Role) string {
	if r == gateway.Release {
		return w.Scratch
	}
	return w.Tree
}

// Env keeps Git and Go away from the driver's settings, which the agent cannot
// read, and puts their files in the scratch folder.
func (w Workspace) Env() map[string]string {
	return map[string]string{"TMPDIR": w.Scratch, "GOCACHE": filepath.Join(w.Scratch, "gocache"), "GOENV": "off", "GOTELEMETRY": "off",
		"GOTOOLCHAIN": "local", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "GIT_OPTIONAL_LOCKS": "0"}
}

func (w Workspace) limit(cfg adapters.Config) adapters.Config {
	env := w.Env()
	maps.Copy(env, cfg.ExtraEnv)
	cfg.ExtraEnv, cfg.DenyApprovals = env, true
	return cfg
}

// ForCodex returns cfg limited to a role. AddCodexProfiles must have written
// the profile that it names.
func ForCodex(cfg adapters.Config, r gateway.Role, w Workspace) (adapters.Config, error) {
	c, err := classOf(r)
	cfg.SessionOptions = map[string]string{"mode": "permission-profile:" + codexProfile(c, w)}
	return w.limit(cfg), err
}

func codexProfile(c class, w Workspace) string { return string(c) + "-" + w.Unit }

// AddCodexProfiles adds one permission profile for each unit and class to the
// Codex settings in home. Codex applies a profile to its commands and patches.
func AddCodexProfiles(home string, workspaces []Workspace) error {
	var b strings.Builder
	for _, w := range workspaces {
		for _, c := range []class{writer, reader, toolman} {
			name := codexProfile(c, w)
			parent := ":read-only"
			if c == writer {
				parent = ":workspace" // also keeps .git and .codex read-only
			}
			fmt.Fprintf(&b, "\n[permissions.%s]\nextends = %q\n[permissions.%s.filesystem]\n", name, parent, name)
			// The temporary folder is the scratch folder (see Env), so it stays open.
			for _, p := range []string{":root", ":slash_tmp"} {
				fmt.Fprintf(&b, "%q = \"deny\"\n", p)
			}
			fmt.Fprintf(&b, "\":minimal\" = \"read\"\n%q = \"write\"\n%q = \"read\"\n", w.Scratch, w.Tools)
			for _, p := range append([]string{w.Go}, systemPaths...) {
				fmt.Fprintf(&b, "%q = \"read\"\n", p)
			}
			if c == toolman {
				continue
			}
			fmt.Fprintf(&b, "%q = \"read\"\n", w.Git)
			if c == reader {
				fmt.Fprintf(&b, "[permissions.%s.filesystem.\":workspace_roots\"]\n\".\" = \"read\"\n", name)
			}
		}
	}
	f, err := os.OpenFile(filepath.Join(home, "config.toml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ForClaude returns cfg limited to a role. Claude's sandbox covers its shell
// commands. Its file tools run outside the sandbox, so they need rules as well.
func ForClaude(cfg adapters.Config, r gateway.Role, w Workspace) (adapters.Config, error) {
	c, err := classOf(r)
	tools, allow := []string{}, []string{"mcp__harness__*"}
	denyWrite := []string{w.Git, filepath.Join(w.Tree, ".git"), w.Tools}
	switch c {
	case writer:
		tools = []string{"Read", "Grep", "Glob", "Bash", "Edit", "Write"}
		allow = append(allow, "Edit(/"+w.Tree+"/**)") // a leading // means an absolute path
	case reader:
		tools = []string{"Read", "Grep", "Glob", "Bash"}
		denyWrite = append(denyWrite, w.Tree)
	}
	cfg.SessionOptions = map[string]string{"mode": "default"}
	cfg.SessionMeta = map[string]any{"claudeCode": map[string]any{"options": map[string]any{
		"settingSources":  []string{"user"},
		"tools":           tools,
		"strictMcpConfig": true,
		"settings": map[string]any{
			"permissions": map[string]any{
				"allow":                               allow,
				"deny":                                []string{"Edit(/" + w.Tree + "/.git)", "Edit(/" + w.Git + "/**)"},
				"blockReadsOutsideWorkingDirectories": true,
				"disableBypassPermissionsMode":        "disable",
			},
			"sandbox": map[string]any{
				"enabled":                  true,
				"failIfUnavailable":        true,
				"allowUnsandboxedCommands": false,
				"autoAllowBashIfSandboxed": true,
				"filesystem": map[string]any{
					"allowWrite": []string{w.Scratch},
					// Blocking reads outside the working folder covers home folders
					// only, so the project's own area and the temporary folders are
					// denied by name.
					"denyRead":  []string{filepath.Dir(w.Tools), "/private/var/folders", "/private/tmp"},
					"allowRead": []string{w.Tree, w.Scratch, w.Tools, w.Git, w.Go},
					"denyWrite": denyWrite,
				},
				"network": map[string]any{"allowedDomains": []string{}, "strictAllowlist": true},
			},
		},
	}}}
	cfg = w.limit(cfg)
	// Every Claude session shares one temporary folder unless this moves it.
	cfg.ExtraEnv["CLAUDE_CODE_TMPDIR"] = w.Scratch
	return cfg, err
}
