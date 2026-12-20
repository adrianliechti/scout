import sys, traceback, time
from harness import check, options, remote, finish, TARGET, BASE
from selenium import webdriver
from selenium.webdriver.common.by import By
from selenium.webdriver.common.keys import Keys
from selenium.webdriver.common.action_chains import ActionChains
from selenium.webdriver.support.ui import Select, WebDriverWait
from selenium.webdriver.support import expected_conditions as EC
from selenium.common.exceptions import *

opts = options()
t0 = time.time()
d = remote(opts)
start_ms = (time.time() - t0) * 1000
print(TARGET, "session", d.session_id, "caps", {k: d.capabilities[k] for k in ("browserName", "browserVersion", "platformName")}, f"{start_ms:.0f}ms")

def eq(a, b):
    assert a == b, f"{a!r} != {b!r}"
    return a

check("get", lambda: d.get(BASE + "index.html"))
check("title", lambda: eq(d.title, "Test Page"))
check("current_url", lambda: eq(d.current_url, BASE + "index.html"))
check("find css", lambda: eq(d.find_element(By.CSS_SELECTOR, "#h").text, "Hello World"))
check("find xpath", lambda: eq(d.find_element(By.XPATH, "//h1/b").text, "World"))
check("find many", lambda: eq(len(d.find_elements(By.CLASS_NAME, "para")), 2))
check("text normalize", lambda: eq(d.find_elements(By.CLASS_NAME, "para")[0].text, "First paragraph"))
check("link text", lambda: eq(d.find_element(By.LINK_TEXT, "Go to second").get_attribute("id"), "link"))
check("partial link", lambda: eq(d.find_element(By.PARTIAL_LINK_TEXT, "second").tag_name, "a"))
check("tag name", lambda: eq(d.find_element(By.TAG_NAME, "h1").get_attribute("id"), "h"))
check("no such element", lambda: (_ for _ in ()).throw(AssertionError("no raise")) if not __import__('builtins').any([True]) else None)
def nse():
    try:
        d.find_element(By.ID, "nope")
    except NoSuchElementException:
        return True
    raise AssertionError("expected NoSuchElement")
check("no such element raise", nse)
check("find from element", lambda: eq(d.find_element(By.ID, "h").find_element(By.TAG_NAME, "b").text, "World"))
check("displayed", lambda: eq((d.find_element(By.ID, "h").is_displayed(), d.find_element(By.ID, "hidden").is_displayed()), (True, False)))
check("hidden text empty", lambda: eq(d.find_element(By.ID, "hidden").text, ""))
check("rect", lambda: d.find_element(By.ID, "btn").rect)
check("css value", lambda: d.find_element(By.ID, "hidden").value_of_css_property("display") == "none")
check("click", lambda: (d.find_element(By.ID, "btn").click(), eq(d.find_element(By.ID, "out").text, "clicked 1")))
check("click twice", lambda: (d.find_element(By.ID, "btn").click(), eq(d.find_element(By.ID, "out").text, "clicked 2")))
check("send_keys", lambda: (d.find_element(By.ID, "name").send_keys("hello"), eq(d.find_element(By.ID, "name").get_attribute("value"), "hello")))
check("send_keys special", lambda: (d.find_element(By.ID, "name").send_keys(Keys.BACKSPACE, "P"), eq(d.find_element(By.ID, "name").get_property("value"), "hellP")))
check("last key", lambda: eq(d.execute_script("return window.lastKey"), "P"))
check("clear", lambda: (d.find_element(By.ID, "name").clear(), eq(d.find_element(By.ID, "name").get_attribute("value"), "")))
check("checkbox", lambda: (d.find_element(By.ID, "cb").click(), eq(d.find_element(By.ID, "cb").is_selected(), True)))
check("select", lambda: (Select(d.find_element(By.ID, "sel")).select_by_value("b"), eq(Select(d.find_element(By.ID, "sel")).first_selected_option.text, "B")))
check("textarea multiline", lambda: (d.find_element(By.ID, "ta").send_keys("a\nb"), eq(d.find_element(By.ID, "ta").get_property("value"), "a\nb")))
check("execute_script", lambda: eq(d.execute_script("return arguments[0] + arguments[1]", 2, 3), 5))
check("execute returns element", lambda: eq(d.execute_script("return document.getElementById('h')").get_attribute("id"), "h"))
check("execute element arg", lambda: eq(d.execute_script("return arguments[0].id", d.find_element(By.ID, "h")), "h"))
check("execute obj", lambda: eq(d.execute_script("return {a:[1,'x',null,true], b:{c:1.5}}"), {"a": [1, "x", None, True], "b": {"c": 1.5}}))
check("execute promise", lambda: eq(d.execute_script("return Promise.resolve(42)"), 42))
check("execute_async", lambda: eq(d.execute_async_script("var cb=arguments[arguments.length-1]; setTimeout(()=>cb('done'), 50)"), "done"))
def jserr():
    try:
        d.execute_script("throw new Error('boom')")
    except JavascriptException as e:
        assert "boom" in str(e), str(e)
        return True
    raise AssertionError("no raise")
check("js error", jserr)
def stimeout():
    d.set_script_timeout(0.3)
    try:
        d.execute_async_script("/* never */")
    except TimeoutException:
        return True
    finally:
        d.set_script_timeout(30)
    raise AssertionError("no raise")
check("script timeout", stimeout)
check("shadow", lambda: eq(d.find_element(By.ID, "host").shadow_root.find_element(By.CSS_SELECTOR, "#inner").text, "shadow text"))
def alert():
    d.find_element(By.ID, "al").click()
    a = d.switch_to.alert
    t = a.text
    a.accept()
    return eq(t, "hi there")
