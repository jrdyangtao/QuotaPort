"""Browser acceptance tests using the actual Go snapshots for synthetic sessions."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

from playwright.sync_api import sync_playwright
from ui_documents import document

with tempfile.TemporaryDirectory() as tmp:
    target = Path(tmp) / "sample.json"
    subprocess.run(["go", "test", "-count=1", "-run", "^TestUsageDocumentFixture$", "."],
                   env=dict(os.environ, QUOTAPORT_UI_FIXTURE=str(target)), check=True)
    sample = json.loads(target.read_text())

with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    errors = []

    def frame(panel=False):
        w, h = (380, 600) if panel else (1170, 744)
        page = browser.new_page(viewport=dict(width=w, height=h), timezone_id="Asia/Shanghai")
        page.set_default_timeout(3000)
        page.clock.set_fixed_time(sample["now"] / 1000)
        page.on("pageerror", lambda error: errors.append(str(error)))
        page.on("console", lambda msg: errors.append(msg.text) if msg.type == "error" else None)
        page.evaluate("""window.events=[];
          const bridge={postMessage:s=>window.events.push(JSON.parse(s))};
          window.webkit={messageHandlers:{panel:bridge,quota:bridge}};""")
        page.set_content(document(panel))
        return page

    def capture(page, name, hover=None):
        assert not errors, errors
        assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
        assert page.evaluate("!document.getElementById('usagePage') || $('usagePage').scrollWidth<=innerWidth")
        if os.getenv("SCREENSHOT") or (name.startswith("orca-") and os.getenv("ORCA_PREVIEW")):
            if hover is not None:
                hover.hover()
            else:
                page.mouse.move(2, 2)
            page.wait_for_timeout(200)
            page.screenshot(path="docs/" + name + ".png")

    data, panel = sample["data"], sample["panel"]
    p = frame()
    p.evaluate("receive({event:'ready',prefs:{},native:true})")
    p.evaluate("s=>receiveUsage({data:s})", data)
    p.click("#localOnly")
    assert not errors, errors
    windows = panel["Windows"]

    def check(key):
        amount = int(p.locator(".metric strong").first.inner_text().replace(",", ""))
        assert amount == windows[key]["Total"], (key, amount, windows[key]["Total"])

    check("today")
    feed = sample["sessions"]
    p.evaluate("receiveSessions", feed)
    assert p.locator(".activeRow").count() == 2
    assert "45%" in p.inner_text("#liveSessions") and "等待输入" in p.inner_text("#liveSessions")
    assert "panel.js" in p.inner_text(".running .activity")
    assert "已等待 2 分钟" in p.inner_text(".waiting .activity")
    assert "子任务 1" in p.inner_text(".running .turnMetrics")
    capture(p, "usage")
    p.click('[data-do="recentSessions"]')
    assert p.locator(".activeRow.recent").count() == 5
    p.click(".activeRow.running")
    assert "当前会话" in p.inner_text("#liveSessions")
    expected = feed["Active"][0]["Tokens"]
    assert int(p.locator(".metric strong").first.inner_text().replace(",", "")) == expected
    p.click('[data-do="allSessions"]')
    p.click('[data-do="recentSessions"]')
    p.click('[data-do="range-today"]')
    check("today")
    assert p.locator(".uBar").count() == 24
    weekdays = ["周一", "周二", "周三", "周四", "周五", "周六", "周日"]
    p.locator(".uBar").nth(16).hover()
    assert "16:00–17:00" in p.locator(".uBar").nth(16).get_attribute("data-tip")
    assert p.locator(".uBar").nth(16).evaluate("e=>getComputedStyle(e,'::after').content!=='none'")
    p.click('[data-do="range-week"]')
    check("week")
    assert p.locator(".uBar span").all_text_contents() == weekdays
    assert p.locator(".uBar[data-point]").count() == 2  # Tuesday
    assert p.locator(".uBar").last.get_attribute("data-tip").endswith("尚未开始")
    p.select_option("#uRange", "7")
    assert p.locator(".uBar[data-point]").count() == 7
    assert int(p.locator(".metric strong").first.inner_text().replace(",", "")) != windows["week"]["Total"]
    for key, cmd in [("week", "week"), ("all", "all"), ("month", "month")]:
        p.click('[data-do="range-' + cmd + '"]')
        check(key)
    p.select_option("#uRange", "custom")
    p.fill("#fromDate", "2026-10-20")
    check("today")
    p.click('[data-do="group-Session"]')
    p.locator('td button[data-kind="Session"]').first.click()
    assert p.locator('[data-do="clearSession"]').count() == 1
    p.click('[data-do="clearSession"]')
    p.select_option("#uTool", "Claude Code")
    assert p.locator(".metric strong").first.inner_text() != "0"
    p.click('[data-page="projects"]')
    capture(p, "projects")
    assert p.locator(".projs tbody tr").count() == 6
    p.click('[data-do="sort-Week"]')
    p.locator('[data-edit]').first.click()
    p.fill("#pAlias", "新项目")
    p.select_option("#pMerge", index=1)
    p.click("#pEdit .primary")
    req = p.evaluate("events.at(-1)")
    assert req["action"] == "usageSave"
    assert any(v["Alias"] == "新项目" and v["Merge"] for v in req["usage"]["Projects"].values())
    p.evaluate("s=>receiveUsage({data:s})", data)
    p.locator('td button[data-kind="Project"]').first.click()
    assert "最近会话" in p.inner_text("#usageBody")
    p.click('[data-do="back"]')
    p.click('[data-page="history"]')
    capture(p, "history")
    assert p.locator(".heatCell").count() == 365
    p.click('button.heatCell[data-day="2026-10-20"]')
    assert "当日模型" in p.inner_text("#usageBody")
    p.click('[data-do="dayRange"]')
    p.click('[data-do="export"]')
    req = p.evaluate("events.at(-1)")
    assert req["action"] == "usageExport" and req["filter"]["Start"] == req["filter"]["End"] == "2026-10-20"
    p.click("#usagePrefs")
    p.check("#showTitles")
    p.fill("#uPaths", "~/Work/logs")
    p.click('[data-do="price"]')
    p.fill("#subscription", "20")
    p.click('[data-price="gpt-5.4"]')
    p.select_option('#priceMethod','manual')
    p.fill("#unit0", "8")
    p.select_option("#currency", "CNY")
    p.click("#uForm .primary")
    cfg = p.evaluate("events.at(-1).usage")
    assert cfg["SessionTitles"] and not cfg["DisableSessions"]
    assert cfg["Currency"] == "CNY" and cfg["Paths"] == ["~/Work/logs"] and cfg["Prices"]
    p.click("#usagePrefs")
    p.click("#clearUsage")
    p.click("#noClear")
    p.click("#clearUsage")
    p.click("#yesClear")
    assert p.evaluate("events.at(-1).action") == "usageClear"
    p.emulate_media(color_scheme="dark")
    p.set_viewport_size(dict(width=910, height=568))
    for key in ("tokens", "projects", "history"):
        p.click('[data-page="' + key + '"]')
        assert p.evaluate("document.documentElement.scrollWidth<=910 && $('usagePage').scrollWidth<=910")
    p.evaluate("""d=>receiveUsage({data:{...d,Rows:[],Projects:[],Config:{...d.Config,Paused:true}}})""", data)
    assert "监测已暂停" in p.inner_text("#usageBody")
    q = frame(True)
    idle = dict(Active=[], Recent=feed["Recent"], Waiting=0, Running=0)
    state = dict(options=dict(sort="five", tokenTab=False), usage=panel, sessions=idle, rows=[], sites=[])
    command = "events.filter(e=>e.action!=='panelHeight'&&e.action!=='quotaHeight').at(-1)"

    def fit(limit=1000):
        # Mirror NSPopover and check resize messages settle even with a scroll bar.
        q.wait_for_timeout(250)
        height = "events.filter(e=>e.action==='panelHeight').at(-1).height"
        target = q.evaluate(height)
        q.set_viewport_size(dict(width=380, height=min(target, limit)))
        q.wait_for_timeout(60)
        assert not errors, errors
        assert q.evaluate(height) == target, "panel height feedback loop"
        assert q.evaluate("Math.abs(document.querySelector('footer').getBoundingClientRect().bottom-innerHeight)<1")
        assert q.evaluate("document.querySelector('header').getBoundingClientRect().top===0")
        assert q.evaluate("$('tokenPanel').scrollHeight > $('tokenPanel').clientHeight+2") == (target > limit)
        return target

    q.evaluate("receive", state)
    q.click('[data-tab="tokens"]')
    assert q.evaluate(command)["action"] == "tabTokens"
    state["options"]["tokenTab"] = True
    assert int(q.inner_text(".tHero strong").replace(",", "")) == windows["today"]["Total"]
    idle_height = fit()
    assert not q.is_visible("#activeGroup") and not q.is_visible("#panelLiveBadge")
    assert q.locator(".tRank").count() == 5 and "%" in q.inner_text("#projectRank")
    assert q.locator("[data-section]").count() == 0 and q.locator(".panelSession.recent").count() == 0
    cells = q.locator(".sparkCell")
    assert cells.count() == 24
    assert q.locator(".sparkTick").all_text_contents() == [f"{h:02}" if not h%4 else "" for h in range(24)]
    capture(q, "menu-usage")

    def hover_column(index, label, amount):
        cells.nth(index).hover(position=dict(x=3, y=4))
        tooltip = q.locator(".sparkTip:visible")
        assert tooltip.count() == 1 and label in tooltip.inner_text(), (label, tooltip.all_text_contents())
        assert tooltip.locator("b").inner_text() == (f"{amount:,} Token" if amount is not None else "尚未开始")
        assert tooltip.evaluate("""e=>{const tip=e.getBoundingClientRect(), card=e.closest('.tHero').getBoundingClientRect();
          const r=document.createRange();r.selectNodeContents(document.querySelector('.tHero strong'));
          return tip.left>r.getBoundingClientRect().right && tip.right<=card.right && tip.top>=card.top}""")

    for hour, value in enumerate(windows["today"]["Chart"]):
        hover_column(hour, f"{hour:02}:00–{hour+1:02}:00", value if hour<23 else None)
    # A nine-digit total should stay readable in the compact 380 pt popover.
    large = dict(windows["today"], Total=114340986, Chart=[114340986]+[0]*23)
    big_panel = dict(panel, Windows=dict(windows, today=large))
    q.evaluate("receive", dict(state, usage=big_panel))
    hover_column(0, "00:00–01:00", large["Total"])
    assert q.inner_text(".tHero strong") == "114,340,986"
    assert q.evaluate("$('tokenBody').scrollWidth===$('tokenBody').clientWidth")
    q.evaluate("receive", state)
    q.mouse.move(2, 2)
    assert not q.locator(".sparkTip:visible").count()
    cells.first.focus()
    q.keyboard.press("ArrowRight")
    assert "01:00–02:00" in q.locator(".sparkTip:visible").inner_text()
    q.keyboard.press("End")
    assert "23:00–24:00" in q.locator(".sparkTip:visible").inner_text()
    q.keyboard.press("Tab")
    assert not q.locator(".sparkTip:visible").count()
    q.click('[data-range="week"]')
    assert q.inner_text('[data-range="week"]') == "本周"
    assert q.locator(".sparkTick").all_text_contents() == weekdays
    assert "较上周" in q.inner_text(".tHero small")
    assert cells.count() == 7
    for i, value in enumerate(windows["week"]["Chart"]):
        hover_column(i, f"10月{19+i}日 "+weekdays[i], value if i<=1 else None)
    capture(q, "menu-week", cells.first)
    cross_year = dict(windows["week"], Start="2025-12-29", Chart=[1,2,3,4,5,6,7], Total=28)
    q.evaluate("receive", dict(state, usage=dict(panel, Windows=dict(windows, week=cross_year))))
    hover_column(3, "1月1日 周四", 4)
    hover_column(6, "1月4日 周日", 7)
    q.evaluate("receive", state)
    q.click("#dashboard")
    assert q.evaluate(command) == dict(action="usageMain", period="week")
    q.click('[data-range="month"]')
    hover_column(19, "10月20日", windows["today"]["Total"])
    q.click('[data-range="all"]')
    hover_column(-1, "2026.10", windows["month"]["Total"])
    years = dict(windows["all"], Start="2021-10-09", Months=61, Chart=[1]*60, Total=60)
    q.evaluate("receive", dict(state, usage=dict(panel, Windows=dict(windows, all=years))))
    hover_column(0, "2021.10–2021.11", 1)
    hover_column(-1, "2026.10", 1)
    q.evaluate("receive", state)
    q.click('[data-range="today"]')
    state.update(sessions=feed, options=dict(sort="five", tokenTab=True))
    q.evaluate("receive", state)
    two_height = fit()
    assert q.locator(".panelSession.running").count() == q.locator(".panelSession.waiting").count() == 1
    assert q.locator("#activeList button").first.get_attribute("data-open-session") == feed["Active"][1]["ID"]
    assert q.inner_text("#panelLiveBadge") == "2" and "45%" in q.inner_text(".panelSessions")
    assert not q.is_visible(".tRank") and q.is_visible("#recentToggle")
    assert q.locator(".panelSession.recent").count() == 2
    assert q.evaluate("$('activeGroup').offsetTop < $('recentGroup').offsetTop")
    assert q.locator(".waiting .sModel").evaluate("e=>e.scrollWidth<=e.clientWidth")
    assert "编辑文件" in q.inner_text(".running .activity")
    assert "52,370" in q.get_attribute(".running .turnMetrics", "title")
    assert "8.9K" in q.inner_text(".running .turnMetrics")
    capture(q, "menu-sessions", cells.nth(16))
    q.click(".panelSession.running")
    assert q.evaluate(command) == dict(action="usageMain", period="all", session=feed["Active"][0]["ID"])
    q.click("#recentToggle")
    assert fit() > two_height
    q.evaluate("receive", state)
    assert q.locator(".panelSession.recent").count() == 5
    q.locator(".panelSession.recent").first.click()
    assert q.evaluate(command)["session"] == feed["Recent"][0]["ID"]
    q.evaluate("resetTokenPanel()")
    assert q.get_attribute("#recentToggle", "aria-expanded") == "false"
    q.emulate_media(color_scheme="dark")
    state.update(sessions=dict(Running=1, Waiting=0, Active=feed["Active"][:1], Recent=feed["Recent"]))
    q.evaluate("receive", state)
    single_height = fit()
    assert single_height < two_height and idle_height > 0
    capture(q, "menu-sessions-dark")

    running, waiting = feed["Active"]
    rows = [dict(running, ID=f"{index:032x}", Window=100, Used=pct, Last=running["Last"]-index)
            for index, pct in enumerate([69, 70, 90, 91])]
    rows.append(dict(waiting, Window=0, Used=0, Last=running["Last"]-100))
    many = dict(state, sessions=dict(Running=4, Waiting=1, Active=rows[::-1], Recent=feed["Recent"]))
    q.evaluate("receive", many)
    compact = fit(540)
    assert q.inner_text("#panelLiveBadge") == "5"
    assert q.locator("#activeList button").count() == 3 and "其余 2" in q.inner_text("#activeToggle")
    q.click("#activeToggle")
    assert fit(540) > compact > two_height
    assert q.locator("#activeList button").evaluate_all("els=>els.map(e=>e.dataset.openSession)") == [
        waiting["ID"], *[r["ID"] for r in rows[:4]]]
    assert q.locator("#activeList .contextUnknown").count() == 1
    meters = q.locator("#activeList .contextMeter")
    assert meters.evaluate_all("els=>els.map(e=>e.dataset.level)") == ["normal", "medium", "medium", "high"]
    assert len(set(meters.evaluate_all("els=>els.map(e=>getComputedStyle(e.querySelector('i')).backgroundColor)"))) == 3
    q.evaluate("receive", many)
    assert q.get_attribute("#activeToggle", "aria-expanded") == "true" and q.locator(".tRank").count() == 0
    q.click("#activeToggle")
    assert fit(540) == compact
    q.click("#recentToggle")
    assert fit(540) > compact
    q.evaluate("resetTokenPanel()")
    assert q.evaluate("$('tokenPanel').scrollTop===0 && $('recentList').childElementCount===2")
    # End all tasks, then reopen one while the group is collapsing.
    q.evaluate("receive", dict(state, sessions=idle))
    q.wait_for_timeout(50)
    q.evaluate("receive", state)
    assert fit() == single_height
    q.evaluate("receive", dict(state, sessions=idle))
    assert fit() == idle_height and not q.is_visible("#activeGroup")
    assert not q.is_visible("#panelLiveBadge") and q.locator(".panelSession.recent").count() == 0
    q.emulate_media(reduced_motion="reduce")
    q.evaluate("receive", many)
    assert q.evaluate("!$('activeGroup').getAnimations().length")
    q.evaluate("receive", dict(state, sessions=dict(Active=[], Recent=[])))
    assert not q.is_visible("#recentGroup") and not q.is_visible("#activeGroup")
    assert fit() < idle_height
    for unavailable in [dict(panel, Paused=True), dict(Error="读取失败")]:
        q.evaluate("receive", dict(many, usage=unavailable))
        assert not q.is_visible("#activeGroup") and not q.is_visible("#panelLiveBadge")
    q.evaluate("receive", dict(state, sessions=idle))
    for k in ("week", "month", "all"):
        q.click('[data-range="' + k + '"]')
        assert int(q.inner_text(".tHero strong").replace(",", "")) == windows[k]["Total"]
    q.click("#dashboard")
    assert q.evaluate(command) == {"action": "usageMain", "period": "all"}
    p.evaluate("s=>receiveUsage({data:s})", data)
    p.evaluate("showUsage('week')")
    check("week")
    assert p.locator(".uBar span").all_text_contents() == weekdays
    p.evaluate("showUsage('all')")
    check("all")
    q.click('[data-tab="quota"]')
    assert q.is_visible("#totals") and not q.is_visible("#tokenPanel")
    assert not errors, errors
    # Complete Bot/dashboard hand-off through the public bridge.
    orca = sample["orca"]
    p.emulate_media(color_scheme="light")
    p.set_viewport_size(dict(width=1170,height=775))
    p.evaluate("s=>receiveUsage({data:s})", orca["data"])
    p.evaluate("receiveSessions", orca["sessions"])
    p.evaluate("showUsage('today')")
    check("today")
    assert "软件开发" in p.inner_text(".activeRow.running .turnName")
    assert "菜单栏会话监测" in p.inner_text(".activeRow.running .turnName")
    assert "Bot 用量排行" in p.inner_text("#usageBody")
    p.click('[data-page="projects"]')
    assert p.locator(".botRow").count()==3
    assert p.locator(".projs tbody tr").count()==4
    dev=p.locator(".botToggle",has_text="软件开发")
    dev.click()
    assert p.locator(".chatRow").count()==3
    assert p.locator(".chatRow").first.locator("td").first.inner_text().endswith("主聊天")
    assert p.locator(".chatRow").evaluate_all("els=>els.every(e=>e.scrollWidth<=e.closest('table').clientWidth)")
    capture(p,"orca-projects")
    target=p.locator(".chatRow button",has_text="菜单栏会话监测")
    target_key=target.get_attribute("data-chat")
    expected=sum(r["Total"] for r in data["Rows"] if orca["data"]["Orca"]["Links"].get(r["Session"])==target_key)
    target.click()
    assert int(p.locator(".metric strong").first.inner_text().replace(",",""))==expected
    assert "菜单栏会话监测" in p.inner_text(".projectTitle")
    p.click('[data-do="chatHistory"]')
    p.click('[data-do="export"]')
    assert p.evaluate("events.at(-1).filter.Chat")==target_key
    p.click('[data-page="projects"]')
    p.click('[data-do="byPath"]')
    assert p.evaluate("events.at(-1).usage.Orca.DirectoryMode")
    p.evaluate("s=>{s.Config.Orca.DirectoryMode=true;receiveUsage({data:s})}",orca["data"])
    assert p.locator(".projs tbody tr").count()==6
    p.click('[data-do="byBot"]')
    assert not p.evaluate("events.at(-1).usage.Orca.DirectoryMode")
    p.evaluate("s=>receiveUsage({data:s})",orca["data"])
    p.locator("[data-edit-bot]").first.click()
    p.fill("#botAlias","本地别名")
    p.click("#aliasForm button")
    assert "本地别名" in p.evaluate("Object.values(events.at(-1).usage.Orca.Aliases)")
    p.click("#usagePrefs")
    p.click('[data-do="orca"]')
    assert "已连接" in p.inner_text(".orcaInfo") and p.is_checked("#groupOrca")
    capture(p,"orca-settings")
    p.uncheck("#detectOrca")
    assert p.is_disabled("#orcaRefresh")
    p.check("#detectOrca")
    assert p.is_enabled("#orcaRefresh")
    p.click("#orcaLinks")
    p.select_option("#mapKind","none")
    p.locator("[data-link]").first.click()
    p.select_option("#linkBot",index=2)
    p.select_option("#linkChat",index=1)
    p.click("#mapForm .primary")
    assert p.evaluate("Object.values(events.at(-1).usage.Orca.Rules)[0].Chat")
    p.click("#usagePrefs")
    p.click('[data-do="orca"]')
    p.fill("#orcaPath","~/Orca")
    p.uncheck("#showOrcaTitles")
    p.uncheck("#watchOrca")
    p.click('[data-do="price"]')
    p.click('[data-do="orca"]')
    assert not p.is_checked("#watchOrca")
    p.click("#orcaRefresh")
    assert p.evaluate("events.at(-1).usage.Orca.HideTitles && events.at(-1).usage.Orca.ManualSync")
    p.evaluate("s=>receiveUsage({data:s})",orca["data"])
    p.emulate_media(color_scheme="dark")
    p.set_viewport_size(dict(width=910,height=610))
    assert p.evaluate("$('usagePage').scrollWidth<=910")
    p.evaluate("showUsage('today')")
    p.click(".activeRow.running")
    p.click('[data-do="fixSession"]')
    p.select_option("#linkBot","-")
    p.click("#mapForm .primary")
    assert p.evaluate("Object.values(events.at(-1).usage.Orca.Rules)[0].Ignore")
    q.emulate_media(color_scheme="light")
    q.evaluate("receive",dict(state,usage=orca["panel"],sessions=orca["sessions"],options=dict(sort="five",tokenTab=True)))
    q.click('[data-range="today"]')
    fit()
    assert not q.is_visible("#projectRank")
    assert "软件开发" in q.inner_text(".running .sTitle") and "菜单栏会话监测" in q.inner_text(".running .sChat")
    capture(q,"orca-menu")
    q.evaluate("receive",dict(state,usage=orca["panel"],sessions=idle,options=dict(sort="five",tokenTab=True)))
    assert "Bot 用量排行" in q.inner_text("#projectRank")
    browser.close()
    print("Usage dashboard, filters, settings, history, project drilldown and panel passed")

