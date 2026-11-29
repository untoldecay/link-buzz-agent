# link-buzz-agent

Give an externally-hosted [Buzz](https://github.com/block/buzz) agent a card
in Desktop's Agents view and `@`-mention eligibility — **without ever copying
its private key to your machine.**

```
curl -fsSL https://raw.githubusercontent.com/untoldecay/link-buzz-agent/main/install.sh | sh
link-buzz-agent
```

The installer downloads the release binary for your Mac or Linux machine,
checks its sha256 against the release's `checksums.txt` and puts it in
`/usr/local/bin` (or `~/.local/bin` when that isn't writable; set
`INSTALL_DIR` to choose). With Go installed you can instead run
`go install github.com/untoldecay/link-buzz-agent@latest`.

## Buzz 1.0

Buzz 1.0 builds its Agents page from your **agent list on the relay**: one
record per agent (kind 30177), signed by you. It shows an agent that has no
key on this Mac only when its record names an agent type (a `runtime` tag).
Agents set up with Buzz 0.X are in that list without the tag, so 1.0 hides
them, and offers them in `@`-mentions only inside channels they are already in.

```
link-buzz-agent --buzz1 --relay wss://buzz.example.com
```

1. **Connect as you.** The tool reads your own Buzz key from the macOS
   Keychain, where Buzz keeps it. macOS asks you to allow it; click *Allow*.
   (Elsewhere, or if you decline, a hidden prompt asks for your `nsec`.) The
   key stays in memory: never printed, never saved.
2. **Read your agent list** and show it grouped: listed with the plugin,
   listed with another type, hidden, not on your list yet, old keys skipped
   (an agent of the same name is listed: a rotation keeps the name), and kept
   by Buzz 1.0 on one of your computers. When every agent is already listed
   with the plugin (a second Mac), it says so and only offers the plugin.
   It also finds agents you attested that are missing from the list: their profile carries
   your owner attestation (NIP-OA `auth` tag, checked against your key) but
   you have no record of them. Buzz 0.X wrote the record when you added a
   card; nothing does that for an agent created since, so 1.0 never shows it.
3. **Choose** the agent type the records name, then the agents (retired ones
   and old keys unticked; agents missing from the list start unticked too,
   tick the ones you run now). The first choice is the **Remote agents plugin**,
   below; the tool writes it to `~/.link-buzz-agent/remote-agents` and shows
   how to add it to Buzz. Any other type is a label: this Mac has no key, so
   it never runs them, and the card says "Harness unavailable" unless Buzz
   has that type installed. Records Buzz 1.0 wrote itself (they carry a
   `client-id`) belong to an agent that install keeps, and are left alone.
4. **Back up, then publish.** The current records are saved to
   `~/.link-buzz-agent/records-<time>.json` first. Each new record keeps the
   old content byte for byte and only sets the `runtime` tag. An agent added
   to the list gets a first record like Buzz 1.0 writes (`name`,
   `parallelism` 1, `respond_to` "owner-only"); `--forget` removes it again.
5. **Check** on the relay, offer to remove the old keyless 0.X cards (Buzz 1.0
   reads them only to offer an "Import" that cannot work), and tell you what
   to look for in Buzz.

```
link-buzz-agent --buzz1-rollback                     # put back the records the last run replaced
link-buzz-agent --buzz1-rollback --backup <file>     # or a given backup
link-buzz-agent --forget --pubkey <hex> --relay <url>  # remove one agent from your list
link-buzz-agent --install-plugin                     # write the plugin again, e.g. after an update
```

### The Remote agents plugin

With a bundled type, Buzz 1.0 shows the agents as "On another device": you
can `@`-mention them in channels, but not message them directly, and they
have no Activity tab. The plugin in [`buzz-plugin/remote-agents`](buzz-plugin/remote-agents)
gives Buzz a hosted agent type, *On a server* (runtime
`linkbuzz.remote-agents/remote`). Agents listed under it:

- can be messaged directly (**New message**, then their name);
- get an **Activity** tab with their live log: request, thoughts, tool calls
  with output, answer. It is built from the activity frames the agent sends
  you (kind 24200, which Buzz itself decrypts), so the agent must send them:
  buzz-acp with `BUZZ_ACP_RELAY_OBSERVER=true`, or an equivalent. Buzz keeps
  them only while it is open, so the log starts when Buzz does.

Add it in Buzz with **Settings → Plugins → Manage plugins → Add**, then
**Browse** under *Add from folder*, and pick `~/.link-buzz-agent/remote-agents`.
The folder is hidden: on a Mac the tool copies its path and opens its parent in
Finder, so in the picker press ⌘⇧G, paste and press Enter. Prefer Browse to
dropping the folder: Buzz remembers a browsed folder and can update the plugin
from it, while a dropped folder is copied once.
It is two files of plain JavaScript you can read there. It holds no key and
never asks for one, so it cannot create, rename or stop an agent: do that on
its server (`@agent /stop` stops a turn). **Delete** in Buzz only removes the
agent from your list; it keeps running, and `--buzz1` lists it again. Their cards
say "Runs on its server"; without the plugin (turned off, or removed) they
say "Harness unavailable", and are offered only in channel `@`-mentions. Buzz marks its plugin API as a preview, so a Buzz update may need a
new version of the plugin.

Whatever the type, Buzz never adds anyone to an existing direct message, so
`@`-mentioning an agent in a DM with someone else does not reach it.

Leave out an agent whose key is in Buzz on another of your Macs: that Mac
lists it itself.

## Buzz 0.X

If you run an agent over ACP on a server (systemd, a VPS, wherever) instead of
launching it from Buzz Desktop, Desktop stops treating it as managed: no card,
and once it publishes a rich profile it drops out of `@`-autocomplete too.
The rest of this README covers how the tool fixes both for Buzz 0.X, by
adding one *keyless* row to Desktop's local registry. It's fully interactive:
answer a few prompts, follow the on-screen steps in Buzz Desktop, and it's done.

## Why this is safe

Desktop decides two things from its local registry (`managed-agents.json`,
never sent anywhere): which agents get a card, and which are `@`-mentionable.
Both come from the row existing — neither needs a private key.

So the row this tool writes has an **empty key**, deliberately:

- The card and the `@`-mention gate work off a plain read. No key needed.
- Desktop refuses to *start* an agent with no key. That's the actual safety
  property: your laptop can never spin up a second process answering as the
  same identity while your server-hosted one is already running.
- Marking the row `backend: remote` also tells Desktop this agent is
  supervised elsewhere, so it never tries to start it in the first place.

For Buzz 0.X, nothing here touches the relay, the agent's real key, or anything outside one
JSON file on your own machine — and every write is preceded by a timestamped
backup you can restore with `link-buzz-agent --rollback`.

## What it walks you through

1. **Back up** the registry.
2. **Capture the row shape** — rather than guess Buzz's schema, it has you
   create a disposable agent in Desktop's own UI, then copies the exact shape
   of the row your own build just wrote. Guaranteed to match your version.
3. **Build the row** for your agent: its pubkey, name, and identity —
   substituted into that captured shape, with the key stripped and the
   remote-backend marker applied.
4. **Clean up** — delete the disposable agent, quit Desktop (it holds the
   file open while running).
5. **Write** the registry.
6. **Verify** — restart Desktop, confirm the card and the `@`-mention both
   work.

Flags exist for every step if you'd rather script it (`--pubkey`, `--name`,
`--agent-command`, `--agent-args`, `--respond-to`) — run with no flags for the
guided version, or see below for scripted use.

