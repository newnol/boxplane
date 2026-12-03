"""Exercise the dashboard against two isolated file-backed provider connections."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile

from playwright.sync_api import sync_playwright


def check_dashboard(server, address, token):
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(executable_path=os.getenv("CHROME_BIN"))
        page = browser.new_page()
        try:
            if server.poll() is not None:
                raise RuntimeError("Boxplane exited before the browser opened")
            page.goto(f"http://{address}/")
            page.locator("#token-form input").fill(token)
            page.locator("#token-form input").press("Enter")
            for count, connection in enumerate(("east", "west"), 1):
                page.locator("#open-create").click()
                page.select_option("#create-connection", connection)
                page.locator("#create-submit").click()
                page.wait_for_function(
                    "n => document.querySelector('#managed-count').textContent === String(n)",
                    arg=count, timeout=15000,
                )
            sandbox_id = page.locator(".delete-button").first.get_attribute("data-id")
            row = page.locator("#inventory-body tr").filter(
                has=page.locator(f'.delete-button[data-id="{sandbox_id}"]')
            )
            for action, expected in (("stop", "Stopped"), ("resume", "Running"),
                                     ("stop", "Stopped"), ("start", "Running")):
                row.get_by_role("button", name=action.title(), exact=True).click()
                row.get_by_text(expected, exact=True).wait_for(timeout=15000)
            page.locator(".delete-button").first.click()
            page.locator("#confirm-delete").click()
            page.wait_for_function("document.querySelector('#managed-count').textContent === '1'")
        finally:
            browser.close()


def main():
    with tempfile.TemporaryDirectory() as directory:
        binary = Path(directory) / "boxplane"
        subprocess.run(["go", "build", "-buildvcs=false", "-o", binary, "./cmd/boxplane"], check=True)
        token = secrets.token_hex(24)
        address = "127.0.0.1:18126"
        connections = [
            dict(id=name, type="fixture", projects=["demo"], path=f"{directory}/{name}.json")
            for name in ("east", "west")
        ]
        principal = dict(actorId="test", role="operator", projects={"demo": "operator"},
                         connections={"demo": ["east", "west"]})
        env = dict(os.environ, BOXPLANE_ADDR=address, BOXPLANE_STATE_PATH=f"{directory}/state",
                   BOXPLANE_CONNECTIONS=json.dumps(connections),
                   BOXPLANE_TOKENS=json.dumps({token: principal}))
        server = subprocess.Popen([binary], env=env)
        try:
            check_dashboard(server, address, token)
        finally:
            server.terminate()
            server.wait(timeout=15)
        print("Dashboard passed login, create on two connections, inventory refresh and deletion.")


if __name__ == "__main__":
    main()
