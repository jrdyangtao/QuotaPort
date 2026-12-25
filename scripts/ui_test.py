"""Run from the repository root with Playwright and Chromium."""
import os
import time
from pathlib import Path
from playwright.sync_api import sync_playwright

from ui_documents import document

html = document(False)
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.getenv("CHROMIUM"))
    page = browser.new_page(viewport=dict(width=1170, height=744), timezone_id="Asia/Shanghai")
    page.set_default_timeout(3000)
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.on("console", lambda msg: errors.append(msg.text) if msg.type=="error" else None)
    page.set_content(html)
    assert not errors, errors
    page.click("#example")
    assert page.locator(".total").all_text_contents() == ["668%", "521%", "7 张"]
    if os.getenv("SCREENSHOT"):
        page.screenshot(path="docs/preview.png")
    page.select_option('#scope','@cpa')
    assert page.locator(".total").all_text_contents() == ["274%", "197%", "3 张"]
    page.select_option('#statistics','enabled')
    assert page.locator(".total").all_text_contents() == ["199%", "138%", "3 张"]
    assert page.locator('.row').count()==4
    page.select_option('#statistics','all')
    page.select_option('#scope','')
    assert page.locator('.groupRow[aria-expanded=true]').count() == 2
    page.click('#group')
    assert page.locator('.groupRow[aria-expanded=false]').count() == 2
    assert page.locator('.row').count() == 0
    page.click('#group')
    assert page.locator('.row').count() == 10
    page.fill('#searchBox','美国')
    assert page.locator('.row').count() == 4
    page.fill('#searchBox','')
    page.select_option('#scope','us')
    assert page.locator(".total").all_text_contents() == ["274%", "197%", "3 张"]
    page.select_option('#scope','hk')
    page.click('[data-mode="low"]')
    assert page.locator(".row").count() == 2
    assert page.locator(".five .total").text_content() == "394%"
    page.click('[data-mode="cards"]')
    assert page.locator(".row").count() == 3
    page.fill("#searchBox", "atlas")
    page.click(".row")
    assert "2 张" in page.inner_text("#detailContent")
    page.fill("#date", "2030-06-01T18:20")
    page.click("#note .primary")
    assert "续期备注" in page.inner_text(".row")
    page.click(".row")
    page.click("#removeNote")
    assert "下次续期" in page.inner_text(".row")
    page.click("#settings")
    page.evaluate("window.webkit={messageHandlers:{quota:{postMessage:s=>window.payload=JSON.parse(s)}}}")
    page.fill("#siteName","香港")
    page.fill("#root", "http://[fd00::5]:8317/proxy")
    page.fill("#key", "mock-test")
    page.click("#test")
    assert "明文" in page.inner_text("#formMsg") and page.is_visible("#siteHTTP")
    page.check("#siteHTTP")
    page.fill("#root", "http://192.168.1.1:8317")
    assert not page.is_checked("#siteHTTP") and page.input_value("#key")==""
    page.fill("#key", "mock-test")
    page.check("#siteHTTP")
    page.click("#test")
    assert page.evaluate("payload.plainHTTP && payload.action==='test'")
    page.evaluate("window.receive({event:'tested',message:'OK'})")
    page.fill("#root", "https://example.com")
    page.fill("#key", "test-only")
    page.click("#test")
    assert page.evaluate("payload.action")=="test"
    page.evaluate("window.receive({event:'tested',message:'OK'})")
    assert page.inner_text('#formMsg')=='OK'
    page.click("#submit")
    assert page.evaluate("payload.action") == "connect"
    now = int(time.time())
    valid = dict(left=21.25,reset=now+1200)
    row = dict(id=1,name='<img src=x onerror="alert(1)">',status='active',plan='plus',
               five=valid, week=dict(left=90, reset=now-120), cards=dict(count=2,dates=[now-60,now+60]))
    site=dict(name="香港",id="hk",color="blue",root="https://example.com")
    sample = dict(event="snapshot", time=now, hasKey=True,reason="connect",prefs=dict(minutes=5,sites=[site]),
                  sites=[dict(site,at=now,ms=82)],
                  rows=[row,dict(row,id=2,duplicate=True),dict(row,id=3,problem='403',cards=dict(count=2,dates=[],cached=True)),
                        dict(row,id=4,five=None,week=valid,cards=None)])
    page.evaluate("x=>window.receive(x)",sample)
    assert page.locator(".total").all_text_contents() == ["21.25%", "21.25%", "1 张"]
    assert page.locator("img:not(.logo)").count()==0 and page.input_value("#key")==""
    page.click("#sync")
    assert page.evaluate("payload.action") == "refresh"
    page.evaluate("window.receive({event:'failure',message:'401'})")
    assert "保留" in page.inner_text("#updated")
    # A restored window should sync only if the interval elapsed. An extra
    # activation while syncing must neither cancel nor duplicate the request.
    page.evaluate("payload = null; window.quotaDidShow()")
    assert page.evaluate("payload") is None
    sample["time"] = now-600
    page.evaluate("x=>window.receive(x)", sample)
    page.evaluate("window.quotaDidShow()")
    assert page.evaluate("payload.action") == "refresh"
    page.evaluate("payload=null; window.quotaDidShow()")
    assert page.evaluate("payload") is None
    assert not errors, errors
    browser.close()
    print("UI tests passed")
