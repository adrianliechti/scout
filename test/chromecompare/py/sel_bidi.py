"""Selenium with webSocketUrl: classic commands plus the BiDi modules."""
import sys
import threading
import time

from selenium import webdriver
from selenium.webdriver.common.by import By
from harness import check, options, remote, finish, TARGET, BASE

def eq(a, b):
    if a != b:
        raise AssertionError(f"{a!r} != {b!r}")
    return a


def wait_for(cond, timeout=3):
    end = time.time() + timeout
    while time.time() < end:
        if cond():
            return True
        time.sleep(0.02)
    raise AssertionError("timed out")


opts = options()
opts.web_socket_url = True
t0 = time.time()
d = remote(opts)
start_ms = (time.time() - t0) * 1000
print(TARGET, "session", d.session_id, "ws", d.caps.get("webSocketUrl"), f"{(time.time()-t0)*1000:.0f}ms")

check("classic get", lambda: (d.get(BASE + "index.html"), eq(d.title, "Test Page"))[1])

logs = []
check("console handler", lambda: (
    d.script.add_console_message_handler(lambda e: logs.append(e)),
    d.execute_script("console.log('hello', 42)"),
    wait_for(lambda: any(getattr(e, "text", None) == "hello 42" or (isinstance(e, dict) and e.get("text") == "hello 42") for e in logs)),
)[2])

errs = []
check("js error handler", lambda: (
    d.script.add_javascript_error_handler(lambda e: errs.append(e)),
    d.execute_script("setTimeout(() => { throw new Error('boom') }, 0)"),
    wait_for(lambda: len(errs) > 0),
    str(errs[0])[:80],
)[3])

check("script.execute", lambda: eq(d.script.execute("() => document.title"), "Test Page"))
check("script.execute args", lambda: eq(d.script.execute("(a, b) => a + b", 2, 3), 5))


def exec_throws():
    try:
        d.script.execute("() => { throw new Error('nope') }")
    except Exception as e:  # noqa: BLE001
        return str(e)[:60]
    raise AssertionError("no exception")


check("script.execute throws", exec_throws)


def tree():
    t = d.browsing_context.get_tree()
    ctxs = t if isinstance(t, list) else t.get("contexts", t)
    first = ctxs[0]
    ctx = first["context"] if isinstance(first, dict) else first.context
    children = first["children"] if isinstance(first, dict) else first.children
    return eq(ctx, d.current_window_handle), len(children or [])


check("getTree", tree)


def new_tab():
    r = d.browsing_context.create(type="tab")
    ctx = r if isinstance(r, str) else (r.get("context") if isinstance(r, dict) else r.context)
    d.browsing_context.navigate(context=ctx, url=BASE + "second.html", wait="complete")
    handles = d.window_handles
    d.switch_to.window(ctx)
    title = d.title
    d.browsing_context.close(context=ctx)
    d.switch_to.window(handles[0])
    return eq((title, ctx in handles, len(d.window_handles)), ("Second", True, 1))


check("create/navigate/close", new_tab)


def locate():
    r = d.browsing_context.locate_nodes(context=d.current_window_handle, locator={"type": "css", "value": ".para"})
    nodes = r if isinstance(r, list) else r.get("nodes", r)
    sid = nodes[0]["sharedId"] if isinstance(nodes[0], dict) else nodes[0].shared_id
    el = d.find_elements(By.CSS_SELECTOR, ".para")[0]
    return eq((len(nodes), sid), (2, el.id))


check("locateNodes = classic element id", locate)


def shot():
    r = d.browsing_context.capture_screenshot(context=d.current_window_handle)
    data = r if isinstance(r, str) else r.get("data")
    return len(data) > 1000


check("captureScreenshot", shot)

reqs = []
check("network events", lambda: (
    d.network.add_event_handler("before_request_sent", lambda e: reqs.append(e)),
    d.get(BASE + "second.html"),
    wait_for(lambda: len(reqs) > 0),
    len(reqs),
)[3])


def user_ctx():
    uc = d.browser.create_user_context()
    uc = uc if isinstance(uc, str) else (uc.get("userContext") if isinstance(uc, dict) else uc.user_context)
    ucs = d.browser.get_user_contexts()
    d.browser.remove_user_context(user_context=uc)
    return uc, str(ucs)[:80]


check("user contexts", user_ctx)


def prompt():
    d.get(BASE + "index.html")
    seen, closed = [], []
    d.browsing_context.add_event_handler("user_prompt_opened", lambda e: seen.append(e))
    d.browsing_context.add_event_handler("user_prompt_closed", lambda e: closed.append(e))
    d.find_element(By.ID, "pr").click()
    wait_for(lambda: len(seen) > 0 and len(closed) > 0)
    try:
        d.switch_to.alert.text
        open_after = True
    except Exception:  # noqa: BLE001
        open_after = False
    h = seen[0].handler if hasattr(seen[0], "handler") else seen[0].get("handler")
    return eq((h, open_after, d.find_element(By.ID, "out").text), ("dismiss", False, "null"))


check("prompt dismissed as it opens", prompt)

check("classic still works", lambda: eq(d.find_element(By.ID, "h").text, "Hello World"))

d.quit()
fails = finish(version=d.capabilities.get("browserVersion"), startMs=start_ms, totalMs=(time.time() - t0) * 1000)
print("fails:", fails, f"time {(time.time()-t0)*1000:.0f}ms")
sys.exit(1 if fails else 0)
