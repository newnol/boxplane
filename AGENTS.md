# Boxplane contributor and agent guide

Place this file at the repository root. It applies to human contributors and coding agents working on Boxplane Cloud, the self-hosted control plane, adapters and the relay agent.

## Start a task

1. Read the user request, linked issue, relevant design decision and current implementation. Inspect the working tree, open PRs and recent changes touching the same code. Preserve unrelated work.
2. Choose the smallest change with an observable outcome. Use the existing issue if one fits. A typo or a narrow documentation correction can go straight to a PR.
3. Record the issue owner, milestone, acceptance cases, dependencies and any provider costs. For an M0 spike, write the question it settles and the evidence required. A spike may finish with a documented limitation.
4. Check the actual project manifests and CI definitions for supported commands. When a toolchain is first introduced, its PR must document a reproducible local command and wire the same check into CI.

## Coordinate agents

**One owner per issue and one writer per overlapping change.** The owner is responsible for integration, verification and handoff. A single agent can handle the entire task. Split work only when the user or project workflow authorizes delegation and the work has independent outputs.

| Role | Responsibility | Output |
| --- | --- | --- |
| Coordinator or issue owner | Identify dependencies, agree interfaces, assign file ownership and integrate results | Issue scope, ownership and one coherent PR or linked child PRs |
| Implementer | Work in an isolated branch/worktree, preserve agreed contracts and run relevant checks | Commit, commands run and evidence |
| Reviewer | Read the diff and acceptance criteria independently, check failure paths and ownership boundaries | Findings with severity and reproduction or verification steps |
| Release operator | Verify the release candidate, migrations, artifact digest and recovery path | Release record and deployment result |

When splitting an issue, record each agent's **scope, paths, contract, acceptance cases and base commit** in the parent issue or the active collaboration session. Assign one writer for shared schemas, migrations, API contracts and generated files. If a task needs a file owned by another agent, coordinate the change first. Integrate shared contracts before dependent implementations. Parallel agents use separate worktrees or checkouts.

Use this handoff when transferring or resuming work:

```text
Issue / branch / head commit:
Completed:
Changed paths and contract decisions:
Checks run and observed results:
Blocked or unverified:
Next action and owner:
```

## Issues and branches

- Keep one deliverable per issue. A parent issue tracks a milestone; child issues carry independently verifiable outcomes. Suggested states are Ready, In progress, In review, Blocked and Done. A blocked item names the dependency and next owner.
- An issue body includes the problem, scope, acceptance criteria, relevant test IDs and evidence required. For a change to behavior, include one failure or recovery case. Use the issue number in the branch name.
- Start from current `main`. Use `feat/<issue>-<slug>`, `fix/<issue>-<slug>`, `docs/<issue>-<slug>` or `spike/<issue>-<slug>`. A small issue-free change may use `docs/<slug>`. Example: `spike/12-create-timeout`.
- Use short-lived branches and merge through PRs. When stacked work is necessary, name the parent PR and retarget the child to main after the parent lands. Avoid rewriting a branch another agent is actively using.
- Commit one logical change at a time. Use an imperative subject such as `fix(adapter): reconcile timed-out creates`. Keep generated artifacts with the source change that requires them.

## Pull requests and review

Open a draft PR early when an interface or dependency needs discussion. Target main for standalone changes. Use `Closes #N` when merging the PR completes the issue; use `Refs #N` for partial work. A PR description should answer:

```text
Outcome and linked issue:
User-visible or API behavior:
Test IDs, exact commands and observed results:
Provider/runtime versions and evidence for live checks:
Migration, rollout and rollback implications (when relevant):
Remaining limitations:
```

The author checks the diff after resolving conflicts and reruns affected tests. An independent reviewer examines changes to tenancy, credentials, quota, migrations, relay routing or lifecycle recovery. Record actual review author and findings. Automated agent review supplements GitHub approval rules. An agent may prepare a merge-ready PR; the maintainer or an explicitly authorized merge workflow merges it. Prefer squash merge for a single deliverable. Delete the merged branch after dependent work has moved off it.

