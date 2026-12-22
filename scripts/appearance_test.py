"""Check the shipping UI with the same four synthetic accounts in each view."""
import os
from datetime import datetime
from playwright.sync_api import sync_playwright
from ui_documents import document


def at(date):
    return int(datetime.fromisoformat(date + "+08:00").timestamp())


now = at("2026-12-20T16:10")
sites = [dict(id="sg", name="新加坡", platform="sub", color="teal", at=now),
         dict(id="hk", name="香港", platform="cpa", color="purple", at=now)]
rows = []
for i, (name, five, week, clock, date, cards, end) in enumerate([
        ("maple", 86, 57, "18:35", "25T17:51", 2, 24),
        ("atlas", 42, 34, "19:20", "26T11:40", 1, 20),
        ("ivy", 100, 95, "17:10", "26T16:10", 0, 3),
        ("fern", 100, 98, "17:10", "27T15:58", 0, 26)]):
    s = sites[i//2]
    rows.append(dict(id=i+1, name=name+"@example.com", site=s["id"], platform=s["platform"], plan="Plus",
                     status="active", baseStatus="active", sample=now, canManage=True, operationMark="fixture",
                     schedulable=True, ends=now+86400*end, renew=now+86400*(end-1) if i<2 else 0,
                     five=dict(left=five, reset=at("2026-12-20T"+clock)),
                     week=dict(left=week, reset=at("2026-12-"+date)),
                     cards=dict(count=cards, dates=[now+86400*(16-i*4)]*cards)))
snapshot = dict(rows=rows, sites=sites, at=now, connected=True, options=dict(sort="server"), notes={})
active = [dict(ID=str(i+1)*32, State="running", Started=now-60*age, Last=now-i, Bot=bot, ChatTitle=topic,
               Name=bot, Model=model, Used=pct, Tool=tool, Tokens=amount, Window=100)
          for i,(bot,topic,model,age,pct,tool,amount) in enumerate([
              ("软件体验","界面优化","gpt-6.3-astra",48,45,"Codex",38200000),
              ("开发助手","接口调试","gpt-6.2-astra",16,22,"Claude Code",6800000)])]
recent = [dict(v, ID=str(i+5)*32, State="recent", Last=now-3600*(1+2*i), Tokens=[21600000,9400000][i],
               ChatTitle=["用量统计","周报整理"][i]) for i,v in enumerate(active)]
values = [9,24,6,3,0,0,0,4,24,21,33,53,25,69,93,59,28]+[0]*7
chart = [round(v*114340986/sum(values)) for v in values]
chart[0] += 114340986-sum(chart)
day = dict(Total=sum(chart), Previous=101726856, In=100000000, Out=14340986,
           USD=85.48, Cached=81000000, Chart=chart, Start="2026-12-20", Requests=1534)
sessions = dict(Active=active, Recent=recent, Running=2, Waiting=0)
usage = dict(Windows=dict(today=day), At=now)


def capture(page, name):
    page.mouse.move(0, 0)
    page.wait_for_timeout(250)
    if os.getenv("APPEARANCE_PREVIEW"):
        page.screenshot(path="docs/"+name+".png", scale="css")


with sync_playwright() as driver:
    browser = driver.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    for panel in [True, False]:
        errors = []
        w,h = (410,690) if panel else (1196,790)
        p = browser.new_page(viewport=dict(width=w,height=h),timezone_id="Asia/Shanghai")
        p.set_default_timeout(3000)
        p.clock.set_fixed_time(now)
        p.on("pageerror", lambda e: errors.append(str(e)))
        p.on("console",lambda e: errors.append(e.text) if e.type=="error" else None)
        p.evaluate("""window.events=[]; const bridge={postMessage:s=>events.push(JSON.parse(s))};
                      window.webkit={messageHandlers:{panel:bridge,quota:bridge}}""")
        p.set_content(document(panel))
        if panel:
            p.evaluate("receive",dict(snapshot, sessions=sessions,usage=usage))
            def fit(action):
                p.wait_for_timeout(220)
                height = p.evaluate("a=>events.filter(e=>e.action===a).at(-1).height",action)
                p.set_viewport_size(dict(width=410, height=height))
                assert p.evaluate("document.documentElement.scrollWidth===410")
            fit("quotaHeight")
            capture(p,"sites-attention")
            assert p.locator(".summary strong").all_text_contents()==["328%", "284%"]
            assert p.locator(".attentionTag").inner_text()=="订阅 12/23 到期"
            p.keyboard.press("Meta+o")
            assert p.evaluate("events.at(-1).action")=="main"
            p.emulate_media(color_scheme="dark")
            p.click('[data-tab="tokens"]')
            fit("panelHeight")
            capture(p,"menu-tokens")
            assert p.locator("#activeList button").count()==2
            assert p.locator("#recentList button").count()==2
            assert not p.is_visible("#projectRank")
            assert p.locator(".sparkCell").count()==24
            assert p.locator(".sTitle").first.inner_text().startswith("软件体验")
        else:
            p.evaluate("receive",dict(snapshot,event="snapshot",prefs=dict(sites=sites,minutes=5),time=now,hasKey=True))
            capture(p,"controls-dashboard")
            p.click('[data-scope="hk"]')
            assert p.locator(".row").count()==2 and p.input_value("#scope")=="hk"
            p.click('[data-scope=""]')
            assert p.locator(".rowAction.on").count()==4
            for width in [1440,1170,1120,1119,980,910]:
                p.set_viewport_size(dict(width=width,height=744))
                assert p.evaluate("document.documentElement.scrollWidth===innerWidth"),width
                assert p.locator(".toolbar,.row,.groupRow").evaluate_all("els=>els.every(e=>e.scrollWidth<=e.clientWidth)"),width
                assert p.locator(".attentionTag").evaluate("e=>e.scrollWidth<=e.clientWidth"),width
            p.emulate_media(color_scheme="dark")
            p.set_viewport_size(dict(width=1170,height=744))
            p.click('[data-page="tokens"]')
            assert p.inner_text("#pageTitle")=="Token 用量" and not p.is_visible("#siteNav")
            p.click('[data-page="quota"]')
            assert p.is_visible("#siteNav")
        assert not errors,errors
    browser.close()
print("Sidebar, compact navigation, alert dates, two-column quota view and live tokens passed")
