"""Exercise the pricing draft and sync bridge with a disposable local usage fixture."""
import copy
import json
import os
from pathlib import Path
import subprocess
import tempfile
from playwright.sync_api import sync_playwright
from ui_documents import document

with tempfile.TemporaryDirectory() as tmp:
    source = Path(tmp) / "sample.json"
    subprocess.run(["go", "test", "-count=1", "-run", "^TestUsageDocumentFixture$", "."],
                   env=dict(os.environ, QUOTAPORT_UI_FIXTURE=str(source)), check=True)
    fixture = json.loads(source.read_text())

data = fixture["data"]
model = 'gpt-6.3-astra'
unmatched = 'codex-auto-review'
book = data['Pricing']
quote = dict(Model=model, Provider='openai', Source='models.dev', Price=[8, .4, 40, 10, 0],
             Missing=16, Higher=[dict(Above=272000, Price=[16, .8, 60, 20, 0])],
             Priority=dict(Price=[16, .8, 80, 20, 0]))
for name in (model, unmatched, 'x<&"test'):
    data['Rows'].insert(0, dict(data['Rows'][0], Model=name))
book.update(Synced=fixture["now"]//1000, CNY=6.81, RateAt=fixture["now"]//1000)
for name in ["Automatic", "Current"]:
    book[name][model] = quote
book["History"][model] = [dict(At=fixture["now"], Card=quote)]
data["Config"]["Currency"] = 'CNY'
data["Config"]["Subscription"] = 20
shots = os.getenv("PRICE_SHOTS")
with sync_playwright() as pw:
    b = pw.chromium.launch(executable_path=os.getenv('CHROMIUM'))
    p = b.new_page(viewport=dict(width=1170, height=760), timezone_id="Asia/Shanghai")
    p.set_default_timeout(4000)
    p.clock.set_fixed_time(fixture["now"]/1000)
    errors = []
    p.on("pageerror", lambda error: errors.append(str(error)))
    p.on("request", lambda req: errors.append(req.url) if req.url.startswith("http") else None)
    p.evaluate("""window.events=[];window.webkit={messageHandlers:{quota:{postMessage:s=>events.push(JSON.parse(s))}}}""")
    p.set_content(document(False))
    p.evaluate("receive({event:'ready',prefs:{},native:true})")
    p.evaluate("d=>receiveUsage({data:d})",data)
    p.click("#localOnly")
    p.click("#usagePrefs")
    p.click('[data-do="price"]')

    def check(state):
        assert not errors, errors
        assert p.evaluate("$('usageDialog').scrollWidth <= $('usageDialog').clientWidth")
        if shots:
            p.wait_for_timeout(220)
            p.screenshot(path=str(Path(shots) / (state+".png")))

    check('prices')
    assert p.input_value('#rate')=='6.81' and p.is_disabled('#rate')
    assert p.is_checked('#autoPrices') and p.is_checked('#autoRate')
    assert 'models.dev' in p.inner_text('[data-price="gpt-6.3-astra"]')
    p.click('[data-price-filter="missing"]')
    assert p.locator('[data-price]').count()==2
    assert 'x<&"test' in p.inner_text('#priceRows')
    p.click('[data-price="codex-auto-review"]')
    p.select_option('#priceMethod','alias')
    p.fill('#priceAlias',unmatched)
    p.click('#priceApply')
    assert '有效 ID' in p.inner_text('#uProblem')
    p.fill('#priceAlias',model)
    p.click('#priceApply')
    p.click('[data-price-filter="custom"]')
    assert '别名' in p.inner_text('#priceRows') and model in p.inner_text('#priceRows')
    p.click('[data-price-filter="used"]')
    p.fill('#priceQuery','astra')
    p.click('[data-price="gpt-6.3-astra"]')
    p.click('#priceLog summary')
    assert '272,000' in p.inner_text('#priceState') and 'Fast' in p.inner_text('#priceState')
    check('detail')
    p.select_option('#priceMethod','manual')
    p.fill('#unit0','12')
    p.fill('#subscription','25')
    p.click('#syncPrices')
    assert p.evaluate("events.at(-1)")=={"action":"usagePrices"}
    after=copy.deepcopy(data)
    after['Pricing'].update(CNY=6.94,Problem="备用价格源不可用")
    p.evaluate("d=>receiveUsage({data:d})",after)
    assert p.input_value('#unit0')=='12' and p.input_value('#subscription')=='25'
    assert p.input_value('#rate')=='6.94' and '备用' in p.inner_text('#priceProblem')
    p.click('#priceApply')
    p.fill('#priceQuery','')
    p.emulate_media(color_scheme='dark')
    p.set_viewport_size(dict(width=910,height=568))
    check('compact')
    p.click('[data-price="gpt-6.3-astra"]')
    p.click('#resetPrice')
    p.click('#priceApply')
    assert 'models.dev' in p.inner_text('[data-price="gpt-6.3-astra"]')
    p.locator('#autoRate').locator('..').click()
    p.fill('#rate','7.01')
    p.locator('#autoPrices').locator('..').click()
    p.select_option('#costBasis','latest')
    p.click('[data-do="source"]')
    p.click('[data-do="price"]')
    assert p.input_value('#rate')=='7.01'
    p.click('#uForm .primary')
    cfg=p.evaluate("events.at(-1).usage")
    assert cfg['PriceAliases'][unmatched]==model and model not in cfg['Prices']
    assert not cfg['AutoRate'] and cfg['Rate']==7.01 and not cfg['AutoPrices']
    assert cfg['LatestPrices'] and cfg['Subscription']==25
    assert not errors,errors
    b.close()
print("Pricing, aliases, automatic sync, manual override, history and narrow dark layout passed")
