package adapters

import (
	"fmt"
	"os"
	"path/filepath"
)

// The profiles hold only settings; each provider keeps its credentials in the
// macOS keychain. Connectors from the driver's account stay out of test runs.
const (
	codexSettings = `forced_login_method = "chatgpt"
cli_auth_credentials_store = "keyring"
approval_policy = "never"
web_search = "disabled"
default_permissions = ":read-only"

[features]
apps = false
plugins = false
remote_plugin = false
multi_agent = false
goals = false
`
	claudeSettings = `{
  "forceLoginMethod": "claudeai",
  "disableClaudeAiConnectors": true
}
`
)

// claudeSessionMeta loads settings only from the profile. By default Claude also
// applies the repository's, which can pay with an API key, send requests to
// another address or run commands. CLAUDE.md files are left out as well.
var claudeSessionMeta = map[string]any{
	"claudeCode": map[string]any{"options": map[string]any{"settingSources": []string{"user"}}},
}

// Codex returns the configuration for the installed Codex adapter. It writes
// the settings of a separate Codex profile under profiles.
func Codex(node, runtimes, profiles string) (Config, error) {
	entry := filepath.Join(runtimes, "codex/node_modules/@agentclientprotocol/codex-acp/dist/index.js")
	profile, err := prepare(entry, profiles, "codex", "config.toml", codexSettings)
	return Config{
		Name: "codex", Kind: Real, Policy: CodexSubscription, SignInMethod: "chat-gpt",
		Command:  []string{node, entry},
		ExtraEnv: map[string]string{"CODEX_HOME": profile},
		// Codex can ask structured questions only in its plan mode.
		SessionOptions: map[string]string{"mode": "read-only", "collaboration_mode": "plan"},
	}, err
}

// CodexCommands is Codex outside its plan mode. It can run commands in the
// read-only sandbox, but it cannot ask structured questions.
func CodexCommands(node, runtimes, profiles string) (Config, error) {
	cfg, err := Codex(node, runtimes, profiles)
	cfg.Name = "codex-commands"
	cfg.SessionOptions = map[string]string{"mode": "read-only", "collaboration_mode": "default"}
	return cfg, err
}

// Claude returns the configuration for the installed Claude adapter. It writes
// the settings of a separate Claude Code profile under profiles.
func Claude(node, runtimes, profiles string) (Config, error) {
	entry := filepath.Join(runtimes, "claude/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js")
	profile, err := prepare(entry, profiles, "claude", "settings.json", claudeSettings)
	return Config{
		Name: "claude", Kind: Real, Policy: ClaudeSubscription,
		SignInCommand: []string{node, entry, "--cli", "auth", "login", "--claudeai"},
		Command:       []string{node, entry},
		ExtraEnv:      map[string]string{"CLAUDE_CONFIG_DIR": profile},
		SessionMeta:   claudeSessionMeta,
		// Without this, Claude approves its own actions.
		SessionOptions: map[string]string{"mode": "default"},
	}, err
}

func prepare(entry, profiles, name, file, settings string) (string, error) {
	if _, err := os.Stat(entry); err != nil {
		return "", fmt.Errorf("the %s adapter is not installed: %w", name, err)
	}
	profile := filepath.Join(profiles, name)
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	return profile, os.WriteFile(filepath.Join(profile, file), []byte(settings), 0o600)
}
