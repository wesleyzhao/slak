# Contributing to Slak

Start with the [handoff demo](README.md#try-the-handoff). Slak deliberately keeps one shared workspace, a single SQLite history and one executable. For a larger change, open an issue describing the interaction that is difficult today and how someone could tell it improved.

## Local checks

Run from the source directory on Linux or macOS with Go 1.26 or later. Use a disposable state directory and synthetic data.

```sh
sh verify.sh
RACE=1 sh verify.sh
```

The script checks Go formatting, module integrity, vet, tests, a build with CGO disabled and command-line help. It also checks JavaScript syntax when Node.js is present. The second command adds race detection and needs a C compiler. Run `gofmt` on changed Go files.

For browser or agent changes, exercise Chromium and the separate CLI. With Python 3, Playwright and Chromium already installed, run `python3 smoke.py`. To install the optional tools in an isolated environment, run these commands in the same shell.

```sh
python3 -m venv "$HOME/.venvs/slak-check"
. "$HOME/.venvs/slak-check/bin/activate"
python3 -m pip install playwright
python3 -m playwright install chromium
python3 smoke.py
```

Set `CHROMIUM` to select a different Chromium executable. The smoke check builds a local executable, starts a disposable workspace and exercises retries, paging, channels, mentions, assignment revisions and human acceptance.

## Send a focused change

- Explain the user-visible behavior, include steps to check it and list what you tested. Add a regression test for a bug. Update [API.md](API.md) and [TASKS.md](TASKS.md) when the client contract changes.
- Check the affected entry points. For task changes, try competing claims, an old revision and a retry after a lost acknowledgment. For storage changes, test a populated prior layout, recovery to a fresh path and rejection of unknown layouts.
- Inspect the staged diff and file list. Never include workspace files, keys, logs, generated executables or private URLs. Use synthetic data in screenshots. See [security reporting](SECURITY.md) for sensitive concerns.

Keep existing public API examples working or explain the compatibility impact and upgrade steps.
