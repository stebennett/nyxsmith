# P0-06: Issues, dependencies and reconciliation

**Date:** 24 December 2026
**Status:** all five cases work against the fake GitHub. This is SIMULATED evidence, so P0-06 is not a PASS under the test plan (D-6).
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §4, ADR-002

## Conclusion

GitHub Issues can stay the only backlog, if GitHub behaves as its documentation says. Our logic for sync, edits, dependencies and lost replies works. No request was sent to a real repository.

P0-05 is still open. These tests used a fixed token and say nothing about sign-in.

## Cases

| Case | Simulated result | Observed |
| --- | --- | --- |
| 06.1 Sync | Works | 18 issues were imported once each, over at least five pages, without the pull request. An unchanged repeat got only `304` replies. Issues created or reopened outside the harness were found, and none started work. |
| 06.2 Create and edit | Works | A second client confirmed each write, and other fields kept their values. An edit based on old text was not sent. |
| 06.3 Dependencies | Works | A dependency was read, removed and added again. Cycles were refused before any write, and an imported cycle was held. A mention in text had no effect. |
| 06.4 Lifecycle | Works | Completed, not planned, duplicate, reopened, label-only and requirement changes were told apart. A hidden, not-planned or duplicate blocker held the work. |
| 06.5 Interrupted writes | Works | No duplicate issue and no false approval, including after a restart. |

## Rules that the tests support

- **Lost reply to a new issue:** each issue carries a random hidden marker. Look for the marker before anything else. If it is not there, stop and ask the driver, because the request could still arrive. Never send again automatically.
- **Lost reply to an edit:** read the issue, compare it with the text the driver saw, and then send again only if nothing else changed.
- **Approval:** needs text that was read back from GitHub and is still there. Reopening an issue cancels it. Label changes and line endings do not.
- **Redirects:** do not follow them for writes. Go resends a redirected `POST` as a `GET`, which looks like success.
- **Next-page links:** refuse another host, which could otherwise receive the token.

## Findings for the design

| Finding | Effect |
| --- | --- |
| The documentation does not say that adding a dependency updates the issue | A sync of recent changes can miss it. Do a full sync regularly, and read the blockers again before starting work. |
| Each issue reports a total number of blockers | If the list is shorter, a blocker cannot be read. Hold the work. |
| GitHub drops labels without an error if the account cannot push | Check labels when reading back |
| Issues can also be closed as `duplicate` | Treat it like not planned |
| Labels can only be replaced as a whole set through an issue edit | A label that someone adds at the same moment is lost. Test the separate label endpoints in P1-08. |

## Limitations

- **Edits can still collide.** GitHub has no "only if unchanged" option for edits. A change made between our read and our write is overwritten. One made after our write is detected, not prevented.
- **A confirmed retry can still duplicate.** If the driver confirms that no issue exists and the first request then arrives, there are two.
- **Repeated reopening can be missed.** If an issue was already reopened once, closing and reopening it between two syncs leaves no trace in the fields read here.
- **"Completed" means what GitHub says.** The rule that managed work also needs its pull requests merged belongs to P0-07.
- **The journal is a file,** and cards and approvals are kept in memory. P0-09 tests recovery with SQLite.

## Assumed, and to check on a real repository

1. The total number of blockers includes those in repositories that the account cannot read.
2. Issue lists return the total and accept `If-None-Match` as documented.
3. A new issue appears in the list soon after it is created.
4. GitHub keeps the hidden marker and the text exactly, apart from line endings.
5. What GitHub does with a dependency cycle.

If the first is wrong, a hidden blocker would go unnoticed.

## Repeat the tests

```sh
devcontainer exec --workspace-folder . go test -count=2 ./spikes/issues
```

Each test creates a new fixture. Set `NYXSMITH_EVIDENCE` to a folder to save redacted records. Ten records from two runs on macOS are in the driver's local fixture folder and are not committed. They mark each case PASS with the source SIMULATED.

The API details come from GitHub's documentation for [issues](https://docs.github.com/en/rest/issues/issues), [dependencies](https://docs.github.com/en/rest/issues/issue-dependencies) and [API use](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api), read on 24 December 2026 for version `2026-03-10`.
