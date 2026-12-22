// Package childenv builds the environment for agent processes. It copies only
// named variables, so a credential in the driver's shell never reaches an agent.
package childenv

import (
	"fmt"
	"slices"
	"strings"
)

// inherited lists the variables copied from the parent when they are set.
var inherited = []string{
	"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "TMPDIR", "TZ", "USER",
}

// settable lists the variables a caller may add or replace. They select a
// provider's profile folder, or keep Git and Go away from the driver's settings
// and caches. None can carry a credential.
var settable = []string{
	"CLAUDE_CODE_TMPDIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME",
	"GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "GIT_OPTIONAL_LOCKS", "GOCACHE", "GOENV", "GOTELEMETRY", "GOTOOLCHAIN", "TMPDIR",
}

// Build returns the sorted environment for a child process: the allowlisted
// variables of parent, plus extra. It fails if extra has any other name.
func Build(parent []string, extra map[string]string) ([]string, error) {
	var env []string
	for _, entry := range parent {
		name, _, ok := strings.Cut(entry, "=")
		if _, replaced := extra[name]; ok && !replaced && slices.Contains(inherited, name) {
			env = append(env, entry)
		}
	}
	for name, value := range extra {
		if !slices.Contains(settable, name) {
			return nil, fmt.Errorf("variable %q may not be passed to an agent", name)
		}
		env = append(env, name+"="+value)
	}
	slices.Sort(env)
	return env, nil
}
