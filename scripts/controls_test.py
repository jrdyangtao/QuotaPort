"""Exercise the two bundled views against an isolated, synthetic native bridge."""
from datetime import datetime
import os
from playwright.sync_api import sync_playwright
from ui_documents import document

now = int(datetime.fromisoformat("2026-12-21T15:15:00+08:00").timestamp())
sub = dict(id="east", name="新加坡", platform="sub", at=now, color="teal",
           root="https://east.example.org", manage=True, manageRoute=True, allowCards=True, remember=True, localKey=True)
cpa = dict(sub, id="west", name="美国西部", platform="cpa", color="purple", manageRoute=False, root="https://west.example.org")
a = dict(site="east", id=41, name="maple@example.com", platform="sub", plan="plus",
         baseStatus="active", status="active", sample=now, ends=now+19*86400,
         schedulable=True, canManage=True, canRoute=True, operationMark="one", cardMark="card",
         five=dict(left=38, reset=now+12000), week=dict(left=72, reset=now+355000),
         cards=dict(count=1, dates=[now+11*86400]))
b = dict(a, status="paused", name="oak@example.com", id=42, schedulable=False, operationMark="two",
         five=dict(left=67, reset=now+7300), cards=dict(count=0))
c = dict(a, id=43, name="juniper@example.com", disabled=True, baseStatus="inactive", status="inactive",
         excluded=True, operationMark="three", cards=dict(count=0))
d = dict(a, site="west", id=41, name="birch@example.com", platform="cpa", operationMark="four",
         canRoute=False, schedulable=None, five=dict(left=82, reset=now+7800))
e = dict(d, id=50, name="spruce@example.com", status="rate_limited", operationMark="five", cards=dict(count=0))
rows = [a, b, c, d, e]