## CI contract

These are checks to introduce as the corresponding components land. At bootstrap, inspect the actual workflow runs before claiming a gate is enforced.

| Trigger | Checks | Evidence |
| --- | --- | --- |
| Documentation PR | Validate changed Markdown, internal paths, examples and referenced test IDs where the referenced files are available | Validation output and scope |
| Backend or adapter PR | Build affected binaries, formatting and static checks, unit tests, adapter contracts and relevant Postgres integration tests | Commands, logs, test results and versions |
| Shared API, migration or dependency PR | Run consumers' compatibility tests, migration on fresh and previous supported schema, plus the applicable backend suite | Upgrade result and recovery notes |
| Terminal, file, preview or relay PR | Browser or protocol smoke test through the normal entry point; check ownership and cleanup as well as success | Transcript, checksum, marker or provider trace |
| Merge to main | Repeat integration on merged code and build commit-addressed candidate artifacts | Commit SHA, artifact digest and CI run |
| Release candidate | Run applicable P0 cases on their designated backends; trigger live cloud tests from a trusted workflow with a test account | Per-backend result matrix and cleanup inventory |

Use fixture providers and fake clocks on ordinary PRs for quota, credit, timeout, idle and notification failures. Run untrusted PR code without provider credentials or deploy access. Keep cloud jobs bounded by timeout, capacity and cost. Tag resources with a run ID and retain an independent cleanup path on failure or cancellation. Never expose credentials, terminal keystrokes or customer files in logs or artifacts.

CI reports **Pass, Fail, Blocked or N/A** for each required backend. A skipped required case remains Blocked. Use N/A for a documented optional capability. For flaky failures, retain the first failing run and track the cause even if a retry succeeds. Configure branch protection against the actual stable check names after the workflows exist.

## CD, releases and rollback

- During M0, main is an integration branch. Build and test on merge. Activate staging deployment when a staging environment exists. A merge alone does not authorize a production release.
- Use prerelease tags such as `v0.1.0-alpha.1` for preview builds. The release operator selects a tested commit, records changes and known limitations, then promotes the exact artifact digest tested in staging.
- Self-hosted releases publish versioned artifacts, checksums, compatible agent/control-plane versions, upgrade instructions and migration notes. Cloud deployment uses a separate protected environment with maintainer approval.
- Before Cloud rollout, verify database backup/recovery for schema changes, agent protocol compatibility and the last known good digest. After rollout, smoke-test login, one sandbox lifecycle and cleanup, plus relay connectivity when affected.
- On regression, pause rollout and restore the previous compatible artifact. If migrations prevent a binary rollback, use the migration-specific recovery plan and verify it on a restored copy before touching production data. Record affected versions, outcome and follow-up issue.

## Boxplane invariants for review

| When touching | Verify |
| --- | --- |
| Create, retry or delete | Persist operation identity before dispatch. An ambiguous create retains its reservation and enters reconciliation. Prove one backend resource and one slot after retry. See LIF-02 to LIF-06. |
| Inventory and tenancy | A full successful snapshot is required before marking a resource missing. External inventory is read-only. Actor, project and ownership are checked server-side. See INV-01 to INV-10. |
| Quota and billing | Recheck project quota, budget and provider credit at dispatch. Record distinct reasons and preserve running jobs. See QUO-01 to QUO-15. |
| Idle and scheduling | Unknown job state keeps the sandbox running. Recheck activity before stop. Opening a preview of a stopped sandbox must leave it stopped. See IDA-07 to IDA-09 and PRV-05. |
| Terminal, files and relay | Check the session's current actor, tenant, host, sandbox and action. Verify ownership after reconnect, file integrity after an interrupted upload, and scoped cleanup. See PTY-04, PTY-07, PTY-08 and FIL-02. |

## Definition of done

The acceptance criteria are demonstrated through the normal entry point, including the specified backend and failure path. The PR links its evidence, updates any affected contract and identifies unresolved limitations. Close the issue after merge and after any acceptance step explicitly assigned to that issue. Record deployment separately so a merged change and a deployed release remain traceable.
