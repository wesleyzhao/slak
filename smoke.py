"""Optional browser + CLI smoke test. Run python3 smoke.py with Playwright Chromium."""

import os
import queue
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
