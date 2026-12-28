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
        page.set_content(document(panel), timeout=15000)
        return page

    p = frame()
    p.evaluate("receive({event:'ready',prefs:{},native:true})")
    p.click("#localOnly")
    p.evaluate("""window.sessionFixture={data:{Rows:[],Files:1,Projects:[],Config:{Projects:{},Orca:{}},
      Orca:{Bots:{b:'Bot'},Links:{'0123456789abcdef0123456789abcdef':'c'},Chats:{c:{Bot:'b',Title:'<img src=x>'}}},
      Models:[{Session:'0123456789abcdef0123456789abcdef',At:1234,Model:'alpha',Window:64000,Effort:'high',Home:'hash',
      Changes:[{At:1234,Field:'模型',Before:'beta',After:'alpha',Applied:false}]},...Array.from({length:13},(_,i)=>({Session:'quiet'+i,Home:'hash',At:1234}))]}};receiveUsage(sessionFixture)""")
    p.click('[data-page="models"]')
    assert p.locator('#modelPage > :last-child > #modelMonitor > summary').inner_text()=='会话参数监测'
    assert p.is_hidden('#modelUnexplained') and p.is_hidden('#modelSessions')
    p.click('#modelMonitor > summary');p.click('#modelMore')
    assert p.locator('#modelSessions details').count()==14
    p.check('#modelUnexplained');p.click("#modelSessions summary")
    p.evaluate('receiveUsage(sessionFixture);receiveProbes({history:[]})')
    assert p.is_checked('#modelUnexplained') and p.locator('#modelSessions details[open]').count()==1
    p.click('#modelSessions [data-session-ledger]');assert p.is_hidden('#modelPage') and p.is_visible('#usageBody')
    p.click('[data-page="models"]');assert p.is_visible('#modelSessions [data-session-ledger]')
    p.click('#modelMonitor > summary');p.evaluate('receiveUsage(sessionFixture)');assert p.is_hidden('#modelUnexplained')
    p.click('#modelMonitor > summary');assert p.is_checked('#modelUnexplained')
    p.uncheck('#modelUnexplained');assert p.locator('#modelSessions details').count()==14
    assert "原因未知" in p.inner_text("#modelSessions") and "Bot" in p.inner_text("#modelSessions")
    assert not p.locator("#modelSessions img").count()
    assert not p.locator('#probeOpen,#probeForm,#probeFromAccount,#bankManage,#csPanel,#winNative').count()
    assert '站点与渠道检测' not in p.inner_text('#modelPage')
    assert p.locator('#winEngine option').evaluate_all('a=>a.map(o=>o.value)')==['public','local','quick']
    assert p.input_value('#winConcurrency')=='1' and not p.is_checked('#winPelican')
    assert not p.evaluate("events.some(e=>['windowPing','windowStart','probeStart'].includes(e.action))")
    p.evaluate("receiveProbes({step:2,total:3,busy:true,area:'window'})")
    p.click('#winCancel')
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
    # Reuse the same per-site rows (not the deduplicated overview). No management credential on this bridge.
    sites = [dict(id="east", name="East", platform="sub", manageRoute=True, root="http://192.168.0.2:8317/p", color="blue"),
             dict(id="west", name="West", platform="cpa", manage=True, version="v8", root="https://example.org/proxy", color="teal")]
    rows = [dict(id=i, name="mock-"+str(i), site=site["id"], platform=site["platform"], status="active",
                 probeMark=site["id"]+str(i), group=i, local=i) for site in sites for i in (1, 2)]
    p.evaluate("x=>receive(x)", dict(event="snapshot", prefs=dict(sites=sites), sites=sites, rows=rows, hasKey=True, time=1234))
    sites.append(dict(id="sample-gateway",name="Demo-Sub",platform="sub",root="https://example.invalid/sample-gateway",manageRoute=True,color="blue"))
    p.evaluate("x=>receive(x)", dict(event="snapshot", prefs=dict(sites=sites), sites=sites, rows=rows, hasKey=True, time=1234))
    # Maintenance window: only a fresh inventory, never array offsets, can be submitted.
    p.click('#winOpen')
    assert p.input_value('#winEngine')=='public' and p.input_value('#winHost')=='http://127.0.0.1:61001'
    p.select_option('#winEngine','local')
    # Private HTTP requires explicit trust even though the site was approved at setup.
    p.select_option('#winSite','east');p.fill('#winModel','beta')
    assert p.is_disabled('#winRead') and p.locator('#winEngine [value=public]').evaluate('o => o.disabled')
    assert 'HTTP' in p.inner_text('#winSnapshot');p.check('#winPlain')
    assert p.evaluate('events.at(-1).action')=='windowBrowse'
    assert 'UserToken' not in p.evaluate('events.at(-1).probe.Window')
    def inventory(group=9,authorized=False,mfa=False,site='east',seq=None,groups=None,expired=False,problem='',saved='',note=''):
        if seq is None: seq=p.evaluate('events.at(-1).probe.Browse.Seq')
        p.evaluate('''r=>{r.Until=Date.now()+600000;if(r.Group)r.Preview={Site:r.Site,Group:r.Group,Model:'',Scope:r.Problem?'':'mock-records'+r.Seq,At:Date.now()-(r.expired?305000:0),Skipped:1,
         Members:[{Mark:'east2',Name:'Account 2',New:true},{Mark:'east1',Name:'Account 1'}]};receiveProbes({history:[],browse:r,questions:[{ID:'dingdong-v1',Revision:'fixture',Name:'叮咚鸡',Prompt:'叮咚鸡？',Mode:'contains',Expected:'大狗叫'}]})}''',dict(Site=site,Seq=seq,Group=group,Problem=problem,Authorized=authorized,MFA=mfa,Remembered=saved,LoginNote=note,Groups=groups or [dict(ID=9,Name='OpenAI Pool')],Models=['gpt-6.3-astra'],expired=expired))
    saved='mock@example.invalid'
    inventory(saved=saved);assert saved in p.inner_text('#winSavedLabel') and sites[0]['root'] in p.inner_text('#winSavedLabel')
    previous=p.evaluate('events.at(-1).probe.Browse.Seq');p.click('#winUseSaved');reuse=p.evaluate('events.at(-1)')
    assert reuse['action']=='windowSavedLogin' and reuse['probe']['PlainHTTP'] and reuse['probe']['Browse']['Previous']==previous
    assert set(reuse['probe']['Browse'])=={'Seq','Root','Previous'} and not p.input_value('#winPassword')
    inventory(mfa=True,saved=saved);assert p.is_visible('#winOTP') and p.is_hidden('#winRemember') and p.is_hidden('#winUseSaved')
    p.click('#winLoginCancel');assert p.evaluate('events.at(-1).action')=='windowBrowse'
    inventory(authorized=True,saved=saved);p.click('#winForget');assert p.evaluate('events.at(-1).action')=='windowForget'
    inventory(saved=saved);assert p.is_visible('#winUseSaved') and p.is_hidden('#winForget')
    p.click('#winSignIn');assert not p.is_checked('#winRemember') and not p.input_value('#winPassword')
    p.check('#winRemember');p.fill('#winPassword','fixture');p.click('#winLoginCancel');assert not p.is_checked('#winRemember') and not p.input_value('#winPassword')
    p.click('#winErase');p.click('#winEraseNo');assert p.evaluate('events.at(-1).action')=='windowForget'
    p.click('#winErase');p.click('#winEraseYes');erase=p.evaluate('events.at(-1)')
    assert erase['action']=='windowEraseLogin' and set(erase['probe']['Browse'])=={'Seq','Root','Previous'}
    inventory(group=0,note='已忘记');assert p.is_hidden('#winSaved') and '已忘记' in p.inner_text('#winLoginNote')
    p.click('#winRead');inventory(saved=saved);p.click('#winSignIn');p.check('#winRemember');p.fill('#winPassword','fixture')
    p.select_option('#winSite','west');assert p.is_hidden('#winAuth') and not p.input_value('#winPassword') and not p.is_checked('#winRemember')
    late=p.evaluate('events.at(-1).probe.Browse.Seq');p.select_option('#winSite','east');assert not p.is_checked('#winPlain')
    p.check('#winPlain');inventory(site='west',seq=late,saved=saved);assert p.is_hidden('#winSaved')
    inventory(note='本地加密库不可用，可临时登录');assert '临时登录' in p.inner_text('#winLoginNote') and p.input_value('#winGroup')=='9'
    p.fill('#winModel','beta')
    p.click('[data-win=all]');assert p.locator('#winAccounts input:checked').count()==2
    p.click('[data-win=new]');assert p.locator('#winAccounts input:checked').input_value()=='east2'
    p.select_option('#winMode','custom');assert p.is_disabled('#winPing');p.check('#winCustom input[value=tools]')
    assert p.is_disabled('#winRun') and '登录' in p.inner_text('#winWhy') and not p.is_disabled('#winPing')
    p.click('#winSignIn');assert not p.is_checked('#winRemember');p.check('#winRemember');p.fill('#winEmail','mock@example.invalid');p.fill('#winPassword','mock-password');p.click('#winLogin')
    assert p.evaluate('events.at(-1).action')=='windowLogin' and p.evaluate('events.at(-1).probe.Browse.Remember') and not p.input_value('#winPassword')
    inventory(mfa=True);p.fill('#winOTP','123456');p.click('#winLogin');assert p.evaluate('events.at(-1).action')=='windowOTP' and not p.input_value('#winOTP') and set(p.evaluate('events.at(-1).probe.Browse'))=={'Seq','Root','OTP'}
    inventory(authorized=True);assert not p.is_disabled('#winRun') and p.locator('#winAccounts input:checked').input_value()=='east2'
    assert p.is_disabled('#winConcurrency') and '不支持指定并发' in p.inner_text('#winServiceNote')
    p.click('[data-win=all]')
    p.select_option('#winEngine','quick')
    p.click('#winRun')
    assert '2 个账号共用 1 把临时 Key' in p.inner_text('#winBudget') and '整批授权上限 $5.00' in p.inner_text('#winBudget')
    assert 'Chanshui 提交间隔' not in p.inner_text('#winBudget')
    p.click('#winBack')
    p.select_option('#winEngine','local')
    p.click('[data-win=new]')
    p.select_option('#winMode','fast')
    for invalid in ['','0','33','2.5']:
        p.fill('#winConcurrency',invalid); assert p.is_disabled('#winRun')
    p.select_option('#winMode','solo')
    assert p.is_disabled('#winConcurrency') and p.is_checked('#winPelican') and p.is_disabled('#winPelican')
    p.click('#winPing'); solo=p.evaluate('events.at(-1).probe.Window')
    assert solo['API']=='v1' and solo['Sections']==['pelican'] and solo['Pelican'] and not solo['Concurrency']
    p.select_option('#winMode','fast');assert not p.is_checked('#winPelican')
    p.evaluate("$('winAdvanced').open=true")
    for name,expected in [('Request','360'),('Normal','15'),('Drawing','20'),('ReadSec','60'),('Lease','10'),('Verify','300'),('Workers','3')]:
        assert p.input_value('#win'+name)==expected
    for name,value in [('Request','601'),('Lease','21'),('ReadSec','4'),('Workers','4'),('Verify','9'),('Drawing','1.5')]:
        el='#win'+name; old=p.input_value(el);p.fill(el,value);assert p.is_disabled('#winRun');p.fill(el,old)
    p.fill('#winConcurrency','1');p.fill('#winLease','16');p.click('#winRun');p.check('#winTerms')
    assert p.is_disabled('#winSubmit') and '16 分钟' in p.inner_text('#winBudget') and not p.is_checked('#winExtend')
    p.check('#winExtend');assert not p.is_disabled('#winSubmit');p.click('#winBack');p.click('#winRun');assert not p.is_checked('#winExtend');p.click('#winBack');p.fill('#winLease','10')
    p.fill('#winConcurrency','3');p.check('#winPelican');p.click('#winRun');p.check('#winTerms')
    assert p.is_disabled('#winSubmit') and '单次并发 3' in p.inner_text('#winScope') and '画鹈鹕' in p.inner_text('#winScope')
    p.check('#winDrawConsent');assert not p.is_disabled('#winSubmit');p.click('#winBack')
    p.click('#winRun');assert not p.is_checked('#winDrawConsent');p.click('#winBack')
    p.uncheck('#winPelican');p.select_option('#winMode','custom')
    p.click('#winRun');p.check('#winTerms');assert not p.is_disabled('#winSubmit')
    p.evaluate("$('winQuota').value='0.7';$('winQuota').dispatchEvent(new Event('input',{bubbles:true}))")
    assert p.is_hidden('#winConfirm') and not p.is_checked('#winTerms')
    p.click('#winRun');p.check('#winTerms');p.click('#winSubmit')
    payload=p.evaluate('events.at(-1)');assert payload['action']=='windowStart'
    opts=payload['probe']['Window'];assert 'UserToken' not in opts and opts['Scope']=='mock-records'+str(payload['probe']['Browse']['Seq']) and opts['Sections']==['tools'] and opts['Quota']==0.7 and not opts['Transfer']
    assert payload['probe']['Accounts']==['east2'] and 'Secret' not in payload['probe'] and 'mock-password' not in str(payload)
    p.evaluate("receiveProbes({busy:true,message:'1/2',history:[]})");p.click('#winCancel')
    assert p.evaluate('events.at(-1).action')=='probeCancel'
    p.evaluate("receiveProbes({history:[],pending:true,outstanding:'private test window'})")
    assert p.is_visible('#winPending') and p.is_disabled('#winRun');p.click('#winRecover')
    assert p.evaluate('events.at(-1).action')=='windowRecover'
    p.evaluate("""receiveProbes({history:['east1','west1'].map((v,i)=>({Account:v,Target:v,Binding:'window',Platform:i?'cpa':'sub',
       Channel:v,Model:'beta',Protocol:'responses',Engine:'local',At:1234,Requests:1,Input:5,Output:1,Metered:1,Receipts:[v],
       Audit:{Score:85+i,Max:100,Mode:'channel',Profile:'fast',Completed:1,Total:1,Parts:[{Key:'tools',Points:1,max_points:1}]}}))})""")
    p.click('#winCompare summary');p.select_option('#winLeft','west1');p.select_option('#winRight','east1')
    assert not p.inner_text('#winDiff');p.check('#winPair');assert '86/100' in p.inner_text('#winDiff') and '85/100' in p.inner_text('#winDiff')
    p.click('#winCompare summary');p.select_option('#winSite','west');assert p.locator('#winEngine [value=public]').evaluate('o=>o.disabled')
    # A signed capability check is separate from metadata and does not accept a long-term key.
    def guard_preview(ok):
        p.evaluate("""ok=>{const q=events.at(-1).probe;receiveProbes({history:[],browse:{Site:'west',Group:0,Seq:q.Browse.Seq,GuardReady:ok,GuardNote:ok?'已核验':'缺少组件',Models:['gpt-6.3-astra'],Preview:{Site:'west',Group:0,Model:q.Model,Scope:'guard-test',At:Date.now(),Members:[{Mark:'west1',Name:'CPA one'}]}}})}""",ok)
    guard_preview(False);p.select_option('#winCandidates','gpt-6.3-astra');p.wait_for_timeout(550);guard_preview(False)
    assert p.locator('#winEngine [value=public]').evaluate('o=>o.disabled') and '缺少组件' in p.inner_text('#winGuardNote')
    p.select_option('#winMode','fast');p.fill('#winSecret','mock-only-key');p.check('#winAccounts input');p.click('#winRun')
    assert 'Web 单次并发 3' in p.inner_text('#winScope')
    p.click('#winBack');p.uncheck('#winAccounts input')
    p.click('#winGuard');assert p.evaluate('events.at(-1).probe.Browse.CheckGuard');guard_preview(True)
    p.fill('#winSecret','never-send-me');p.select_option('#winEngine','public');assert p.is_hidden('#winSecret') and not p.input_value('#winSecret')
    p.check('#winAccounts input');assert p.input_value('#winMode')=='custom' and p.is_checked('#winCustom [value=fingerprint]') and p.is_disabled('#winCustom [value=web]')
    assert p.is_disabled('#winPelican') and p.is_disabled('#winConcurrency')
    p.click('#winRun');assert not p.locator('#winBudget .batchKey').count() and '8 分钟' in p.inner_text('#winGuardTerms') and '40 次' in p.inner_text('#winBudget')
    p.check('#winTerms');assert p.is_disabled('#winSubmit');p.check('#winPublic');p.click('#winSubmit')
    q=p.evaluate('events.at(-1).probe');assert 'Secret' not in q and 'never-send-me' not in str(q) and q['Window']['GuardConsent'] and q['Window']['Transfer'] and q['Window']['Limit']==40
    p.click('#winRead')
    # Reproduce the screenshot without contacting a public service or sending a JWT.
    previous=p.evaluate('events.at(-1).probe.Browse.Seq');p.select_option('#winSite','sample-gateway')
    p.select_option('#winEngine','public');p.select_option('#winMode','deep')
    inventory(site='west',seq=previous);assert p.locator('#winAccounts input').count()==0
    groups=[dict(ID=9,Name='OpenAI Pool'),dict(ID=10,Name='Other Pool')]
    inventory(group=0,site='sample-gateway',groups=groups);p.select_option('#winGroup','10');late=p.evaluate('events.at(-1).probe.Browse.Seq');p.select_option('#winGroup','9')
    inventory(group=10,site='sample-gateway',seq=late,groups=groups);assert p.locator('#winAccounts input').count()==0
    inventory(site='sample-gateway',groups=groups,authorized=True);p.select_option('#winCandidates','gpt-6.3-astra')
    assert p.input_value('#winModel')=='gpt-6.3-astra' and not p.is_disabled('#winPing') and '勾选' in p.inner_text('#winWhy')
    p.click('#winPing');ping=p.evaluate('events.at(-1)');assert ping['action']=='windowPing' and 'sample-gateway' not in str(ping) and 'gpt-' not in str(ping) and 'Transfer' not in str(ping)
    p.click('[data-win=all]')
    assert p.evaluate("$('usagePage').scrollWidth<=innerWidth")
    if os.environ.get('QUOTA_WINDOW_SHOTS'):
        p.set_viewport_size(dict(width=1120,height=940));p.locator('#winForm').scroll_into_view_if_needed();p.screenshot(path=os.environ['QUOTA_WINDOW_SHOTS']+'/selection.png')
    p.click('#winRun');assert p.is_visible('#winConfirm') and not p.is_checked('#winPublic')
    if os.environ.get('QUOTA_WINDOW_SHOTS'):
        p.screenshot(path=os.environ['QUOTA_WINDOW_SHOTS']+'/confirmation.png');p.set_viewport_size(dict(width=910,height=600))
    assert 'Demo-Sub' in p.inner_text('#winScope') and 'gpt-6.3-astra' in p.inner_text('#winScope') and '$1.40' not in p.inner_text('#winBudget')
    assert '2 个账号共用 1 把临时 Key' in p.inner_text('#winBudget') and '整批授权上限 $0.70' in p.inner_text('#winBudget')
    assert '官网会收到同一把 Key' in p.inner_text('#winBudget')
    p.check('#winTerms');assert p.is_disabled('#winSubmit');p.check('#winPublic');assert not p.is_disabled('#winSubmit')
    p.click('#winBack');assert p.evaluate('events.at(-1).action')=='windowPing'
    p.click('#winRun');assert not p.is_checked('#winPublic') and not p.is_checked('#winTerms');p.press('#winBack','Escape')
    p.fill('#winConcurrency','4');p.check('#winPelican')
    p.fill('#winModel','custom/precise-model');p.click('#winRun');p.check('#winTerms');p.check('#winPublic')
    assert p.is_disabled('#winSubmit') and '可能进入公开历史' in p.inner_text('#winPublicBox')
    p.check('#winDrawConsent');p.click('#winSubmit')
    times=p.evaluate('events.at(-1).probe.Window.Times');assert times['Request']==360 and times['Lease']==10 and not any(times[k] for k in ['AutoRead','AutoVerify','Extend'])
    options=p.evaluate('events.at(-1).probe.Window');assert options['API']=='web' and options['Concurrency']==4 and options['Pelican'] and options['DrawConsent']
    assert not p.is_checked('#winPelican') and not p.is_checked('#winDrawConsent')
    public=p.evaluate('events.at(-1)');assert public['action']=='windowStart' and public['probe']['Window']['Transfer'] and public['probe']['Model']=='custom/precise-model'
    # A completed public round permits one read-only inventory, never another launch.
    p.evaluate("receiveProbes({busy:true,history:[]});receiveProbes({history:[],message:'整轮完成'})")
    assert p.evaluate('events.at(-1).action')=='windowBrowse' and p.evaluate('events.at(-1).probe.Window.Group')==9
    oldseq=p.evaluate('events.at(-1).probe.Browse.Seq');p.click('#winRecover')
    p.evaluate("receiveProbes({busy:true,history:[]});receiveProbes({history:[],message:'紧急恢复复核完成，无待处理项'})")
    assert p.evaluate('events.at(-1).action')=='windowBrowse' and p.evaluate('events.at(-1).probe.Browse.Seq')>oldseq
    inventory(site='sample-gateway',groups=groups,authorized=True,seq=oldseq);assert p.locator('#winAccounts input').count()==0
    inventory(site='sample-gateway',groups=groups,authorized=True,problem='仅供预览：临时冷却，请稍后刷新')
    assert '冷却' in p.inner_text('#winSnapshot') and p.locator('#winAccounts input').count()==2
    assert p.input_value('#winModel')=='custom/precise-model' and p.input_value('#winMode')=='deep'
    p.select_option('#winCandidates','gpt-6.3-astra');p.click('[data-win=all]');assert p.is_disabled('#winRun')
    p.click('#winRead');inventory(site='sample-gateway',groups=groups,authorized=True)
    assert p.input_value('#winModel')==p.input_value('#winCandidates')=='gpt-6.3-astra'
    p.click('#winRun');assert not p.is_checked('#winTerms') and not p.is_checked('#winPublic')
    p.check('#winTerms');p.check('#winPublic');p.click('#winSubmit')
    second=p.evaluate('events.at(-1)');assert second['action']=='windowStart' and second['probe']['Window']['Scope']!=public['probe']['Window']['Scope']
    assert second['probe']['Window']['Preset']=='deep' and second['probe']['Window']['Group']==9
    p.select_option('#winSite','east');assert not p.is_checked('#winPlain') and not p.is_checked('#winPublic')
    p.evaluate("receiveProbes({busy:true,history:[]});receiveProbes({history:[],message:'已取消'})")
    assert p.input_value('#winModel')=='' and p.locator('#winAccounts input').count()==0
    p.click('#winOpen');p.evaluate('receiveProbes({history:[]})')
    p.evaluate("""receiveProbes({history:[{Binding:'dedicated',Target:'east2',Account:'east2',Receipts:['east2','east2','east2'],
      Model:'beta',Channel:'a',Protocol:'chat',At:1234,Requests:3,Metered:3,Input:10,Output:5,Bank:{Samples:3,Probability:.9,Unknown:.01,Verdict:'相符'}},
      {Binding:'dedicated',Target:'east1',Receipts:['east2'],Model:'beta',Channel:'b',Protocol:'chat',At:1234,Requests:1,Metered:1,Input:8,Output:2,
      Fault:'未命中',Bank:{Samples:1,Probability:.99,Candidate:'unsafe'}}]})""")
    for row in p.locator('#probeHistory summary').all():row.click()
    text=p.inner_text('#probeHistory')
    assert all(t in text for t in ['专组目标 East / mock-2','逐题用量已核对','专组目标 East / mock-1','未通过核验','未评分','90.00%'])
    assert 'unsafe' not in text and '99.00%' not in text and 'fixture-' not in text
    p.evaluate("""receiveProbes({history:[{Account:'east2',Model:'beta',SelfTest:'sub',Channel:'self',Protocol:'management',At:1234,Requests:1},
      {Account:'west1',Model:'beta',Protocol:'chat',Channel:'route',At:1234,Requests:1,Input:0,Output:0,Metered:0,
        Bank:{Version:'v6',Verdict:'拒判：未取得三份有效样本',Samples:0},Fault:'HTTP 401'}]})""")
    p.locator("#probeHistory summary").first.click()
    text=p.inner_text("#probeHistory")
    assert all(t in text for t in ["East / mock-2", "West / mock-1", "归属未验证", "管理测试", "HTTP 401", "推理 Key"]) and "未取得三份" not in text
    assert p.evaluate("$('usagePage').scrollWidth <= innerWidth")
    p.evaluate("""receiveProbes({history:[{Account:'west1',Binding:'codex',Protocol:'responses',Model:'beta',Channel:'codex',At:1,Requests:3,Metered:0,Input:0,Output:0,Bank:{Version:'v6',Samples:3,Verdict:'拒判'}},
      {Binding:'usage',Receipts:['east2','east1'],Model:'beta',Channel:'mixed',At:2,Requests:2,Input:8,Output:9,Metered:2,Cost:.002,CostReports:2,Fault:'串号',Bank:{Version:'v6',Samples:1,Verdict:'拒判'}}]})""")
    for row in p.locator("#probeHistory summary").all():
        row.click()
    text=p.inner_text("#probeHistory")
    assert all(t in text for t in ["已指定 CPA 凭据", "未独立核验", "非指定路由", "0.002000", "East / mock-2 × 1", "East / mock-1 × 1", "串号", "未评分"]) and "最高分" not in text
    # Independent report: zero verified receipts is neither a zero bill nor
    # permission to assign this third-party score to the intended account.
    p.evaluate("""window.reportFixture={Binding:'window',Engine:'public',Protocol:'responses',Platform:'sub',Target:'east1',Channel:'audit-sample',At:1798000000000,
      Model:'gpt-6.3-astra',Requests:65,Fault:'权限不足',Audit:{Public:true,Profile:'standard',Ref:'abcdef0123456789abcdef0123456789',Completed:19,Total:19,Reported:65,
      Verification:{State:'permission',Listed:false,Checked:0,Passed:0,RetryUntil:Date.now()/1000+120},
      Document:{Status:'done',Scoring:'2026-12-14-v12-flagship-vision',Input:146690,Output:17181,Requests:65,CacheRead:6500,CacheWrite:190,Selected:['fingerprint','tools'],Skipped:['thinking'],
      Fingerprint:{basis:'numeric',top_model:'gpt-6-astra',used_outputs:4,top_prob:.937,results:[{model:'gpt-6-astra',probability:.937,similarity:.882},{model:'gpt-6-sol',probability:.063,similarity:.76}],evidence:[{usable:true,parsed_count:217,expected_count:220}]},
      Total:{Mode:'channel',Score:87,Max:100,Parts:[{Key:'tools',Applicable:true,Known:true,Points:1,max_points:1,Contribution:10},{Key:'cache',Applicable:false},{Key:'web',Applicable:true,Known:false}]},Capability:{Score:76,Max:100,iq_score:79}}}};
      receiveProbes({history:[reportFixture]})""")
    assert '最接近 gpt-6-astra' in p.inner_text('#probeHistory') and p.locator('#winRight option').count()==1
    p.click('#probeHistory>details>summary')
    for row in p.locator('.auditEntry details summary').all(): row.click()
    text=p.inner_text('#probeHistory')
    assert all(t in text for t in ['0/65','首条核验前','零账单','19/19','146690','17181','gpt-6-sol','93.7%','88.2%','指纹库版本未知','87/100','76/100','不适用','联网 · 未知','账号核验 · 权限','未归入账号'])
    assert not p.locator('#probeHistory .probeTrend i:not(.gap)').count()
    p.evaluate("""receiveProbes({history:[{...reportFixture,Requests:57,CostReports:30,Cost:.03,Audit:{...reportFixture.Audit,API:'web',Total:20,Completed:20,Pelican:false,ReadUntil:Date.now()/1000+600,Document:{...reportFixture.Audit.Document,Requests:57},Verification:{State:'interrupted',Listed:true,Found:55,Checked:30,Passed:30}}}]})""")
    p.locator('#probeHistory>details').evaluate('e=>e.open=true');text=p.inner_text('#probeHistory')
    assert all(t in text for t in ['未选绘图','20/20','请求 57','账单 55','30/57','费用小计','总额未知'])
    before=p.evaluate('events.length');p.click('[data-audit=auditResume]');assert p.evaluate('events.length')==before
    p.click('[data-audit=auditResume]');assert p.evaluate('events.at(-1).action')=='auditResume'
    p.evaluate("""receiveProbes({history:[{...reportFixture,Audit:{...reportFixture.Audit,Pelican:true,Drawing:{Stage:'done',Status:'invalid_svg',Stop:'length',Truncated:true,SVG:false,Bytes:0,Tokens:24576,KLine:'missing'}}}]})""")
    p.locator('#probeHistory>details').evaluate('e=>e.open=true');text=p.inner_text('#probeHistory')
    assert all(t in text for t in ['截断：是','停止原因：length','含 SVG：否','源码 0 B','耗时 未知','24576 Token','K 线绑定：missing'])
    p.evaluate('receiveProbes({history:[reportFixture]})');p.locator('#probeHistory>details').evaluate('e=>e.open=true')
    if os.environ.get('QUOTA_WINDOW_SHOTS'):
        p.set_viewport_size(dict(width=1120,height=1250));p.locator('.auditEntry').evaluate("x=>x.scrollIntoView({block:'center'})")
        p.locator('.auditEntry').screenshot(path=os.environ['QUOTA_WINDOW_SHOTS']+'/audit-offline.png')
    p.click('[data-audit=auditRead]');assert p.evaluate('events.at(-1).action')=='auditRead'
    p.evaluate("auditResponse(reportFixture.Audit.Ref,'本地脱敏报告',{x:'<img src=x onerror=alert(1)>',verdict:{tools:{ok:true}}})")
    assert not p.locator('.auditEntry img').count() and '<img' in p.inner_text('.auditRaw')
    for action in ['auditJSON','auditMD','auditVerify','auditOpen']:
        n=p.evaluate('events.length');p.click('[data-audit='+action+']')
        if action in ['auditVerify','auditOpen']:
            assert p.evaluate('events.length')==n
            p.click('[data-audit='+action+']')
        event=p.evaluate('events.at(-1)');assert event['action']==action and set(event['probe'])=={'ReportRef','Confirm','PlainHTTP'}
    p.evaluate("reportFixture.Audit.Document.Fingerprint={basis:'behavioral',top_model:'openai/gpt-5.4',top_similarity:.85,top_prob:.42};receiveProbes({history:[reportFixture]})")
    assert '余弦相似度 85%' in p.inner_text('#probeHistory') and '42%' not in p.inner_text('#probeHistory')
    p.evaluate("delete reportFixture.Audit.Document;receiveProbes({history:[reportFixture]})")
    assert '旧记录未保存完整报告' in p.inner_text('#probeHistory') and not p.locator('.auditActions').count()
    # Same synthetic row, two sites: no cross-site attribution or version comparison.
    p.evaluate("""window.nat={Binding:'window',Target:'shared',Account:'shared',Platform:'cpa',Engine:'native',SiteScope:'east',Channel:'aa',Model:'beta',Protocol:'chat',At:1200,Requests:6,Input:5,Output:1,Metered:6,Receipts:Array(6).fill('shared'),
      Bank:{Version:'v6',Digest:'bb',Planned:2,Valid:2,Decisive:2,Agree:2,Gap:.7,Unknown:.03,Candidate:'beta',Verdict:'参考相符',Top:Array.from({length:5},(_,i)=>({Label:i?'other-'+i:'beta',Match:i?.02:.8})),Rounds:[{Samples:3,Leader:'beta',Match:.8,Unknown:.02,Gap:.7,Verdict:'参考相符'}]},
      Dimensions:{Engine:'native 3',Identity:.8,AccountVerified:true,Reasoning:null,Channel:null}};
      receiveProbes({history:[nat,{...nat,At:2500,Protocol:'responses',Bank:{...nat.Bank,Version:'v6 next'}},{...nat,SiteScope:'west',At:3500}],library:{behavior:34,digest:'new',rollback:true,previous:'embedded'}})""")
    assert p.locator('#nativeTimeline details').count()==2 and p.locator('#probeHistory>details').count()==3
    for row in p.locator('#nativeTimeline summary').all():row.click()
    assert '协议、库版本' in p.inner_text('#nativeTimeline') and p.inner_text('#nativeTimeline').count('不直接比较')==1
    p.locator('#probeHistory>details>summary').first.click();text=p.inner_text('#probeHistory')
    assert all(x in text for x in ['Top 5','70.00 个百分点','非身份概率','可判轮一致性','轻量未测','80.0 / 100'])
    assert p.locator('#probeHistory progress:visible').count()==5
    # Real-time progress is displayed only for the original site. Review actions
    # only carry the local reference, never original credentials or wire IDs.
    p.evaluate("""()=>{ receiveProbes({area:'window',busy:true,history:[]});const site=document.getElementById('winSite');window.fixturePulse={Site:site.value,Target:'shared',Number:1,Count:2,Step:2,Total:3,Started:Date.now()-21000,Until:Date.now()+15000,Model:'model-fixture',Protocol:'responses',Stage:'等待正文首字节',HTTP:200};probePulse(fixturePulse)}""")
    assert all(x in p.inner_text('#winStatus') for x in ('第 2/3 题','正文首字节','HTTP 200','秒','剩余')) and p.is_visible('#winCancel')
    p.evaluate("if(document.getElementById('winSite').value)probePulse({...fixturePulse,Site:'other',Model:'hidden-model'})")
    assert 'hidden-model' not in p.inner_text('#winStatus')
    p.evaluate("""()=>{window.retryFixture={...nat,Account:'',Fault:'上游等待响应头超时',FirstIssue:'上游等待响应头超时',Recovery:'已撤权并恢复',CostReports:1,Cost:.005,Requests:2,Platform:'sub',NativeCheck:{Ref:'a'.repeat(32),Attempted:true,State:'partial',Plain:true,Checked:1,Passed:1,RetryUntil:Date.now()/1000+3400},Steps:[{Kind:'bank',HTTP:200,HeaderMS:130,BodyMS:200,Millis:21000}]};receiveProbes({history:[retryFixture]})}""")
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    assert all(x in p.inner_text('#probeHistory') for x in ('部分核验','精确匹配 1/2','响应头 130 ms','正文首字节 200 ms','已撤权并恢复','未知，不等于免费'))
    for a in ['nativeReview','nativeForget']:
        button=p.locator('[data-native='+a+']');before=p.evaluate('events.length');button.click();assert before==p.evaluate('events.length')
        if a=='nativeReview':assert '明文 HTTP' in button.inner_text()
        button.click();assert p.evaluate('events.at(-1)')=={'action':a,'probe':{'Confirm':True,'PlainHTTP':a=='nativeReview','ReportRef':'a'*32}}
    p.evaluate("receiveProbes({history:[{...retryFixture,RecoveryFault:'仍有待恢复项',NativeCheck:{...retryFixture.NativeCheck,RetryUntil:1}}]})")
    assert '恢复异常' in p.inner_text('#probeHistory') and not p.locator('[data-native]').count()
    # Synthetic reproduction: billing proof and recovery survive a failed first sample.
    p.evaluate('''()=>{window.shot={...retryFixture,At:Date.parse('2026-12-24T00:53:26+08:00'),Target:'合成测试目标',Model:'gpt-6.3-astra',Protocol:'responses',Fault:'流式响应未通过验证',FirstIssue:'流式响应未通过验证',Requests:1,Cost:.019328,Receipts:[],Metered:0,
       NativeCheck:{Attempted:true,State:'complete',Checked:1,Passed:1},Bank:{Samples:0,Planned:1,Valid:0,Decisive:0,Verdict:'未完成，未评分',Version:'v6'},Dimensions:{Engine:'native 6',AccountVerified:false},
       Steps:[{Kind:'bank',HTTP:200,HeaderMS:3588,BodyMS:3588,Millis:21734,State:'协议/结构异常',Attribution:'精确匹配用量',Limit:4096,Requested:'SSE',Format:'SSE',Phase:'event',Subcode:'SSE_EVENT_ERROR',Events:{error:1},StreamError:'event_error',Indexes:['1:0']}]};receiveProbes({history:[shot]})}''')
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    text=p.inner_text('#probeHistory')
    assert all(x in text for x in ('精确匹配 1/1','$0.019328','已撤权并恢复','0/3','不计账号分','HTTP 200 SSE','3588 ms','21734 ms','实际 SSE','SSE_EVENT_ERROR','error×1','索引 1:0','流内错误')) and '未核验' not in text and 'Top 5' not in text
    p.evaluate('''receiveProbes({history:[{...shot,Fault:'流式专项答案不是 TIDE',Bank:{...nat.Bank,Planned:1,Valid:1,Samples:3},Dimensions:{...nat.Dimensions,AccountVerified:false,FingerprintOnly:true},Steps:[{Kind:'stream',Format:'JSON',Subcode:'TIDE_MIME',Phase:'mime'}]}]})''')
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    assert all(x in p.inner_text('#probeHistory') for x in ('保留已完成指纹','相似标签 beta','Top 5','不计账号分','TIDE_MIME'))
    # Reported durations and scores below are synthetic history, not runtime limits.
    p.evaluate("""()=>{const parts=['bank','art','style','ability','tool','stream'].map((Kind,i)=>({Kind,State:['完成','失败','未选','未执行','未执行','未执行'][i],Planned:[3,1,0,3,1,1][i],Sent:[3,1,0,0,0,0][i]}));
        window.seven={...shot,Model:'合成演示',Requests:4,CostReports:3,Cost:.063072,FirstIssue:'用户主动取消',Fault:'用户主动取消',Plan:{Policy:'skip',Parts:parts},NativeCheck:{Attempted:true,State:'partial',Checked:3,Passed:3},Bank:{...nat.Bank,Planned:1,Samples:3,Valid:1},Dimensions:{...nat.Dimensions,Identity:.924,FingerprintOnly:true,AccountVerified:false},Steps:[218,233,247].map(n=>({Kind:'bank',Requested:'JSON',Format:'JSON',HTTP:200,Sample:'有效 '+n}))};receiveProbes({history:[seven]})}""")
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    text=p.inner_text('#probeHistory');assert all(x in text for x in ('分项成绩卡','92.4 / 100','3/4','$0.063072','未选','失败','未执行','有效 218','有效 233','有效 247','不计可信账号分','用户主动取消'))
    p.evaluate("""receiveProbes({history:[{...shot,Cost:.019408,Steps:[{Kind:'bank',HTTP:200,Millis:19994,Format:'SSE',Phase:'event',Subcode:'SSE_UNKNOWN_EVENT',Events:{other:1,output_text:437}}]}]})""")
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    assert all(x in p.inner_text('#probeHistory') for x in ('other×1','output_text×437','19994 ms','未观察到 EOF','$0.019408','SSE_UNKNOWN_EVENT'))
    p.evaluate("""receiveProbes({history:[{...shot,Cost:0,CostReports:0,Fault:'超时',FirstIssue:'超时',NativeCheck:{Attempted:true,State:'missing',Checked:0,Passed:0},Steps:[{Kind:'bank',Requested:'JSON',Millis:150884,Subcode:'TIMEOUT',Phase:'headers',HTTP:0}]}]})""")
    assert all(x in p.inner_text('#probeHistory') for x in ('150884 ms','TIMEOUT','headers','未收到响应头','费用未知','不能据耗时确定','请求 JSON'))
    assert 'Mac example' not in p.inner_text('#probeHistory')
    p.evaluate("""receiveProbes({history:[{...seven,Build:'Mac example',Strategy:'auto',FormatMode:'auto',Classifier:'strict v6',Bank:{Version:'test-library',Planned:1,Samples:2,Valid:0,Decisive:0,Rounds:[{Samples:2,Verdict:'中止'}],Partial:{Round:1,Samples:2,Top:[{Label:'beta',Match:.95}],Reference:'beta',Unknown:.02}},Dimensions:{Engine:'QuotaPort native',AccountVerified:false},Steps:[{Kind:'bank',Requested:'SSE',Format:'SSE',InputShape:'input:string',CapField:'max_output_tokens',HTTP:0,Subcode:'TIMEOUT',Timing:{Legs:[{Layer:'站点上游',Phase:'等待响应头',HeadMS:180000,TotalMS:240000,Category:'os_timeout',Hop:{BeginMS:1045,WroteMS:1050,FaultMS:151169,RemainingMS:29881,HeaderLeftMS:29881,TotalLeftMS:89876,ErrorLayer:'OS/TCP',Reused:false}}]}}]}]})""")
    row=p.locator('#probeHistory>details').first
    if not row.evaluate('el=>el.open'):row.locator('summary').first.click()
    text=p.inner_text('#probeHistory');assert all(x in text for x in ('构建 Mac example','传输 自动','分类器 strict v6','库 test-library','双题参考候选 beta','2/3 份有效样本','不计可信账号分','写毕 1050 ms','首网络字节 未知','等头余量 29881 ms','OS/TCP','新连接','max_output_tokens'))
    p.evaluate("""() => {window.artTest=[0,1].map(i=>({At:2100+i,Model:'beta',Channel:'offline'+i,Protocol:'responses',Requests:1,Metered:0,Input:0,Output:0,
      FirstIssue:'fixture issue',Steps:[{Kind:'art',State:'已完成',HTTP:200,Millis:1234,Limit:8192,Meter:'未知',Attribution:'仅渠道'}],
      Art:{Ref:String(i+1).repeat(32),Challenge:'鹈鹕 <img src=x>',Animated:true,Note:'净化作品'}}));
      receiveProbes({history:artTest,area:'probe',message:'推理 HTTP 403',libraryMessage:'行为库未安装'})}""")
    p.locator('#probeHistory>details>summary').first.click()
    assert all(x in p.inner_text('#probeHistory') for x in ('绘图专项','1234 ms','HTTP 200','计量 未知','fixture issue'))
    p.click('#artGallery>summary')
    for i in (0,1):
        pane=p.locator('.artPane').nth(i);ref=str(i+1)*32
        pane.locator('select').select_option(ref)
        assert p.evaluate('events.at(-1)')=={'action':'artRead','probe':{'Confirm':True,'ReportRef':ref}}
        p.evaluate('''ref=>artResponse(ref,'已净化',btoa('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 800 500"><g><circle r="12"/><animateTransform attributeName="transform" type="rotate" from="0 20 30" to="360 20 30" dur="2s" repeatCount="indefinite"></animateTransform></g></svg>'))''',ref)
        pane.locator('button').nth(0).click();assert pane.locator('button').nth(0).inner_text()=='暂停'
        pane.locator('button').nth(0).click();pane.locator('button').nth(1).click();pane.locator('summary').click()
        assert 'animateTransform' in pane.locator('pre').inner_text() and not pane.locator('svg,object,iframe,p img').count()
        assert pane.locator('img').evaluate('el=>el.src.startsWith("data:image/svg+xml;base64,") && el.complete && el.naturalWidth>0')
    assert p.locator('.artPane img:visible').count()==2
    pane.locator('button').nth(2).click();assert p.evaluate('events.at(-1).action')=='artExport'
    before=p.evaluate('events.length');pane.locator('button').nth(3).click();assert p.evaluate('events.length')==before
    pane.locator('button').nth(3).click();assert p.evaluate('events.at(-1).action')=='artRemove'
    p.evaluate('receiveProbes({history:[]})');assert p.is_hidden('#artGallery') and not p.locator('#artGallery img[src]').count()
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
