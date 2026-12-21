"""Both bundled WebKit documents exercised with a local, synthetic card bridge."""
from datetime import datetime
import os
from playwright.sync_api import sync_playwright
from ui_documents import document

now = int(datetime.fromisoformat("2026-12-20T16:10:00+08:00").timestamp())
dates = [now+86400*2, now+86400*15]
cards = dict(count=2, dates=dates, cached=False)
five, week = dict(left=4,reset=now+2600), dict(left=58,reset=now+172800)
before = dict(Five=five,Week=week,Cards=cards)
after = dict(Five=dict(five,left=100),Week=week,Cards=dict(count=1, dates=dates[:1]))
with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    errors = []

    def capture(page,name):
        assert not errors, errors
        assert page.locator("#cardDialog").evaluate("e=>e.clientWidth>=e.scrollWidth")
        if os.getenv("CREDIT_PREVIEW"):
            page.mouse.move(2,2)
            page.wait_for_timeout(200)
            page.screenshot(path="docs/credit-"+name+".png")

    for panel in [False,True]:
        page = browser.new_page(viewport=dict(width=380 if panel else 1170,height=720 if panel else 810),timezone_id="Asia/Shanghai")
        page.set_default_timeout(4000)
        page.on("pageerror",lambda e:errors.append(str(e)))
        page.on("console",lambda e:errors.append(e.text) if e.type=='error' else None)
        page.clock.set_fixed_time(now)
        page.evaluate("""window.events=[];const bridge={postMessage:s=>events.push(JSON.parse(s))};
            window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        page.set_content(document(panel))
        last="events.filter(e=>e.action.startsWith('card')).at(-1)"
        for platform in ['cpa','sub']:
            site=dict(id='demo',color='teal',platform=platform,name='新加坡',at=now,root='https://demo.example.org',manage=False,localKey=True,remember=True)
            row=dict(site='demo',id=71,platform=platform,name='maple@example.com',status='active',plan='plus',
                     five=five,week=week,cards=cards,cardMark='opaque',group=1,local=1,sample=now)
            def refresh(row=row,history=None):
                message=dict(sites=[site],rows=[row],connected=True,at=now,options=dict(sort='five'))
                if not panel:
                    message.update(event='snapshot',hasKey=True,time=now,prefs=dict(sites=[site],minutes=5),reason='card',cardHistory=history or [])
                page.evaluate("e=>receive(e)",message)
            refresh()
            page.click('[data-id="demo:71"]')
            assert not page.locator('.prepareCard').count()
            site['allowCards']=True
            refresh(dict(row,cards=dict(cards,cached=True)))
            assert page.is_disabled('.prepareCard')
            refresh()
            assert page.is_enabled('.prepareCard')
            assert page.locator('.pickOne').count()==(2 if platform=='cpa' else 0)
            page.click('.prepareCard')
            assert page.evaluate(last)==dict(action='cardPreview',site='demo',id=71,cardMark='opaque',choice=0)
            preview=dict(Status='preview',Panel=panel,Ticket='once',Site=site['name'],Platform=platform,Account=row['name'],
                         Before=before,Until=now+90,Choice=0)
            page.evaluate("receiveCard",preview)
            assert "无法撤销" in page.inner_text('#cardDialog') and '50%' in page.inner_text('#cardDialog')
            assert page.locator('#chosenCard').count()==(1 if platform=='cpa' else 0)
            if platform=='sub':
                assert 'Sub2API 选卡' in page.inner_text('#cardDialog')
            if platform=='cpa' and panel:
                capture(page,"confirm")
            page.click('#dismissCard')
            assert page.evaluate(last)['action']=='cardPreview'
            page.click('.prepareCard')
            page.evaluate("receiveCard",dict(preview,Until=now-1))
            assert page.is_disabled("#useCard")
            page.click('#dismissCard')
            if platform=='cpa':
                page.locator('.pickOne').last.click()
                assert page.evaluate(last)['choice']==1
                page.evaluate("receiveCard",dict(preview,Choice=1))
                assert page.input_value('#chosenCard')=='1'
            else:
                page.click('.prepareCard')
                page.evaluate("receiveCard",preview)
            n=page.evaluate("events.filter(e=>e.action==='cardUse').length")
            page.evaluate("()=>{const b=$('useCard');b.click();b.click()}")
            assert page.evaluate("events.filter(e=>e.action==='cardUse').length")==n+1
            assert page.evaluate(last)==dict(action='cardUse',site='demo',id=71,choice=int(platform=='cpa'),ticket='once')
            page.keyboard.press('Escape')
            assert page.is_visible('#cardDialog')
            result=dict(preview,Status='done',Note='已使用 1 张重置卡，上游报告重置 1 个窗口',After=after)
            pending=dict(preview,ID='p',Status='pending',Note='结果待确认，请先在站点核对。',Account='atlas@example.com',At=now-7900,Expires=dates[0])
            refresh(dict(row,five=after['Five'],cards=after['Cards']),[dict(result,ID='d',At=now,Expires=dates[1]),pending])
            page.evaluate("receiveCard",result)
            assert "4% → 100%" in page.inner_text('#cardDialog') and '58% → 58%' in page.inner_text('#cardDialog')
            page.click('#dismissCard')
            if panel:
                page.click('[data-id="demo:71"]')
            else:
                page.click('#closeDetail')
                page.click('#cardHistoryBtn')
                assert page.locator('.creditRecord').count()==2
                if platform=='cpa':
                    capture(page,'history')
                page.click('[data-check-card]')
                page.click('#resolveCard')
                assert page.evaluate(last)==dict(action='cardResolve',ticket='p')
                page.evaluate("receiveCard",dict(Panel=False,Status="checked",Note="已核对"))
                page.click('#dismissCard')
        if not panel:
            page.click('#settings')
            page.click('[data-action=edit]')
            assert page.is_checked('#allowCards')
            page.fill('#root','https://server.example.org')
            assert not page.is_checked('#allowCards')
            page.check('#allowCards')
            page.fill('#key','synthetic')
            page.click('#submit')
            assert page.evaluate('events.at(-1).allowCards')
        assert not errors,errors
    browser.close()
print("Both card dialogs, permissions, cached reads, expiry, cancellation, selection, history and double click passed")

