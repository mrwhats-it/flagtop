# flagtop guide

What each screen does, how the cleanup score works, and how AI assistants use flagtop.

flagtop answers four everyday questions from the terminal, without opening a browser, and gives AI
assistants the same answers as short text.

## First start and projects

Run `flagtop`. If it has no API key yet, it asks three things and saves them:

1. **Server** — it checks `localhost:8000` first; otherwise type your URL, or `https://api.flagsmith.com` for Flagsmith Cloud.
2. **API key** — an *Organisation* API key (Flagsmith → Organisation Settings → API Keys). Typing is hidden.
3. **Project** — picked automatically if there is only one.

If you run it in a folder with a `.flagtop.env` (made by `scripts/quickstart.sh`), it offers to use that instead.
Change the answers later with `flagtop init`.

flagtop shows **one project at a time** (its name is top-left). Press `P` to switch; the choice is remembered.
To choose when you start, run `flagtop --pick` (or `flagtop -P`): it opens with the project list, like
`claude --resume`. `flagtop --project "Shop"` opens a project directly.
The list shows the projects of the API key's organisation. On our self-hosted Flagsmith (free plan) an
organisation could have only **one** project: creating a second one was refused, so the list had one entry.
A project in another organisation needs that organisation's API key (`flagtop init`).
From the second start on, the last data appears instantly (marked "showing saved data") while fresh data loads.

## The sample shop

[examples/shop](../examples/shop) is a small coffee shop web page that reads its feature flags from your
Flagsmith every 3 seconds. Start it with `./scripts/shop.sh` (the quickstart offers it too) and open
http://127.0.0.1:3000. The buttons at the bottom pick the environment it reads.

| Flag | What changes on the page |
|---|---|
| `dark_mode` | dark theme |
| `maintenance_banner` | yellow maintenance strip at the top |
| `experiment_hero_headline` | a different headline |
| `new_checkout_flow` | "⚡ Checkout in one click" instead of "Proceed to checkout" |
| `payment_paypal_button` | a PayPal button |
| `referral_program` | an invite offer; its **value** `{"limit": 200}` sets the number of credits |
| `search_autocomplete` | suggestions while you type in the search box |
| `recommendations_engine` | a "You might also like" row |
| `feature_tour` | a "Take the tour" bubble |
| `gdpr_cookie_banner_v2` | a cookie notice |
| `chat_support_widget` | a chat button |

The other 19 demo flags are not used in its code on purpose. Run `flagtop --code examples/shop`: the detail
pane lists where each flag is used, and the Stale screen marks the unused ones "unused in code".

The shop only gets the environments' client-side keys (the keys apps normally put in web pages), never
your admin API key. It uses `127.0.0.1` rather than `localhost`, because some browsers try IPv6 first for
`localhost` and Docker only listens on IPv4. From another computer, forward both ports:
`ssh -L 3000:127.0.0.1:3000 -L 8000:127.0.0.1:8000 <you>@<server>`.

## The 4 screens

Press `1`, `2`, `3`, `4` to switch.

### 1 · Flags — "what is on, where?"

One table: every flag in the project, and whether it is on (`● on`) or off (`○ off`) in each
environment. Pick a flag and an environment, press `space` to flip it, or `e` to change its value.
**Nothing changes until you confirm** — flagtop first shows "off → on" and asks `y` / `n`. Changing
Production shows a red warning.

### 2 · Diff — "why does it work in Staging but not in Production?"

Shows **only the flags that are set differently** in two environments.

Example: the team tested the new checkout in Staging and it works, but real users still see the old one.
The Diff screen shows one line: `new_checkout   Staging: on   Production: off`. Someone forgot to switch
it on. Press `p` ("promote") to copy Staging's setting to Production, after a confirmation.

### 3 · Stale — "which flags can we delete?"

Flags are meant to be temporary. Once a feature is fully launched (or cancelled), the switch is just
clutter in the code. Teams rarely clean them up, and old forgotten switches can cause real accidents.

