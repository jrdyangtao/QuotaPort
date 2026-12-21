"""Verify the update controls and the panel bridge without a live site."""
import os
from playwright.sync_api import sync_playwright
from ui_documents import document

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    page = browser.new_page(viewport={"width": 980, "height": 700}, timezone_id="Asia/Shanghai")
    page.set_default_timeout(4000)
    errors = []
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
        window.webkit={messageHandlers:{panel:bridge,quota:bridge}}""")
    page.set_content(document(False))
    page.evaluate("receive({event:'ready',prefs:{},native:true})")
    page.click("#updateTab")
    assert page.evaluate("events.at(-1).action") == "updatesRead"
    opts = dict(startup=True, hours=6, download=True, onQuit=False, beta=False)
    state = dict(current=dict(version="1.0.0", build=20), available="", notes="",
                 supported=True, options=opts, checked=1797825240, message="已是最新版本")
    def update(**fields):
        page.evaluate("updates=>receive({event:'updates',updates})", dict(state, **fields))
    update()
    assert page.is_hidden("#upOffer") and page.is_checked("#upStartup")
    assert page.evaluate("document.querySelector('#setup').scrollWidth <= document.querySelector('#setup').clientWidth")
    if os.getenv("CONTROLS_PREVIEW"):
        page.mouse.move(3, 3)
        page.locator("#setup").screenshot(path="docs/updates.png")
    page.check("#upQuit")
    assert page.evaluate("events.at(-1).updateOptions.onQuit")
    page.uncheck("#upDownload")
    assert page.is_disabled("#upQuit") and not page.evaluate("events.at(-1).updateOptions.onQuit")
    page.select_option("#upHours", "12")
    assert page.evaluate("events.at(-1).updateOptions.hours")==12
    page.click("#upCheck")
    assert page.evaluate("events.at(-1).action") == "updateCheck"
    update(busy=True)
    assert page.is_disabled("#upCheck")
    update(available="1.0.1", notes="<img src=x>", ready=True)
    assert not page.locator("#upOffer img").count()
    for key in ("Skip","Later","Install"):
        page.click("#up"+key)
        assert page.evaluate("events.at(-1).action") == "update"+key
    page.click('[data-link="issues"]')
    assert page.evaluate("events.at(-1)") == dict(action="updateLink", link="issues")
    page = browser.new_page(viewport=dict(width=380, height=545))
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.set_default_timeout(4000)
    page.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
        window.webkit={messageHandlers:{panel:bridge,quota:bridge}}""")
    page.set_content(document(True))
    page.evaluate("receive({options:{},update:'1.0.1',rows:[],sites:[]})")
    page.click("#panelUpdate")
    assert page.evaluate("events.at(-1).action") == "updateInstall"
    assert not errors, errors
    print("Update preferences, check, skip, deferred install, links and panel passed")
    browser.close()
