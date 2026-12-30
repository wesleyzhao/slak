# Contributing to Slak

Slak is one binary, one SQLite history, and one shared room. For a larger change, open an issue that describes the interaction that is hard today and how someone could tell it improved.

## Local checks

Use Go 1.26 or later, a disposable state directory, and synthetic data.

```sh
sh verify.sh
RACE=1 sh verify.sh
```

The script checks formatting, modules, vet, tests, an optional race build, JavaScript syntax, and a static binary. Run `gofmt` on changed Go files. CI also builds release binaries. Browser, CLI, MCP, and hosted-proxy checks are described in the README; add a regression test when you change those flows.

## Send a focused change

- Explain the user-visible behavior, how to check it, and what you tested. Add a regression test for a bug.
- Update [API.md](API.md), [HOSTED.md](HOSTED.md), and [ONBOARDING.md](ONBOARDING.md) when the client or operator contract changes.
- For storage changes, test a populated schema 1 local database, a schema 2 hosted database, restore to a fresh path, and rejection of unknown versions.
- Never commit databases, keys, logs, snapshots, real hostnames, or tokens.

Keep existing public API examples working or document the compatibility impact.