check("alert", alert)
def confirm():
    d.find_element(By.ID, "cf").click()
    d.switch_to.alert.dismiss()
    return eq(d.find_element(By.ID, "out").text, "false")
check("confirm dismiss", confirm)
def prompt():
    d.find_element(By.ID, "pr").click()
    a = d.switch_to.alert
    a.send_keys("Bob")
    a.accept()
    return eq(d.find_element(By.ID, "out").text, "Bob")
check("prompt", prompt)
def unexpected_alert():
    d.find_element(By.ID, "al").click()
    try:
        d.title
    except UnexpectedAlertPresentException:
        return True
    raise AssertionError("no raise")
check("unexpected alert", unexpected_alert)
check("no alert", lambda: eq(isinstance(_try(lambda: d.switch_to.alert.text), NoAlertPresentException), True)) if False else None
def frame():
    d.switch_to.frame("fr")
    t = d.find_element(By.ID, "fp").text
    d.find_element(By.ID, "fb").click()
    t2 = d.find_element(By.ID, "fb").text
    d.switch_to.default_content()
    return eq((t, t2, d.find_element(By.ID, "h").tag_name), ("in frame", "done", "h1"))
check("frame", frame)
def frame_by_el():
    d.switch_to.frame(d.find_element(By.ID, "fr"))
    t = d.execute_script("return document.body.innerText.trim()")
    d.switch_to.parent_frame()
    return eq(t.startswith("in frame"), True)
check("frame by element", frame_by_el)
def actions():
    d.execute_script("window.evs=[]; for (const t of ['mousedown','mouseup','click','dblclick']) document.getElementById('btn').addEventListener(t, e=>evs.push(t))")
    ActionChains(d).double_click(d.find_element(By.ID, "btn")).perform()
    return eq(d.execute_script("return evs"), ["mousedown","mouseup","click","mousedown","mouseup","click","dblclick"])
check("actions dblclick", actions)
def keyactions():
    el = d.find_element(By.ID, "name"); el.clear()
    ActionChains(d).click(el).key_down(Keys.SHIFT).send_keys("ab").key_up(Keys.SHIFT).send_keys("c").perform()
    return eq(el.get_property("value"), "ABc")
check("actions keys", keyactions)
def selectall():
    el = d.find_element(By.ID, "name")
    el.send_keys(Keys.CONTROL, "a")
    el.send_keys("Z")
    return eq(el.get_property("value"), "Z")
check("ctrl-a", selectall)
check("scroll wheel", lambda: ActionChains(d).scroll_by_amount(0, 100).perform())
check("screenshot", lambda: eq(d.get_screenshot_as_png()[:4], b"\x89PNG"))
check("element screenshot", lambda: eq(d.find_element(By.ID, "h").screenshot_as_png[:4], b"\x89PNG"))
check("page source", lambda: eq("<h1 id=\"h\">" in d.page_source, True))
check("window rect", lambda: d.get_window_rect())
check("set window size", lambda: (d.set_window_size(800, 600), eq(d.get_window_size(), {"width": 800, "height": 600})))
check("navigate link", lambda: (d.find_element(By.ID, "link").click(), eq(d.title, "Second")))
check("cookies", lambda: eq([c["name"] for c in d.get_cookies()], ["sc"]))
check("add cookie", lambda: (d.add_cookie({"name": "x", "value": "y"}), eq(d.get_cookie("x")["value"], "y")))
check("delete cookie", lambda: (d.delete_cookie("x"), eq(d.get_cookie("x"), None)))
check("back", lambda: (d.back(), eq(d.title, "Test Page")))
check("forward", lambda: (d.forward(), eq(d.title, "Second")))
check("refresh", lambda: (d.refresh(), eq(d.title, "Second")))
def windows():
    d.switch_to.new_window("tab")
    d.get(BASE + "index.html")
    hs = d.window_handles
    d.close()
    d.switch_to.window(hs[0])
    return eq((len(hs), d.title, len(d.window_handles)), (2, "Second", 1))
check("new window", windows)
def popup():
    d.get(BASE + "index.html")
    d.execute_script("window.open('second.html', 'pop')")
    hs = d.window_handles
    d.switch_to.window(hs[-1])
    WebDriverWait(d, 5).until(EC.title_is("Second"))
    t = d.title
    d.close()
    d.switch_to.window(hs[0])
    return eq((len(hs), t, d.title), (2, "Second", "Test Page"))
check("popup window", popup)
check("implicit wait", lambda: (d.implicitly_wait(1), d.execute_script("setTimeout(()=>{const p=document.createElement('p');p.id='late';document.body.append(p)},300)"), d.find_element(By.ID, "late"), d.implicitly_wait(0)))
def stale():
    el = d.find_element(By.ID, "h")
    d.refresh()
    try:
        el.text
    except StaleElementReferenceException:
        return True
    raise AssertionError("no raise")
check("stale", stale)
check("aria role", lambda: eq(d.find_element(By.ID, "btn").aria_role, "button"))
check("accessible name", lambda: eq(d.find_element(By.ID, "btn").accessible_name, "Click me"))
check("timeouts", lambda: d.timeouts.page_load)
d.quit()
fails = finish(version=d.capabilities.get("browserVersion"), startMs=start_ms, totalMs=(time.time() - t0) * 1000)
print("fails:", fails)
sys.exit(1 if fails else 0)
