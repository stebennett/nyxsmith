package adapters

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Policy names the provider whose subscription rules apply to an agent.
type Policy string

// The policies.
const (
	CodexSubscription  Policy = "codex"
	ClaudeSubscription Policy = "claude"
)

const (
	// maxUsedPercent is the driver's allowance for every plan window. It also
	// keeps a turn far from the limit, where a provider could start to charge.
	maxUsedPercent = 50
	billingTimeout = 20 * time.Second
	statusPatience = 8 * time.Second
	statusRetry    = 250 * time.Millisecond

	billingAttempts = 3
	billingRetry    = time.Second
)

// ErrBilling means that subscription use without extra charges is not proven.
var ErrBilling = errors.New("subscription not confirmed")

// errUnreported marks a failed check that a later report may settle.
var errUnreported = fmt.Errorf("%w: a report is missing", ErrBilling)

type account struct {
	Label  string
	Active bool
	Meta   struct {
		ClaudeCode struct{ Kind, Plan string }
	} `json:"_meta"`
}

type authReport struct {
	State    string
	Accounts []account
}

type quotaReport struct {
	Pools []struct {
		PoolID string
		Label  string
		State  string
		Meters []struct {
			MeterID     string
			Label       string
			UsedPercent *float64
			Status      string
			ResetsAt    string
		}
	}
}

// extraPools names, for each policy, the pool that is charged beyond the plan
// and the only state that rules a charge out.
var extraPools = map[Policy]struct{ pool, name, off string }{
	CodexSubscription:  {"credits", "credits", "exhausted"},
	ClaudeSubscription: {"extra_usage", "extra usage", "unavailable"},
}

// check returns a summary for the record if the reports prove that the policy's
// subscription pays and nothing else can. Anything missing or new fails.
func (p Policy) check(auth authReport, quota quotaReport) (string, error) {
	fail := func(format string, args ...any) (string, error) {
		return "", fmt.Errorf("%w: "+format, append([]any{ErrBilling}, args...)...)
	}
	extra, ok := extraPools[p]
	if !ok {
		return fail("no policy named %q", p)
	}
	if auth.State == "unauthenticated" {
		return "", ErrAuthRequired
	}
	if auth.State != "authenticated" || len(auth.Accounts) != 1 || !auth.Accounts[0].Active {
		return fail("the agent does not report one active account")
	}
	a := auth.Accounts[0]
	subscription := a.Label == "ChatGPT" || strings.HasPrefix(a.Label, "ChatGPT ")
	if p == ClaudeSubscription {
		subscription = a.Meta.ClaudeCode.Kind == "account" && a.Meta.ClaudeCode.Plan != ""
	}
	if !subscription {
		return fail("the agent would use %q", a.Label)
	}
	summary, off := []string{a.Label}, false
	for _, pool := range quota.Pools {
		if pool.PoolID == extra.pool {
			if pool.State != extra.off {
				return fail("%s could be charged (state %q)", extra.name, pool.State)
			}
			off = true
			continue
		}
		for _, m := range pool.Meters {
			name := strings.TrimSpace(pool.Label + " " + m.Label)
			if name == "" {
				name = pool.PoolID + " " + m.MeterID
			}
			if m.UsedPercent == nil {
				return fail("the usage of %s is unknown", name)
			}
			if *m.UsedPercent > maxUsedPercent {
				return fail("%s is %v%% used, over the allowance of %d%%", name, *m.UsedPercent, maxUsedPercent)
			}
			summary = append(summary, fmt.Sprintf("%s %v%% used", name, *m.UsedPercent))
		}
	}
	if !off {
		return "", fmt.Errorf("%w: the agent does not say whether %s could be charged", errUnreported, extra.name)
	}
	if len(summary) == 1 {
		return "", fmt.Errorf("%w: the agent does not report plan usage", errUnreported)
	}
	return strings.Join(append(summary, extra.name+" off"), "; "), nil
}

// authReport asks for the account until the agent knows it, for a limited time.
// The Codex adapter answers "unknown" while it is still reading the account.
func (c *Client) authReport(ctx context.Context) (authReport, error) {
	deadline := time.Now().Add(statusPatience)
	for {
		var r authReport
		if err := c.conn.call(ctx, "auth/status", object{}, &r); err != nil {
			return authReport{}, err
		}
		if r.State != "unknown" || time.Now().After(deadline) {
			return r, nil
		}
		select {
		case <-time.After(statusRetry):
		case <-ctx.Done():
			return authReport{}, ctx.Err()
		}
	}
}

// CheckBilling asks the agent which account pays and how much is used. It needs
// an open session, because Claude reports usage only through one. It asks again
// if a report is missing: an agent may need a moment, or may only now notice
// that it was signed out.
func (c *Client) CheckBilling(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, billingTimeout)
	defer cancel()
	for attempt := 1; ; attempt++ {
		summary, err := c.checkBillingOnce(ctx)
		if !errors.Is(err, errUnreported) || attempt == billingAttempts {
			return summary, err
		}
		select {
		case <-time.After(billingRetry):
		case <-ctx.Done():
			return "", err
		}
	}
}

func (c *Client) checkBillingOnce(ctx context.Context) (string, error) {
	auth, err := c.authReport(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: account report: %w", ErrBilling, err)
	}
	var quota quotaReport
	if auth.State == "authenticated" {
		if err := c.conn.call(ctx, "quota/status", object{}, &quota); err != nil {
			return "", fmt.Errorf("%w: usage report: %w", errUnreported, err)
		}
	}
	return c.cfg.Policy.check(auth, quota)
}

// SignIn runs the configured sign-in and waits for it to finish.
func (c *Client) SignIn(ctx context.Context) error {
	if len(c.cfg.SignInCommand) == 0 {
		return c.conn.call(ctx, "authenticate", object{"methodId": c.cfg.SignInMethod}, nil)
	}
	cmd := exec.CommandContext(ctx, c.cfg.SignInCommand[0], c.cfg.SignInCommand[1:]...)
	var out bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = c.dir, c.conn.cmd.Env, &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = outputGrace
	if err := cmd.Run(); err != nil {
		// The output may hold a sign-in link, so it is not passed on.
		return fmt.Errorf("sign-in did not finish (%d bytes of output): %w", out.Len(), err)
	}
	return nil
}

// SignOut removes the sign-in from the agent's own profile.
func (c *Client) SignOut(ctx context.Context) error {
	return c.conn.call(ctx, "logout", object{}, nil)
}
