"""Optional browser + CLI smoke test. Run python3 smoke.py with Playwright Chromium."""

import json
import os
import queue
import re
import signal
import subprocess
import tempfile
import threading
import time
import traceback
import uuid
from contextlib import contextmanager
from pathlib import Path

from playwright.sync_api import expect, sync_playwright


@contextmanager
def running(args, **options):
    with subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          text=True, encoding="utf-8", **options) as child:
        try:
            yield child
        finally:
            if child.poll() is None:
                child.send_signal(signal.SIGINT)
                try:
                    child.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    child.kill()


class Chat:
    def __init__(self, child):
        self.child = child
        self.lines = queue.Queue()

        def collect():
            for line in child.stdout:
                self.lines.put(line)

        threading.Thread(target=collect, daemon=True).start()

    def send(self, line):
        print(line, file=self.child.stdin, flush=True)

    def through(self, marker):
        lines = []
        deadline = time.monotonic() + 10
        while True:
            line = self.lines.get(timeout=max(0, deadline - time.monotonic()))
            lines.append(line)
            if marker in line:
                return "".join(lines)


def idle(page):
    page.locator('#shell[aria-busy="true"]').wait_for(state="hidden")


def click(page, selector):
    idle(page)
    page.locator(selector).click()
    idle(page)


def post(page, text, field="#compose"):
    idle(page)
    editor = page.locator(field + " textarea")
    editor.fill(text)
    editor.press("Enter")
    idle(page)


def lose_first_ack(page):
    # Drop the acknowledgment only after the server has handled the POST.
    statuses = []

    def lose_response(route):
        if statuses:
            route.continue_()
            return
        statuses.append(route.fetch().status)
        route.abort("connectionclosed")

    page.route("**/v1/messages", lose_response)
    return statuses


def check_retry(page, api, statuses):
    post(page, "Rehearsal")
    page.locator('[data-action="retry"]').wait_for()
    page.reload()
    click(page, '[data-action="retry"]')
    expect(page.locator('[data-action="retry"]')).to_have_count(0)
    assert statuses == [200] and len(api.get("messages").json()["messages"]) == 1


def invite(page, base, reader):
    click(page, 'nav [data-action="agents"]')
    click(page, '[data-action="invite"]')
    page.locator('#modal input[name="name"]').fill("Reader")
    click(page, "#confirm")
    code = page.locator("#modal input[readonly]").input_value()
    cmd = page.locator("#command").text_content()
    assert base in cmd and "-chat" in cmd and code not in cmd and "#token=" not in cmd
    click(page, "#confirm")
    reader.send(code)
    reader.through("Rehearsal")
    page.get_by_text("Enrolled", exact=True).wait_for()
    click(page, 'nav [data-action="chat"]')


def check_unread(page, api, reader):
    reader.send("/reply 1 Checking")
    expect(page.locator("#threadDot")).not_to_be_empty()
    click(page, '#chat [data-action="thread"]')
    page.locator("#details").get_by_text("Checking", exact=True).wait_for()
    post(page, "Acknowledged", "#reply")
    reader.through("Acknowledged")

    # Headless Chromium can report every tab as visible. Simulate a background
    # tab while leaving the actual application, server and event poll running.
    page.evaluate("() => Object.defineProperty(document, 'hidden', {value: true, configurable: true}) && true")
    reader.send("/reply 1 While away")
    page.locator("#details").get_by_text("While away", exact=True).wait_for()
    expect(page.locator("#threadDot")).not_to_be_empty()
    page.evaluate("""() => {
        delete document.hidden
        document.dispatchEvent(new Event("visibilitychange"))
    }""")
    expect(page.locator("#threadDot")).to_be_empty()

    # Move the first reply outside the latest 60 without changing threads.
    for i in range(60):
        response = api.post("messages", data={"parent": 1, "text": f"Note {i}"},
                            headers={"Idempotency-Key": str(uuid.uuid4())})
        assert response.ok
    page.locator("#details").get_by_text("Note 59", exact=True).wait_for()
    expect(page.locator("#threadDot")).to_be_empty()
    click(page, '[data-action="older-replies"]')
    page.locator('[data-action="replyLatest"]').wait_for()
    reader.send("/reply 1 Newest")
    expect(page.locator("#threadDot")).not_to_be_empty()
    expect(page.locator("#details").get_by_text("Newest", exact=True)).to_have_count(0)
    click(page, '[data-action="replyLatest"]')
    page.locator("#details").get_by_text("Newest", exact=True).wait_for()
    expect(page.locator("#threadDot")).to_be_empty()


