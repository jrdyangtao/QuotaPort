"""Regression and preview fixtures for the two site-grouped quota lists."""
import os
from datetime import datetime
from playwright.sync_api import sync_playwright

from ui_documents import document

now = int(datetime.fromisoformat("2026-12-20T16:10:00+08:00").timestamp())
sites = [dict(id=key, name=name, platform=kind, color=color, at=now, count=count)
         for key, name, kind, color, count in [
             ("us", "美国西部", "sub", "blue", 3),
             ("hk", "香港", "sub", "teal", 2),
             ("cpa", "新加坡", "cpa", "purple", 2)]]
rows, due = [], {}
for i, (name, five, week) in enumerate([
        ("cedar", 100, 98), ("atlas", 100, 90), ("orion", 100, 76),
        ("pixel", 100, 100), ("forest", 100, 100),
        ("maple", 70, 20), ("sky", 77, 23)]):
    site = sites[0 if i < 3 else 1 if i < 5 else 2]
    dates = [now + 6 * 86400 + (i-6)*12000] if i>=5 else []
    if dates:
        due[site['id']+':'+str(i)] = dates
    rows.append(dict(id=i, site=site['id'], platform=site['platform'], sample=now, plan='plus',
                     status='active', name=name+'@example.com', group=i+1, local=i+1,
                     five=dict(left=five, reset=now+8700-i*396),
                     week=dict(left=week, reset=now+340200+i*16440),
                     cards=dict(dates=dates, count=len(dates)), renew=now+(i+6)*86400))
