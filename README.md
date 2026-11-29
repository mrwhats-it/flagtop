# flagtop

**A terminal dashboard for Flagsmith feature flags, with the same answers for AI assistants.**

See what is on in every environment, what differs between Staging and Production, which flags can be
deleted, and which A/B test won. Every screen is also a command with short JSON output for scripts and
AI assistants.

**Remove a dead flag in one key.** On the Stale screen, press `R`. Claude Code deletes the flag check
from your code and keeps the right branch. flagtop shows the `git diff`, then asks whether to archive the
flag in Flagsmith. One cleanup that usually takes an hour now takes about 20 seconds
([how it works](#remove-a-flag-from-the-code-r)).

**[Quick start](#quick-start)** · **[How it uses Flagsmith](#how-it-uses-flagsmith)** · [Guide](docs/GUIDE.md) ·
[Measured results](#measured-results) · [Testing](#testing)

## Quick start

```sh
curl -fsSL https://raw.githubusercontent.com/mrwhats-it/flagtop/main/scripts/install.sh | sh
flagtop --demo
```

The first line installs one program file to `~/.local/bin` (no `sudo`, checksum verified).
The second starts flagtop with built-in demo data, so no server is needed.
With Go you can install with `go install github.com/mrwhats-it/flagtop@latest` instead. Windows: get the `.zip` from [Releases](https://github.com/mrwhats-it/flagtop/releases).

**With a real, self-hosted Flagsmith** (needs Docker):

```sh
git clone https://github.com/mrwhats-it/flagtop && cd flagtop
./scripts/quickstart.sh
flagtop
```

The quickstart also offers a **sample shop** on http://127.0.0.1:3000 ([examples/shop](examples/shop)). It reads 11 of
the demo flags, so a flag you flip in flagtop changes the page within a few seconds. Start it later with
`./scripts/shop.sh`, and try `flagtop --code examples/shop` to see where each flag is used.

**With your own Flagsmith** (server or Cloud): run `flagtop`. It asks for the URL and an Organisation API key.

**Let Claude Code or Codex (not tested) use it:** `flagtop skill install`.

<details>
<summary>What <code>quickstart.sh</code> does</summary>

It installs nothing. First it checks for Docker, Python 3, curl, Go (or flagtop) and a free port, and says how
to fix anything missing. Then it asks before each step:

1. Start Flagsmith in Docker (Postgres + Flagsmith; about 900 MB of images, about 1.3 GB RAM).
2. The login email for your local Flagsmith.
3. The project name (Development, Staging and Production are created).
4. Whether to add 30 demo flags, and whether to make them look months old so the Stale screen has data.
5. Whether to start the sample shop (a 20 MB web server image).

`--yes` accepts every default, `--no-demo` keeps the project empty, `--port 9000` picks another port
(it also offers the next free port if 8000 is taken). The first run took 6 min 22 s in our clean-clone
test with images already downloaded; expect 6–10 min. The web UI is then on http://localhost:8000, and the
login is in `.flagtop.env`. Tested on Linux only.
</details>

<details>
<summary>Settings, projects and environment variables</summary>

The first start saves the URL, key and project in `~/.config/flagtop/config.json` (readable only by you).
`flagtop init` changes them, `flagtop --pick` starts with the project list, and `P` switches project in the
dashboard. Scripts and CI can use environment variables instead; they win over the saved settings:

```sh
export FLAGSMITH_API_URL=https://flagsmith.example.com   # default http://localhost:8000
export FLAGSMITH_API_KEY=...        # organisation API key
export FLAGSMITH_PROJECT="My App"   # id or name; default is the first project
```
</details>

<details>
<summary>Remove everything</summary>

```sh
docker compose --profile shop down -v   # in the repo folder: stops Flagsmith and the shop, deletes the data
rm ~/.local/bin/flagtop           # the program
rm -rf ~/.config/flagtop ~/.cache/flagtop        # saved settings and cached data (Linux)
rm -rf ~/Library/Application\ Support/flagtop ~/Library/Caches/flagtop   # same on macOS
rm -rf ~/.claude/skills/flagtop ~/.agents/skills/flagtop   # only if you ran `flagtop skill install`
```
</details>

The ask panel (`c`) sends questions to the Claude Code or Codex on your machine. It uses your own account
and can run commands and edit files in the folder you start flagtop from; flagtop says so before the first question.

Built for the **WeMakeDevs × Flagsmith "Toggle Wars" hackathon — Track 03: Build on Open Source Flagsmith**
(also usable for Track 04 through the bundled [Agent Skill](skills/flagtop/SKILL.md)).

```
 flagtop  Demo Project · 30 flags · 3 envs                                        ● synced now · demo data (no server)
1 Flags   2 Diff 8   3 Stale 10   4 Experiments

  NAME                                     Dev     Staging Prod     AGE   │ beta_dashboard
  ai_search_beta                           ○ off   ● on    ● on     253d  │ Controls beta_dashboard
  audit_trail_ui                           ● on    ● on    ○ off    117d  │ standard · created 232d ago
▸ beta_dashboard                           ● on    ● on    ● on     232d  │ tags   ops, kill-switch
  billing_annual_first                     ○ off   ○ off   ○ off    296d  │ owners priya
  cache_layer_redis                        ● on    ● on    ○ off    249d  │
  chat_support_widget                      ○ off   ● on    ○ off    1y    │ Development   ● on   changed 221d ago
  dark_mode                                ○ off   ○ off   ○ off    1y    │               ! 1 segment override(s)
  experiment_hero_headline ⧉               ● on    ○ off   ● on     102d  │ Staging       ● on   changed 171d ago
  feature_tour                             ○ off   ○ off   ○ off    161d  │               ! 1 segment override(s)
  gdpr_cookie_banner_v2                    ● on    ● on    ○ off    308d  │ Production    ● on   changed 16d ago
j/k move · h/l env · space toggle · e edit value · / filter · 1-4 tabs · r refresh · ? help · q quit
```

*(Real screen captured from a pseudo-terminal by [`tools/termshot`](tools/termshot); colors removed.)*

## How it uses Flagsmith

Flagsmith is the only data source. flagtop has no database of its own: every screen is built from
Flagsmith's API, and every change goes back to Flagsmith.

**1. Self-hosted, open-source Flagsmith.** [`docker-compose.yml`](docker-compose.yml) runs the official
`flagsmith/flagsmith` image with Postgres (trimmed to 2 containers, bound to `127.0.0.1`).
[`scripts/quickstart.sh`](scripts/quickstart.sh) creates a login, organisation, project, the Development,
Staging and Production environments, and an organisation API key through Flagsmith's API. All development
and all measurements in this README used this self-hosted setup. Flagsmith Cloud uses the same API.

**2. Admin API, for the dashboard and the commands** (header `Authorization: Api-Key <organisation key>`):

| What flagtop does | Flagsmith API |
|---|---|
| list projects, pick one (`P`, `--pick`) | `GET /api/v1/projects/` |
| load environments, flags, tags | `GET /environments/?project=`, `GET /projects/{id}/features/`, `GET /projects/{id}/tags/` |
| load each flag's state per environment | `GET /environments/{key}/featurestates/` (segment and identity overrides are counted, not mixed in) |
| turn a flag on/off, change a value, promote, undo | `PATCH /environments/{key}/featurestates/{id}/` |
| archive a stale flag | `PATCH /projects/{id}/features/{id}/` with `is_archived` |
| Experiments screen (Flagsmith Experimentation) | `GET /environments/{key}/experiments/`, `GET …/experiments/{id}/`, `GET …/experiments/{id}/results/` |
| create an experiment (`experiment new`) | `POST …/warehouse-connections/` (events stored in Flagsmith's own Postgres), `POST /projects/{id}/features/` (multivariate flag), `POST …/experiment-metrics/`, `POST …/experiments/`, `POST …/experiments/{id}/start/` |
| change who is enrolled (`+`/`-`, `experiment rollout`) | `PATCH …/experiments/{id}/rollout/` |
| live shoppers (`L`, `simulate`) | `GET /api/v1/environment-document/` (server-side key, local evaluation), `POST /api/v1/events/` (`$flag_exposure` + metric events), `POST …/experiments/{id}/results/refresh/`; a few `GET /api/v1/identities/` calls to check the local evaluation |
| setup check and seeding demo data | `GET /projects/`, `POST /projects/{id}/features/`, `POST /projects/{id}/tags/`, `POST /environments/` |

**3. Flags API, for the sample shop.** [`examples/shop`](examples/shop) reads its flags the way any app does:
`GET /api/v1/flags/` with the environment's client-side key (`X-Environment-Key`), every 3 seconds. That is
why a flag flipped in flagtop changes the shop within a few seconds. The shop never sees the admin key.

**4. Flagsmith concepts flagtop builds on:** projects, environments, feature states with on/off and
values (remote config), multivariate flags, segment overrides, tags, archiving and experiments. The
Diff, Stale and Changes screens are flagtop's own logic on top of that data: comparing environments,
scoring cleanup candidates, and comparing each load with the previous one to record changes.

## What it answers

| Question | flagtop |
|---|---|
| "What is actually on in production?" | All environments in one table, in the terminal; search with `on:prod` |
| "Why does Staging behave differently from Production?" | **Diff** screen lists only the differences; `p` copies a setting across |
| Old flags nobody removes ("flag debt") | **Stale** screen ranks every flag 0–100 (higher = safer to delete) with the reason — [how the score works](docs/GUIDE.md#3--stale--which-flags-can-we-delete). `R` removes it from the code and archives it |
| Risky changes (wrong environment, wrong value) | Every change shows "before → after" and asks to confirm; Production gets a red warning |
| AI assistants reading far more data than they need | One command returns just the answer — up to 97 % less text than the official CLI's output (measured below) |

## Measured results

All numbers below come from running the scripts in this repo against the self-hosted Flagsmith in
`docker-compose.yml` with the seeded 30-flag, 3-environment demo project. Re-run them yourself:
`scripts/bench.sh` (tokens) and `go test ./internal/tui -run Large -v` (speed).

**Agent cost — what an agent must read to answer a question** (official Flagsmith CLI v2.0.0 vs flagtop;
tokens ≈ bytes ÷ 4, bytes and call counts are exact):

| Task | Approach | Calls | Bytes | ~Tokens |
|---|---|---|---|---|
| What differs between Staging and Production? | official CLI `--json` ×2, agent diffs | 2 | 16,226 | 4,056 |
| | official CLI with hand-written `--jq` ×2, agent diffs | 2 | 1,998 | 499 |
| | **`flagtop diff staging production --json`** (diff computed) | **1** | **1,195** | **298** |
| | **… `--fields flag,change`** | **1** | **695** | **173** |
| Which flags are safe to clean up? | official CLI: features + 3 environments, agent judges | 4 | 29,654 | 7,413 |
| | **`flagtop stale --json --fields flag,score,reasons`** | **1** | **951** | **237** |
| What is on in Production? | official CLI `--json` | 1 | 8,123 | 2,030 |
| | official CLI with hand-written `--jq` | 1 | 1,405 | 351 |
| | **`flagtop flags -q on:production --json --fields flag`** | **1** | **280** | **70** |

- vs. the official CLI's default JSON: **93–97 % fewer tokens**, and 1 call instead of 2–4.
- vs. an expert writing `jq` filters: **40 % fewer** for the diff (**65 %** with `--fields`) and **80 % fewer** for
  "what is on in prod" — and the agent no longer has to diff or judge the data itself (we checked: both approaches
  find the same 13 differing flags). There is no `jq` equivalent of the stale scoring.
- Safety: in a non-interactive shell a write without `--yes` changes nothing and exits `5` with the exact plan.

**Human speed** (keystrokes after opening the tool):

| Task | flagtop |
|---|---|
| See every flag that differs between two environments | `2` (one key) |
| See cleanup candidates with reasons | `3` (one key) |
| Toggle a flag in production, with preview | `l` `l` `space` `y` |
| Find flags by tag and state | `/` `tag:checkout off:prod` |

**Performance** (`TestLargeProjectIsFast`, 5,000 flags, 200×60 terminal): **4.2 ms per keypress + redraw**,
**18 ms per filter keystroke**. Load is 3 rounds of parallel API requests regardless of project size
(plus pagination at 500 items per page).

## The dashboard

| Tab | Shows | Keys |
|---|---|---|
| **1 Flags** | every flag × every environment, tags, age; detail pane with values, segment overrides, code references | `h`/`l` pick env · `space` toggle · `e` edit value |
| **2 Diff** | a rollout strip (`Development ──8──▶ Staging ──13──▶ Production`), then only the flags that differ between env A and env B, and how | `a`/`b` pick envs · `s` swap · `p` promote A's state to B |
| **3 Stale** | cleanup candidates scored 0–100 with reasons and a suggestion | `R` remove from code · `x` archive |
| **4 Experiments** | Flagsmith Experimentation: status, rollout, leading variant, win probability; calls a winner only at ≥ 95 %. `L` starts the live river (below) | `L` live shoppers · `+`/`-` rollout · `[`/`]` speed · `R` results |
| **5 Changes** | every flag change flagtop has seen, newest first: made in flagtop, on the Flagsmith website or by an assistant | `u` undo (with preview) |

### Live experiment river (`L`)

On the **Experiments** screen, select a running experiment and press `L`. Simulated shoppers flow
through the screen as dots. At the gate, Flagsmith's split decides where each one goes: into the lane of
its variant, or into the bottom lane ("not in experiment"). Shoppers who buy become `★` at the right edge,
and the bars on the right show each variant's conversion rate.

```
shoppers →     Flagsmith: 50% enrolled                          bought? ★ │ ● LIVE  40 shoppers/s · 0:16
                          ┃┈ control · "Buy now" ┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈ │ 402 shoppers · 50% enrolled
                          ┃            ●                  ●         ·  ▐ │ 217 events → Flagsmith
                          ┃                  ●          ● ●            ▐ │ ✓ assignments match Flagsmith 10/10
    •  •• •            •  ┃┈ get_it_today · "Get it today" ┈┈┈┈┈┈┈┈┈┈┈┈┈ │ control  "Buy now"
 •      •      •    •   • ┃                         ●             ·    ▐ │ ████████████████░░░░░░░░   8.7%
   •          •• •     •  ┃            ●                ●       ★      ▐ │ get_it_today  "Get it today"
 • •       ••     •       ┃●                        ●                  ▐ │ ████████████████████████  13.3%
                          ┃┈ not in experiment · sees "Buy now" ┈┈┈┈┈┈┈┈ │
                          ┃      ·        ·           ·  ··  ··  ··      │ FLAGSMITH RESULTS
                          ┃       ·    · ·    ·   ·   ·            ·     │ get_it_today +106% · 99.9% chance to win
```

*(Real screen from the self-hosted server; colors removed and the width shortened.)*

- **What is real:** the split. Each shopper is evaluated like a server-side SDK does it (local evaluation
  of the environment document, with Flagsmith's own hashing). Before any traffic, flagtop asks Flagsmith
  for 10 shoppers' variants and stops if even one differs. Every exposure and purchase is sent to
  Flagsmith as a real event, and the **FLAGSMITH RESULTS** box is Flagsmith's own computation.
- **What is simulated:** only the decision to buy (control 10 %, the variant 40 % more by default).
- `+`/`-` changes the rollout in Flagsmith (5 → 10 → 25 → 50 → 75 → 100 %) after a preview. Within
  2 seconds more dots take the experiment lanes. **★ WINNER** appears only when Flagsmith is 95 % sure.
- Flagsmith computes results at most every 5 minutes; the screen shows when they were computed and when
  the next update is due. The LIVE ESTIMATE line uses the same formula on this session's shoppers.

Without a server, `flagtop --demo` runs the same screen on the demo experiment.

**Ask panel:** under the details, press `c` and ask a question in plain words. It goes to the Claude Code
or Codex (not tested) installed on your machine, and the answer streams into the pane (with the flagtop commands it ran).
flagtop only relays it. The assistant has full access, like running Claude Code yourself
(`FLAGTOP_ASK_READONLY=1` limits it to `flagtop` commands).
[More](docs/GUIDE.md#ask-panel--just-ask).

Everywhere: `j`/`k` move, `g`/`G` top/bottom, `/` filter (`tag:x`, `on:env`, `off:env`), `r` refresh
(auto every 30 s), `?` help, `q` quit. Nothing is written until you press `y` on a preview.

Designed to hold up in real terminals: works from 44×10 up (below that it says so instead of drawing garbage),
switches to a single-environment column under 72 columns and to drill-down detail under 110, keeps the
cursor on the same flag across refreshes, shows "offline" with the last good data when the server drops,
and never uses color as the only signal (`● on` / `○ off`, `▸`, `!`).

### Remove a flag from the code (`R`)

Start flagtop with your code folder (`flagtop --code .`) and Claude Code or Codex installed.

1. On the **Stale** screen, select a flag and press `R`.
2. flagtop prepares an instruction for the assistant and shows it, highlighted, above the ask box: the flag,
   which branch to keep (the "on" code for a flag that is on everywhere, the "off" code for a flag that is
   off everywhere), and where the flag is used. **Nothing runs yet.**
   `enter` sends it, `e` puts it in the ask box so you can change it, `esc` cancels.
3. The assistant edits the code. Its steps stream into the panel.
4. flagtop shows the `git diff` in the panel and scans the code again.
5. flagtop asks **"Archive the flag in Flagsmith? y/n"**. To undo the code change: `git checkout .`.

Measured on the sample shop with Claude Code: `search_autocomplete` removed from `app.js` in 16.8 s, $0.26.

## For agents and scripts

```sh
flagtop flags --json                                   # every flag, on/off per env
flagtop flags --env production --json --fields flag,on
flagtop get new_checkout_flow --json                   # one flag, all envs, overrides, code refs
flagtop diff staging production --json
flagtop stale --code . --json                          # adds "no_code_refs" from a source scan
flagtop refs --code ./src --json                       # where flags are used + SDK calls to flags that don't exist
flagtop experiments --json                             # verdict: winner | inconclusive | no_data
flagtop experiment new --env staging --flag checkout_cta --control "Buy now" --variant "Get it today" --metric purchase --rollout 10 --dry-run --json
flagtop experiment rollout checkout_cta 50 --dry-run --json
flagtop simulate checkout_cta --for 60s --yes --json   # simulated shoppers, real events; returns Flagsmith's verdict
flagtop changes --json --limit 10                      # recent flag changes, made anywhere
flagtop toggle new_checkout_flow --env production --on --dry-run --json
flagtop set rate_limit_v2 --env staging --value 500 --yes
flagtop promote new_checkout_flow --from staging --to production --dry-run
flagtop archive legacy_export_csv --dry-run
flagtop schema                                          # every command, flag and exit code as JSON
```

Contract: JSON on stdout (one line), errors as `{"error":{"code","message","hint","data"}}` on stderr,
exit codes `0` ok · `2` usage · `3` auth · `4` not found · `5` confirmation required · `6` network · `7` unsupported.
Error hints name the valid flags/environments ("did you mean: dark_mode").

**Agent Skill:** [`skills/flagtop/SKILL.md`](skills/flagtop/SKILL.md) follows the
[Agent Skills spec](https://agentskills.io/specification) and is compiled into the binary.
`flagtop skill install` puts it where Claude Code (`~/.claude/skills/`) and Codex (`~/.agents/skills/`) look;
`--agent claude|codex` picks one, `--project` installs into the repo so it ships with it, and
`flagtop skill print` outputs it for `AGENTS.md` or other assistants. With it, the assistant
uses the dry-run → user approval → `confirm_with` flow for every change.

## Testing

`go test ./...` — 38 tests (also run with `-race`):

- **Layout invariant at 15 terminal sizes** (20×5 … 300×80), every tab, modal and help screen: the frame is
  exactly the terminal height and no line is wider than the terminal.
- **Hostile data:** 240-character names, emoji, CJK, combining marks, tabs/newlines inside names and values,
  huge JSON values, empty projects, one environment, flags without states.
- **Resize storm:** 400 random sizes. **Key fuzz:** 6,000 random keys at random sizes — no panics, frame always fits.
- **Flows:** toggle/cancel/confirm, edit value, filter capturing `q`, promote, archive, selection stable across reloads,
  first-load error with retry, offline after data, failed write.
- **CLI contract:** valid one-line JSON for every read command, no ANSI in piped output, `--fields`,
  dry-run never writes, exit 5 without `--yes`, idempotent writes, helpful not-found hints.
- **API client** against a fake Flagsmith (pagination, archived flags, override filtering, typed values,
  auth/network/timeout errors) and, with `FLAGTOP_LIVE=1`, against a real server.
- **Real terminal:** `tools/termshot` runs flagtop in a pseudo-terminal and renders the output through a
  terminal emulator; that is how the screenshots here were made.

Bugs these tests caught during the build: the "too small" message overflowing 20-column terminals, dialogs
taller than short terminals, filter typing taking 241 ms per key at 5,000 flags (now 18 ms), and environment
states being attached to the wrong environment when the API returns environments out of order.

## Project layout

```
main.go                 entry point
internal/core           domain model + pure logic: diff, stale scoring, filter (no I/O)
internal/backend        Flagsmith Admin API client + in-memory demo backend
internal/tui            Bubble Tea v2 dashboard (model/update, view, styles)
internal/cli            Cobra commands, JSON output, safe-write flow, schema
internal/scan           source scanner for flag references
skills/flagtop          Agent Skill
tools/termshot          PTY + terminal-emulator screenshot tool
scripts/                quickstart, benchmark, demo backdating
docker-compose.yml      minimal self-hosted Flagsmith
```

Demo note: `scripts/backdate-demo.sh` rewrites timestamps in the **local demo database only**, so a freshly
seeded project looks months old and the Stale tab has something to show. Never run it against real data.

## License

MIT
