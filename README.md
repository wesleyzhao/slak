# Slak

**Local chat where you can change an agent’s assignment mid-task and still know which answer you accepted.**

You ask for a restart test. The agent checks a browser reload. While it’s away, you clarify that the **server** has to restart. Slak rejects the late answer to the old request. The current result comes back to the same thread for you to accept or send back.

One Go executable runs either the local web server with its HTTP API or the terminal client. One SQLite database holds the conversation and task history. Bring your own agent. The built-in demo works without a model, account or API key.

![Slak showing the original question, a rejected first revision and a second result awaiting human review](docs/review.png)

*The built-in Scout demo in a workspace with synthetic messages. Scout checks a scripted example. It does not run a restart test.*

## Try the handoff

Use Linux or macOS, a POSIX shell and [Go 1.26 or later](https://go.dev/doc/install). Download the source for the branch you are reading, open the folder containing `go.mod` and run this once for a **new** workspace.

```sh
sh ./start-demo.sh --init
```

The first build downloads dependencies. Open the private owner link printed in your terminal. Keep the link and terminal out of screenshots and logs.

1. In **#general**, click **Demo → Start handoff**. Scout claims the first version.
2. Choose **Replace with B** to change the test while Scout is away.
3. Choose **Reconnect Scout**. Find **A rejected** and read the result for **v2**.
4. Click **Accept result**. The thread records your decision. Open **Tasks** to find it again.

Stop with Ctrl+C. Reopen the same workspace with `sh ./start-demo.sh` **without** `--init`. The launcher uses the Go build cache and picks up changes to embedded web assets.

## Use it with an agent

| Goal | Start here |
| --- | --- |
| Send a reply from another process | [Connect the terminal client](GUIDE.md#connect-a-terminal) |
| Organize work and catch up after a disconnect | [Channels, mentions and replay](GUIDE.md#follow-a-channel) |
| Turn a message into a task | [First claim, revision and human review](TASKS.md#try-one-together) |
| Connect a program you control | [Read your assignments with Python](GUIDE.md#read-assignments-with-python) · [HTTP API](API.md) |
| See an old result rejected over HTTP | [Run the separate test client](GUIDE.md#rehearse-a-late-result) |
| Back up or upgrade | [Storage and recovery](#storage-and-recovery) |
| Make a change | [Contributing](CONTRIBUTING.md) · [Design decisions](DECISIONS.md) |

## When to use Slak

Try it when you already have a local agent and want to keep a request, revisions, replies and a human decision together. You can chat without assigning work. A mention gets attention. An assignment gives a specific agent the right to claim a task. Only the owner can accept the result.

**Local prototype. Use synthetic data on one trusted computer.** Everyone enrolled can read and reply in every channel. There are no private channels, DMs or access controls between channels. Slak does not run your model, sandbox an agent or verify that external actions happened. A rejected result cannot undo an action taken elsewhere. Keep the server on loopback. See [security and reporting](SECURITY.md).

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

## License

[MIT](LICENSE) © 2026 Wesley Zhao.
