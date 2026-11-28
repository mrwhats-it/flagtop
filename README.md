# flagtop

**A dashboard for Flagsmith feature flags that runs in the terminal — and gives AI assistants the same answers in a short, safe form.**

> **[Guide](docs/GUIDE.md):** what each screen does, how the cleanup score works, and
> [how an AI assistant finds and uses flagtop](docs/GUIDE.md#how-an-ai-assistant-uses-it).

flagtop puts the answers to four everyday questions on one keyboard-driven screen:

1. **What is switched on, and where?** — every flag in Development, Staging and Production side by side.
2. **Why does it work in Staging but not in Production?** — only the flags that are set differently.
3. **Which flags can we delete?** — old switches nobody needs anymore, scored 0–100 with the reason.
4. **Which version won the A/B test?** — and whether the result is clear yet.

Every screen is also a command (`flagtop diff staging production --json`), so AI assistants and
scripts get the same answers — in a fraction of the text, and with a "show the plan first, then confirm"
rule before anything is changed.

### For judges: try it

**1. Install flagtop** (one program file, no `sudo`, nothing else changes):

```sh
curl -fsSL https://raw.githubusercontent.com/mrwhats-it/flagtop/main/scripts/install.sh | sh
```

The script picks the file for your system (Linux or macOS, Intel or ARM), downloads it from this repo's
[Releases](https://github.com/mrwhats-it/flagtop/releases), checks its SHA-256 checksum and copies it to
`~/.local/bin`. Windows: download the `.zip` from Releases. With Go installed you can instead run
`go install github.com/mrwhats-it/flagtop@latest`.

**2. Pick how to run it:**

| You have | Run | Takes |
|---|---|---|
| nothing else | `flagtop --demo` | seconds. Built-in demo data; changes last until you quit. |
| Docker | `git clone https://github.com/mrwhats-it/flagtop && cd flagtop && ./scripts/quickstart.sh`, then `flagtop` | about 6–10 min the first time: about 900 MB of images, 1–3 min of database setup, then about 70 s to create the 30 demo flags (6 min 22 s in our clean-clone test, images already downloaded). Real self-hosted Flagsmith; web UI on http://localhost:8000, login in `.flagtop.env`. |
| a Flagsmith server or Cloud account | `flagtop`, then enter the server URL and an Organisation API key | about 1 min |

The quickstart installs nothing. It first checks for Docker, Python 3, curl, Go (or flagtop) and a free port 8000,
and says how to fix anything missing. Then it asks before each step: start Flagsmith in Docker, the login email,
the project name, whether to add the 30 demo flags, and whether to make them look months old (so the Stale screen
has data). `--yes` accepts every default; `--no-demo` keeps the project empty. If port 8000 is taken, it offers the next free
port (or use `--port 9000`) and saves it in `.env`, which `docker compose` reads; flagtop's setup looks there too.
Tested on Linux; the macOS and Windows builds are built and (macOS) unit-tested by CI, not tried by hand.

The ask panel (`c`) needs Claude Code (or Codex, not tested) installed and logged in. It uses your own account
and has full access in the folder you start flagtop from; flagtop says so and asks once before the first question.

**3. Remove everything afterwards:**

```sh
docker compose down -v            # in the repo folder: stops Flagsmith and deletes its data
rm ~/.local/bin/flagtop           # the program
rm -rf ~/.config/flagtop ~/.cache/flagtop        # saved settings and cached data (Linux)
rm -rf ~/Library/Application\ Support/flagtop ~/Library/Caches/flagtop   # same on macOS
rm -rf ~/.claude/skills/flagtop ~/.agents/skills/flagtop   # only if you ran `flagtop skill install`
```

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

## What it answers

| Question | flagtop |
|---|---|
| "What is actually on in production?" | All environments in one table, in the terminal; search with `on:prod` |
| "Why does Staging behave differently from Production?" | **Diff** screen lists only the differences; `p` copies a setting across |
| Old flags nobody removes ("flag debt") | **Stale** screen ranks every flag 0–100 (higher = safer to delete) with the reason — [how the score works](docs/GUIDE.md#3--stale--which-flags-can-we-delete) |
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

## Quick start

**Try it with no server** (built-in demo data):

```sh
go install github.com/mrwhats-it/flagtop@latest
flagtop --demo
```

**Self-hosted Flagsmith in one command** (Postgres + one Flagsmith container, ~900 MB of images, ~1.3 GB RAM):

```sh
git clone https://github.com/mrwhats-it/flagtop && cd flagtop
./scripts/quickstart.sh          # checks what you have, then asks before each step (--yes: no questions)
source .flagtop.env && go run .  # or: go build -o flagtop . && ./flagtop
```

**Let Claude Code and Codex (not tested) use it** (one-time, installs the bundled [Agent Skill](skills/flagtop/SKILL.md)):

```sh
flagtop skill install   # then ask: "which feature flags can we clean up?"
```

**Your own Flagsmith** (cloud or self-hosted): just run `flagtop`. The first start asks for the server
URL (it finds a local one on its own) and an API key (Organisation Settings → API Keys), checks them, lets you
pick a project and saves the answers in `~/.config/flagtop/config.json` (readable only by you). Run
`flagtop init` to change them later; start with `flagtop --pick` to choose a project first, or press `P` in the
dashboard to switch. Later starts show the
last data instantly while fresh data loads.

For scripts and CI, use environment variables instead (they win over the config file):

```sh
export FLAGSMITH_API_URL=https://flagsmith.example.com   # default http://localhost:8000
export FLAGSMITH_API_KEY=...        # organisation API key
export FLAGSMITH_PROJECT="My App"   # id or name; default is the first project
```

## The dashboard

| Tab | Shows | Keys |
|---|---|---|
| **1 Flags** | every flag × every environment, tags, age; detail pane with values, segment overrides, code references | `h`/`l` pick env · `space` toggle · `e` edit value |
| **2 Diff** | only the flags that differ between env A and env B, and how (on/off, value, both, missing) | `a`/`b` pick envs · `s` swap · `p` promote A's state to B |
| **3 Stale** | cleanup candidates scored 0–100 with reasons and a suggestion | `x` archive |
| **4 Experiments** | Flagsmith Experimentation: status, leading variant, win probability; calls a winner only at ≥ 95 % | |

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

## For agents and scripts

```sh
flagtop flags --json                                   # every flag, on/off per env
flagtop flags --env production --json --fields flag,on
flagtop get new_checkout_flow --json                   # one flag, all envs, overrides, code refs
flagtop diff staging production --json
flagtop stale --code . --json                          # adds "no_code_refs" from a source scan
flagtop refs --code ./src --json                       # where flags are used + SDK calls to flags that don't exist
flagtop experiments --json                             # verdict: winner | inconclusive | no_data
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

## How it uses Flagsmith

flagtop talks to the Flagsmith Admin API (`Authorization: Api-Key …`), the same API the web UI uses:

- `GET /projects/`, `/environments/?project=`, `/projects/{id}/features/`, `/projects/{id}/tags/`
- `GET /environments/{key}/featurestates/` per environment (segment and identity overrides are counted, not mixed in)
- `PATCH /environments/{key}/featurestates/{id}/` to toggle or set values, `PATCH /projects/{id}/features/{id}/` to archive
- `GET /environments/{key}/experiments/` and `…/experiments/{id}/results/` for Experimentation

It works with Flagsmith Cloud and self-hosted; development and every number above used the self-hosted
Docker setup in this repo.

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
