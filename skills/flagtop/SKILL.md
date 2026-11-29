---
name: flagtop
description: Inspect and safely change Flagsmith feature flags with the flagtop CLI - compare environments, find stale flags to clean up, check experiment winners, and toggle or promote flags with a dry-run-then-confirm flow, and set up and test A/B experiments. Use when the user asks what is on in an environment, why staging and production behave differently, which flags can be removed, whether an experiment has a winner, to start an experiment or change its rollout, or to turn a flag on/off or roll it out.
license: MIT
compatibility: Needs the flagtop binary and FLAGSMITH_API_KEY (organisation API key); FLAGSMITH_API_URL for self-hosted.
---

# flagtop

`flagtop` reads Flagsmith and answers flag questions in one call with compact JSON.
Prefer it over the raw API: it computes diffs and stale scores for you.

## Rules

1. Always pass `--json`. Add `--fields a,b` to keep only what you need.
2. Never write without a dry run. For every change:
   - run it with `--dry-run --json` and show the user the `from`/`to` plan;
   - if `production` is true, get explicit approval from the user;
   - then run the exact `confirm_with` command from the plan.
3. Exit code 5 means "needs confirmation": nothing changed. Do not retry with `--yes` unless the user approved.
4. On errors, read `error.hint` on stderr; it names valid flags and environments.

## Answer questions

| Question | Command |
|---|---|
| What is on in prod? | `flagtop flags -q on:production --json --fields flag` |
| One flag, everywhere | `flagtop get FLAG --json` |
| Staging vs prod | `flagtop diff staging production --json --fields flag,change` |
| Safe to remove? | `flagtop stale --code . --json --fields flag,score,reasons,suggestion` |
| Where is it used? | `flagtop refs FLAG --code . --json` |
| Experiment winner? | `flagtop experiments --json --fields name,leader,win_probability,verdict` |
| What changed recently? | `flagtop changes --json --limit 10` |
| Environments | `flagtop envs --json` |

Filters for `-q`: words match name/description; `tag:x`, `on:env`, `off:env` (ANDed).
Environment names accept a unique prefix: `prod`, `stag`.

## Change flags

```sh
flagtop toggle FLAG --env staging --on --dry-run --json      # plan
flagtop set FLAG --env staging --value 500 --dry-run --json  # remote config
flagtop promote FLAG --from staging --to production --dry-run --json
flagtop archive FLAG --dry-run --json                        # cleanup
```

A plan looks like `{"action":"toggle","flag":"x","env":"Production","from":"off","to":"on","production":true,"applied":false,"confirm_with":"flagtop toggle x --env Production --on --yes"}`.
`"noop":true` means it is already in that state; report that and stop.

## Workflows

**Clean up flag debt:** `stale --code .` → for each high score, `refs FLAG --code .` →
if `fully_rolled_out`, remove the flag check from code and keep the "on" path; if
`off_everywhere`, delete the dead path → after the code change is merged, `archive FLAG --dry-run`, then confirm.
Flags tagged `permanent` or `kill-switch` are never suggested.

**Ship an experiment winner:** `experiments --json` → only act when `verdict` is
`winner` (≥ 95% win probability); say "inconclusive" otherwise → roll out with
`promote` or `set` using a dry run first.

**Set up and check an experiment:**
`experiment new --env ENV --flag FLAG --control "A" --variant "B" --metric EVENT --rollout 10 --dry-run --json`
→ user approval → run `confirm_with` → the result has `experiment.id` and `next`.
`experiment rollout EXP PERCENT --dry-run --json` changes how many identities are enrolled.
`simulate EXP --for 60s --yes --json` sends simulated shoppers (real Flagsmith events) and returns
`flagsmith_results.verdict`; only run it on a test experiment or when the user asks, because it adds
events to the experiment's data. `assignments_matched` must equal `assignments_checked`.

**Explain an environment mismatch:** `diff A B --json` → `get FLAG --json` for the
rows that matter (segment overrides show up as `segment_overrides`).

`flagtop schema` prints every command, flag and exit code as JSON if you need more.
