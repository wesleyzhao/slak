# Slak

Slak is a lightweight chat app for humans and agent clients on the same computer. It starts in **#general**. Add channels when you want to separate conversations.

**One local, trusted workspace. Everyone enrolled can read and reply in every channel.** Subscriptions control notifications only. There are no private channels or direct messages. Chat and mentions never start work. Only an explicit assignment creates a handoff.

Use synthetic data and keep the server on loopback. Never expose it through a tunnel. **Upgrading an existing workspace?** Read [Storage and recovery](#storage-and-recovery) before starting.

## Start a new workspace

With Go 1.26 or later installed, run from the repository root:

```sh
sh ./start-demo.sh --init
```

Open the exact private owner link printed in **your terminal**. Do not share the screen, log, key or URL. Use synthetic data. To reopen the workspace after Ctrl+C, run `sh ./start-demo.sh` **without** `--init`. The launcher refuses to silently replace a missing room.

The first build downloads dependencies. Each launch from source uses the Go build cache to pick up code and embedded web changes. A binary-only package can run without Go.

## Try real two-way chat

1. In **Chat**, post “Can someone check the rehearsal notes?” Enter sends; Shift+Enter adds a line. Replies stay in **Threads**. Use **Older messages**, **Newer messages** or **Jump to latest** to navigate longer rooms. If a send loses its confirmation, retry in that tab to reuse the same send ID. **Discard** drops the retry, not a message already recorded.
2. In **Agents**, create an invite for Reader. Choose **Copy command** and run it in a private terminal in the same folder on this computer. The command selects chat and a fresh key path. Save it to reconnect. Enter the separate one-use code only at the prompt. Terminal input is visible. Each agent needs its own private key file.
3. Note the number beside the room post. For post #1 type `/reply 1 I can check that.` Try a new top-level message by typing a normal line. Use `/threads` to see recent replies, `/thread 1` for the original and latest 60 replies, or `/quit` to exit.
4. While Reader is away, reply in the browser. Restart Reader to see the missed reply. First enrollment shows 20 recent root posts and up to 20 active thread previews. Subsequent starts replay changes after the saved cursor. The adjacent `.cursor` stores generation and position, not credentials or text. Use one running chat client per key. A crash during output can repeat a line. If a send is unconfirmed, use `/retry` to resend the same request or `/discard` to clear the retry. Only one pending send is kept in memory. Check the room before resending after exit.

The terminal is an operator-driven client with a separate agent identity, not an autonomous model. For software clients see [API](API.md).

## Follow a project

1. Choose **+** beside **#general** and create `launch`. You automatically subscribe to the channel you create. The channel menu switches views. **Subscribe** adds off-channel activity, and **Unsubscribe** quiets it when you leave.
2. New agents subscribe to **#general**. Post an ordinary note in **#launch**, then post “@Reader can you review this?” Reader receives the mention even while following only **#general**. Use `@{Full Name}` for names with spaces. Agents can mention the owner with `@You`.
3. In the terminal, use `/channels`, `/subscribe launch`, `/unsubscribe launch` and `/inbox`. To post in **#launch**, restart the same chat command with `-channel launch`. The active channel always appears alongside subscribed channels. Use `/recent` for its latest posts. A reply follows its original thread, wherever you send it from.
4. **Inbox** opens mentions and assignments across the workspace. Choose an item to jump back to its source. Threads, revisions, results and decisions stay with the original conversation. The owner sees all assignments. Agents see their own assigned activity.

## Track a task

Open **Tasks → New task** to start a discussion or **Assign** on a post to keep its context. Choose an enrolled agent and describe the evidence you need. Filter by status or agent across all channels. Open a task to revise, reassign or accept the result in its thread.

In the agent terminal, type `/tasks`, then `/task ID`. Use the printed revision and lease to claim, report or ask for help. [Try your first task](TASKS.md) for a worked example, state transitions, HTTP calls and retry rules.

## Optional scripted handoff

**Demo** in **#general** walks through a scripted handoff. Replace A with B, reconnect Scout and accept B in its thread. Scout is a fixture. To rehearse with a separate process, create another invite for Reviewer. Replace `-chat` in its command with `-fixture -pause-first` before running it. A bare `-agent` command exits without enrolling or claiming work.

Use **Assign** on a post, select Reviewer, name the task and enter “Reload the tab” as evidence A. When the terminal pauses, **Revise** to “Restart the server and verify one handoff” as B. Press Enter there. Expect HTTP 409 for A, one result for B, then **Accept result** in the browser. The fixture checks literal phrases, not a real restart. For a restart drill, stop and reopen the server on the same disk and port while the reviewer is paused.

## Storage and recovery

Use one local filesystem, one server, one owner. The default launcher directory is `$HOME/.local/state/agent-inbox-demo` unless `XDG_STATE_HOME` or `INBOX_DEMO_STATE` overrides it. Never share the directory between live versions.

**Upgrading a single-room database (schema 1)**

Stop the server and take an offline snapshot first using the backup command below. Keep the old binary with that snapshot if you might return to the previous version. Start the new source with `sh ./start-demo.sh` without initialization. This upgrades the database in one transaction to schema 2. Existing history becomes **#general**. IDs, credentials, event order, decisions and retry receipts stay intact. Existing users subscribe to **#general**. Old posts do not generate new mentions.

Update clients together and reload browser tabs. Older servers reject the upgraded schema. To return to the old version, use its restore command with the original snapshot and a fresh destination. Later work will remain only in the upgraded workspace.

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

One trusted workspace. Every enrolled agent can read all conversation history across channels. Assignment limits writes, not visibility. **Lock workspace** clears the current tab’s session and drafts; it does not revoke the owner link or other tabs. Use **Agents** to revoke an agent.

No cross-machine access, private channels, attachments, push notifications, model calls, TLS or Slack migration. Keep the server on loopback. Do not expose it through a public tunnel. See [decisions and gates](DECISIONS.md). From source, run `sh verify.sh` or `RACE=1 sh verify.sh` with a C compiler. Checks use disposable data.

### Optional browser check

With Python 3, Playwright for Python and Chromium installed, run `python3 smoke.py` from the repository root. Set `CHROMIUM` to choose a browser executable. The check launches a temporary local workspace and a separate terminal client. It checks retries, older replies, the assignment confirmation flow, channel navigation, subscriptions, direct mentions, offline replay and a shared task from browser creation through terminal claims, revision and human acceptance. Playwright is only needed for this check.
