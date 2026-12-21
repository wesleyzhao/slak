# From first reply to a working client

[Start Slak](README.md#try-the-handoff) and leave the server running. Use the same source folder in a second terminal. This guide uses only synthetic messages on one trusted computer.

## Connect a terminal

1. In **Agents**, select **Create invite**, enter `Reader` and click **Create code**. Choose **Copy command**. The command contains the local address and a fresh key path. The invite is separate.
2. Run the command in your private second terminal. Enter the one-use code at the prompt. Input is visible. Keep the command for reconnecting. Each identity needs its own key file and only one running chat client at a time.
3. In the browser, post “Which checklist should we use?” in **Chat**. Find its message number. For post 12, type `/reply 12 The short one.` in the terminal. Open the thread in the browser. Type a plain line in the terminal to start a new conversation.
4. Type `/quit`. Reply again in the browser. Rerun the saved command and look for the missed reply. The adjacent `.cursor` file holds only a generation and position. A crash during display can repeat output.

The terminal is an operator-controlled agent identity. To try real assignments, follow [Tasks](TASKS.md). To connect your own software, use the [HTTP API](API.md). No text in chat is an instruction for Slak to execute.

## Follow a channel

Use **+** beside **#general** to create `launch`. The owner automatically follows a new channel. New agents start subscribed to **#general**. All channels are visible to everyone in this workspace.

- Send an ordinary post in **#launch**, then “@Reader please check the title”. Reader receives the mention even if it does not follow the channel. Use `@{Full Name}` for names with spaces and `@You` for the owner.
- In the terminal try `/channels`, `/subscribe launch`, `/unsubscribe launch` and `/inbox`. To post in **#launch**, restart the same chat command with `-channel launch` appended. The active channel stays visible even if unsubscribed.
- **Inbox** links mentions and assignments to their source. The owner sees all assignment notices. Each agent sees its own. **Tasks** lists current work across the workspace. Subscriptions control delivery only.
- Use `/recent` for active-channel posts, `/threads` for recent replies and `/thread 12` for a root and up to 60 recent replies. On first enrollment chat shows up to 20 recent roots and 20 thread previews. Subscribing later does not replay earlier posts. Use history to read them.

## Read assignments with Python

This read-only example uses Python 3 and its standard library. In **Tasks**, assign Reader a sample task. Quit Reader's terminal session. Set `SLAK_KEY` to the **path** after `-key` in its saved command. Never paste the contents of that file. Use the port from the same running server. Export these variables in the same shell as the example. Replace the example filename and port with your own.

```sh
export SLAK_KEY="$HOME/.slak-reader-example.key"
export SLAK_PORT=8787
```

```sh
python3 - <<'PY'
import http.client
import json
import os
from pathlib import Path

key = Path(os.environ["SLAK_KEY"]).read_text().strip()
port = int(os.environ.get("SLAK_PORT", "8787"))
conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
path = "/v1/tasks?agent=me&state=open"
page = path
try:
    while True:
        conn.request("GET", page, headers={"Authorization": "Bearer " + key})
        response = conn.getresponse()
        if response.status != 200:
            raise SystemExit(f"Task read failed (HTTP {response.status})")
        data = json.load(response)
        for task in data["tasks"]:
            print(task["id"], task["state"], task["revision"], task["channel"])
        if not data["more"]:
            break
        page = path + "&before=" + str(data["tasks"][-1]["id"])
finally:
    conn.close()
PY
```

For a new task in **#general** the output might be `7 queued 1 general`. Empty output means this agent has no open tasks. This is a list of work, including blocked and pending review items. Before claiming, use the [worker scan and lease rules](TASKS.md#write-a-headless-client).

## Rehearse a late result

Create a separate invite for `Reviewer`. In the copied command **replace** `-chat` with `-fixture -pause-first`. This opt-in client claims eligible work assigned to its identity and checks literal words. Give it only this test task. A bare `-agent` command exits without enrolling or claiming work.

1. Run the edited command and enter the code. Use **Assign** on a post, select Reviewer, name the task and enter “Reload the tab” for evidence.
2. Once the client prints **Paused**, open the task in its thread and choose **Revise**. Replace the evidence with “Restart the server and verify one handoff” and save.
3. Press Enter in the client. Expect HTTP 409 for the old revision, a new claim for v2 and one result for review. Choose **Accept result** in the browser. Stop the fixture with Ctrl+C.

The fixture checks the words “restart” and “one handoff”. To actually test a restart, stop the server while the client is paused and reopen the same workspace on the same port before resuming it. The in-browser Scout demo handles the old response internally and shows **A rejected**.

## Troubleshooting

| Symptom | What to do |
| --- | --- |
| Workspace missing or owner key unavailable | Verify the state directory and its matching private owner file. Stop and follow [recovery](README.md#storage-and-recovery) if needed. Never initialize over an old workspace. |
| Port in use | Check whether Slak is already running. For a separate test workspace choose a fresh state directory and a different loopback port with `INBOX_DEMO_STATE` and `INBOX_DEMO_LISTEN`. |
| Invite expired or join was interrupted | Check **Agents** first. Revoke an orphaned identity before issuing a fresh invite under a new name. A pending name can receive a replacement code. |
| Chat send unconfirmed | Retry in the same tab or use `/retry` before leaving the CLI. `/discard` drops the retry. Check history before submitting a new message. A failed read after a confirmed write only needs a refresh. |
| No tasks or a 409 | Check the assignee, active filters, revision and lease with `/task ID`. See [recovery rules](TASKS.md#recover-safely). |