with sync_playwright() as driver:
    browser = driver.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    for panel in [True, False]:
        errors = []
        page = browser.new_page(viewport=dict(width=380 if panel else 1180, height=846 if panel else 898), timezone_id="Asia/Shanghai")
        page.set_default_timeout(4000)
        page.on("pageerror", lambda err: errors.append(str(err)))
        page.on("console", lambda msg: errors.append(msg.text) if msg.type=="error" else None)
        page.clock.set_fixed_time(now)
        page.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
            window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        page.set_content(document(panel))

        def receive(current=rows, mode="all", history=None, busy=False):
            flags = dict(enabledOnly=mode!="all", routingOnly=mode=="routing")
            sites = [sub, cpa]
            snapshot = dict(rows=current, sites=sites, connected=True, options=dict(sort="server"), busy=busy, at=now, **flags)
            if not panel:
                snapshot.update(event="snapshot", reason="accountStatus", hasKey=True, time=now,
                                prefs=dict(minutes=5,sites=sites,**flags), cardHistory=history or [])
            page.evaluate("s=>receive(s)",snapshot)
            assert not errors, errors

        def picture(name):
            if os.getenv("CONTROLS_PREVIEW"):
                page.mouse.move(1,1)
                page.wait_for_timeout(200)
                page.screenshot(path="docs/controls-"+name+".png")

        def close_detail(key):
            page.click('[data-id="'+key+'"]' if panel else '#closeDetail')

        sub.update(manage=False, manageRoute=False)
        once = dict(a, canManage=False, canRoute=False, operationMark="", statusOnce="consent-one")
        receive([once]+rows[1:])
        if panel:
            page.click('[data-id="east:41"]')
            page.click("#changeStatus")
        else:
            page.click('[data-id="east:41"] [data-remote]')
        assert "授权本次并停用" in page.inner_text("#applyRemote")
        page.click("#applyRemote")
        assert page.evaluate("events.filter(x=>x.action==='accountStatus').at(-1)") == dict(
            action="accountStatus", site="east", id=41, target=True, authorizeOnce=True, operationMark="consent-one")
        receive([dict(once,disabled=True,status="inactive",baseStatus="inactive",statusOnce="consent-two")]+rows[1:])
        page.click("#changeStatus")
        assert "授权本次并启用" in page.inner_text("#applyRemote")
        page.click("#applyRemote")
        assert page.evaluate("events.filter(x=>x.action==='accountStatus').at(-1).target") is False
        receive([once]+rows[1:])
        close_detail("east:41")
        page.evaluate("events.length=0")
        sub.update(manage=True, manageRoute=True)
        receive()
        assert page.locator(".row").count()==5
        if not panel:
            picture("dashboard")
        for mode, expected in [("enabled", "269%"), ("routing", "120%"), ("all","307%")]:
            page.select_option("#statistics",mode)
            msg=page.evaluate("events.filter(s=>s.action==='statistics').at(-1)")
            assert msg['enabledOnly']==(mode!="all") and msg.get('routingOnly',False)==(mode=="routing")
            receive(mode=mode)
            assert page.input_value("#statistics")==mode
            metrics=page.locator(".summary strong" if panel else ".total").all_text_contents()
            assert metrics[0]==expected,metrics
            assert page.locator(".row").count()==5

        page.click('[data-id="east:41"]')
        assert page.is_enabled('#changeSchedule') and page.is_enabled('#changeStatus')
        if panel:
            picture("menu")
        page.click("#changeSchedule")
        assert "暂停调度" in page.inner_text('#confirmText') and sub["name"] in page.inner_text('#confirmText')
        page.click("#dismissRemote")
        request="events.filter(x=>['accountStatus','accountSchedule'].includes(x.action))"
        assert not page.evaluate(request)
        page.click("#changeStatus")
        receive([dict(a,operationMark="other")]+rows[1:])
        assert not page.is_visible('#applyRemote')
        receive()
        page.click("#changeSchedule")
        page.evaluate("()=>{const b=$('applyRemote'); b.click();b.click()}")
        assert page.evaluate(request)==[dict(action="accountSchedule",site="east",id=41,target=True,operationMark="one")]
        changed=[dict(a,status="paused",schedulable=False,operationMark="paused",operationNote="暂停调度 · 已回读站点并确认")]+rows[1:]
        receive(changed)
        assert page.inner_text("#changeSchedule")=="开启调度"
        assert "已回读" in page.inner_text("#remoteMsg")
        page.click("#changeStatus")
        assert "已暂停" in page.inner_text("#confirmRemote")
        page.click("#applyRemote")
        assert page.evaluate(request+".at(-1)")==dict(action="accountStatus",site="east",id=41,target=True,operationMark="paused")
        receive([dict(changed[0],disabled=True,baseStatus="inactive",status="inactive",operationMark="off")]+rows[1:])
        assert page.inner_text("#changeStatus")=="启用账号" and page.inner_text("#changeSchedule")=="开启调度"
        page.click("#changeStatus")
        page.click("#applyRemote")
        assert page.evaluate(request+".at(-1).target")==False
        receive(changed)
        close_detail("east:41")
        page.click('[data-id="west:41"]')
        assert page.is_visible("#changeStatus") and not page.is_visible("#changeSchedule")
        page.click("#changeStatus")
        page.click("#applyRemote")
        assert page.evaluate(request+".at(-1)")==dict(action="accountStatus",site="west",id=41,target=True,operationMark="four")
        receive()
        close_detail("west:41")
        receive([dict(a,canManage=False,canRoute=True,operationMark="route")]+rows[1:])
        page.click('[data-id="east:41"]')
        assert page.is_visible("#changeSchedule") and not page.is_visible("#changeStatus")
        receive([dict(a,offline=True)]+rows[1:])
        assert page.is_disabled("#changeSchedule")
        close_detail("east:41")
        if panel:
            page.set_viewport_size(dict(width=380,height=530))
            page.emulate_media(color_scheme="dark")
            receive([dict(a,name="example"*15+"@example.org")]+rows[1:])
            page.click('[data-id="east:41"]')
            page.click("#changeSchedule")
            assert page.locator('#remote').evaluate("el=>el.scrollWidth<=el.clientWidth+1")
            page.click("#dismissRemote")
        else:
            entry=dict(Site=sub["name"], Account=a["name"], Platform="sub", At=now, Status="changed", Note="已回读站点并确认")
            history=[dict(entry,Operation="暂停调度",From="已开启调度",Actual="已暂停调度"),
                     dict(entry,Site=cpa['name'],Platform='cpa',Account=d['name'],At=now-8100,Operation="启用账号",From="已停用",Actual="已启用"),
                     dict(entry,Status="done",At=now-9500,Note="已使用 1 张重置卡",Before=dict(Five=a["five"],Week=a["week"],Cards=a["cards"]),
                          After=dict(Five=dict(left=100),Week=a["week"],Cards=dict(count=0)))]
            receive(history=history)
            page.click("#cardHistoryBtn")
            assert page.locator(".creditRecord").count()==3 and "已暂停调度" in page.inner_text("#cardDialog")
            assert "38% → 100%" in page.inner_text("#cardDialog")
            picture("log")
            page.click("#dismissCard")
            page.click("#settings")
            page.locator("[data-action=edit]").first.click()
            assert page.is_checked("#manage") and page.is_checked("#manageRoute")
            page.fill("#root","https://changed.example.org")
            assert all(not page.is_checked("#"+k) for k in ("manage","manageRoute","allowCards"))
            page.check("#manageRoute")
            page.fill("#key","test-key")
            page.click("#submit")
            msg=page.evaluate("events.at(-1)")
            assert msg["manageRoute"] and not msg["manage"] and not msg["allowCards"]
        assert not errors, errors
    browser.close()
print("Status and scheduling controls, confirmation, mixed history, all scopes, compact/dark UI passed")