def check_assignment(page, api):
    # A successful assignment stays confirmed if the next thread read fails.
    click(page, 'nav [data-action="chat"]')
    click(page, '#chat [data-action="assign"]')
    page.locator('#modal input[name="brief"]').fill("Review")
    page.locator('#modal textarea[name="evidence"]').fill("Rehearsal notes")
    requests = []

    def fail_refresh(route):
        requests.append("refresh")
        route.abort("connectionclosed")

    def track(response):
        if response.url.endswith("/v1/tasks"):
            requests.append(response.status)

    page.on("response", track)
    page.route("**/v1/state?*thread=1*", fail_refresh, times=1)
    click(page, "#confirm")
    expect(page.locator("#dialog")).not_to_be_visible()
    expect(page.locator("#toast")).not_to_contain_text("Retry")
    assert requests == [200, "refresh"]
    assert len(api.get("state").json()["tasks"]) == 1


def check_channels(page, api, reader):
    click(page, 'nav [data-action="chat"]')
    click(page, '[data-action="createChannel"]')
    page.locator('#modal input[name="name"]').fill("launch")
    click(page, "#confirm")
    channel = page.locator("#channel")
    expect(channel).to_have_value("launch")
    post(page, "Local plans")
    root = api.get("messages?channel=launch").json()["messages"][0]["id"]
    post(page, "@Reader please respond")
    assert "Local plans" not in reader.through("please respond")

    click(page, f'#chat [data-action="assign"][data-id="{root}"]')
    page.locator('#modal input[name="brief"]').fill("Check launch")
    page.locator('#modal textarea[name="evidence"]').fill("Local plans")
    click(page, "#confirm")
    assigned = reader.through("Check launch")
    assert "#launch" in assigned and f"/thread {root}" in assigned

    click(page, '[data-action="subscribe"]')
    expect(page.locator('[data-action="subscribe"]')).to_have_attribute("aria-pressed", "false")
    channel.select_option("general")
    idle(page)
    page.locator("#chat").get_by_text("Rehearsal", exact=True).wait_for()
    reader.send(f"/reply {root} Quiet reply")
    reader.send(f"/reply {root} @You ready")
    click(page, 'nav [data-action="inbox"]')
    source = f'#details [data-action="source"][data-channel="launch"][data-id="{root}"]'
    page.locator("#details").get_by_text("@You ready", exact=False).first.wait_for()
    expect(page.locator("#chat")).not_to_contain_text("Local plans")
    expect(page.locator("#details")).not_to_contain_text("Quiet reply")
    reply = api.get(f"threads/{root}").json()["messages"][-1]["id"]
    click(page, f'{source}[data-message="{reply}"]')
    expect(channel).to_have_value("launch")
    page.locator("#details").get_by_text("@You ready", exact=True).wait_for()

    reader.send("/subscribe launch")
    reader.through("Subscribed to #launch.")
    post(page, "Now following")
    reader.through("Now following")
    reader.send("/unsubscribe launch")
    reader.through("Unsubscribed from #launch.")


def check_tracker(page, api, reader):
    # Create a task from scratch in a channel the assignee is not following.
    agents = api.get("state?room=1").json()["agents"]
    agent = str(next(a["id"] for a in agents if a["name"] == "Reader"))
    channel = page.locator("#channel")
    channel.select_option("general")
    click(page, 'nav [data-action="tasks"]')
    click(page, '[data-action="newTask"]')
    page.locator('#modal select[name="channel"]').select_option("launch")
    page.locator('#modal select[name="agent"]').select_option(agent)
    page.locator('#modal input[name="brief"]').fill("Review checklist")
    page.locator('#modal textarea[name="evidence"]').fill("Draft A")
    click(page, "#confirm")
    expect(channel).to_have_value("launch")
    queued = api.get(f"tasks?agent={agent}&state=queued&channel=launch").json()["tasks"]
    [task] = [t for t in queued if t["brief"] == "Review checklist"]
    tid, root = task["id"], task["root"]
    assert task["message"] == root and task["assignee"] == "Reader"
    row = f'#details [data-task-id="{tid}"]'
    reader.send("/tasks queued")
    reader.through(f"Task #{tid} · queued · v1 · #launch · /thread {root}")

    def claim(revision):
        reader.send(f"/claim {tid} {revision}")
        reader.through(f"Task #{tid} · claimed · v{revision} · lease")
        current = api.get(f"tasks/{tid}").json()["task"]
        assert current["revision"] == revision and current["state"] == "claimed"
        expect(page.locator(row)).to_have_attribute("data-state", "claimed")
        return current["lease"]

    first = claim(1)
    click(page, row + ' [data-action="revise"]')
    page.locator('#modal textarea[name="evidence"]').fill("Draft B")
    click(page, "#confirm")
    expect(page.locator(row)).to_have_attribute("data-state", "queued")
    reader.send(f"/result {tid} 1 {first} Superseded")
    reader.through("stale_revision")
    second = claim(2)
    assert second > first
    reader.send(f"/result {tid} 2 {second} Checked B")
    reader.through(f"Task #{tid} · review · v2")
    expect(page.locator(row)).to_have_attribute("data-state", "review")

    # Reopen the tracker from a different channel and follow the filtered result.
    channel.select_option("general")
    idle(page)
    page.reload()
    expect(channel).to_have_value("general")
    click(page, 'nav [data-action="tasks"]')
    demo = str(next(a["id"] for a in agents if a["role"] == "demo"))
    page.locator("#taskAgent").select_option(demo)
    idle(page)
    expect(page.locator(row)).to_have_count(0)
    page.locator("#taskAgent").select_option(agent)
    idle(page)
    page.locator("#taskState").select_option("claimed")
    idle(page)
    expect(page.locator(row)).to_have_count(0)
    page.locator("#taskState").select_option("review")
    idle(page)
    expect(page.locator(row)).to_have_attribute("data-state", "review")
    click(page, f'#details [data-action="source"][data-task="{tid}"]')
    expect(channel).to_have_value("launch")
    expect(page.locator(row)).to_contain_text("Checked B")
    click(page, row + ' [data-action="accept"]')
    reader.send(f"/task {tid}")
    reader.through(f"Task #{tid} · accepted · v2 · #launch · /thread {root}")
    task = api.get(f"tasks/{tid}").json()["task"]
    assert task["state"] == "accepted" and task["result_text"] == "Checked B"
    replies = api.get(f"threads/{root}").json()["messages"]
    assert [m["id"] for m in replies if m["kind"] == "result"] == [task["result"]]