flagtop gives every flag a **cleanup score from 0 to 100**. Higher = safer to delete. It adds points for
each sign that the flag is no longer needed:

| Sign | Points | Why it matters |
|---|---|---|
| On in every environment, same value | +45 | The feature is fully launched. The switch does nothing anymore. |
| Off in every environment | +40 | The feature was abandoned. Its code never runs. |
| Nobody changed it for 30+ days | +15, up to +30 at 60+ days | Nobody is using the switch. |
| Not found anywhere in your code | +25 | Only checked if you point flagtop at your code (`--code .`). |

Example: `search_autocomplete ■■■■□ 75` = on everywhere (+45) and untouched for 110 days (+30).
It is very likely safe to remove the switch and keep the "on" code.

Never listed: flags younger than 14 days, flags with special per-user rules, and flags tagged
`permanent` or `kill-switch` (emergency off-switches that are meant to stay forever).
Press `x` to archive (hide) a flag. Archived flags can be restored in Flagsmith.

**Press `R` to remove a flag from your code.** This needs `--code <folder>` and Claude Code or Codex.
flagtop writes the instruction for the assistant and shows it highlighted above the ask box. It says which
code to keep, and lists where the flag is used. Nothing is sent until you press `enter`
(`e` lets you change the text first, `esc` cancels). When the assistant is done, flagtop shows the
`git diff` and asks whether to archive the flag in Flagsmith. Undo the code change with `git checkout .`.

### 5 · Changes — "what changed, and can I undo it?"

Every time flagtop loads data (every 30 seconds, or when you press `r`), it compares the new data with the
previous load. Each difference is a change, wherever it was made: in flagtop, on the Flagsmith website, by
an AI assistant or by a script. The Changes screen lists them, newest first:

```
  WHEN  FLAG                ENV       CHANGE
▸ 2m    new_checkout_flow   Prod      on → off
  1h    rate_limit_v2       Staging   "100" → "500"
```

Select a change and press `u` to undo it. flagtop shows a preview first ("Production: off → on") and warns
when the flag has changed again since. A cell that just changed in the Flags screen lights up for 2 seconds.

The list is saved (up to 500 changes per project), so changes made while flagtop was closed appear at the
next start. `flagtop changes --json` gives the same list to scripts and assistants.

Limits: flagtop only sees the result of each load, so it can't show who made a change, and two changes to
the same flag between two loads appear as one. Flagsmith's own change history (audit log) returned no
entries on our free self-hosted server, so flagtop doesn't rely on it.

### 4 · Experiments — "which version won?"

An **experiment** (A/B test) shows different versions to different users and measures which one does
better, e.g. which headline gets more sign-ups.

flagtop shows, for each version, how many users saw it, how many did the thing you are measuring, and
the **win probability**: how likely it is that this version is truly the better one (calculated by
Flagsmith). flagtop only says "winner" at **95 % or more**. Below that it says "no clear winner yet",
because calling a winner too early is the most common A/B-testing mistake.

### Ask panel — "just ask"

Under the details on the right there is an **ask box**. Press `c`, type a question
("is it safe to remove this flag?"), press `enter`. flagtop sends it to the **Claude Code or Codex
already installed on your machine** and shows the answer as it streams in, including the flagtop
commands it ran (`$ flagtop stale …`). flagtop does not write any of the answer; it only passes along
which screen and flag you are looking at.

- Follow-up questions continue the same conversation. `esc` stops an answer or leaves the box,
  `ctrl+l` clears it.
- Commands in the box: `/clear` (new conversation), `/model haiku` (faster, cheaper model; `/model default`
  to go back), `/help`. The assistant runs in one-shot mode where its own interactive commands don't
  exist, so flagtop handles these itself; any other `/command` is sent to the assistant as text.
