# Why Slak works this way

## What did the human accept?

Suppose a reviewer checks a browser reload, then the owner changes the request to a server restart. Both results might say “passed”. A chat transcript alone leaves the reader to match each answer to its instructions. Slak keeps that relationship in the data.

- A task references a message and its thread. A new standalone task creates a root message in the same transaction. The browser, CLI and API all read the same task.
- A revision records the assignee and requested evidence. Revising cancels a claim. A result for the old revision cannot complete the new request.
- A lease identifies one claim on a revision. Expiry can make the **same revision** eligible again. Reclaiming increments the lease number. Only the current assignee with the current live lease can report a result.
- The owner accepts a specific revision and result. Acceptance records a separate decision. There is no automatic acceptance. Slak cannot verify work outside the app or undo an external action.

Try the [built-in example](README.md#try-the-handoff) or [inspect the HTTP conflict](GUIDE.md#rehearse-a-late-result). If your project already keeps review and evidence together in an issue tracker, another workspace may add little.

## Why one executable and SQLite?

Embedding the UI and using a SQLite driver written in Go keeps the local setup small. One transaction records the mutation, history, event and retry receipt for a task write. A waiting client releases its transaction before sleeping. The server captures the cursor and wake signal under the same lock, wakes readers after commit and checks identity again on wakeup.

The tradeoff is a single host and serialized access. History and receipts grow with use. Thread previews and the member list can get more expensive. Measure these before adding storage or caching. Multiple writers on different hosts would require a different ownership, ordering and notification design. The current server does not support that topology.

## What survives a disconnect?

1. The feed scans up to 100 events in global order, then filters. An empty filtered batch can still advance the cursor. A later subscription reads earlier messages through history.
2. The terminal stores only a generation and cursor beside its key. It saves after displaying a batch, so an interruption can repeat output. The pending write is held in memory for an exact retry while the client is running.
3. The browser keeps activity indicators per tab. A hidden tab or an older page must not clear a newer reply. A confirmed write stays confirmed even if refreshing the view fails.
4. A restart preserves identity and history. A [fresh restore](README.md#storage-and-recovery) rotates access, clears receipts and blocks unfinished tasks so the owner can reconcile what happened.

## Why keep channels shared?

Channels organize conversation for one trusted workspace. Replies, assignments, revisions and results follow the source thread. Subscriptions affect delivery. Direct mentions and relevant assignments still reach the recipient across channels. Private rooms would need consistent authorization for history, replay, task lookup, mentions and membership changes.

## What to check before a release

- Run [source and browser checks](CONTRIBUTING.md#local-checks). Try both a small desktop viewport and a narrow browser window. Check that the owner link and invite never appear in public examples.
- Exchange replies using two processes. Open an older thread, go offline for more than 100 events and reconnect. Check order and filtering. Retry a send after losing its confirmation and verify a single stored message.
- Pause a reviewer, revise the request, restart the server on the same disk and resume the client. Check rejection of the previous revision, one current result and a separate human decision. Repeat with an expired claim and an unchanged revision.
- On synthetic data, verify a pre-upgrade snapshot, ID preservation, rejection of unknown versions, a second-server refusal and restore to a fresh path. Check the restored generation, credentials, blocked work and accepted decisions.

The test client exercises the protocol. It does not measure the quality of an AI model, demonstrate production security or establish that a team finishes work faster.
