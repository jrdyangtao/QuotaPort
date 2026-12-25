const post=obj=>window.webkit.messageHandlers.quota.postMessage(JSON.stringify(obj));
const cardUI=createCardUI(false);
const columns={name:'ChatGPT 账号',five:'5h 剩余 / 重置',week:'7D 剩余 / 重置',renew:'续期 / 订阅到期',cards:'重置卡'};
let nativeScheduler=false;
let prefs={sites:[],minutes:5},hasKey=false,rows=[],snapshot=0,busy='',demo=false,warning='',activeID=null;
let mode='all',order='five',direction=1,timer,confirmForget='',notes={};
const remoteUI=remoteControls(render,request=>{
    clearTimeout(timer);
    setBusy('accountStatus');
    post(request);
});
let sites=[],all=[],scope='',editing='',foldSaveFailed=false,menuScope='';
const quotaList=createQuotaList({host:$('rows'),viewport:$('rows'),toggle:$('group'),compact:false,redraw:renderRows,
    send:message=>{if(!demo&&window.webkit?.messageHandlers?.quota)post(message)}});
const station=id=>sites.find(s=>s.id===id);
const config=id=>prefs.sites?.find(s=>s.id===id);
const noteFor=r=>notes[uid(r)];
const option=(key,text)=>`<option value="${esc(key)}">${esc(text)}</option>`;
const siteOptions=list=>list.map(s=>option(s.id,s.name)).join('');
const renewal=r=>noteFor(r)||r.renew;
function ring(v) {
    const pct=v===null?0:Math.min(100,Math.max(0,v));
    return `<svg class="ring" viewBox="0 0 88 88" aria-hidden="true">
      <g fill="none" stroke-width="6.5" transform="rotate(-90 44 44)">
       <circle cx="44" cy="44" r="35" stroke="var(--track)"/>
       <circle cx="44" cy="44" r="35" pathLength="100" stroke="var(--color)" stroke-linecap="round" stroke-dasharray="${pct} 100" opacity="${pct?1:0}"/>
      </g><text x="44" y="40" text-anchor="middle" fill="var(--color)" font-size="15" font-weight="600">${v===null?'—':Math.round(v)+'%'}</text>
      <text x="44" y="55" text-anchor="middle" fill="var(--muted)" font-size="10">平均</text></svg>`;
}
const tickets=`<svg class="art" viewBox="0 0 102 86" aria-hidden="true">
 <defs><linearGradient id="foil" x2="0.8" y2="1"><stop stop-color="#ffce7e"/><stop offset="1" stop-color="#efa342"/></linearGradient></defs>
 <g transform="rotate(10 54 40)"><rect x="15" y="17" width="76" height="47" rx="7" fill="#ffe9be" stroke="#f7cf92"/></g>
 <g transform="rotate(-12 52 49)"><path d="M17 25h65q6 0 6 6v10a7 7 0 0 0 0 14v10q0 6-6 6H17q-6 0-6-6V55a7 7 0 0 0 0-14V31q0-6 6-6" fill="url(#foil)" stroke="#e9a445"/>
 <path d="M66 26v44" stroke="white" stroke-width="2" stroke-dasharray="4 4"/>
 <path d="M53 47a11 11 0 1 0-3 9M53 38v9h-9" stroke="white" stroke-width="3.4" fill="none" stroke-linecap="round" stroke-linejoin="round"/></g></svg>`;