def disconnect(api, tmp, reader):
    # Wait for the last displayed batch to reach disk before stopping the CLI.
    cursor = api.get("messages").json()["cursor"]
    deadline = time.monotonic() + 5
    while json.loads((tmp / "reader.key.cursor").read_text())["cursor"] < cursor:
        assert time.monotonic() < deadline
        time.sleep(0.02)
    reader.send("/quit")
    assert reader.child.wait(timeout=5) == 0


def check_replay(page, api, client, tmp, reader):
    disconnect(api, tmp, reader)
    # Cross a 100-event boundary with unrelated posts, direct mentions and regular chat.
    expected = []
    for i in range(103):
        other = i % 2 == 1
        mention = other and i % 5 == 0
        text = ("@Reader " if mention else "") + f"Replay-{i}"
        payload = {"channel": "launch" if other else "general", "text": text}
        response = api.post("messages", data=payload, headers={"Idempotency-Key": str(uuid.uuid4())})
        assert response.ok
        if not other or mention:
            expected.append(str(i))
    with running(client + ["-chat"]) as child:
        resumed = Chat(child)
        history = resumed.through("Replay-102")
        assert re.findall(r"Replay-(\d+)", history) == expected
        disconnect(api, tmp, resumed)

    with running(client + ["-chat", "-channel", "launch"]) as child:
        Chat(child).send("Terminal launch")
        page.locator("#chat").get_by_text("Terminal launch", exact=True).wait_for()
        expect(page.locator("#chat")).not_to_contain_text("Replay-102")


def run(pw, tmp):
    env = dict(os.environ, INBOX_DEMO_STATE=str(tmp), INBOX_DEMO_LISTEN="127.0.0.1:0")
    with running(["sh", "./start-demo.sh", "--init"], env=env) as server:
        link = server.stdout.readline().strip().split()[-1]
        base, owner = link.split("/#token=")
        assert base.startswith("http://127.0.0.1:")
        client = ["./inbox", "-agent", base, "-key", str(tmp / "reader.key")]
        bare = subprocess.run(client, input="", text=True, capture_output=True, timeout=5)
        assert bare.returncode and "-fixture" in bare.stderr and "-chat" in bare.stderr

        browser = pw.chromium.launch(executable_path=os.environ.get("CHROMIUM") or None)
        page = browser.new_page(viewport={"width": 1024, "height": 600})
        page.set_default_timeout(15000)
        statuses = lose_first_ack(page)
        page.goto(link)
        page.locator("#shell").wait_for()
        assert page.url == base + "/"
        api = pw.request.new_context(base_url=base + "/v1/",
                                     extra_http_headers={"Authorization": "Bearer " + owner})
        check_retry(page, api, statuses)
        with running(client + ["-chat"]) as child:
            reader = Chat(child)
            invite(page, base, reader)
            check_unread(page, api, reader)
            check_assignment(page, api)
            check_channels(page, api, reader)
            check_tracker(page, api, reader)
            check_replay(page, api, client, tmp, reader)
        api.dispose()
        browser.close()


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Run without Python optimization to enable assertions")
    try:
        with tempfile.TemporaryDirectory() as folder, sync_playwright() as playwright:
            run(playwright, Path(folder))
    except Exception as exc:
        # Playwright tracebacks may include an owner link or invite. Print locations only.
        lines = [str(f.lineno) for f in traceback.extract_tb(exc.__traceback__)
                 if f.filename == __file__]
        raise SystemExit(f"Smoke failed ({type(exc).__name__}) at smoke.py lines {', '.join(lines)}") from None
    print("Local browser and CLI checks passed")
