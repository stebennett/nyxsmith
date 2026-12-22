package evidence

import (
	"regexp"
	"strings"
)

const redacted = "[redacted]"

var patterns = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)\bbearer\s+[^\s"',]+`), "Bearer " + redacted},
	{regexp.MustCompile(`\beyJ[\w-]+(\.[\w-]+)*`), redacted},
	{regexp.MustCompile(`\bsk-[\w-]{16,}`), redacted},
	{regexp.MustCompile(`\b(gh[opsur]_|github_pat_)\w{16,}`), redacted},
	{regexp.MustCompile(`\bnyx-inert-[0-9a-f]{16,}`), redacted},
	{regexp.MustCompile(`([?&](code|state|token|access_token|id_token|refresh_token)=)[^&\s"']+`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)("?\b(api_?key|access_?token|id_?token|refresh_?token|client_?secret|password|secret)"?\s*[:=]\s*"?)[^\s",}]+`), "${1}" + redacted},
	{regexp.MustCompile(`[\w.%+-]+@[\w-]+(\.[\w-]+)+`), "[email]"},
	{regexp.MustCompile(`\b[A-Z0-9]{4}-[A-Z0-9]{4,5}\b`), "[code]"},
	{regexp.MustCompile(`/(Users|home)/[^/\s"']+`), "~"},
}

// Redactor removes secrets and personal identifiers from text. Text must be
// complete: a secret split across two calls is not recognised.
type Redactor struct {
	exact []string
}

// NewRedactor returns a Redactor that also removes the given exact values.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{}
	for _, s := range secrets {
		if s != "" {
			r.exact = append(r.exact, s)
		}
	}
	return r
}

// String returns s with secrets replaced.
func (r *Redactor) String(s string) string {
	for _, secret := range r.exact {
		s = strings.ReplaceAll(s, secret, redacted)
	}
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	return s
}
