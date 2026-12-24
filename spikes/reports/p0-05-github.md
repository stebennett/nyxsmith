# P0-05: GitHub connection and brokered Git

**Date:** 24 December 2026
**Status:** all five cases work against the fake GitHub. This is SIMULATED evidence, so P0-05 is not a PASS under the test plan (D-6).
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §4, ADR-002, ADR-005

## Conclusion

The GitHub CLI can sign the driver in from the web page, with no terminal, and can give Git its token without the harness ever holding it. A Git broker can limit each unit to its own branch. Nothing here needs an OAuth app of our own.

The tests used the real CLI (2.106.0) and real Git on macOS, with a fake GitHub behind a local proxy. No request was made to a real repository. The only real GitHub check was reading the status of the driver's existing sign-in, which showed as connected.

## Cases

| Case | Simulated result | Observed |
| --- | --- | --- |
| 05.1 Sign-in | Works | Approved, refused, expired and cancelled sign-ins were told apart. A sign-in was reused after a restart, stopped working when revoked, and was renewed. The token was only in the keychain. |
| 05.2 Repository identity | Works | HTTPS and SSH addresses matched the chosen repository ID. Fifteen mismatches were refused with nothing changed. |
| 05.3 Branch, commit, push | Works | Work started from a target commit that the checkout did not have. One branch was pushed. The checkout's files, status and configuration were identical afterwards. |
| 05.4 Wrong destination, stale head | Works | Ten destinations were refused before any request. A branch that someone else moved before, between or during our requests was never replaced. A clean rebase was pushed; a conflict changed nothing. |
| 05.5 Lost connection | Works | Work stayed local and was reported as blocked or unconfirmed. After reconnecting, a commit that had arrived was not sent again. |

## Rules that the tests support

- **Sign-in:** run `gh auth login --web` without a terminal, show its code and link on the page, then ask `gh auth status` for the result.
- **Token storage:** refuse to sign in if there is no keychain, and check again afterwards. The CLI otherwise saves the token in a plain file and reports success.
- **Repository identity:** compare the numeric ID when connecting and before every push. Names can pass to another repository.
- **Connecting to GitHub:** use a bare repository that belongs to the broker and shares only the checkout's objects. The checkout's settings can redirect an address, add a proxy or name programs to run.
- **Credentials:** the CLI is Git's only credential helper. Give Git an empty home folder, because it would otherwise use a `.netrc` file.
- **Pushing:** record the intent, push with a lease on the exact old commit, then read the branch back. Only the read-back counts as success.

## Findings for the design

| Finding | Effect |
| --- | --- |
| The driver's `gh` is a wrapper script that can switch to a bot account | Use the program itself and refuse scripts |
| Signing out with the CLI revokes the token on GitHub | It would also sign out the driver's terminal. "Disconnect" in the product should only stop using the sign-in. The test page has no sign-out. |
| The CLI sends usage data to GitHub and copies the code over the clipboard | Both are turned off |
| Git's HTTP library resends a request after a dropped connection | Safe with a lease, but one push can appear as two requests |
| A failed push leaves a local commit, and the tool gateway reports only a general failure | P0-04 should tell the agent that its work is saved, so that it does not try again |
| The CLI can request tokens that expire and renew themselves | Not tested. Consider it for production. |

## Limitations

- **Any program run by the driver can use the sign-in,** including `gh` itself. P0-03 showed that agents cannot reach the keychain settings or the network.
- **The CLI's messages are not a stable interface.** The code and link are read from its text. Rerun the native test on every CLI update.
- **Filters in the checkout's configuration still run** when a worktree is created or committed. Only hooks and file monitoring are turned off.
- **Address shortcuts in the driver's personal Git settings are not followed,** so such an `origin` is refused.
- **Shallow and partial checkouts** were not tested.

## Assumed, and to check on a real repository

1. The device sign-in page works with the code as documented.
2. A revoked or expired token gives status 401 for both the API and Git.
3. The repository reply includes `permissions.push` for a personal account.
4. A pushed branch can be read back straight away.
5. GitHub refuses a push whose lease is stale, as Git's own server does.

## Repeat the tests

```sh
devcontainer exec --workspace-folder . go test -count=2 ./spikes/ghcli ./spikes/broker
```

For the real CLI, on macOS:

```sh
devcontainer exec --workspace-folder . env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go test -c -o bin/broker.test ./spikes/broker
(cd spikes/broker && NYXSMITH_GH=/opt/homebrew/bin/gh ../../bin/broker.test -test.v -test.run 0501)
```

It uses a temporary home folder and keychain. Set `NYXSMITH_EVIDENCE` to a folder to save redacted records. Twenty-two records from two runs are in the driver's local fixture folder and are not committed.
