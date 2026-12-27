"""Offline quick-check controls, bridge consent, result rendering and rechecks."""
import os

from playwright.sync_api import sync_playwright
from ui_documents import document

with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv('CHROMIUM'))
    p = browser.new_page(viewport=dict(width=1050, height=850))
    p.set_default_timeout(3000)
    errors = []
    p.on('pageerror', lambda exc: errors.append(str(exc)))
    p.on('request', lambda req: errors.append(req.url) if req.url.startswith('http') else None)
    p.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
                  window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
    p.set_content(document(False))
    p.evaluate("receive({event:'ready',prefs:{},native:true})")
    p.click("#localOnly")
    p.click('[data-page="models"]')
    model = "gpt-6.3-astra"
    site = dict(id="west", name="West", platform="cpa", manage=True, version="v8", root="https://example.org/proxy", color="teal")
    rows = [dict(id=i, name="mock-"+str(i), site=site["id"], platform="cpa", status="active",
                 probeMark="west"+str(i), group=i, local=i) for i in (1, 2)]
    p.evaluate("x=>receive(x)", dict(event="snapshot", prefs=dict(sites=[site]), sites=[site], rows=rows, hasKey=True, time=1234))
    builtin = dict(ID="dingdong-v1", Revision="rev", Name="叮咚鸡", Mode="contains", Prompt="叮咚鸡？", Expected="大狗叫")
    state = dict(quickSites=dict(w="west"), questions=[builtin], history=[])

    def update():
        p.evaluate('b=>receiveProbes(b)', state)

    def last():
        return p.evaluate("events.at(-1)")

    def preview():
        request = last()
        assert request["action"] == "windowBrowse"
        state["browse"] = dict(Seq=request["probe"]["Browse"]["Seq"], Site="west", Group=0, Models=[model],
                               Preview=dict(Site="west", Group=0, Model=model, Scope="new",
                                            At=p.evaluate("Date.now()"),
                                            Members=[dict(Mark=row["probeMark"], Name=row["name"]) for row in rows]))
        update()
        del state["browse"]

    update()
    p.click('#winOpen')
    p.select_option('#winEngine', 'quick')
    p.select_option('#winSite', 'west')
    preview()
    assert p.is_visible('#quickBox') and p.is_hidden('#winPingBox') and p.is_hidden('#winGuardBox')
    assert p.is_visible('#winSecret') and p.is_hidden('#winMode') and p.input_value('#winModel') == model
    assert p.inner_text('#quickPrompt') == '叮咚鸡？' and p.inner_text('#quickAnswer') == '大狗叫'
    p.click('#quickAdd')
    p.fill('#quickName', '语气')
    p.fill('#quickText', '请说你好')
    p.select_option('#quickMode', 'any')
    p.fill('#quickExpected', '你好\n您好')
    p.click('#quickSave')
    assert last()['action'] == 'quickSave'
    custom = dict(last()['probe']['Question'], ID='user01', Revision='two')
    state.update(questions=[builtin, custom], quickSelected='user01')
    update()
    assert p.inner_text('#quickPrompt') == '请说你好'
    p.click('#quickEdit')
    p.click('#quickDiscard')
    p.click('#quickDelete')
    p.click('#quickDelete')
    assert last()['action'] == 'quickDelete'
    state.update(questions=[builtin], quickSelected=builtin['ID'])
    update()
    p.click('#winFilters [data-win=all]')
    p.fill('#winSecret', 'test-only-key')
    assert p.is_visible('#quickNonStream') and not p.is_checked('#quickNonStream')
    p.check('#quickNonStream')
    p.click('#winRun')
    assert '请求 JSON' in p.inner_text('#winScope')
    p.click('#winBack')
    p.click('#winAdvanced > summary')
    p.select_option('#winProtocol', 'chat')
    assert p.is_hidden('#quickNonStream')
    p.select_option('#winProtocol', 'responses')
    p.uncheck('#quickNonStream')
    assert '共 6 次' in p.inner_text('#quickEstimate')
    for count in (1, 5, 10, 3):
        p.check(f'.quickTimes [value="{count}"]')
        assert f'共 {count*2} 次' in p.inner_text('#quickEstimate')
    assert p.evaluate("!events.some(e=>['windowPing','windowStart'].includes(e.action))")
    if os.getenv("QP_CAPTURE"):
        p.locator("#quickBox").screenshot(path="../quick-form.png")
    p.click('#winRun')
    assert p.is_disabled('#winSubmit') and '6 次' in p.inner_text('#winBudget')
    assert '叮咚鸡？' in p.inner_text('#winScope') and p.is_hidden('#winPublic')
    p.check('#winTerms')
    p.click('#winSubmit')
    payload = last()['probe']
    assert payload['Window']['Quick'] == dict(ID='dingdong-v1', Revision='rev', Effort='high')
    assert payload['Window']['Limit'] == 3 and payload['Window']['API'] == 'quick'
    assert payload['Window']['Engine'] == 'quick' and payload['Secret'] == 'test-only-key'
    assert 'Address' not in payload['Window'] and '大狗叫' not in str(payload)
    assert not p.input_value('#winSecret')
    state['history'] = [
        dict(Account=target, Target=target, Binding='window', SiteScope='w', Platform='cpa',
             Channel=target, Model=model, Protocol='responses', Engine='quick', Recovery='已恢复',
             At=1700000000000+i, Requests=3, Input=21, Output=12, Metered=3, Receipts=[target]*3,
             Quick=dict(payload['Window']['Quick'], Name='叮咚鸡', Mode='contains', Group=0, Batch='b', Ref=target,
                        Planned=3, Hits=i+2, Trials=[dict(Hit=j<i+2, MS=1700, Input=7, Output=4, Saved=True) for j in range(3)]))
        for i, target in enumerate(('west1', 'west2'))]
    state['history'][0]['Quick'].update(Metadata=2, RateLimits=1)
    update()
    assert '1 个需复核' in p.inner_text('#quickLatest')
    p.click('#quickLatest [data-quick=details][data-ref=west1]')
    assert '元数据 2 条、额度通知 1 条' in p.inner_text('#probeHistory')
    p.click('#probeHistory [data-quick=read]:visible')
    assert last()['action'] == 'quickRead'
    p.evaluate("quickAnswers('west1',['<img src=x>','大狗叫！','其他'])")
    assert p.locator(".quickTrial img").count() == 0 and '大狗叫！' in p.inner_text('#probeHistory')
    if os.getenv("QP_CAPTURE"):
        p.locator("#quickLatest").screenshot(path="../quick-summary.png")
    p.click('#quickLatest [data-quick=retry]')
    preview()
    assert p.locator('#winAccounts :checked').count() == 1 and p.is_checked('#winAccounts [value=west1]')
    assert not p.input_value('#winSecret') and not p.is_checked('#winTerms')
    p.click('#quickLatest [data-quick=deepBatch]')
    preview()
    assert p.input_value('#winMode') == 'deep' and p.input_value('#winEngine') == 'local'
    assert p.is_checked('#winAccounts [value=west1]') and p.is_disabled('#winRun')
    assert p.evaluate("events.filter(e=>e.action==='windowStart').length===1")
    state['history'][1]['Account'] = ''
    state['history'][1]['RecoveryFault'] = '待恢复'
    update()
    assert '恢复异常' in p.inner_text('#quickLatest') and '100%' not in p.inner_text('#quickLatest')
    broken = state['history'][0]
    broken.update(Fault='流式响应未通过验证（SSE_UNKNOWN_EVENT）', Account='')
    broken['Quick'].update(Trials=[], Hits=0, Quarantine=[dict(Class='response_extension', First=4, Count=1)])
    update()
    p.click('#quickLatest [data-quick=details][data-ref=west1]')
    assert '非流式兼容模式' in p.inner_text('#probeHistory') and '首次 #4' in p.inner_text('#probeHistory')
    p.click('#probeHistory [data-quick=repeat]:visible')
    preview()
    assert not p.is_checked('#quickNonStream')
    p.check('#quickNonStream')
    p.fill('#winSecret', 'test-only-key')
    p.click('#winRun')
    p.check('#winTerms')
    p.click('#winSubmit')
    assert last()['probe']['Window']['Quick']['NonStream'] is True
    assert p.evaluate("events.filter(e=>e.action==='windowStart').length===2")
    broken['Quick']['NonStream'] = True
    update()
    p.click('#quickLatest [data-quick=details][data-ref=west1]')
    assert '站点仍返回流式数据' in p.inner_text('#probeHistory')
    p.click('#probeHistory [data-quick=repeat]:visible')
    preview()
    assert p.is_checked('#quickNonStream') and not p.is_checked('#winTerms')
    assert p.evaluate("$('usagePage').scrollWidth <= innerWidth")
    assert not errors, errors
    browser.close()
    print("Quick checks, local question bank, billing consent, privacy and review passed")
