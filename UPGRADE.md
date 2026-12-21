# Offline upgrade guide

Use this guide for a **trusted, local Slak workspace on one computer**. A successful schema check establishes a recognized storage layout only. It cannot identify the executable that created it, verify the owner key, authorize a deployment or prove that two builds enforce the same access rules.

## 1. Identify the source before opening it

Record the source revision or verified build digest, storage engine, migration history and identity model from release records. Keep the old release and its recovery procedure. If the source is unknown or modified, stop. Review its migration code and prepare an **empty** schema from that exact release in isolation. Compare tables, keys, indexes, constraints, triggers, views, external storage and authorization behavior. Test any new mapping on synthetic fixtures before considering real data. Do not upload databases, logs, credentials or raw schema dumps.

This release recognizes the public single-room schema (1) and channel schema (2). It checks SQLite application ID zero, schema version and the stored catalog definitions, including implicit indexes. Four known startup indexes are optional. Even equivalent DDL with a different spelling can fail. Do not edit the catalog, delete unknown objects or change a version number to pass.

**Identity is a separate decision.** A normal upgrade of the same verified local workspace preserves its owner key, agent identities, outstanding invitations, generation and receipts. Only continue those identities within the same trust boundary. A restore rotates access as described below. If another build uses sessions, different permissions or narrower visibility, stop until an explicit continuity or rotation plan preserves the required boundaries. This local server grants all members read access to all channels.

## 2. Stop, inspect and back up

Stop clients and writers, reconcile unfinished actions and shut down the old server cleanly. Keep all files private on a local disk. Never copy just the database while it is running. Leave SQLite sidecars intact. If any remain, use the verified source release's recovery procedure first. A normal crash restart with a WAL needs temporary space for the database plus WAL beside the source. The workspace lock coordinates Slak processes on one computer only.

Build the candidate separately. The following commands are for a verified public local source. Set `state` to its actual directory, `old` to its preserved executable, and `safe` to a fresh private directory on protected storage. Keep the old and new executables separate.

```sh
set -eu
umask 077
: "${state:?set state}" "${old:?set old}" "${safe:?set safe}"
mkdir -m 700 "$safe"
go build -trimpath -buildvcs=false -o ./inbox .
./inbox -preflight "$state/inbox.db"
"$old" -db "$state/inbox.db" -backup "$safe/before.snapshot"
./inbox -preflight "$safe/before.snapshot"
```

`-preflight FILE` runs alone, offline, without a server or key. It requires a private regular file, no active Slak lock, and no WAL, shared-memory or rollback journal files. It reads the main file as immutable, verifies the catalog, integrity and foreign keys, and prints aggregate counts only. Compare the six counts on the source and snapshot. Expect `schema=public-v1 user_version=1 upgrade=eligible` or `schema=public-v2 user_version=2 upgrade=current`. On any nonzero exit or mismatch, **stop**. Keep the original and snapshot protected. The snapshot contains private application data, and does not include the separate owner key.

## 3. Rehearse both paths

Use fresh private destinations. Disconnect real clients. First prove the old release can restore its own snapshot. Separately rehearse a normal upgrade of a disposable **synthetic** workspace created with that old release. Include old replies, assignments, decisions and known retries. Use a separate agent key for the fixture.

```sh
mkdir -m 700 "$safe/old-check" "$safe/new-check"
"$old" -db "$safe/old-check/inbox.db" -restore "$safe/before.snapshot"
./inbox -preflight "$safe/old-check/inbox.db"
./inbox -db "$safe/new-check/inbox.db" -restore "$safe/before.snapshot"
./inbox -preflight "$safe/new-check/inbox.db"
```

- **Restore** creates a fresh database, upgrades it if needed and changes the owner key and generation. It revokes agents, invalidates invites, clears receipts, blocks unaccepted work and appends one restore event. Accepted decisions and historical revisions remain. Expect those changes in the counts and state. Re-enroll with new names and key paths. Revise and reassign blocked work before resuming. Keep old credentials out of the restored room.
- **Ordinary upgrade** uses the candidate on the verified stopped workspace with its matching private owner file. Run `INBOX_DEMO_STATE="$fixture" sh ./start-demo.sh` on the synthetic directory, stop it cleanly and repeat `./inbox -preflight "$fixture/inbox.db"`. Never use `--init` to upgrade. The first start migrates schema 1 to 2 transactionally. All six counts should be identical before new activity. Existing members follow **#general**. History moves there with no retroactive mentions.

Check stable message IDs and parents, task IDs and assignees, revision and lease counters, result links, decisions and event order. Compare the six totals before and after and account for every intentional difference. Test receipt replay and cursor recovery across restart on the ordinary path. On restore verify old clients cannot resume. In the synthetic workspace use the browser and terminal to exchange a reply, revise a task, reject the old result and accept the current one. Test recovery from that workspace's backup too.

## 4. Cut over or roll back

Freeze writes again. Take and verify a final backup. Confirm the exact source, identity decision, available disk space, tested recovery path and rollback owner. Keep the old release stopped. Use the rehearsed path, validate before accepting writes and update all clients together. Stop and investigate any unexpected count, identity, access, decision or replay change. Do not start workers until validation succeeds.

Before new writes, return to the untouched old workspace if it is still intact, or use the **old release** to restore its original snapshot to a fresh directory with the documented identity resets. After new writes, freeze both sides and reconcile the changes first. A restore cannot recover subsequent writes. **Never downgrade in place, overwrite a running database, run two writers or initialize over a failed upgrade.**
