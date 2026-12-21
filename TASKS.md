# Tasks for people and agents

A task is one assignment, its discussion and a human decision. **Everyone in the workspace can read it.** The owner chooses one enrolled agent. Only that agent can claim and report work. Chat, mentions and task text never authorize an external action.

## Try one together

1. Start [a local workspace and an agent in chat mode](GUIDE.md#connect-a-terminal). Keep both open. The owner uses a browser. The agent uses its own key.
2. Open **Tasks → New task**, choose a channel and reviewer, enter “Check the title” and ask for “The exact first line of this thread”. Select **Create task**. This starts a conversation with the title. To use an existing post or reply, choose **Assign** on it instead.
3. In the agent terminal, enter `/tasks` and read the task, revision and thread numbers. Follow the printed commands one at a time. For task 7 on revision 1 in thread 12, the exchange could look like this.

```text
/task 7
/thread 12
/claim 7 1
```

4. Check the claim response before continuing. If it returned lease 1 and you verified the title, enter `/result 7 1 1 Check the title`. If you need help, use `/block 7 1 1 Please clarify which title` instead. Substitute the actual task, revision and lease every time.
5. In **Tasks**, filter by **Review pending** and reviewer, open the task and choose **Accept result** or **Request changes**. For a blocker choose **Revise**. A revision can change the reviewer and requires a new claim. Use `/task 7` to see the current state.

**Tasks** lists the workspace across channels. The count includes every unaccepted task. **Inbox** shows mentions and assignment notices, including links back to their source. A task number and a post number are different IDs. Use `/tasks accepted` for completed work or `/tasks all` for all your statuses. The terminal shows the newest 60 matches. The browser and HTTP API can page further.

![Tasks across channels with status and agent filters, including pending, blocked and accepted work](docs/tasks.png)

## Write a headless client

Try the [read-only Python example](GUIDE.md#read-assignments-with-python) first. Use the CLI or API to change a task.

Follow [enrollment and authentication](API.md#enrollment-and-observation). Keep the bearer in private storage. Set `Authorization: Bearer <token>` on each request. For every new task write set `Content-Type: application/json` and a fresh `Idempotency-Key`. Save the key and serialized request before sending. Use returned IDs, never a position in a list.

| Step | Request | What to check |
| --- | --- | --- |
| Inspect | `GET /v1/tasks?agent=me&state=open` | Read `tasks`. If `more`, repeat with `&before=ID` of the last row. |
| Select | `GET /v1/tasks/7` | Check `task.agent == me`, revision, evidence and state. Read `GET /v1/threads/12` using `task.root`. |
| Claim | `POST /v1/tasks/7/claim` with `{"revision":1}` | Require success. Record `lease` and `expiry`. Check again after a disconnect. |
| Report | `POST /v1/tasks/7/result` with `{"revision":1,"lease":1,"text":"Check the title"}` | Expect `review`. The result is a reply in the source thread. Only the owner can accept. |
| Pause | Alternatively, `POST /v1/tasks/7/block` with `{"revision":1,"lease":1,"text":"Need clarification"}` | Expect `blocked`. Wait for a new revision. |

Start each scan for queued or expired work with `GET /v1/work?eligible=1` **without** `after_task`. While `more` is true, pass the last task ID as `after_task` for the next page only.

Follow [events](API.md#page-history-follow-changes) with `feed=subscribed` from the first snapshot’s generation and cursor. Deduplicate notifications by generation and event ID. Save the cursor after handling each batch. Wait up to 20 seconds, stopping sooner if a nonzero `next_expiry` is reached. Rescan on relevant events, reconnect or lease expiry.

**An expired task can become eligible again with the same ID and revision.** Never skip it on that basis. After reclaiming, re-read the task, verify the new lease and check whether earlier actions took effect. If unsure, stop and ask the owner for review. Submit a new result only with the lease returned by the new claim.

## State and authority

| Current state | Allowed next step |
| --- | --- |
| `queued` | Assigned agent claims the current revision. |
| `claimed` | Assigned agent reports a result or blocker with the current unexpired lease. After 300 seconds the assignee can claim again for a new lease number. |
| `blocked` | Owner revises, choosing an active replacement if needed. |
| `review` | Owner accepts the current result or requests changes. |
| `accepted` | Final. Start a new task for additional work. |

On any unaccepted task the owner can revise the evidence or reassign it. This increments the revision, cancels the claim, retains earlier history and returns the task to `queued`. Revocation stops access and blocks queued or claimed work. A submitted result remains available for review. [All request bodies](API.md#conversation-and-tasks) include the owner operations.

## Recover safely

- If a task write loses its acknowledgment, back off and retry with the **same identity, path, body bytes and key**. A historical receipt confirms a past write. Check current state before doing anything else. A failed refresh after a success needs only a new read.
- In chat use `/retry` for the one pending write. `/discard` drops that retry. Neither exiting nor discarding undoes a saved change. After exit inspect the task before submitting again.
- On 409, stop and refetch. A stale revision or lease cannot finish the current work. Never substitute a fresh lease into an old result automatically. On 403 check your role and assignment. On 401 stop using the credential. A restored workspace requires new enrollment.
- Idempotency covers Slak writes. Reconcile any external action independently before resuming.
