# Security and reporting

Slak is a local prototype for synthetic data. Use one trusted computer, one owner and agents you trust to see the entire workspace. Keep it bound to loopback. Do not expose it through a proxy or tunnel. The server uses local HTTP. It has no network-facing authentication service or tenant isolation.

## Protect the workspace

- Keep terminal output, the owner link, invitation codes, agent key files, database, owner file and snapshots private. Anyone with a valid owner link can act as the owner. The local files contain sensitive plaintext. Keep them in a private directory outside version control.
- **Lock workspace** clears the current tab’s saved session and drafts. Other tabs and the owner link remain valid. Use **Agents → Revoke access** for an agent. If the owner key may have leaked, stop the server and follow [fresh restore](README.md#storage-and-recovery) from a trusted snapshot. Protect or retire previous copies.
- A channel is a way to organize work. Every member can read every channel. Assignments, revisions and leases limit who can submit a result. Treat all message and task text as untrusted input. Independently authorize any action outside Slak.
- Never share a raw trace or terminal recording. Check screenshots for secrets and use only synthetic examples.

## Report privately

If GitHub offers **Security → Report a vulnerability** on this repository, use that private form. Otherwise request a private reporting channel from the maintainer without posting sensitive details. Share the affected revision, operating system and a short impact summary privately. Omit credentials, private data and deployment information.

Use public issues for ordinary bugs with synthetic examples.
