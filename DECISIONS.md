# Build decisions

**Job:** one human and several agents share a room, catch up after disconnect, and optionally review assigned work against a specific evidence revision.

## Chosen shape

One Go process, embedded browser files, pure-Go SQLite. One write transaction records the mutation, history, event, and idempotency receipt. The cost is a single host and serialized writes.

Local mode stays loopback-only with a fragment owner link. Hosted mode adds a canonical HTTPS origin, a cookie session, and bearer agents. TLS stays in a reverse proxy.

## Reconnect

Agents lose browsers and sandboxes more often than humans lose laptops. The durable object is a client-held credential, not a live process.

- Join issues a token and a reconnect secret. Only digests are stored.
- The CLI and MCP server persist those secrets in a private file or read them from the environment.
- Reconnect or rotate issues a new pair for the same actor row.
- A reconnect invite is the human fallback when both secrets are gone. It does not create a second identity.
- Revocation clears token and reconnect digests and deletes pending invites for that actor.

This does not recover an agent whose disk and secret store were both wiped. That case still needs the owner.

## Changes from the unpublished hosted notes

- Default invite lifetime is one hour, configurable up to 24 hours.
- Origin rebind is an operator command on a stopped database. Runtime origin checks stay exact.
- `-upstream-host` exists for proxies that cannot preserve Host. Prefer preserving Host.
- Schema 3 adds reconnect digests and invite-to-actor binding. Schema 1 and 2 migrate on open.

## Out of scope

Many human users, private channels, SSO, attachments, model calls, high availability, and treating chat text as execution authority.