source = dict(sites=sites, rows=rows, at=now, connected=True, expiring=due, options=dict(sort="five"))
prefs = dict(sites=sites, minutes=5)
snapshot = dict(event="snapshot", prefs=prefs, rows=rows, sites=sites, time=now, hasKey=True)
header = '[data-fold="{}"]'
with sync_playwright() as pw:
    errors = []
    browser = pw.chromium.launch(executable_path=os.getenv('CHROMIUM'))

    def frame(panel):
        w, h = (380, 600) if panel else (1170, 986)
        p = browser.new_page(viewport=dict(width=w, height=h), timezone_id="Asia/Shanghai")
        p.set_default_timeout(3500)
        p.clock.set_fixed_time(now)
        p.on("pageerror", lambda e: errors.append(str(e)))
        p.on("console", lambda e: errors.append(e.text) if e.type=="error" else None)
        p.evaluate("""window.events=[];
          const bridge={postMessage:s=>events.push(JSON.parse(s))};
          window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        p.set_content(document(panel))
        return p

    def send(p, state):
        p.evaluate("s=>receive(s)",state)
        assert not errors, errors

    def fit(p,limit=860):
        p.wait_for_timeout(80)
        measure = "events.filter(e=>e.action==='quotaHeight').at(-1).height"
        height = p.evaluate(measure)
        p.set_viewport_size(dict(width=380,height=min(limit,height)))
        p.wait_for_timeout(100)
        assert height == p.evaluate(measure), "popover size feedback"
        assert p.evaluate("document.documentElement.scrollWidth<=380")
        return height

    def preview(p, kind):
        if os.getenv("SITE_PREVIEW"):
            p.mouse.move(2, 2)
            p.wait_for_timeout(200)
            p.screenshot(path="docs/sites-"+kind+".png")

    def closed(p):
        return p.locator('.groupRow[aria-expanded=false]').evaluate_all("els=>els.map(e=>e.dataset.fold)")

    # Full quotas and an active account can still have a billing reminder.
    for compact in (True, False):
        view=frame(compact)
        station=dict(sites[2],name="示例站",count=2)
        one=dict(rows[5],name="ivy@example.com",renew=0,ends=now+3*86400,cards=dict(count=0,dates=[]),
                 five=dict(left=100,reset=now+3600),week=dict(left=95,reset=now+6*86400))
        two=dict(rows[6],name="fern@example.com",renew=now+3*86400+1,cards=dict(count=0,dates=[]),
                 five=dict(left=100,reset=now+3600),week=dict(left=98,reset=now+6*86400))
        state=dict(source if compact else snapshot,sites=[station],rows=[one,two],expiring={},notes={})
        if not compact:
            view.set_viewport_size(dict(width=910,height=600))
            send(view,dict(event="ready",prefs=prefs,sites=[station],native=True,hasKey=True))
        send(view,state)
        headerTip=view.locator(".groupAlert")
        assert headerTip.inner_text()=="1"
        tip=headerTip.get_attribute("title")
        assert "ivy@example.com" in tip and "订阅将在 3 天内到期" in tip and "fern@" not in tip
        first=view.locator('[data-id="cpa:5"]')
        assert first.locator('.attentionTag').inner_text()=="订阅 12/23 到期"
        assert not view.locator('[data-id="cpa:6"] .attentionTag').count()
        assert first.locator('.attentionTag').evaluate('el=>el.scrollWidth<=el.clientWidth')
        if compact:
            fit(view)
            preview(view,"attention")
        changed=dict(one,unknown=True,retry=now+300)
        send(view,dict(state,rows=[changed,two]))
        assert headerTip.inner_text()=="1" and " +2" in first.inner_text()
        assert "CPA 下次重试" in headerTip.get_attribute("title")
        first.click()
        assert view.locator(".attentionDetail li").count()==3
        assert "账号身份信息不完整" in view.inner_text(".attentionDetail")
        if compact:
            first.click()
        else:
            view.click("#closeDetail")
        send(view,dict(state,notes={"cpa:5": now-60}))
        assert "备注日期已过" in first.inner_text()
        send(view,dict(state,rows=[dict(one,ends=0),two]))
        assert not view.locator(".groupAlert,.attentionTag").count()
        for patch,reason in [
            (dict(renew=now+3600),"将在 3 天内续期"),
            (dict(renew=now-60),"已到续期日"),
            (dict(ends=now-60),"订阅已到期"),
            (dict(week=None),"未返回 7D 额度"),
            (dict(five=dict(left=100,reset=now)),"5h 已到重置时间"),
            (dict(problem='<img src=x>'),"额度读取失败"),
            (dict(status="error",reason="授权已失效"),"授权已失效"),
            (dict(limited=True),"额度受限"),
            (dict(disabled=True),"账号已停用"),
            (dict(schedulable=False),"暂停调度"),
            (dict(offline=True),"站点离线"),
            (dict(duplicate=True),"同一账号有多条记录"),
        ]:
            send(view,dict(state,rows=[dict(one,**patch),two]))
            assert reason in headerTip.get_attribute("title"),reason
            assert not view.locator('.siteGroup img').count()
        view.close()
    panel, main = frame(True), frame(False)
    send(panel, source)
    send(main, dict(event="ready", prefs=prefs, sites=sites, native=True, hasKey=True))
    send(main, snapshot)
    send(main, dict(event="outlook",outlook={},expiring=due))
    total = ["647%", "507%"]
    expected = ["300%","264%","200%","200%","147%","43%"]
    full_height = fit(panel,720)
    for p, fold, alert, totals, scroll in [(panel,'#foldAll','#cardStrip','.summary strong','#list'),
                                           (main,'#group','#cardSummary','.summary .total','#rows')]:
        assert p.locator(totals).all_text_contents()[:2]==total
        assert p.locator('.siteAmount').all_text_contents()==expected
        assert p.locator('.row .badge, .row .kind').count()==0
        assert p.locator('.siteGroup').evaluate_all("""gs=>gs.every(g=>
            Array.from(g.querySelectorAll('.row')).every(r=>r.dataset.id.startsWith(g.querySelector('button').dataset.fold+':')))""")
        assert p.locator('.groupRow .kind').all_text_contents()==['SUB','SUB','CPA']
        assert closed(p)==[]
        p.click(header.format('hk'))
        assert closed(p)==['hk']
        assert p.evaluate("events.filter(e=>e.action==='foldSites').at(-1)")==dict(action='foldSites',siteIDs=['hk'],collapse=True)
        assert p.locator('.row').count()==5
        if p==panel:
            assert fit(p)<full_height
        p.eval_on_selector(scroll,"e=>e.scrollTop=0")
        preview(p,'menu' if p==panel else 'dashboard')
        p.click(fold)
        assert len(closed(p))==3 and p.locator('.row').count()==0
        assert p.locator('.siteAmount').all_text_contents()==expected
        assert p.locator('[data-fold="cpa"] .groupAlert').inner_text()=='2'
        saves = p.evaluate("events.filter(e=>e.action==='foldSites').length")
        if p==panel:
            assert fit(p)<full_height-300
        p.click(alert)
        assert closed(p)==[] and p.locator('.row').count()==2 and p.locator('.siteGroup').count()==1
        assert p.locator('.siteTitle .badge').inner_text()=='新加坡'
        assert p.locator(totals).all_text_contents()[:2]==total
        p.click(fold)
        assert closed(p)==['cpa']
        p.click(alert)
        assert len(closed(p))==3 and saves==p.evaluate("events.filter(e=>e.action==='foldSites').length")
        p.click('#issues' if p==panel else '[data-mode="issues"]')
        assert p.locator('.row').count()==2 and closed(p)==[]
        p.click('#issues' if p==panel else '[data-mode="all"]')
        assert len(closed(p))==3
        p.click(fold)
        assert not closed(p)
        p.click('[data-sort="week"]' if p==panel else '[data-key="week"]')
        assert p.locator('.row').first.get_attribute('data-id')=='us:2'
        assert p.locator('.groupRow').evaluate_all("els=>els.map(e=>e.dataset.fold)")==['us','hk','cpa']
        assert p.locator('.row').last.get_attribute('data-id')=='cpa:6'
    # Preferences applied to both the initial state and subsequent live updates.
    saved = dict(source,options=dict(source['options'],collapsed=['us']))
    send(panel, saved)
    send(main,dict(event='foldSites',collapsed=['us']))
    assert closed(panel)==closed(main)==['us']
    main.fill('#searchBox','cedar')
    assert main.locator('.row').count()==1
    main.fill('#searchBox','')
    assert closed(main)==['us']
    main.set_viewport_size(dict(width=910,height=568))
    panel.emulate_media(color_scheme='dark')
    assert fit(panel,530)>530
    panel.locator('#list').evaluate('e=>e.scrollTop=94')
    main.locator('#rows').evaluate('e=>e.scrollTop=85')
    for p,selector in [(panel,'#list'),(main,'#rows')]:
        top=p.locator(selector).evaluate('e=>e.scrollTop')
        assert top>0
        changed = [dict(r,name='Updated '+r['name']) for r in rows]
        send(p,dict(saved if p==panel else snapshot,rows=changed))
        assert closed(p)==['us'] and p.locator(selector).evaluate('e=>e.scrollTop')==top
        assert p.locator('.groupRow').evaluate_all("els=>els.every(e=>e.scrollWidth<=e.clientWidth)")
    # Long sites must remain identifiable after their first rows scroll away.
    many=[dict(rows[0],id=i,local=i+1,group=i+1) for i in range(30)]
    for p,selector in [(panel,'#list'),(main,'#rows')]:
        send(p,dict(source if p==panel else snapshot,rows=many,options=dict(sort="five",collapsed=[])))
        if p==main:
            send(p, dict(event='foldSites',collapsed=[]))
        p.locator(selector).evaluate("e=>e.scrollTop=340")
        y=p.locator(selector).bounding_box()['y']
        assert abs(p.locator(header.format("us")).bounding_box()['y']-y)<1
        p.click(header.format("us"))
        assert p.locator(selector).evaluate("e=>e.scrollTop")==0
    send(panel,source)
    panel.select_option('#siteScope','@cpa')
    panel.click('#foldAll')
    assert panel.evaluate("events.filter(e=>e.action==='foldSites').at(-1).siteIDs")==['cpa']
    assert not errors,errors
    browser.close()
print('Grouped quota views, warnings, totals, saved layout, height and scrolling passed')
