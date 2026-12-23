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
    p.evaluate("receiveProbes({bankModels:['gpt-6.3-astra'],bankVersion:'v6',history:[]})")
    assert "gpt-6.3-astra" in p.text_content("#probeSupported") and p.is_hidden("#probeEnroll")
    p.check("#probeAccept")
    p.select_option("#probeMode", "personal")
    assert p.is_disabled("#probeRun") and p.is_visible("#probeEnroll")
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
        Builtin=False, Protocol="chat", Endpoint="https://models.example.org/v1/chat/completions", Model="beta", Secret="mock-example-only",
        Enroll=False, Confirm=True, Vocabulary=""))
    p.click("#probeOpen")
    p.fill("#probeURL", "https://models.example.org/v1")
    p.check("#probeAccept")
    p.select_option("#probeProtocol", "responses")
    assert p.is_disabled("#probeRun")
    p.check("#probeEnroll")
    p.fill("#probeVocabulary", "/private/mock")
    p.select_option("#probeMode", "bank")
    assert p.is_hidden("#probeEnroll") and "2,048" in p.inner_text("#probeBankInfo")
    assert p.is_disabled("#probeRun")
    p.check("#probeAccept")
    p.click("#probeRun")
    assert p.evaluate("events.at(-1).probe.Protocol") == "responses"
    assert p.evaluate("events.at(-1).probe.Secret") == ""
    assert p.evaluate("events.at(-1).probe.Builtin && !events.at(-1).probe.Enroll && !events.at(-1).probe.Vocabulary")
    p.evaluate("receiveProbes({step:2,total:3,busy:true})")
    assert "2/3" in p.inner_text("#probeStatus")
    p.click("#probeCancel")
    assert p.evaluate("events.at(-1).action") == "probeCancel"
    p.evaluate("""receiveProbes({busy:false,history:[{Model:'beta',Channel:'hash',At:1234,Fault:'HTTP 429',
       Features:{},Input:12,Output:8,Cached:0,Requests:2,Metered:1,Results:['未知','未知','未知']}]})""")
    p.click("#probeHistory summary")
    assert "HTTP 429" in p.inner_text("#probeHistory") and "20 Token" in p.inner_text("#probeTotals")
    assert p.evaluate("$('usagePage').scrollWidth <= innerWidth")
    p.evaluate("""receiveProbes({history:[{Protocol:'responses',Model:'beta',Channel:'hash',At:1234,
      Bank:{Version:'v6',Verdict:'拒判：冲突',Samples:3,Probability:.76,Unknown:.1},Features:{},Input:5,Output:7,
      Cached:2,CacheReports:1,Reasoning:3,ReasoningReports:1,Requests:3,Metered:1}]})""")
    p.click("#probeHistory summary")
    assert all(token in p.inner_text("#probeHistory") for token in ["Responses", "拒判", "推理 3", "缓存读取 2", "76.00%"])
    assert "基线" not in p.inner_text("#probeHistory")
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