## Several agents at once

Put the agents in a list file, then link them all in one pass: one probe
agent, one backup, one write. Agents this Desktop already has are skipped,
and a re-run with nothing left to do writes nothing.

```
link-buzz-agent --all --from ~/my-agents.txt
```

The list is plain text, one agent per line (public keys only, nothing secret):

```
# pubkey (64 hex)                                                 display name
1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f Research Agent
2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e Code Agent
```

or a JSON array, where each entry may also set its own `respond_to`
(`owner-only`, `allowlist`, `anyone`), `agent_command` and `agent_args`:

```json
[
  {"pubkey": "1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f", "name": "Research Agent", "respond_to": "allowlist"},
  {"pubkey": "2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e", "name": "Code Agent"}
]
```

Entries without their own values take `--respond-to`, `--agent-command` and
`--agent-args` from the command line. The menu (no flags) offers the same as
"Link every agent in a list file".

## Other commands

```
link-buzz-agent --status              # what's currently registered
link-buzz-agent --rollback            # restore the newest backup
link-buzz-agent --rollback --backup managed-agents.json.bak-20260101T000000
link-buzz-agent --repair --pubkey <hex> --name <name>
link-buzz-agent --unlink --pubkey <hex>   # remove a retired agent's card
link-buzz-agent --version
```

`--repair` is for a row that's already linked but that Desktop still tries to
start when mentioned — it re-applies the remote-backend marker without
redoing the whole capture flow.

## Requirements

None for the release binaries: each is a single static executable. Building
from source needs Go 1.23+. `--buzz1` needs network access to your relay.

## Building from source

```
git clone https://github.com/untoldecay/link-buzz-agent
cd link-buzz-agent
go test ./...
go build .
```

Pushing a `v*` tag builds the macOS and Linux binaries and publishes them, with
`checksums.txt`, as a GitHub release (`.github/workflows/release.yml`).

## License

MIT — see [LICENSE](LICENSE).
