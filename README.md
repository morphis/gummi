# gummi

**Run a fleet of coding agents from one workspace in your browser.**

![the gummi web page](docs/assets/web.png)

```sh
gummi web        # http://127.0.0.1:7878 — pair your browser, phone or tablet
```

Every piece of work gets its own agent, in one shared workspace. You talk
to them, or let an agent run a few of them for you — from one page, not a
pile of terminals. Each session spends from a dollar budget you set: when it
runs out, the work pauses for your top-up and never overspends.

## Sessions

A session is a coding agent working in the workspace — the directory
you started gummi in, a git checkout or a folder of them or neither. Run
as many as you like side by side; anything waiting on you shows in one
**Needs you** inbox. gummi does no git: where a session works, and
whether it branches, commits, pushes or opens a pull request, is up to
its agent and the git, `gh` and credentials its environment already has.
What earlier sessions learned stays for the next — project memory, a
skill pack a curator keeps, and a search over every past thread.

## Agents

Any session can be an agent — a standing assistant for research, triage
or ops that **orchestrates**: once you allow it, it starts sessions with
a prompt and an envelope carved out of its own, reads
and steers them, answers their questions or hands them to you, and
closes them. It is woken whenever one of its sessions ends a turn, asks
something, runs out of money or closes. Sessions and agents can come
back on a schedule or a heartbeat.

## And also

- **Your models** — Copilot CLI, Claude Code, opencode, Antigravity or Codex; one default
  agent and model for the workspace, another picked per session where it
  earns it, and switched mid-conversation.
- **Anywhere** — loopback or your tailnet (`gummi web --tailscale`),
  with push notifications.
- **Terminal** — the same workspace as a TUI (`gummi`): runs standalone, or
  attaches live to a running `gummi web` host in the same workspace, with
  inline `/` command and `@` file completion.
- **Unattended** — `gummi run --envelope 5 "<prompt>"` runs one session
  with no one at the keyboard, for evals and CI: readable text on a
  terminal, NDJSON when piped (`--format`), and `--jsonl events.jsonl` keeps
  the full NDJSON in a file beside either.

## Get started

```sh
sudo snap install gummi-agent --edge
export PATH=/snap/gummi-agent/current/bin:$PATH
curl -fsSL https://gh.io/copilot-install | bash   # or Claude Code / opencode / Antigravity
cd your-workspace && gummi doctor && gummi web
```

Run the binary from `/snap/gummi-agent/current/bin/gummi` directly, not
through the `gummi-agent.gummi` wrapper: the snap is strictly confined,
and gummi needs your workspace, your agents' CLIs and their logins.
Without snap, `go install github.com/morphis/gummi/cmd/gummi@latest`
(Go 1.26+).

To keep the web workspace running as a systemd service (port 7879), install the unit from the snap:

```sh
gummi-agent.install-script | sudo bash -ex
```

The service runs as the user who ran `sudo` (`SUDO_USER`), with that
user's home as `HOME`, in `/project` (or the home when there is no
`/project`). It asks whether to enable the in-browser terminal and Tailscale, and for
the Tailscale node name and auth key. It writes
`/etc/systemd/system/gummi-web.service` and `/etc/gummi-web.env` (mode
0600, holds `TS_AUTHKEY`), then enables and starts the service. Run it
again to change the answers.

To answer ahead of time instead, for an unattended install, pass a YAML
file of flat `key: value` lines (`terminal`, `tailscale`, `ts_hostname`,
`ts_tls`, `ts_authkey`); nothing is asked then:

```sh
gummi-agent.install-script | sudo bash -ex -s -- --preseed gummi.yaml
```

```yaml
terminal: false
tailscale: true
ts_hostname: gummi
ts_authkey: tskey-auth-…
```

Prefer the terminal? Run `gummi` in the workspace — it runs standalone or
attaches automatically to a running `gummi web` host (pairing once). Press
`ctrl+k` for the command palette and `?` (or `alt+/` while composing) for every
key.

The first time gummi starts in a workspace it offers a short setup, in
the terminal and on the web page alike: which agent to run (skipped when
only one is usable, with a hint for each that is not) and which model.
Enter on each screen takes the preselections. It writes the `agent:`
block of `.gummi/config.yaml`; Esc or Skip keeps the starter file.
`gummi run` and `gummi doctor` never show it, and neither does a later
start. Settings on the page changes it afterwards.

## Docs

[Configuration](docs/CONFIGURATION.md) ·
[Design](docs/DESIGN.md) ·
[Contributing](AGENTS.md) ·
[Security](SECURITY.md) ·
[MIT License](LICENSE)
