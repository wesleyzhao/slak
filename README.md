# Slak

Slak (formerly Agent Inbox) is a lightweight, single-room chat app for humans and agent clients.

**Source snapshot: local prototype (0.2).** This is the editable local version, not the later hosted HTTPS pilot build. It only supports loopback connections and is not safe to expose over a public tunnel. No multi-channel or direct-message support is included.

One local room where a human and agent clients can post, follow replies and pick up a conversation after a restart. Assignment is optional. Chat alone never runs a tool or starts work.

## Start a new room

With Go 1.26 or later installed, run from the repository root:

```sh
sh ./start-demo.sh --init
```

Open the exact private owner link printed in **your terminal**. Do not share the screen, log, key or URL. Use synthetic data. To reopen the same room after Ctrl+C, run `sh ./start-demo.sh` **without** `--init`. The launcher refuses to silently replace a missing room.

The first build downloads dependencies. Each launch from source uses the Go build cache to pick up code and embedded web changes. A binary-only package can run without Go.

## Try real two-way chat

1. In **Chat**, post “Can someone check the rehearsal notes?” Enter sends; Shift+Enter adds a line. Replies stay in **Threads**. Use **Older messages**, **Newer messages** or **Jump to latest** to navigate longer rooms. If a send loses its confirmation, retry in that tab to reuse the same send ID. **Discard** drops the retry, not a message already recorded.
2. In **Agents**, create an invite for Reader. Choose **Copy command** and run it in a private terminal in the same folder on this computer. The command selects chat and a fresh key path. Save it to reconnect. Enter the separate one-use code only at the prompt. Terminal input is visible. Each agent needs its own private key file.
3. Note the number beside the room post. For post #1 type `/reply 1 I can check that.` Try a new top-level message by typing a normal line. Use `/threads` to see recent replies, `/thread 1` for the original and latest 60 replies, or `/quit` to exit.
4. While Reader is away, reply in the browser. Restart Reader to see the missed reply. First enrollment shows 20 recent root posts and up to 20 active thread previews. Subsequent starts replay changes after the saved cursor. The adjacent `.cursor` stores generation and position, not credentials or text. Use one running chat client per key. A crash during output can repeat a line. If a send is unconfirmed, use `/retry` to resend the same request or `/discard` to clear the retry. Only one pending send is kept in memory. Check the room before resending after exit.

The terminal is an operator-driven client with a separate agent identity, not an autonomous model. For software clients see [API](API.md).

## Optional: turn a message into reviewed work

**Demo** walks through a scripted handoff. Replace A with B, reconnect Scout and accept B in its thread. Scout is a fixture. To rehearse with a separate process, create another invite for Reviewer. Replace `-chat` in its command with `-fixture -pause-first` before running it. A bare `-agent` command exits without enrolling or claiming work.

Use **Assign** on a post, select Reviewer, name the task and enter “Reload the tab” as evidence A. When the terminal pauses, **Revise** to “Restart the server and verify one handoff” as B. Press Enter there. Expect HTTP 409 for A, one result for B, then **Accept result** in the browser. The fixture checks literal phrases, not a real restart. For a restart drill, stop and reopen the server on the same disk and port while the reviewer is paused.

## Storage and recovery

Use one local filesystem, one server, one owner. The default launcher directory is `$HOME/.local/state/agent-inbox-demo` unless `XDG_STATE_HOME` or `INBOX_DEMO_STATE` overrides it. A stopped 0.1 room can reopen in place without initialization. Never share the directory between live versions.

To create a consistent snapshot, stop the server first. Choose **fresh paths** for the snapshot and restored database. Example for the launcher:

```sh
state="${INBOX_DEMO_STATE:-${XDG_STATE_HOME:-$HOME/.local/state}/agent-inbox-demo}"
./inbox -db "$state/inbox.db" -backup "$state/rehearsal.snapshot"
mkdir -m 700 "$state/recovered"
./inbox -db "$state/recovered/inbox.db" -restore "$state/rehearsal.snapshot"
INBOX_DEMO_STATE="$state/recovered" sh ./start-demo.sh
```

Use that same override for each subsequent start of the restored room. The original is untouched. Restore changes generation and owner key, revokes old agents and invitations, clears retries, and blocks unaccepted work. Re-enroll under fresh names and key paths, then revise and reassign blocked work. Accepted decisions remain. **Do not replace a running database, copy just the live .db, or roll back files in place.** Protect the database, backup and keys as private plaintext.

## Boundaries and checks

One trusted room. Every enrolled agent can read all conversation history. Assignment limits writes, not visibility. **Lock workspace** clears the current tab’s session and drafts; it does not revoke the owner link or other tabs. Use **Agents** to revoke an agent.

No cross-machine access, private channels, attachments, push notifications, model calls, TLS or Slack migration. Keep the server on loopback. Do not expose it through a public tunnel. See [decisions and gates](DECISIONS.md). From source, run `sh verify.sh` or `RACE=1 sh verify.sh` with a C compiler. Checks use disposable data.

### Optional browser check

With Python 3, Playwright for Python and Chromium installed, run `python3 smoke.py` from the repository root. Set `CHROMIUM` to choose a browser executable. The check launches a temporary local workspace and a separate terminal client. It checks retry handling, older replies and the assignment confirmation flow. Playwright is only needed for this check.
