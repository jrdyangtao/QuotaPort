"""Offline checks of the WebKit bridge payloads, rendering, consent and navigation."""
import os
from playwright.sync_api import sync_playwright
from ui_documents import document

with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    errors = []

    def frame(panel=False):
        page = browser.new_page(viewport=dict(width=380 if panel else 910, height=600), color_scheme="dark")
        page.set_default_timeout(3000)
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        page.on("request", lambda req: errors.append(req.url) if req.url.startswith("http") else None)
        page.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
                      window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        page.set_content(document(panel))
        return page

    p = frame()
    p.evaluate("receive({event:'ready',prefs:{},native:true})")
    p.click("#localOnly")
    p.evaluate("""receiveUsage({data:{Rows:[],Files:1,Projects:[],Config:{Projects:{},Orca:{}},
      Orca:{Bots:{b:'Bot'},Links:{s:'c'},Chats:{c:{Bot:'b',Title:'<img src=x>'}}},
      Models:[{Session:'s',At:1234,Model:'alpha',Window:64000,Effort:'high',Home:'hash',
      Changes:[{At:1234,Field:'模型',Before:'beta',After:'alpha',Applied:false}]}]}})""")
    p.click('[data-page="models"]')
    p.click("#modelSessions summary")
    assert "原因未知" in p.inner_text("#modelSessions") and "Bot" in p.inner_text("#modelSessions")
    assert not p.locator("#modelSessions img").count()
    p.click("#probeOpen")
    p.fill("#probeURL", "https://models.example.org/v1/chat/completions")
    p.fill("#probeModel", "alpha")
    p.fill("#probeKey", "mock-example-only")
    assert not p.evaluate("events.some(e=>e.action.startsWith('probe'))")
    assert p.is_disabled("#probeRun")
    p.check("#probeAccept")
    p.fill("#probeModel", "beta")
    assert p.is_disabled("#probeRun")
    p.check("#probeAccept")
    p.click("#probeRun")
    assert p.input_value("#probeKey") == ""
    assert p.evaluate("events.at(-1)") == dict(action="probeStart", probe=dict(
        Protocol="chat", Endpoint="https://models.example.org/v1/chat/completions", Model="beta", Secret="mock-example-only",
        Enroll=False, Confirm=True, Vocabulary=""))
    p.click("#probeOpen")
    p.fill("#probeURL", "https://models.example.org/v1")
    p.check("#probeAccept")
    p.select_option("#probeProtocol", "responses")
    assert p.is_disabled("#probeRun")
    p.check("#probeAccept")
    p.click("#probeRun")
    assert p.evaluate("events.at(-1).probe.Protocol") == "responses"
    assert p.evaluate("events.at(-1).probe.Secret") == ""
    p.evaluate("receiveProbes({step:4,busy:true})")
    p.click("#probeCancel")
    assert p.evaluate("events.at(-1).action") == "probeCancel"
    p.evaluate("""receiveProbes({busy:false,history:[{Model:'beta',Channel:'hash',At:1234,Fault:'HTTP 429',
       Features:{},Input:12,Output:8,Cached:0,Requests:2,Metered:1,Results:['未知','未知','未知']}]})""")
    p.click("#probeHistory summary")
    assert "HTTP 429" in p.inner_text("#probeHistory") and "20 Token" in p.inner_text("#probeTotals")
    assert p.evaluate("$('usagePage').scrollWidth <= innerWidth")
    p.click("#probeClear")
    assert p.evaluate("events.at(-1).action") == "probeCancel"
    p.click("#probeClear")
    assert p.evaluate("events.at(-1).action") == "probeClear"
    p.click('[data-page="tokens"]')
    assert p.is_hidden("#modelPage") and p.is_visible("#usageBody")
    q = frame(True)
    q.evaluate("receive({options:{sort:'five'},usage:{ModelIssues:2},probeIssues:1,rows:[],sites:[]})")
    assert "3" in q.inner_text("#panelModels")
    q.click("#panelModels")
    assert q.evaluate("events.some(e=>e.action==='modelMain')")
    assert not errors, errors
    browser.close()
    print("Model page, Orca names, privacy, consent, history and popover passed")