function renderOverview(){
    const unique=aggregate(rows);
    const sums=['five','week'].map((k,i)=>{
        const good=unique.filter(r=>live(r,k));
        const sum=good.reduce((s,r)=>s+r[k].left,0);
        return `<div class="summary ${k}"><div><h3>${icon(i?'cal':'clock')}${i?'7D':'5h'} 剩余合计</h3>
        <div class="total${fmt(sum).length>6?' longTotal':''}">${good.length?fmt(sum)+'<span>%</span>':'—'}</div>
        <small>${good.length} / ${unique.length} 个账号计入</small></div>${ring(good.length?sum/good.length:null)}</div>`;
    });
    const known=unique.filter(r=>r.cards&&!r.cards.cached);
    const n=known.reduce((s,r)=>s+cardCount(r),0);
    const expiry=known.flatMap(r=>r.cards.dates||[]).filter(t=>t>sec()).sort((a,b)=>a-b)[0];
    const due=dueCount(rows);
    const label=due?`<button id="cardSummary" title="有效期不足 7 天 · 点击筛选">${due} 张临期 · 最早 ${short(expiry)} ›</button>`:expiry?'最早到期 '+short(expiry):'已读取 '+known.length+' / '+unique.length+' 个账号';
    sums.push(`<div class="summary cards"><div><h3>${icon('ticket')}可用重置卡</h3><div class="total">${known.length?fmt(n)+'<span> 张</span>':'—'}</div><small>${label}</small></div>${tickets}</div>`);
    $('overview').innerHTML=sums.join('');
}
function account(r,showTag=true){
    const [state,label]=rowStatus(r);
    const initials=Array.from(r.name)[0]?.toUpperCase()||'?';
    const plan=r.plan?r.plan.charAt(0).toUpperCase()+r.plan.slice(1):'OAuth';
    return `<div class="account"><span class="avatar c${r.id%5}" data-state="${state}">${esc(initials)}${showTag?`<i title="${esc(label)}"></i>`:''}</span>
    <div><div class="title"><strong class="truncate" title="${esc(r.name)}">${esc(r.name)}</strong></div>
    <div class="sub" data-state="${state}"><span class="plan truncate">${esc(plan)}</span>
    <i title="${esc(label)}"></i>${(showTag&&attentionTag(r,notes))||esc(label)}</div></div></div>`;
}
function meter(r,k){
    const w=r[k];
    if(!w)return `<div class="muted">—<div class="sub">${r.problem?'读取异常':'未返回窗口'}</div></div>`;
    const stale=!live(r,k);
    const alert=k==='week'&&weekRisk(r)?forecastFor(r):null;
    const label=r.offline?timeLabel(station(r.site)):r.problem?'缓存 '+(w.reset?short(w.reset):''):stale?'已到重置时间':w.reset?short(w.reset)+' 重置':'重置时间未知';
    return `<div class="${k} tone-${quotaColor(r,k)} ${stale?'stale':w.left<=20?'low':''}" title="${w.reset?full(w.reset)+' · '+countdown(w.reset):'时间未知'}">
      <div class="meter"><b>${fmt(w.left)}%</b><div class="track"><div style="width:${w.left}%"></div></div></div>
      <div class="sub">${label}</div>${alert?`<span class="weekFlag ${alert.Level}" title="${weekSummary(alert)}">${weekSummary(alert,true)}</span>`:''}</div>`;
}
function billing(r){
    const renew=renewal(r),t=renew||r.ends;
    if(!t)return '<div class="muted">—<div class="sub">可手动记录</div></div>';
    if(renew&&r.ends){
        const label=noteFor(r)?'续期备注':'下次续期';
        return `<div class="billing" title="${label} ${full(renew)} · 订阅到期 ${full(r.ends)}"><span class="${r.ends<=sec()?'bad':''}">${short(r.ends).slice(0,5)} 到期</span>
          <div class="sub ${renew<=sec()?'bad':''}">${short(renew).slice(0,5)} ${label}</div></div>`;
    }
    return `<div class="${t<=sec()?'bad':''}" title="${full(t)}">${full(t).slice(0,10).replaceAll('-','/')}
    <div class="sub">${renew?(noteFor(r)?'续期备注':'下次续期'):'订阅到期'} ${clock(t)}</div></div>`;
}
function cardCell(r) {
    const n=cardCount(r);
    if(n===null)return '<div class="muted" title="服务端未提供重置卡数据">—</div>';
    const date=r.cards.dates?.find(t=>t>sec());
    const due=cardDue(r);
    if(due.length)return `<div class="cardAlert" title="最早到期 ${full(due[0])} · 还剩 ${dueText(due[0])}"><div class="ticket">${icon('ticket')}${n} 张</div><div class="sub">${short(due[0]).slice(0,5)} 到期</div><b>${due.length} 张临期</b></div>`;
    if(n===0)return '<div class="muted">'+(r.cards.cached?'缓存 0 张':'0 张')+'</div>';
    return `<div><div class="ticket">${icon('ticket')}${n} 张</div><div class="sub">${r.cards.cached?'缓存 · ':''}${date?short(date).slice(0,5)+' 到期':'到期未知'}</div></div>`;
}
function value(r){
    if(order==='name')return r.name;
    if(order==='renew')return renewal(r)||r.ends||null;
    if(order==='cards')return cardCount(r);
    return live(r,order)?r[order].left:null;
}
function renderRows(){
    const alerts=riskCount(rows),due=dueCount(rows);
    const issueCount=rows.filter(r=>needsAttention(r,notes)).length;
    $('filters').querySelector('[data-mode="issues"]').textContent='需关注'+(issueCount?' '+issueCount:'');
    $('cardFilter').hidden=!due&&mode!=='expiring';
    $('cardFilter').textContent='临期卡 '+due;
    $('weekFilter').hidden=!alerts&&mode!=='weekly';
    $('weekFilter').textContent='周提醒 '+alerts;
    const q=$('searchBox').value.trim().toLowerCase();
    const list=rows.filter(r=>[r.name,r.plan,String(r.id),kindName(r),kindTitle(r),station(r.site)?.name].some(s=>s?.toLowerCase().includes(q)) &&
        (mode==='all'||(mode==='expiring'&&cardRisk(r))||(mode==='weekly'&&weekRisk(r))||(mode==='low'&&low(r))||(mode==='cards'&&cardCount(r)>0)||(mode==='issues'&&needsAttention(r,notes))));
    if(order) list.sort((a,b)=>{
        const x=value(a),y=value(b);
        if(x===null||y===null)return Number(x===null)-Number(y===null);
        return direction*(order==='name'?x.localeCompare(y,'zh-Hans-CN',{numeric:true}):x-y);
    });
    $('count').textContent=list.length===rows.length?rows.length:list.length+' / '+rows.length;
    const canChange=r=>(r.canManage&&r.operationMark||r.statusOnce)&&!r.offline&&!demo&&!cooldown(station(r.site)||{});
    $('accounts').classList.toggle('management',rows.some(canChange));
    const action=r=>`<span class="rowAction ${r.disabled?'off':'on'}" data-remote title="${r.disabled?'启用':'停用'}账号，点击查看确认信息"><span>${r.disabled?'启用':'停用'}</span></span>`;
    const row=r=>`<button class="grid row ${r.offline?'offline':''}" data-id="${esc(uid(r))}">${account(r)}${meter(r,'five')}${meter(r,'week')}${billing(r)}${cardCell(r)}${canChange(r)?action(r):icon('chev')}</button>`;
    const key=mode==='all'&&!q?'':JSON.stringify([mode,q]);
    quotaList.render({sites,scope,rows,list,key,notes,row,
        empty:`<div id="empty"><strong>${rows.length?'没有匹配的账号':busy?'正在同步账号…':snapshot?'未发现 ChatGPT 账号':'等待连接'}</strong><p>${rows.length?'请调整搜索或筛选条件':busy?'':snapshot?'请检查管理密钥权限和站点中的 ChatGPT 账号':'在设置中添加站点'}</p></div>`});
    $('foot').textContent=foldSaveFailed?'折叠状态未能保存，当前会话仍然生效。':'合计排除离线、缓存和已过期读数。'+(rows.some(r=>r.unknown)?' 身份待确认的账号暂分开计入。':rows.some(r=>r.shared)?' 重复账号已合并。':'');
    $('interval').textContent=demo?'演示数据 · 本地时间':(prefs.minutes?'每 '+prefs.minutes+' 分钟刷新':'手动刷新')+' · 本地时间';
}
function headings(){
    $('sorters').innerHTML=Object.entries(columns).map(([k,label])=>`<button class="${k===order?'sorted':''}" data-key="${k}">${label}${order===k?(direction===1?'↑':'↓'):icon('sort')}</button>`).join('');
}
function detail(r) {
    if(!r)return;
    const item=(label,html)=>`<div class="line"><b>${label}</b><span>${html}</span></div>`;
    const quota=k=>{
        const w=r[k];
        if(!w)return '未提供';
        return fmt(w.left)+'% 剩余'+(r.included[k]?'':' · 未计入合计')+'<span class="sub">'+
            (w.reset?full(w.reset)+' 重置 · '+countdown(w.reset):'重置时间未知')+'</span>';
    };
    $('closeDetail').disabled=busy==='accountStatus';
    $('remoteBox').innerHTML=remoteUI.view(r,station(r.site),busy,demo);
    $('useCards').innerHTML=cardUI.controls(r,station(r.site),busy,demo);
    const n=cardCount(r);
    const due=new Set(cardDue(r));
    const details=(r.cards?.dates||[]).map(t=>due.has(t)?
        `<span class="sub dueDate">${full(t)} 到期 · 还剩 ${dueText(t)}</span>`:
        `<span class="sub">${full(t)} · ${t<=sec()?'已过期':'到期'}</span>`).join('');
    $('detailContent').innerHTML=account(r,false)+attentionDetail(r,notes)+item('平台与站点',kindTitle(r)+' · '+esc(station(r.site)?.name||'—'))+(kindOf(r)==='cpa'?item('账号状态',esc(statuses[r.status]||'未知')):item('账号 ID',r.id)+item('账号状态',accountText(r))+item('调度开关',routeText(r)))+item('5h 窗口',quota('five'))+item('7d 窗口',quota('week'))+weeklyDetail(r)+
        item('订阅到期',full(r.ends))+item('下次续期 · 服务端',full(r.renew))+
        item('重置卡',n===null?'未提供':n+' 张'+(r.cards.cached?' · 缓存':'')+details)+
        item('数据采集时间',full(r.sample))+
        (r.reason?item('状态说明',esc(r.reason)):'')+
        (r.retry>sec()?item(kindOf(r)==='cpa'?'CPA 下次重试':'临时限制至',full(r.retry)):'')+
        (r.offline?`<p class="bad">站点离线 · ${timeLabel(station(r.site))}，未计入合计。</p>`:'');
}
$('detail').oncancel=e=>{if(busy==='accountStatus')e.preventDefault()};
function showDetail(id) {
    remoteUI.reset();
    activeID=id;
    const r=rows.find(a=>uid(a)===id);
    if(!r)return;
    detail(r);
    $('linkName').value=config(r.site)?.links?.[r.id]||'';
    $('linkBox').hidden=demo||(!config(r.site)?.links?.[r.id]&&sites.length<2);
    const links=new Set((prefs.sites||[]).flatMap(s=>Object.values(s.links||{})));
    $('links').innerHTML=[...links].map(x=>option(x,x)).join('');
    const date=noteFor(r);
    $('date').value=date?localDate(date):'';
    $('removeNote').hidden=!date;
    $('noteTip').textContent=demo?'演示备注仅在本次预览中生效。':'备注优先显示在列表中，仅保存在本机，不改变订阅。';
    $('detail').showModal();
}
function render(){
    if(!sites.some(s=>matchesScope(s,scope)))scope='';
    rows=scopedRows(all,scope);
    const here=station(scope),many=sites.length>1;
    const failed=sites.filter(s=>(s.error||cooldown(s))&&matchesScope(s,scope));
    const err=warning||failed.map(s=>s.name+' · '+(s.missing?'需要密钥':cooldown(s)?cooldown(s):s.at?timeLabel(s):'同步失败')).join('、');
    $('scope').hidden=!many;
    $('scope').innerHTML=option('','全部站点')+'<optgroup label="按平台">'+siteOptions(platforms(sites))+'</optgroup><optgroup label="按站点">'+siteOptions(sites)+'</optgroup>';
    $('statistics').hidden=!sites.length;
    $('statistics').value=statisticsMode();
    $('statistics').disabled=!!busy;
    $('scope').value=scope;
    renderSiteLinks();
    $('server').textContent=(demo?'演示 · ':'')+(many?sites.filter(online).length+'/'+sites.length+' 站点在线':sites[0]?.name||'未连接');
    $('connection').className=demo?'demo':err?'error':snapshot?'live':'';
    $('updated').textContent=err||(here?timeLabel(here):snapshot?'更新于 '+clock(snapshot):'');
    $('updated').title=failed.map(s=>s.name+' · '+s.error+' · '+timeLabel(s)).join('\n')||err;
    $('updated').className=err?'bad':'';
    $('sync').classList.toggle('busy',!!busy);
    $('sync').querySelector('span').textContent=busy?'取消':!hasKey||here?.missing?'连接':platformScope(scope)?'刷新平台':scope?'刷新本站':many?'刷新全部':'刷新';
    $('settings').disabled=!!busy;
    $('sync').disabled=busy==='accountStatus'||busy==='card';
    renderOverview();
    renderRows();
    if($('detail').open) {
        const r=rows.find(a=>uid(a)===activeID);
        if(r)detail(r);else $('detail').close();
    }
}
$('statistics').onchange=()=>{
    const request=statsPayload($('statistics').value);
    if(demo){enabledOnly=request.enabledOnly;routingOnly=!!request.routingOnly;render();publishDemo();return}
    if(!busy){setBusy('statistics');post(request)}
};
function renderSiteLinks(){
    const counts=new Map();
    for(const r of all)counts.set(r.site,1+(counts.get(r.site)||0));
    const link=(id,content,count)=>`<button data-scope="${esc(id)}" aria-pressed="${id===scope}">${content}<small>${count}</small></button>`;
    const html=link('',icon('world')+'全部站点',all.length)+sites.map(s=>
        link(s.id,siteBadge(s)+kindTag(s),counts.get(s.id)||0)).join('');
    const list=$('siteLinks');
    if(list._links!==html){
        list.innerHTML=html;
        list._links=html;
    }
}
$('siteLinks').onclick=e=>{
    const button=e.target.closest('[data-scope]');
    if(!button)return;
    $('scope').value=button.dataset.scope;
    $('scope').onchange();
};
$('scope').onchange=()=>{scope=$('scope').value;$('rows').scrollTop=0;render()};
function schedule(){
    clearTimeout(timer);
    if(!nativeScheduler&&!demo&&hasKey&&prefs.minutes)timer=setTimeout(()=>refresh(),prefs.minutes*60000);
}
function setBusy(task){
    busy=task;
    for(const el of $('setup').querySelectorAll('button,input,select')){
        if(el.closest('#updatePage'))continue;
        if(el.id==='platform'){el.disabled=!!busy||!!editing;continue}
        if(el.id==='cancel'||el.id==='login'||el.id==='abortSync')continue;
        el.disabled=!!busy;
    }
    $('cancel').hidden=!['connect','test'].includes(task);
    $('abortSync').hidden=task!=='refresh'&&task!=='importKey';
    render();
}
const legacySite=s=>!!s?.remember&&!s.localKey;
function manager(){
    $('legacyHint').hidden=!prefs.sites?.some(legacySite);
    $('siteList').innerHTML=(prefs.sites||[]).map(s=>{
        const t=station(s.id);
        const status=s.disabled?'已停用':legacySite(s)?'待迁移':t?.missing?'缺少密钥':t&&cooldown(t)?cooldown(t):t?.error?'同步失败':t?.at?'在线':'待同步';
        const info=legacySite(s)?'密钥仍在旧钥匙串':s.disabled?'本机已暂停监测':!t?'':t.error?t.error+(t.at?' · '+timeLabel(t):''):t.at?`${t.count} 个账号 · ${timeLabel(t)} · 延迟 ${t.ms} ms`:'';
        return `<div class="siteCard" data-for="${esc(s.id)}">
            <div class="line">${siteBadge(s)}${kindTag(s)}<span class="status ${s.disabled?'muted':t?.error?'bad':''}">${status}</span><div class="grow"></div><button data-action="edit">编辑</button>
            <button data-action="toggle">${s.disabled?'启用':'停用'}</button></div>
            <small>${esc(s.root)}${/^http:/i.test(s.root)?' · HTTP 明文':''}${s.localKey&&!t?.missing?' · 密钥已保存到本机':''}${t?.version?' · '+esc(t.version):''}${s.manage?' · 允许远程启停':''}${s.manageRoute?' · 允许调度管理':''}${s.allowCards?' · 手动用卡':''}${s.mirror?' · 镜像自 '+esc(config(s.mirror)?.name):''}</small>
            <div class="line"><small>${esc(info)}</small><div class="grow"></div>
            ${legacySite(s)?'<button data-action="importKey">从钥匙串导入</button>':s.disabled||t?.missing?'':'<button data-action="sync">刷新</button>'}
            <button class="danger" data-action="forget">${confirmForget===s.id?'确认移除':'移除'}</button></div>
        </div>`;
    }).join('');
}
function tab(name){
    if(name==='manager'&&!prefs.sites?.length)name='connect';
    for(const id of ['manager','connect','appearance','general','updatePage'])$(id).hidden=name!==id;
    $('siteTab').classList.toggle('on',['manager','connect'].includes(name));
    $('updateTab').classList.toggle('on',name==='updatePage');
    $('menuTab').classList.toggle('on',name==='appearance');
    $('generalTab').classList.toggle('on',name==='general');
    if(name==='manager'){confirmForget='';manager()}
    if(name!=='connect')$('key').value='';
    if(name==='appearance')menuOptions();
}
function platformFields(){
    const cpa=$('platform').value==='cpa';
    $('keyLabel').textContent=cpa?'CPA 管理密钥（Management Key）':'管理员访问密钥';
    $('keyHint').textContent=cpa?'自动识别 v8 / v0 管理接口。管理密钥权限较高，请使用受信任的 HTTPS 地址。':'请授予 accounts.read、accounts.identity.read 和 openai.quota.read 权限，并限定为 OpenAI OAuth 账号。';
    $('root').placeholder=cpa?'https://cpa.example.com:8317':'https://sub2api.example.com:8443';
    $('key').placeholder=editing&&!$('key').required?'地址未变时，留空沿用当前密钥':cpa?'请输入 CPA Management Key':'粘贴受限管理密钥';
    $('routeLabel').hidden=cpa;
    $('manageHint').textContent=cpa?'启停会影响本站的模型调用。每次操作都需要确认。':'需 accounts.status 权限。未勾选启停时，可在账号详情单次授权。调度开关单独授权。';
    $('allowCardsHint').textContent=cpa?'每次需单独确认。用卡后会尝试恢复该账号的调度。此权限与远程启停独立。':'密钥需额外授予 openai.quota.reset。请关闭站点自动用卡，避免重复消耗。';
    $('mirrorBox').hidden=cpa||$('mirror').options.length<=1;
}
$('platform').onchange=()=>{
    resetSiteHTTP();
    $('key').value='';$('manage').checked=false;$('manageRoute').checked=false;$('allowCards').checked=false;$('root').value='';$('formMsg').textContent='';
    platformFields();
};
function storageHint(){
    $('storageHint').textContent=$('remember').checked?
        '密钥在应用数据目录中加密保存，启动时无需解锁钥匙串。':
        '仅在本次运行中使用。保存后会移除此站点已存的本地密钥。';
}
$('remember').onchange=storageHint;
function editor(id=''){
    editing=id;
    const s=config(id);
    tab('connect');
    $('siteName').value=s?.name||'';
    $('platform').value=kindOf(s);$('platform').disabled=!!s;
    $('manage').checked=!!s?.manage;$('manageRoute').checked=!!s?.manageRoute;
    $('allowCards').checked=!!s?.allowCards;
    $('color').value=s?.color||Object.keys(colors)[(prefs.sites?.length||0)%6];
    $('root').value=s?.root||'';resetSiteHTTP();
    $('key').value='';
    $('key').required=!s||legacySite(s)||!!station(id)?.missing;
    $('remember').checked=!s||!!s.remember;
    storageHint();
    $('enabled').checked=!s?.disabled;
    const targets=(prefs.sites||[]).filter(t=>t.id!==id&&!t.mirror&&kindOf(t)==='sub');
    $('mirrorBox').hidden=!targets.length;
    $('mirror').innerHTML=option('','独立站点（默认）')+siteOptions(targets);
    $('mirror').value=s?.mirror||'';
    platformFields();
    $('formMsg').textContent='';
    $('back').hidden=!prefs.sites?.length;
    $('example').hidden=!!prefs.sites?.length||demo;
    $(s?'key':'siteName').focus();
}
function openSites(){
    $('manageMsg').textContent='';
    if(prefs.sites?.length)tab('manager');else editor();
}
function menuOptions(){
    $('menuScope').innerHTML=option('','全部站点 · 合计')+option('platforms','各平台分别显示')+option('split','各站点分别显示')+option('@sub','仅 Sub2API')+option('@cpa','仅 CPA')+siteOptions(sites);
    $('menuScope').value=['split','platforms','@sub','@cpa'].includes(menuScope)||station(menuScope)?menuScope:'';
}
$('siteTab').onclick=$('back').onclick=openSites;
$('generalTab').onclick=()=>{
    tab('general');$('minutes').value=prefs.minutes;$('dedup').checked=!prefs.noDedup;
    $('generalMsg').textContent='';
};
$('add').onclick=()=>editor();
$('siteList').onclick=e=>{
    const action=e.target.dataset.action;
    if(!action||busy)return;
    const site=e.target.closest('[data-for]').dataset.for,s=config(site);
    if(action==='edit'){editor(site);return}
    if(action==='forget'&&confirmForget!==site){confirmForget=site;manager();return}
    if(action==='sync'){refresh(site);return}
    if(action==='importKey'&&legacySite(s)){
        if(/^http:/i.test(s.root)&&!e.target.dataset.risk){
            e.target.dataset.risk='yes';e.target.textContent='明文可能泄露管理密钥与账号信息，确认导入并同步？';return;
        }
        $('manageMsg').className='';
        $('manageMsg').textContent='正在导入「'+s.name+'」的旧密钥…';
        setBusy(action);post({action,site,root:s.root,...(e.target.dataset.risk?{plainHTTP:true}:{})});return;
    }
    const req={action,site,disabled:!s.disabled};
    setBusy(action);post(req);
};
$('general').onsubmit=e=>{
    e.preventDefault();
    if(!window.webkit?.messageHandlers?.quota){$('generalMsg').textContent='请在 macOS 应用中保存设置';return}
    setBusy('general');
    post({action:'general',minutes:Number($('minutes').value),noDedup:!$('dedup').checked});
};
$('updateTab').onclick=()=>{
    tab('updatePage');
    if(window.webkit?.messageHandlers?.quota)post({action:'updatesRead'});
    else $('upStatus').textContent='请在 macOS 应用中检查更新';
};
function showUpdates(u){
    $('upVersion').textContent='QuotaPort '+u.current.version+'  ·  Apple Silicon';
    $('upTime').textContent=u.checked?'上次检查  '+new Date(u.checked*1000).toLocaleString('zh-CN',{hour12:false}):'尚未检查更新';
    $('upStatus').textContent=u.message;
    $('upOffer').hidden=!u.available;
    $('upTitle').textContent='QuotaPort '+u.available;
    $('upNotes').textContent=u.notes;
    $('upCheck').textContent=u.busy?'处理中…':'检查更新';
    for(const id of ['upPrefs','upCheck','upInstall','upSkip','upLater'])$(id).disabled=!u.supported||u.busy||!!u.armed;
    $('upInstall').textContent=u.ready?'安装并重启…':'安装更新…';
    const o=u.options;
    $('upStartup').checked=o.startup;
    $('upHours').value=String(o.hours);
    $('upDownload').checked=o.download;
    $('upQuit').checked=o.onQuit;
    $('upQuit').disabled=!o.download;
    $('upBeta').checked=o.beta;
}
$('upPrefs').onchange=()=>{
    if(!$('upDownload').checked)$('upQuit').checked=false;
    $('upQuit').disabled=!$('upDownload').checked;
    post({action:'updatesSave',updateOptions:{startup:$('upStartup').checked,hours:Number($('upHours').value),
        download:$('upDownload').checked,onQuit:$('upQuit').checked,beta:$('upBeta').checked}});
};
for(const k of ['Check','Install','Skip','Later'])$('up'+k).onclick=()=>post({action:'update'+k});
for(const b of document.querySelectorAll('#updatePage [data-link]'))b.onclick=()=>post({action:'updateLink',link:b.dataset.link});
$('menuTab').onclick=()=>{
    tab('appearance');
    if(window.webkit?.messageHandlers?.quota)post({action:'menuRead'});
};
function updateAlertFields(){
    $('weekRate').disabled=$('weekNotify').disabled=!$('weekly').checked;
}
$('weekly').onchange=updateAlertFields;
$('appearance').onsubmit=evt=>{
    evt.preventDefault();
    if(!window.webkit?.messageHandlers?.quota){
        $('menuMsg').textContent='请在 macOS 应用中保存设置。';return;
    }
    $('saveMenu').disabled=true;
    post({action:'menuSave',options:{
      ...(!$('weekly').checked?{noWeekly:true}:{}),
      ...($('weekRate').value?{weekRate:Number($('weekRate').value)}:{}),
      ...($('weekly').checked&&$('weekNotify').checked?{weekNotify:true}:{}),
      ...($('cardNotify').checked?{cardNotify:true}:{}),
      ...($('sessionNotify').checked?{sessionNotify:true}:{}),
      scope:$('menuScope').value,mode:$('menuMode').value,sort:$('menuSort').value,
      showDock:!$('hideDock').checked,showMain:$('showMain').checked},login:$('login').checked});
};
window.openPreferences=()=>{
    if(busy==='accountStatus'||busy==='card')return;
    if($('detail').open)$('detail').close();
    if(!$('setup').open)showSetup();
};
function showSetup(){
    clearTimeout(timer);
    openSites();
    $('closeSetup').hidden=false;
    if(!$('setup').open)$('setup').showModal();
    setBusy(busy);
}
function refresh(site=scope){
    if(busy){if(busy==='refresh')post({action:'cancel'});return}
    if(!hasKey||station(site)?.missing){showSetup();return}
    clearTimeout(timer);
    warning='';
    setBusy('refresh');
    post({action:'refresh',site});
}
function resetFilters(){
    mode='all';order='five';direction=1;
    $('searchBox').value='';
    $('filters').querySelectorAll('button').forEach(b=>b.classList.toggle('on',b.dataset.mode==='all'));
    headings();
}
window.receive = e => {
    if(e.cardHistory)cardUI.history(e.cardHistory);
    switch(e.event) {
        case 'ready':
            prefs=e.prefs;enabledOnly=!!prefs.enabledOnly;routingOnly=!!prefs.routingOnly;hasKey=e.hasKey;sites=e.sites||[];notes=e.notes||{};warning=e.warning||'';
            render();
            window.refreshProbeSites?.();
            nativeScheduler=!!e.native;
            if(!hasKey||sites.some(s=>s.missing))showSetup();
            if(hasKey&&!nativeScheduler)refresh('');
            break;
        case 'updates':showUpdates(e.updates);break;
        case 'outlook':
            weekOutlook=e.outlook||{};
            expiringCards=e.expiring||{};
            if(all.length) {renderOverview();renderRows();if($('detail').open)detail(rows.find(a=>uid(a)===activeID))}
            break;
        case 'foldSites':
            quotaList.restore(e.collapsed);
            foldSaveFailed=!!e.saveFailed;
            renderRows();
            break;
        case 'appearance':{
            const o=e.options;
            quotaList.restore(o.collapsed);
            $('weekly').checked=!o.noWeekly;
            $('weekRate').value=o.weekRate||'';
            $('weekNotify').checked=!!o.weekNotify;
            $('cardNotify').checked=!!o.cardNotify;
            $('sessionNotify').checked=!!o.sessionNotify;
            updateAlertFields();
            menuScope=o.scope||'';menuOptions();
            $('menuMode').value=o.mode;$('menuSort').value=o.sort;
            $('hideDock').checked=!o.showDock;$('showMain').checked=o.showMain;
            $('login').checked=e.loginState===1||e.loginState===2;
            $('login').disabled=e.loginState<0;
            $('saveMenu').disabled=false;
            $('menuMsg').className=e.problem?'bad':'';
            $('menuMsg').textContent=e.problem||(e.loginState===2?'请在系统设置的「通用 → 登录项」中允许 QuotaPort。':e.loginState<0?'此环境无法管理系统登录项。':e.saved?'设置已保存':'');
            if(e.saved&&!e.problem&&e.loginState!==2){
                if(hasKey||demo)$('setup').close();
                else openSites();
            }
            break;
        }
        case 'remoteBusy':clearTimeout(timer);setBusy('accountStatus');break;
        case 'cardBusy':setBusy('card');break;
        case 'refreshing':
            warning='';setBusy('refresh');break;
        case 'progress':{
            const status='正在同步 '+e.done+' / '+e.total;
            $(busy==='connect'?'formMsg':busy==='importKey'?'manageMsg':'updated').textContent=status;
            break;
        }
        case 'tested':
            $('formMsg').className='';$('formMsg').textContent=e.message;
            setBusy('');break;
        case 'failure':
            if(busy==='accountStatus'){
                remoteUI.finish();warning=e.message;setBusy('');schedule();
                if($('remoteMsg'))$('remoteMsg').textContent=e.message;
                break;
            }
            if($('setup').open){
                const id=!$('manager').hidden?'manageMsg':!$('general').hidden?'generalMsg':'formMsg';
                $(id).className='bad';$(id).textContent=e.message;
            }else if($('detail').open&&busy==='note'){
                $('noteTip').textContent=e.message;
            }else warning=e.message+(snapshot?' · 保留 '+short(snapshot)+' 的结果':'');
            setBusy('');schedule();break;
        case 'partial':
        case 'snapshot':{
            if(demo){scope='';resetFilters()}
            prefs=e.prefs;enabledOnly=!!prefs.enabledOnly;routingOnly=!!prefs.routingOnly;hasKey=!!e.hasKey;all=e.rows||[];snapshot=e.time;
            sites=e.sites||[];notes=e.notes||{};
            demo=false;warning=e.warning||'';window.refreshProbeSites?.();
            if(e.event==='partial'){
                if($('setup').open&&!$('manager').hidden)manager();
                setBusy(busy);break;
            }
            if(e.reason==='accountStatus')remoteUI.finish();
            if(e.reason==='note')$('detail').close();
            if($('setup').open){
                if(e.reason==='general'||e.reason==='connect'||busy==='connect'){$('setup').close();$('key').value=''}
                else if(!prefs.sites?.length||!$('manager').hidden){
                    $('closeSetup').hidden=false;
                    openSites();
                    if(busy==='importKey'){
                        $('manageMsg').className='';
                        $('manageMsg').textContent='密钥已保存在本机。后续启动无需访问钥匙串。';
                    }
                }
            }
            if(e.reason==='connect')scope='';
            setBusy('');schedule();break;
        }
    }
};
function publishDemo(){
    if(window.webkit?.messageHandlers?.quota)post({action:'demo',rows:all,sites,notes,enabledOnly,routingOnly});
}
function example(){
    const now=sec(),day=86400;
    const account=(id,name,plan,five,week,hours,days,end,renew,cards,status='active')=>({
        id,name,plan,status,sample:now,ends:now+end*day,renew:renew?now+end*day:0,
        five:{left:five,reset:now+Math.floor(hours*3600)},week:{left:week,reset:now+Math.floor(days*day)},
        cards:{count:cards.length,dates:cards.map(c=>now+day*c),cached:false}
    });
    all=[account(105,'Atlas 工作室','pro',86,72,3.22,4.1,23,true,[9,20]),
          account(106,'Bluebird','plus',64,48,1.6,2.27,11,false,[]),
          account(107,'Cedar 设计','plus',15,36,0.8,0.32,8,true,[6]),
          account(108,'Dune','team',98,91,4.6,6.2,27,false,[]),
          account(109,'Echo 开发','plus',52,12,2.84,1.42,4,true,[18]),
          account(110,'Forest','plus',79,65,3.6,5.3,16,false,[]),
          account(105,'Nova 研发','team',67,43,2.1,5.5,19,true,[12]),
          account(106,'Pixel Lab','plus',96,71,3.2,4,14,true,[]),
          account(107,'Maple','plus',36,24,1.2,3,24,true,[7,8]),
          account(108,'Orion','plus',75,59,4.7,6,30,true,[])].map((r,i)=>({...r,site:i<6?'hk':'us',platform:i<6?'sub':'cpa',schedulable:i<6?true:undefined,disabled:i===9,excluded:i===9,status:i===9?'disabled':r.status,group:i+1,local:i+1}));
    sites=[{id:'hk',platform:'sub',name:'香港',color:'blue',count:6,at:now,ms:217},{id:'us',platform:'cpa',version:'v8',name:'美国',color:'purple',count:4,at:now,ms:352}];
    demo=true;notes={};scope='';snapshot=now;warning='';
    $('key').value='';$('setup').close();resetFilters();render();publishDemo();
}
function connect(action){
    if(busy)return;
    if(!window.webkit?.messageHandlers?.quota){
        $('formMsg').textContent='请在 macOS 应用中连接。';return;
    }
    const cpa=$('platform').value==='cpa';
    const plainHTTP=/^http:/i.test($('root').value.trim());
    if(plainHTTP&&!$('siteHTTP').checked){$('formMsg').className='bad';$('formMsg').textContent='请先确认此站点的 HTTP 明文风险。';return}
    const request={action,plainHTTP,allowCards:$('allowCards').checked,platform:$('platform').value,manage:$('manage').checked,manageRoute:!cpa&&$('manageRoute').checked,site:editing,name:$('siteName').value.trim(),root:$('root').value.trim(),key:$('key').value,
       color:$('color').value,mirror:cpa?'':$('mirror').value,disabled:!$('enabled').checked,remember:$('remember').checked};
    clearTimeout(timer);
    $('formMsg').className='';
    $('formMsg').textContent='正在读取账号列表…';
    setBusy(action);post(request);
}
$('connect').onsubmit=e=>{e.preventDefault();connect('connect')};
$('test').onclick=()=>{if($('root').reportValidity())connect('test')};
function resetSiteHTTP(){
    $('siteHTTPRow').hidden=!/^http:/i.test($('root').value.trim());$('siteHTTP').checked=false;
}
$('root').oninput=()=>{
    resetSiteHTTP();$('key').value='';
    const changed=editing&&config(editing).root!==$('root').value.trim();
    if(changed){$('manage').checked=false;$('manageRoute').checked=false;$('allowCards').checked=false}
    $('formMsg').className=changed?'bad':'';
    $('formMsg').textContent=changed?'更换地址需要重新输入密钥，并会清除本站原有的续期备注与手动关联。':'';
};
$('note').onsubmit=evt=>{
    evt.preventDefault();
    if(busy){$('noteTip').textContent='正在同步，请在完成后保存。';return}
    const date=$('date').value?Math.floor(new Date($('date').value).getTime()/1000):0;
    if(demo){
        notes[activeID]=date;$('detail').close();renderRows();publishDemo();
    }else {
        clearTimeout(timer);setBusy('note');
        const r=rows.find(r=>uid(r)===activeID);
        post({action:'note',root:config(r.site).root,site:r.site,id:r.id,date,link:$('linkName').value.trim()});
    }
};
$('removeNote').onclick=()=>{$('date').value='';$('note').requestSubmit()};
$('closeDetail').onclick=()=>$('detail').close();
$('setup').oncancel=e=>{if(busy)e.preventDefault()};
$('setup').onclose=()=>{$('key').value='';schedule()};
$('closeSetup').onclick=()=>$('setup').close();
$('abortSync').onclick=$('cancel').onclick=()=>post({action:'cancel'});
$('example').onclick=example;
$('sync').onclick=()=>refresh();
$('settings').onclick=showSetup;
$('searchBox').oninput=renderRows;
$('overview').onclick=e=>{
    if(e.target.closest('#cardSummary'))$('filters').querySelector(mode==='expiring'?'[data-mode="all"]':'#cardFilter').click();
};
$('filters').onclick=e=>{
    if(!e.target.dataset.mode)return;
    mode=mode===e.target.dataset.mode?'all':e.target.dataset.mode;
    if(mode==='expiring'||mode==='weekly'||mode==='issues')$('searchBox').value='';
    $('filters').querySelectorAll('button').forEach(b=>b.classList.toggle('on',b.dataset.mode===mode));
    renderRows();
};
$('sorters').onclick=e=>{
    const k=e.target.closest('button')?.dataset.key;
    if(!k)return;
    if(order!==k){order=k;direction=1}
    else if(direction===1)direction=-1;
    else order='';
    headings();renderRows();
};
$('rows').onclick=e=>{
    const b=e.target.closest('[data-id]');
    if(b){
        showDetail(b.dataset.id);
        if(e.target.closest('[data-remote]')&&!busy){
            $('changeStatus').click();
            $('confirmRemote')?.scrollIntoView({block:'nearest'});
        }
    }
};
document.addEventListener('keydown',e=>{
    if(e.metaKey&&e.key==='q'&&nativeScheduler){e.preventDefault();post({action:'quit'});return}
    if(!$('usagePage').hidden||$('usageDialog').open)return;
    if(!e.metaKey||$('setup').open||$('detail').open||busy)return;
    if(e.key==='r'){e.preventDefault();refresh()}
    if(e.key===','){e.preventDefault();showSetup()}
    if(e.key==='f'){e.preventDefault();$('searchBox').focus()}
});
function tick(){
    if(!snapshot)return;
    renderOverview();renderRows();
    if($('detail').open)detail(rows.find(a=>uid(a)===activeID));
}
setInterval(tick,15000);
// A hidden WebKit view may pause its timers. Recheck once on restore.
window.quotaDidShow=()=>{
    tick();
    if(!nativeScheduler&&!busy&&!demo&&hasKey&&snapshot&&prefs.minutes&&!$('setup').open&&
       sec()-snapshot>=prefs.minutes*60)refresh();
};
document.addEventListener('visibilitychange',()=>{if(!document.hidden)window.quotaDidShow()});
headings();
if(window.webkit?.messageHandlers?.quota)post({action:'boot'});
else {render();showSetup()}
