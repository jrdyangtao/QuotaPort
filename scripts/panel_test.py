"""Check both real embedded documents with a simulated WebKit bridge."""
import os
from datetime import datetime
from pathlib import Path
from playwright.sync_api import sync_playwright


from ui_documents import document


def receive(page, event):
    page.evaluate("s=>window.receive(s)", event)


with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    errors = []

    def frame(panel):
        w, h = (380, 600) if panel else (1170, 744)
        page = browser.new_page(viewport=dict(width=w, height=h), timezone_id="Asia/Shanghai")
        page.set_default_timeout(2500)
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" else None)
        page.evaluate("""window.events=[];
          const bridge={postMessage:s=>window.events.push(JSON.parse(s))};
          window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        page.set_content(document(panel))
        assert not errors, errors
        return page

    main, panel = frame(False), frame(True)
    now = int(datetime.fromisoformat("2026-12-20T16:10:00+08:00").timestamp())
    for page in (main, panel):
        page.clock.set_fixed_time(now)
    assert panel.evaluate("events[0].action") == "panelReady"
    assert main.evaluate("events[0].action") == "boot"
    opts = dict(scope="", mode="five", sort="five", showDock=False, showMain=False)
    appearance = dict(event="appearance", options=opts, loginState=0, problem="")
    receive(main, appearance)
    receive(main, dict(event="ready", native=True, prefs=dict(root="", minutes=5), hasKey=False))
    main.click("#menuTab")
    assert main.is_checked("#hideDock") and not main.is_checked("#login")
    if os.getenv("SCREENSHOT") or os.getenv("CARD_PREVIEW"):
        main.locator("#setup").screenshot(path="docs/preferences.png")
    main.select_option("#menuMode", "both")
    main.select_option("#menuSort", "week")
    main.check("#login")
    main.uncheck("#hideDock")
    main.click("#saveMenu")
    event = main.evaluate("events.at(-1)")
    assert event == dict(action="menuSave", options=dict(opts,mode="both",sort="week",showDock=True),login=True)
    receive(main,dict(appearance,saved=True,loginState=2))
    assert "允许" in main.inner_text("#menuMsg")
    assert main.is_checked("#weekly") and not main.is_checked("#sessionNotify")
    main.uncheck("#weekly")
    assert main.is_disabled("#weekRate") and main.is_disabled("#weekNotify")
    main.check("#weekly")
    main.fill("#weekRate", "15")
    assert not main.is_checked("#cardNotify") and main.is_enabled("#cardNotify")
    main.check("#cardNotify")
    main.check("#sessionNotify")
    main.check("#weekNotify")
    main.click("#saveMenu")
    assert main.evaluate("events.at(-1).options") == dict(opts, weekRate=15, weekNotify=True, sessionNotify=True,cardNotify=True)
    receive(main,dict(appearance,saved=True,loginState=2))
    main.click("#siteTab")
    main.click("#example")
    if os.getenv("SCREENSHOT"):
        main.emulate_media(color_scheme="dark")
        main.wait_for_timeout(300)
        assert main.locator(".row").first.evaluate("e=>getComputedStyle(e).backgroundColor") != "rgb(255, 255, 255)"
        main.screenshot(path="dist/dark.png")
    data = main.evaluate("events.at(-1)")
    assert data["action"] == "demo"
    rows = data["rows"]
    # The first sorted row has a 5h reset at 18:35 and a 7d reset four days later.
    rows[2]["five"]["reset"] = now + (2*60+25)*60
    rows[2]["week"]["reset"] = now + 4*86400 - 90*60
    state = dict(rows=rows,sites=data["sites"],options=opts,at=now,connected=False,demo=True,notes={},message="",progress="",busy=False)
    receive(panel,state)
    assert "演示数据" in panel.inner_text("#status")
    assert panel.locator(".summary strong").all_text_contents() == ["668%", "521%"]
    assert panel.locator("article").count() == 10
    assert panel.locator(".name b").first.text_content() == "Cedar 设计"
    assert "7" in panel.inner_text("#stats")
    assert panel.evaluate("document.documentElement.scrollWidth<=380")
    if os.getenv("SCREENSHOT"):
        panel.screenshot(path="docs/menu.png")
    def check_reset_layout():
        assert panel.locator(".row").evaluate_all("""rows=>rows.every(r=>{
            const box=e=>e.getBoundingClientRect(), caption=r.querySelector('.caption');
            const [five,week]=Array.from(r.querySelectorAll('.resetTime'),box);
            return box(r).height<=63 && r.scrollWidth<=r.clientWidth &&
                caption.scrollWidth<=caption.clientWidth && five.right<week.left &&
                five.top===week.top && week.right<=box(r.querySelector('.arrow')).left &&
                box(r.querySelector('.pct')).bottom<=five.top &&
                Math.abs(box(r.querySelectorAll('.pct')[0]).right-five.right)<1 &&
                Math.abs(box(r.querySelectorAll('.pct')[1]).right-week.right)<1 &&
                box(r.querySelector('.name')).bottom<=five.top;
        })""")

    expected = ["18:35", "12/24 14:40"]
    assert panel.locator(".row").first.locator(".resetTime").all_text_contents() == expected
    assert "重置还剩" not in panel.inner_text("#list")
    check_reset_layout()
    sample_rows = rows.copy()
    sample_rows[2] = dict(rows[2], week=dict(left=36,reset=now+8*3600))
    sample_rows[8] = dict(rows[8], week=dict(left=18,reset=now+5*3600))
    outlook = {
        "hk:107":dict(Level="miss", Rate=15, Windows=2, Miss=3.75, Capacity=32.25, Source="learned", Samples=4),
        "us:107":dict(Level="now", Rate=15, Windows=1, Need=20, Capacity=20.4, Source="learned", Samples=2),
    }
    receive(panel,dict(state,rows=sample_rows,outlook=outlook))
    assert "2 个账号" in panel.inner_text("#weekStrip")
    assert len(panel.locator(".riskLine").all_text_contents())==2
    assert "3.8%" in panel.inner_text(".riskLine.miss")
    panel.click("#weekStrip")
    assert panel.locator("article").count()==2 and panel.get_attribute("#weekStrip","aria-pressed")=="true"
    assert "20%" in panel.inner_text(".riskLine.now")
    panel.click('[data-id="hk:107"]')
    assert "32.25%" in panel.inner_text(".weekDetail") and "4 组" in panel.inner_text(".weekDetail")
    assert panel.evaluate("document.documentElement.scrollWidth<=380")
    panel.click('[data-id="hk:107"]')
    if os.getenv("SCREENSHOT"):
        panel.screenshot(path="docs/menu-weekly.png")
    panel.click("#weekStrip")
    # Different counts for two accounts, with both warning types present.
    due = {"hk:107":[now+6*86400],"us:107":[now+600,now+2*86400]}
    sample_rows[8] = dict(sample_rows[8],cards=dict(count=2, dates=due["us:107"],cached=False))
    receive(panel,dict(state,rows=sample_rows,outlook=outlook,expiring=due))
    assert "3 张重置卡" in panel.inner_text("#cardStrip")
    panel.click("#cardStrip")
    assert panel.locator("article").count()==2 and panel.get_attribute("#cardStrip","aria-pressed")=="true"
    assert "12/20 16:20" in panel.inner_text('[data-id="us:107"] .expiryLine')
    assert panel.locator(".expiryLine").evaluate_all("""els=>els.every(e=>{
        const r=e.closest(".row"), w=r.querySelector(".riskLine");
        return w.getBoundingClientRect().bottom<=e.getBoundingClientRect().top &&
          r.scrollWidth<=r.clientWidth && e.scrollWidth<=e.clientWidth;
    })""")
    if os.getenv("CARD_PREVIEW"):
        panel.set_viewport_size(dict(width=380,height=724))
        panel.screenshot(path="docs/menu-card-alerts.png")
        panel.set_viewport_size(dict(width=380,height=600))
    panel.click('[data-id="us:107"]')
    assert panel.locator(".detail .dueDate").count()==2 and "还剩 10 分钟" in panel.inner_text(".detail")
    panel.click("#weekStrip")
    assert panel.get_attribute("#cardStrip","aria-pressed")=="false"
    panel.click("#weekStrip")
    # Only the newest reading of a mirrored account counts in the all-sites view.
    mirror=dict(sample_rows[8],group=sample_rows[2]["group"],sample=now+1)
    receive(panel,dict(state,rows=[sample_rows[2],mirror],expiring=due))
    assert "2 张重置卡" in panel.inner_text("#cardStrip")
    assert panel.locator(".expiryLine").count()==1
    receive(panel,state)
    assert not panel.is_visible("#cardStrip") and not panel.locator(".expiryLine").count()
    assert not panel.is_visible("#weekStrip") and not panel.locator(".riskLine").count()
    receive(main,dict(event="outlook",outlook=outlook,expiring={"hk:107":due["hk:107"]}))
    assert "1 张临期" in main.inner_text("#cardSummary")
    main.click("#cardSummary")
    assert main.locator(".row").count()==1 and "1 张临期" in main.inner_text(".cardAlert")
    main.click(".row")
    assert "还剩 6 天" in main.inner_text("#detailContent .dueDate")
    main.click("#closeDetail")
    main.click('#filters [data-mode="issues"]')
    assert main.locator('[data-id="hk:107"]').count()==1
    main.click("#cardFilter")
    assert main.locator(".row").count()==1
    main.click("#weekFilter")
    assert main.locator(".row").count()==2 and main.locator(".weekFlag").count()==2
    main.set_viewport_size(dict(width=910,height=660))
    assert main.evaluate("document.documentElement.scrollWidth<=910")
    assert main.locator(".toolbar").evaluate("e=>e.scrollWidth<=e.clientWidth")
    assert main.locator(".cardAlert").evaluate("e=>e.scrollHeight<=e.closest('.row').clientHeight")
    if os.getenv("CARD_PREVIEW"):
        main.screenshot(path="dist/card-small.png")
    assert main.locator(".weekFlag").evaluate_all("els=>els.every(el=>el.scrollWidth<=el.clientWidth)")
    if os.getenv("SCREENSHOT"):
        main.screenshot(path="dist/small-week.png")
    main.set_viewport_size(dict(width=1170,height=744))
    main.click('[data-mode="all"]')
    receive(main,dict(event="outlook",outlook={}))
    assert not main.is_visible("#weekFilter") and not main.is_visible("#cardFilter")
    nevents=panel.evaluate('events.filter(e=>e.action!=="quotaHeight").length')
    panel.select_option('#siteScope','us')
    assert panel.locator(".summary strong").all_text_contents() == ["274%","197%"]
    assert panel.locator("article").count() == 4
    panel.select_option('#siteScope','hk')
    assert panel.locator(".summary strong").all_text_contents() == ["394%","324%"]
    assert panel.evaluate('events.filter(e=>e.action!=="quotaHeight").length')==nevents
    assert panel.locator('.caption .badge').count()==0
    assert panel.locator(".row").first.locator(".resetTime").all_text_contents() == expected
    check_reset_layout()
    panel.click('[data-id="hk:105"]')
    assert "2 张" in panel.inner_text(".detail")
    assert "重置" in panel.inner_text(".detail")
    panel.emulate_media(color_scheme="dark")
    if os.getenv("SCREENSHOT"):
        panel.screenshot(path="docs/menu-dark.png")
    panel.click('[data-id="hk:105"]')
    assert panel.locator(".detail").count() == 0
    panel.click('[data-sort="week"]')
    assert panel.locator(".name b").first.text_content()=="Echo 开发"
    panel.select_option('#siteScope','')
    edge=[dict(rows[0],name="<img src=x>",five=dict(left=0,reset=now+600)),
          dict(rows[1],week=None,five=dict(left=97,reset=now-1),cards=None),
          dict(rows[2],problem="timeout",cards=None),dict(rows[3],duplicate=True)]
    state.update(connected=True,demo=False,rows=edge)
    receive(panel,state)
    assert panel.locator(".summary strong").all_text_contents() == ["0%", "72%"]
    assert panel.locator("img:not(.logo)").count()==0
    assert panel.locator(".pct.none").count()==1
    assert panel.locator('[data-id="hk:106"] .resetTime').all_text_contents()==["待刷新", "—"]
    assert "读取异常" in panel.inner_text('[data-id="hk:107"]')
    assert "重复账号" in panel.inner_text('[data-id="hk:108"]')
    check_reset_layout()
    # A long email, cached cards and site must not crowd either reset time.
    long_sites = [dict(data["sites"][0], name="特别长的站点名称一二三"), data["sites"][1]]
    full = dict(rows[2], name="long-account-name-for-the-menu@example.org",
                cards=dict(count=12, cached=True, dates=[]), unknown=True)
    only_week = dict(rows[0], five=None, week=full["week"])
    only_five = dict(rows[1], week=dict(left=13,reset=0), five=dict(left=20,reset=now+9*3600))
    receive(panel, dict(state,sites=long_sites,rows=[full,only_week,only_five]))
    assert panel.locator('[data-id="hk:107"] .resetTime').all_text_contents()==expected
    assert panel.locator('[data-id="hk:105"] .resetTime').all_text_contents()==["—",expected[1]]
    assert panel.locator('[data-id="hk:106"] .resetTime').all_text_contents()==["01:10","—"]
    assert "2026-12-21 01:10" in panel.locator('[data-id="hk:106"] .resetTime').first.get_attribute("title")
    assert panel.locator('[data-id="hk:107"] .ticket').inner_text()=="缓存 12"
    check_reset_layout()
    panel.locator('[data-id="hk:107"] .resetTime').last.click()
    assert "2026-12-24 14:40" in panel.inner_text(".detail")
    panel.click('[data-id="hk:107"]')
    state.update(rows=rows*10)
    receive(panel,state)
    assert panel.evaluate("document.querySelector('#list').scrollHeight > 600")
    assert panel.locator("footer").bounding_box()["y"] < 590
    for selector, action in [("#refreshBtn","refresh"),("#settings","settings"),("#dashboard","main"),("#quit","quit")]:
        panel.click(selector)
        assert panel.evaluate("events.at(-1).action")==action
    panel.keyboard.press("Escape")
    assert panel.evaluate("events.at(-1).action")=="close"
    receive(panel,dict(state,rows=[],at=0,connected=False))
    assert panel.locator(".summary strong").all_text_contents() == ["—","—"]
    panel.click("#link")
    assert panel.evaluate("events.at(-1).action")=="settings"
    # Two sites with overlapping local IDs and the same global identity.
    sites = data["sites"]
    a = dict(rows[0], sample=now-40, group=1, local=1)
    b = dict(rows[6], sample=now, group=1, local=7, week=None)
    merged = dict(state,rows=[a,b],notes={"hk:105":now+5000},sites=sites)
    receive(panel,merged)
    assert panel.locator(".summary strong").all_text_contents()==["67%","72%"]
    assert panel.locator('#stats b').all_text_contents()==['1','1'] and "已去重" in panel.inner_text("#notice")
    panel.select_option('#siteScope','us')
    panel.click("#refreshBtn")
    assert panel.evaluate("events.at(-1)")=={"action":"refresh","site":"us"}
    panel.click('[data-id="us:105"]')
    assert "续期备注" not in panel.inner_text(".detail")
    failed = dict(merged,rows=[a,dict(b,offline=True)],sites=[sites[0],dict(sites[1],error="503")])
    receive(panel,failed)
    assert panel.locator(".summary strong").all_text_contents()==["—","—"]
    assert "缓存于" in panel.inner_text("#notice")
    assert "离线缓存" in panel.inner_text("#list")
    panel.select_option('#siteScope','')
    assert panel.locator(".summary strong").all_text_contents()==["86%","72%"]
    assert panel.locator('#stats b').all_text_contents()==['1','2']
    receive(panel,merged)
    assert panel.locator(".summary strong").all_text_contents()==["67%","72%"]
    panel.select_option('#siteScope','@cpa')
    assert panel.locator(".summary strong").all_text_contents()==["67%","—"]
    panel.click("#refreshBtn")
    assert panel.evaluate("events.at(-1)")==dict(action="refresh",site="@cpa")
    panel.select_option('#siteScope','')
    panel.select_option('#statistics','enabled')
    assert panel.evaluate("events.at(-1)")==dict(action="statistics",enabledOnly=True)
    receive(panel,dict(merged,enabledOnly=True,rows=[a,dict(b,excluded=True,disabled=True)]))
    assert panel.locator(".summary strong").all_text_contents()==["86%","72%"]
    # Validate the settings and site-scoped dashboard requests.
    cfg = [dict(t,root="https://"+t["id"]+".example.org:8443",remember=True,localKey=True) for t in sites]
    snap=dict(merged,event="snapshot",hasKey=True,prefs=dict(sites=cfg,minutes=5),time=now,reason="refresh")
    receive(main,snap)
    assert main.locator(".total").all_text_contents()==["67%","72%","1 张"]
    assert main.locator(".row").count()==2
    main.click('[data-id="us:105"]')
    assert main.input_value("#date")==""
    assert not main.is_visible("#changeStatus")
    main.fill("#linkName","pair")
    main.click("#note .primary")
    assert main.evaluate("events.at(-1).site")=="us"
    assert main.evaluate("events.at(-1).link")=="pair"
    receive(main,dict(snap,reason="note"))
    current=dict(snap,rows=[a,dict(b,disabled=False,canManage=True,operationMark='CPA-active',week=rows[6]["week"])],prefs=dict(minutes=5,sites=[cfg[0],dict(cfg[1],manage=True)]))
    receive(main,current)
    main.select_option("#scope","@cpa")
    assert main.locator(".row").count()==1
    main.click('[data-id="us:105"] [data-remote]')
    assert main.is_visible("#confirmRemote")
    main.click("#dismissRemote")
    assert main.is_visible("#changeStatus")
    count=main.evaluate("events.length")
    main.click('#changeStatus')
    assert '美国' in main.inner_text('#confirmText')
    if os.getenv('SCREENSHOT'):
        main.set_viewport_size(dict(width=1170,height=980))
        main.locator('#detail').evaluate('e=>e.scrollTop=0')
        main.locator('#detail').screenshot(path='docs/cpa-account.png')
        main.set_viewport_size(dict(width=1170,height=744))
    main.click('#dismissRemote')
    assert main.evaluate("events.length")==count
    main.click('#changeStatus')
    main.click('#applyRemote')
    assert main.evaluate("events.at(-1)")==dict(action="accountStatus",site="us",operationMark="CPA-active",id=105,target=True)
    disabled=dict(current,reason="accountStatus",rows=[a,dict(b,disabled=True,status="disabled",canManage=True,operationMark='CPA-disabled',excluded=True)])
    receive(main,disabled)
    assert main.inner_text("#changeStatus")=="启用账号"
    main.click('#changeStatus')
    main.click('#applyRemote')
    assert main.evaluate("events.at(-1).target")==False
    receive(main,dict(event="failure",message="写入失败"))
    assert main.inner_text('#remoteMsg')=='写入失败'
    main.click('#closeDetail')
    main.select_option("#statistics","enabled")
    assert main.evaluate("events.at(-1)")==dict(action="statistics",enabledOnly=True)
    receive(main,dict(disabled,prefs=dict(snap["prefs"],enabledOnly=True),reason="statistics"))
    assert main.locator(".total").all_text_contents()==["—","—","—"]
    receive(main,snap)
    main.select_option("#scope","hk")
    main.click("#sync")
    assert main.evaluate("events.at(-1)")==dict(action="refresh",site="hk")
    receive(main,dict(snap,reason="single"))
    main.emulate_media(color_scheme="light")
    main.click("#settings")
    assert main.locator(".siteCard").count()==2
    if os.getenv("SCREENSHOT"):
        main.locator("#setup").screenshot(path="docs/sites.png")
    main.click("#add")
    assert main.input_value("#key")=="" and main.input_value("#root")==""
    assert main.locator("#mirror option").count()==2  # only Sub2API mirrors
    main.select_option('#platform','cpa')
    assert not main.is_checked("#manage") and not main.is_visible('#mirrorBox')
    assert main.is_checked("#remember") and "本机" in main.inner_text("#connect")
    main.uncheck("#remember")
    assert "本次运行" in main.inner_text("#storageHint")
    main.check("#remember")
    main.fill("#siteName","东京")
    main.fill("#root","https://tokyo.example.org")
    if os.getenv("SCREENSHOT"):
        main.locator("#setup").screenshot(path="docs/add-cpa.png")
    main.fill("#key","test-only")
    main.click("#test")
    event=main.evaluate("events.at(-1)")
    assert event["platform"]=="cpa" and not event["manage"] and event["action"]=="test"
    receive(main,dict(event="tested",message="CPA v8"))
    main.check("#manage")
    main.click("#submit")
    event=main.evaluate("events.at(-1)")
    assert event["manage"] and event["platform"]=="cpa"
    receive(main,dict(event="failure",message="模拟错误"))
    main.click("#back")
    main.click('[data-for="us"] [data-action="edit"]')
    assert main.input_value("#root")==cfg[1]["root"] and main.input_value("#key")==""
    assert main.is_checked("#remember")
    assert main.is_disabled("#platform") and main.input_value("#platform")=="cpa"
    assert main.input_value("#key")=="" and not main.is_checked("#manage")
    main.click("#back")
    main.click('[data-for="us"] [data-action="toggle"]')
    assert main.evaluate("events.at(-1)")==dict(action="toggle",site="us",disabled=True)
    receive(main,dict(snap,reason="toggle"))
    main.click('[data-for="hk"] [data-action="forget"]')
    assert main.evaluate("events.at(-1).action")=="toggle"
    main.click('[data-for="hk"] [data-action="forget"]')
    assert main.evaluate("events.at(-1).action")=="forget" and main.evaluate("events.at(-1).site")=="hk"
    receive(main,dict(snap,reason="forget"))
    main.click("#generalTab")
    assert main.is_checked("#dedup")
    main.select_option("#minutes","15")
    main.uncheck("#dedup")
    main.click("#general .primary")
    assert main.evaluate("events.at(-1)")==dict(action="general",minutes=15,noDedup=True)
    receive(main,dict(snap,reason="general"))
    main.click("#settings")
    main.click("#menuTab")
    receive(main,dict(appearance,options=dict(opts,scope="hk")))
    assert main.input_value("#menuScope")=="hk"
    main.select_option("#menuScope","split")
    main.click("#saveMenu")
    assert main.evaluate("events.at(-1).options.scope")=="split"
    receive(main,dict(appearance,saved=True))
    main.set_viewport_size(dict(width=910,height=568))
    assert main.evaluate("document.body.scrollWidth<=910")
    main.click("#settings")
    assert main.locator("#setup").evaluate("e=>e.scrollWidth<=e.clientWidth")
    sites_many=[dict(sites[0],id=str(i),name="很长的站点名称"+str(i)) for i in range(30)]
    receive(panel,dict(merged,sites=sites_many,rows=[]))
    assert panel.evaluate("document.documentElement.scrollWidth<=380")
    assert panel.locator("#sites").evaluate("e=>e.scrollWidth<=e.clientWidth")
    assert panel.locator("#siteScope option").count()==32
    assert panel.locator("#list").evaluate("e=>e.scrollHeight>e.clientHeight")
    assert panel.locator(".groupRow").count()==30
    migration=frame(False)
    oldcfg=[dict(t,localKey=False) for t in cfg]
    missing=[dict(s,missing=True,at=0,error="请重新填写密钥或导入旧密钥") for s in sites]
    receive(migration,dict(event="ready",native=True,prefs=dict(minutes=5,sites=oldcfg),sites=missing,hasKey=False))
    assert migration.is_visible('#legacyHint')
    assert migration.locator('[data-action=importKey]').count()==2
    assert migration.evaluate("events.map(e=>e.action)")==["boot"]
    if os.getenv('SCREENSHOT'):
        migration.locator('#setup').screenshot(path='docs/local-keys.png')
    migration.click('[data-for="hk"] [data-action=edit]')
    assert migration.is_checked('#remember') and migration.input_value('#key')==''
    assert migration.locator('#key').evaluate('e=>e.required')
    migration.click('#back')
    migration.click('[data-for="us"] [data-action=importKey]')
    assert migration.evaluate('events.at(-1)')==dict(action='importKey',site='us',root=oldcfg[1]['root'])
    receive(migration,dict(event="failure",message="未能导入旧密钥"))
    assert "未能导入" in migration.inner_text('#manageMsg')
    migration.click('[data-for="us"] [data-action=importKey]')
    receive(migration,dict(snap,reason='single'))
    assert not migration.is_visible('#legacyHint') and not migration.locator('[data-action=importKey]').count()
    assert "已保存在本机" in migration.inner_text('#manageMsg')
    assert not errors,errors
    browser.close()
    print("Quick panel and settings tests passed")