- Long answers scroll: mouse wheel over the panel, or `PgUp` / `PgDn` (`Shift+↑/↓` for one line)
  while typing. Text above or below the view fades out at the edges. (The mouse is captured for the
  wheel, so hold `Shift` while dragging to select text, e.g. to copy a command.)
- It uses your own Claude / Codex account. A typical answer takes 10–40 s; with Claude Code we saw
  about $0.20–0.26 per question.
- In `--demo` mode the assistant's own flagtop commands also use the demo data. They read the same
  demo flags, but a change the assistant makes is not shown in your dashboard (each flagtop process
  keeps its own in-memory demo data).
- Pick the assistant with `flagtop --ask-with codex` (or `claude`, `off`), or `FLAGTOP_AGENT`.
  Default: Claude Code if installed, otherwise Codex.
- **Full access:** the assistant can do anything Claude Code / Codex (not tested) can do when you run
  it yourself: run any command, read and edit files in the folder you started flagtop from. The panel
  title says "full access". Start flagtop with `FLAGTOP_ASK_READONLY=1` to limit it to `flagtop`
  commands ("read-only").

## Keys

| Key | Does |
|---|---|
| `j` / `k` or arrows | move down / up |
| `1`–`5` | switch screen |
| `/` | search (`checkout`, `tag:growth`, `off:prod`) |
| `space` | flip a flag on/off (Flags screen) |
| `e` | change a flag's value (Flags screen) |
| `a` / `b`, `s`, `p` | pick environments, swap them, copy A → B (Diff screen) |
| `R` | remove a flag from the code with Claude (Stale screen) |
| `x` | archive a flag (Stale screen) |
| `u` | undo a change (Changes screen) |
| `c` | ask Claude Code / Codex about what is on screen |
| `r` | refresh now (it also refreshes by itself every 30 s) |
| `P` | switch project |
| `?` | help · `q` quit |

## How an AI assistant uses it

flagtop is a normal terminal command. Coding assistants such as Claude Code, Cursor or Codex can
already run terminal commands, so they can run flagtop like a developer would. Nothing extra to host.

**How the assistant knows flagtop exists:** we ship an **Agent Skill**,
[`skills/flagtop/SKILL.md`](../skills/flagtop/SKILL.md). A skill is a short instruction file the
assistant loads automatically when the user's request matches its description ("which flags can we
remove?", "why is staging different from prod?"). It tells the assistant which command answers which
question and the safety rules. The skill is built into flagtop; install it once:

```sh
flagtop skill install                # Claude Code + Codex, for all your projects
flagtop skill install --agent codex  # just one of them (claude | codex)
flagtop skill install --project      # just this repo, so teammates who clone it get it too
```

| Assistant | Installed to | In a repo (`--project`) |
|---|---|---|
| Claude Code | `~/.claude/skills/flagtop/` | `.claude/skills/flagtop/` |
| Codex | `~/.agents/skills/flagtop/` | `.agents/skills/flagtop/` |

Both pick it up in their next session. Other assistants: `flagtop skill print >> AGENTS.md`
(or paste it into their rules file). An assistant without
the skill can still discover everything by running `flagtop schema`, which lists every command, option
and error code in one reply.

**What happens in practice:**

```
You:        Which flags can we clean up?
Assistant:  runs  flagtop stale --code . --json
            → "search_autocomplete is on everywhere and unused for 110 days; billing_annual_first
               is off everywhere …  Want me to remove search_autocomplete from the code?"
```

**Why not just call Flagsmith directly?** The assistant would have to download every flag from every
environment and compare them itself. For "what differs between Staging and Production" that was about
4,000 tokens (the word pieces AI models read and are billed by) versus about 173 with flagtop, and
flagtop's answer is computed, so the assistant can't miscount.

**Safety:** any command that changes something must first run with `--dry-run`, which shows the plan
and changes nothing. Without an explicit `--yes`, flagtop refuses and replies with the exact command to
confirm. The skill tells the assistant to show that plan to you and wait for your approval, especially
for Production.
