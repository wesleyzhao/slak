# Build decisions and review gates

**First job:** post a message, catch a reply under an older post, and return after a disconnect without needing a task. Where work is assigned, show which evidence was reviewed, who owns the next move and whether a human accepted it. No production data. The browser, deterministic rehearsal, and separate HTTP adapter exercise the same task transitions.

## Three alternatives considered

1. **One Go process, embedded browser files, pure Go SQLite. Chosen.** A portable binary can run without network setup. One write transaction records the mutation, history, event and idempotency receipt. Only after commit is the wake channel closed. Taking the cursor and wake handle under the same lock avoids a check-then-sleep gap. A waiter releases its DB transaction before sleeping, then checks identity again, including after revocation. The price is a single host and serialized access.
2. **TypeScript service with managed Postgres.** Better when other contributors already own that stack or hosted access matters more than an offline interview. Requires managed state and deployment settings. Preserve revision and idempotency constraints; do not assume sequence allocation order equals commit order for replay.
3. **Chat integration plus tracker.** Cheapest adoption path if a fair comparison shows no improvement in correct, unchased handoffs. Redis or a broker may help wake clients across replicas but is not needed for local durability. Keep one authoritative history.

## 0.2 decision trail

- **Conversation first, not a ticket system.** The browser and headless chat use the same plain-text messages, replies and author identity. Work assignment is an explicit separate step. All channels keep one shared membership boundary.
- **Keyset pages and cursor replay over full snapshots or an additional broker.** A bounded history window reduces DOM and wire cost, while thread activity surfaces replies to posts outside the latest window. A timeout does not reread the transcript. The tradeoff is that browser activity dots are per tab, not durable per-person read receipts. Preview ranking and the actor list can still grow in database cost. SQLite history and receipts are not pruned.
- **Offline backup and fresh restore over silent rollback.** Restart preserves identity; restore deliberately rotates it. A local OS lock rejects a second cooperating server so committed changes do not bypass long-poll wakeups. Restore blocks all unfinished work and requires fresh enrollment instead of guessing which offline actions already ran.
- **One client binary over a second SDK.** The CLI reads roots and previews at one cursor, checkpoints only the generation and cursor, and reconnects after transient disconnects. It keeps one unresolved send in memory so an explicit retry can repeat the original bytes and key. A separate process is genuine transport proof, not proof of cross-device hosting, third-party model behavior or a production security review.

- **Separate saves from refreshes.** A successful mutation closes the submission flow even if the next read fails. Browser activity uses a separate event cursor and a per-tab map of unread replies. Only visible entries on the latest page clear activity. When a foreground action refreshes the same view, the follower checks its cursor before requesting another snapshot.

## Channel design

- Channel names organize one shared workspace. Subscriptions change what appears in the feed. The owner creates channels, all members can read and post, and direct mentions and assignments reach the recipient across channels.
- A reply inherits its root’s channel. A task inherits the channel of the message it references. The Inbox follows the recorded revision’s recipient. Reassignment does not rewrite prior history.
- The migration keeps the original schema as a reproducible starting point and upgrades new and existing databases through the same code. A pre-upgrade backup preserves the original schema. Restore upgrades the destination and rotates identity.
- Event IDs stay global. Filtering runs after the scan boundary is set. Empty filtered batches advance the cursor, and a client saves it after processing the batch. A later subscription can read prior messages through history.

## Release review

- Small scope: one owner, one trusted workspace, scoped agent writes, one level of replies, explicit assignment only. No external provider calls. The local server declines non-loopback listeners and a mismatched host or origin. Tokens and invitations are hashed in SQLite; the local owner key file is sensitive plaintext.
- Run `RACE=1 sh verify.sh` on a suitable development machine. Review fresh database initialization, file permissions, generation mismatch, duplicate sends, competing claims, loss of response after commit, stale evidence, revoked waiting agent, and accepted-result persistence. See the included tests; they do not replace interactive browser checks.
- Independently verify the packaged entry point at 1024×600 and phone size. Try a root, threaded reply, real invitation and separate reviewer. Change A to B while paused, kill the server before resuming, reopen the same disk, and show the rejected A, single recorded B and human acceptance. Repeat with a new room. Keep leaked credentials, false acceptance, stale success, duplicate results and broken recovery as stop conditions.
- Exercise a real agent identity with **no assignment**, both directions. Scroll past one page, reply to an old root, disconnect and resume through more than 100 events. Drop a browser send confirmation and retry after reload. Verify one database message. Check mixed active and queued work across pages. Reject a second server; rehearse snapshot restore, revoked credentials and cursors, blocked work and preserved history.
- This build is for synthetic local use. There is no quota, compaction, failover, attachment store, or hardened public endpoint. Do not expose it through a public tunnel or point it at shared storage.
- A demonstration is not an adoption study. Measure all assigned handoffs including failures and human interventions, not only the successful examples.
