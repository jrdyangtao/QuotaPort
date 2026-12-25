const cardUI=createCardUI(true);
const remoteUI=remoteControls(render,request=>{
    render();
    window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify(request));
});
let scope="",quotaFilter='';
const quotaList=createQuotaList({host:$('groups'),viewport:$('list'),toggle:$('foldAll'),compact:true,redraw:render,
    send:message=>{if(!state.demo)window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify(message))}});
const station=id=>state.sites?.find(s=>s.id===id);
const ask=action=>window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify(action==='usageMain'?{action,period:usageRange}:action==='refresh'?{action,site:scope}:{action}));
const bar=p=>`<div class="bar"><div style="width:${Math.max(0,Math.min(100,p))}%"></div></div>`;
let state={options:{sort:'five'}}, expanded=null, sort='five', direction=1;
function summary(rows,k) {
    const good=rows.filter(r=>live(r,k)), sum=good.reduce((s,r)=>s+r[k].left,0);
    const average=good.length?sum/good.length:0;
    const amount=good.length?fmt(sum):'—';
    return `<div class="summary" title="${good.length} / ${rows.length} 个账号计入">
        <div class="line">${icon(k==='five'?'clock':'cal')}${k==='five'?'5h':'7D'} 剩余合计</div>
        <div class="amount"><strong class="${amount.length>7?'wide':amount.length>5?'medium':''}">${amount}${good.length?'<small>%</small>':''}</strong>
        <span>平均 ${good.length?Math.round(average)+'%':'—'}</span></div>${bar(average)}</div>`;
}
function ordered(rows) {
    if(sort==='server')return rows;
    return [...rows].sort((a,b)=>{
        if(sort==='name')return direction*a.name.localeCompare(b.name,'zh-Hans-CN',{numeric:true});
        const hasA=live(a,sort),hasB=live(b,sort);
        if(!hasA||!hasB)return Number(hasB)-Number(hasA);
        return direction*(a[sort].left-b[sort].left);
    });
}
function expandedView(r) {
    const line=(name,value)=>`<div class="line"><span>${name}</span><b>${esc(value)}</b></div>`;
    const meter=k=>{
        const w=r[k],good=r.included[k];
        const date=w?.reset?full(w.reset)+' 重置':'重置时间未知';
        return `<div class="meter ${quotaColor(r,k)}"><span>${k==='five'?'5h':'7d'}</span>
            ${bar(w?.left||0)}${w?fmt(w.left)+'%':'—'}</div>
            <small>${w?date+(good?'':' · 未计入'):'无可用读数'}</small>`;
    };
    const cards=cardCount(r),note=state.notes?.[uid(r)];
    const due=new Set(cardDue(r));
    const dates=(r.cards?.dates||[]).map(t=>due.has(t)?
        `<div class="line dueDate"><span>还剩 ${dueText(t)}</span><b>${full(t)} 到期</b></div>`:
        line(t>sec()?'卡片到期':'已过期',full(t))).join('');
    return `<section class="detail">
        ${line('账号',r.name)}
        ${attentionDetail(r,state.notes)}
        ${r.site?line('站点',kindTitle(r)+' · '+(station(r.site)?.name||'')):''}
        ${line('套餐 / 状态',(r.plan||'OAuth')+' · '+rowStatus(r)[1])}
        ${kindOf(r)==='sub'?line('账号状态',accountText(r))+line('调度开关',routeText(r)):''}
        ${r.reason?line('状态说明',r.reason):''}
        ${r.retry>sec()?line(kindOf(r)==='cpa'?'CPA 下次重试':'临时限制至',full(r.retry)):''}
        ${remoteUI.view(r,station(r.site),state.busy,state.demo)}
        ${meter('five')}${meter('week')}${weeklyDetail(r)}<hr>
        ${line('订阅到期',full(r.ends))}
        ${line('下次续期',full(r.renew))}
        ${note?line('续期备注',full(note)):''}
        ${line('重置卡',cards===null?'未提供':cards+' 张'+(r.cards.cached?' · 缓存':''))}
        ${dates}${cardUI.controls(r,station(r.site),state.busy,state.demo)}</section>`;
}
function resetTime(w,label,format){
    const t=w?.reset,stale=t&&t<=sec();
    const text=!t?'—':stale?'待刷新':format(t);
    const detail=!w?'无可用读数':!t?'重置时间未知':full(t)+(stale?' · 已到重置时间':'');
    return `<span class="resetTime" title="${label} 重置 · ${detail}" aria-label="${label} 重置 ${text}">${text}</span>`;
}
function row(r) {
    const active=uid(r)===expanded,n=cardCount(r),due=cardDue(r);
    const [indicator,description]=rowStatus(r);
    const pct=k=>`<span class="pct ${quotaColor(r,k)}">${live(r,k)?fmt(r[k].left)+'%':'—'}</span>`;
    const alert=attentionTag(r,state.notes);
    const ticket=n?`<span class="ticket" title="${r.cards.cached?'缓存 · ':''}重置卡 ${n} 张">${icon('ticket')}${r.cards.cached?'缓存 ':''}${alert?n:'重置卡 '+n+' 张'}</span>`:'';
    const label=[r.plan?r.plan[0].toUpperCase()+r.plan.slice(1):'',indicator==='normal'?'已启用':description].filter(Boolean).join(' · ');
    return `<article>
        <button class="grid row" aria-expanded="${active}" data-id="${esc(uid(r))}">
          <span class="name">
           <span class="dot" data-state="${indicator}" title="${description}"></span><b title="${esc(r.name)}">${esc(r.name)}</b>
          </span>
          ${pct('five')}${pct('week')}
          <span class="caption">
            <span class="infoLine">${alert}${ticket}${alert||ticket?'':esc(label)}</span>
            ${resetTime(r.five,'5h',clock)}
            ${resetTime(r.week,'7D',short)}
          </span>
          ${weekRisk(r)?`<span class="riskLine ${forecastFor(r).Level}">${weekSummary(forecastFor(r))}</span>`:''}
          ${due.length?`<span class="expiryLine" title="最早到期 ${full(due[0])} · 还剩 ${dueText(due[0])}">${due.length} 张重置卡临期 · ${due.length>1?'最早 ':''}${short(due[0])} 到期</span>`:''}
          <svg class="arrow"><use href="#chev"/></svg>
        </button>${active?expandedView(r):''}
    </article>`;
}
let tokenTab=false,usageRange='today',showAllActive=false,showRecent=false,previousHeight=0;
$('panelUpdate').onclick=()=>ask('updateInstall');
function render(){
    $('panelUpdate').hidden=!state.update;
    $('panelUpdate').title='查看并安装 QuotaPort '+(state.update||'');
    const badge=$('panelLiveBadge'),count=state.usage?.Paused||state.usage?.Error?0:state.sessions?.Active?.length||0;
    badge.textContent=count;badge.title=sessionCounts(state.sessions);badge.hidden=!count;
    badge.classList.toggle('awaiting',!!state.sessions?.Waiting);
    const entering=$('tokenPanel').hidden;
    if(!tokenTab){previousHeight=0;showAllActive=false;showRecent=false}
    if(tokenTab)previousQuotaHeight=0;
    $('quotaPanel').hidden=tokenTab;
    document.body.classList.toggle('showTokens',tokenTab);
    for(const b of $('modeTabs').children)b.classList.toggle('on',tokenTab===(b.dataset.tab==='tokens'));
    $('tokenPanel').hidden=!tokenTab;
    $('dashboard').innerHTML=icon('window')+(tokenTab?'查看详细统计':'打开主界面');
    if(tokenTab){renderTokens(!entering);return}
    const s=state,sites=s.sites||[];
    enabledOnly=!!s.enabledOnly;routingOnly=!!s.routingOnly;
    if(!sites.some(t=>matchesScope(t,scope)))scope='';
    const selected=sites.filter(t=>matchesScope(t,scope));
    const rows=scopedRows(s.rows||[],scope),unique=aggregate(rows);
    const here=station(scope);
    const failed=selected.filter(t=>t.error);
    const visible=selected.filter(online).length;
    const choices=[{id:'',name:'全部站点'},...platforms(sites),...sites];
    const picker=choices.map(t=>`<option value="${esc(t.id)}">${esc(t.name)}${t.id&&!platformScope(t.id)?' · '+kindName(t):''}</option>`).join('');
    if(picker!==$('siteScope')._picker){
        $('siteScope').innerHTML=picker;
        $('siteScope')._picker=picker;
    }
    $('siteScope').disabled=sites.length<2&&!scope;
    $('siteScope').value=scope;
    $('siteLabel').textContent=choices.find(t=>t.id===scope).name;
    $('sites').title=$('siteLabel').textContent;
    const known=unique.filter(r=>r.cards&&!r.cards.cached);
    const n=known.reduce((a,r)=>a+cardCount(r),0);
    const status=s.busy?'正在同步 '+s.progress:s.demo?'演示数据':failed.length?visible+'/'+selected.length+' 站点在线':
        here?timeLabel(here):s.at?clock(s.at)+' 更新':s.connected?'已连接':'未连接';
    $('status').title=(s.demo?'演示数据 · ':'')+visible+'/'+selected.length+' 站点在线'+(s.at?' · '+clock(s.at)+' 更新':'');
    $('status').innerHTML=`<span class="dot ${s.message||failed.length?'low':s.connected?'good':s.demo?'low':'unknown'}"></span>${esc(status)}`;
    $('refreshBtn').disabled=!!s.busy;
    $('refreshBtn').classList.toggle('busy',!!s.busy);
    $('refreshBtn').title=s.connected?(here?'刷新本站':scope?'刷新平台':'刷新所有账号'):'连接站点';
    $('totals').innerHTML=summary(unique,'five')+summary(unique,'week');
    const selection=statisticsMode();
    const qualifier=selection==='enabled'?'仅启用':selection==='routing'?'调度中':'个账号';
    $('statLabel').innerHTML=`<b>${unique.length}</b> ${qualifier}`;
    $('statistics').disabled=!!s.busy||!s.connected;
    $('statistics').value=selection;
    $('tickets').textContent=known.length?n:'—';
    const missing=unique.filter(r=>!live(r,'five')||!live(r,'week')).length;
    const parts=[];
    if(s.foldSaveFailed)parts.push('站点折叠状态未能保存，当前会话仍然生效');
    if(s.message)parts.push(s.message);
    for(const t of selected)if(cooldown(t))parts.push(t.name+' · '+cooldown(t));
    if(missing)parts.push(missing+' 个账号部分读数未计入');
    if(known.length<unique.length)parts.push('重置卡数据不完整');
    if(rows.some(r=>r.shared||r.duplicate))parts.push('已去重');
    if(rows.some(r=>r.unknown))parts.push('有账号身份待确认');
    if(failed.length)parts.unshift(failed.map(t=>t.name+' · '+(t.missing?'缺少密钥':t.at?timeLabel(t):'离线')).join('、')+'，未计入');
    $('notice').textContent=parts.join(' · ');
    $('notice').hidden=!parts.length;
    document.querySelectorAll('[data-sort]').forEach(b=>{
        b.classList.toggle('sorted',sort===b.dataset.sort);
        b.textContent=(b.dataset.sort==='five'?'5h 剩余':'7D 剩余')+(sort===b.dataset.sort?(direction===1?' ↑':' ↓'):'');
    });
    const risks=riskCount(rows),due=dueCount(rows);
    const issues=rows.filter(r=>needsAttention(r,s.notes));
    if((!due&&quotaFilter==='cards')||(!risks&&quotaFilter==='week')||(!issues.length&&quotaFilter==='issues')){
        if(!s.busy)quotaFilter='';
    }
    const onlyCards=quotaFilter==='cards',onlyRisk=quotaFilter==='week',onlyIssues=quotaFilter==='issues';
    $('cardStrip').hidden=!due&&!onlyCards;
    $('cardStrip').setAttribute('aria-pressed',String(onlyCards));
    $('cardStrip').innerHTML=`<b>${due} 张重置卡有效期不足 7 天</b><span>${onlyCards?'显示全部':'只看临期'} ›</span>`;
    $('weekStrip').hidden=!risks&&!onlyRisk;
    $('weekStrip').setAttribute('aria-pressed',String(onlyRisk));
    $('weekStrip').innerHTML=`<b>周额度提醒 · ${risks} 个账号</b><span>${onlyRisk?'显示全部':'只看提醒'} ›</span>`;
    $('issues').hidden=!issues.length&&!onlyIssues;
    $('issues').setAttribute('aria-pressed',String(onlyIssues));
    $('issues').innerHTML=warningIcon+(onlyIssues?'显示全部':'需关注 '+issues.length);
    const list=onlyIssues?issues:onlyCards?rows.filter(cardRisk):onlyRisk?rows.filter(weekRisk):rows;
    quotaList.render({sites,scope,rows,list:ordered(list),key:quotaFilter,notes:s.notes,row,
        showSites:!!(s.connected||s.busy||s.demo||rows.length),
        empty:`<div id="empty">${s.busy?'正在读取账号…':s.connected?'暂无额度数据':'尚未连接站点'}${s.connected||s.busy?'':'<button id="link">连接站点</button>'}</div>`});
    reportQuotaHeight();
}
window.receive=s=>{
    if(!s.busy)remoteUI.finish();
    if(!state.options||state.options.sort!==s.options.sort||state.at&&!s.at){sort=s.options.sort;direction=1}
    if(!s.busy&&!s.rows?.some(r=>uid(r)===expanded))expanded=null;
    if(!s.demo)quotaList.restore(s.options.collapsed);
    weekOutlook=s.outlook||{};
    expiringCards=s.expiring||{};
    const issues=(s.usage?.ModelIssues||0)+(s.probeIssues||0);
    $('panelModels').textContent=issues?'模型异常 '+issues:'模型检测';
    $('panelModels').classList.toggle('attention',!!issues);
    tokenTab=!!s.options.tokenTab;state=s;render();
};
for(const [id,key] of [['cardStrip','cards'],['weekStrip','week'],['issues','issues']]){
    $(id).onclick=()=>{quotaFilter=quotaFilter===key?'':key;expanded=null;render()};
}
function setSiteScope(id){
    scope=id;quotaFilter='';expanded=null;$('list').scrollTop=0;render();
}
$('sites').onchange=e=>{if(e.target.id==='siteScope')setSiteScope(e.target.value)};
$('stats').onchange=e=>{
    if(e.target.id==='statistics'&&state.connected&&!state.busy&&!state.demo)
        window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify(statsPayload(e.target.value)));
};
$('columns').onclick=e=>{
    const key=e.target.dataset.sort;
    if(!key)return;
    direction=sort===key?-direction:1;sort=key;
    $('list').scrollTop=0;render();
};
$('list').onclick=e=>{
    if(e.target.id==='link'){ask('settings');return}
    const target=e.target.closest('[data-id]');
    if(!target)return;
    const id=target.dataset.id;
    remoteUI.reset();
    expanded=expanded===id?null:id;
    render();
    const item=document.querySelector('[data-id="'+id+'"]').parentElement;
    if(expanded) item.scrollIntoView({block:item.offsetHeight>$('list').clientHeight?'start':'nearest'});
};
$('panelModels').onclick=()=>ask('modelMain');
$('dashboard').onclick=()=>ask(tokenTab?'usageMain':'main');
$('refreshBtn').onclick=()=>ask(tokenTab?'usageRefresh':state.connected&&!station(scope)?.missing?'refresh':'settings');
$('settings').onclick=()=>ask('settings');
$('quit').onclick=()=>ask('quit');
document.addEventListener('keydown',e=>{
    if($('cardDialog').open)return;
    if(e.key==='Escape')ask('close');
    if(e.metaKey&&e.key==='o'){e.preventDefault();$('dashboard').click();return}
    if(e.metaKey&&e.key==='q')ask('quit');
    if(e.metaKey&&e.key==='r'&&tokenTab){e.preventDefault();ask('usageRefresh');return}
    if(e.metaKey&&e.key==='r'&&!state.busy&&state.connected){e.preventDefault();ask('refresh')}
});


$('modeTabs').onclick=e=>{
    const tab=e.target.closest('[data-tab]');if(!tab)return;
    tokenTab=tab.dataset.tab==='tokens';
    state.options.tokenTab=tokenTab;
    ask(tokenTab?'tabTokens':'tabQuota');render();
};
$('tokenPanel').onclick=e=>{
    const b=e.target.closest('button');if(!b)return;
    if(b.dataset.range){usageRange=b.dataset.range;renderTokens(false)}
    if(b.id==='activeToggle'){showAllActive=!showAllActive;renderTokens(true)}
    if(b.id==='recentToggle'){showRecent=!showRecent;renderTokens(true)}
    if(b.dataset.openSession)window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify({action:'usageMain',period:'all',session:b.dataset.openSession}));
};
window.resetTokenPanel=()=>{
    showRecent=false;showAllActive=false;
    $('tokenPanel').scrollTop=0;
    if(tokenTab)renderTokens(false);
};

// The body has natural height even when the parent scrolls. Never use the
// viewport's height as the requested height, or a tall panel cannot shrink.
function reportHeight(){
    if(!tokenTab||$('tokenPanel').hidden)return;
    const h=Math.ceil($('tokenBody').getBoundingClientRect().height+
        $('tokenPanel').getBoundingClientRect().top+document.querySelector('footer').getBoundingClientRect().height);
    if(h===previousHeight||h<200)return;
    previousHeight=h;
    window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify({action:'panelHeight',height:h}));
}
// Measure content, never the constrained scroll viewport. A separate
// action prevents late callbacks from resizing the other tab.
let previousQuotaHeight=0;
function reportQuotaHeight(){
    if(tokenTab||$('quotaPanel').hidden||!$('groups').childElementCount)return;
    const h=Math.ceil($('quotaPanel').getBoundingClientRect().top+
        $('quotaHeader').getBoundingClientRect().height+$('groups').getBoundingClientRect().height+
        document.querySelector('footer').getBoundingClientRect().height);
    if(h===previousQuotaHeight||h<200)return;
    previousQuotaHeight=h;
    window.webkit?.messageHandlers?.panel?.postMessage(JSON.stringify({action:'quotaHeight',height:h}));
}
const quotaObserver=new ResizeObserver(reportQuotaHeight);
quotaObserver.observe($('groups'));
quotaObserver.observe($('quotaHeader'));
const panelObserver=new ResizeObserver(reportHeight);
panelObserver.observe($('tokenBody'));

// Live snapshots can arrive mid-transition. Retarget from the current
// presentation height, and leave identical sections and focus untouched.
const rendered=new Map();
function updateSection(id,html,animate=false){
    const el=$(id);
    if(rendered.get(id)===html)return;
    rendered.set(id,html);
    const oldHeight=el.getBoundingClientRect().height;
    const focused=el.contains(document.activeElement)?document.activeElement:null;
    for(const a of el.getAnimations())a.cancel();
    const motion=animate&&!matchMedia('(prefers-reduced-motion: reduce)').matches;
    const removing=!html&&oldHeight&&motion;
    el.inert=!!removing;
    if(!removing)el.innerHTML=html;
    if(focused?.classList.contains('sparkCell')&&focused.dataset.rangeKey===usageRange){
        const next=el.querySelectorAll('.sparkCell')[focused.dataset.index];
        if(next)focusColumn(next);
    }else if(focused){
        const replacement=focused.id?$(focused.id):[...el.querySelectorAll('[data-open-session]')].find(b=>b.dataset.openSession===focused.dataset.openSession);
        replacement?.focus({preventScroll:true});
    }
    const h=removing?0:el.getBoundingClientRect().height;
    if(motion&&Math.abs(h-oldHeight)>0.5){
        const a=el.animate([{height:oldHeight+'px',opacity:oldHeight?1:0},{height:h+'px',opacity:h?1:0}],
            {duration:185,easing:'cubic-bezier(.25,.75,.35,1)',fill:removing?'both':'none'});
        if(removing)a.onfinish=()=>{
            if(rendered.get(id)===''){el.replaceChildren();el.inert=false}
            a.cancel();
        };
    }
}
function sessionEntry(v){
    const running=v.State!=='recent',wait=v.State==='waiting';
    const age=running?(wait?'等待输入':v.Started?'本轮 '+sessionAge(v.Started,true):'运行中'):sessionAge(v.Last);
    const context=sessionContext(v)||'<span class="contextUnknown" title="日志未提供上下文容量">—</span>';
    const name=esc(sessionName(v)),branch=v.ChatTitle?`<span class="sChat">${esc(v.ChatTitle)}</span>`:'';
    const hasActivity=wait||v.Quiet||v.Activity||v.File||v.Calls||v.Agents||v.TurnTokens;
    const glyph=running?(v.Tool?.toLowerCase().includes('claude')?'code':'terminal'):'chat';
    return `<button class="panelSession ${v.State}" title="${sessionHint(v)}" data-open-session="${esc(v.ID)}">
      <i class="${glyph}">${icon(glyph)}</i>
      <span class="sTitle"><span>${name}</span>${branch}</span>
      <span class="sAge" data-started="${v.Started||0}" data-last="${v.Last}">${age}</span>
      <b title="会话累计 Token">${v.Tokens?compactTokens(v.Tokens):'待计数'}</b>
      ${running?`<span class="sDetail"><span class="sModel">${esc(sessionModel(v)||v.Tool)}</span>${context}</span>`:''}${hasActivity?turnProgress(v):''}</button>`;
}
// Match the chart to the snapshot's local calendar, including weeks that
// straddle a month or year. The entire column is a target, even at zero.
function sparkChart(x){
    const n=x.Chart.length,peak=Math.max(1,...x.Chart);
    const start=new Date(x.Start+'T12:00:00'),now=localDate(sec());
    const columns=x.Chart.map((v,i)=>{
        let tick='',label,future=false;
        if(usageRange==='today'){
            if(i%4===0)tick=pad(i);
            label=hourRange(i);
            future=x.Start+'T'+pad(i)+':00'>now;
        }else if(usageRange==='all'){
            // Invert the integer grouping used for histories over 60 months.
            const monthAt=j=>new Date(start.getFullYear(),start.getMonth()+j,1,12);
            const a=monthAt(Math.ceil(i*x.Months/n)),b=monthAt(Math.ceil((i+1)*x.Months/n)-1);
            const ym=d=>d.getFullYear()+'.'+pad(d.getMonth()+1);
            if(i%Math.ceil(n/6)===0)tick=n<=12?(a.getMonth()+1)+'月':ym(a).slice(2);
            label=ym(a)===ym(b)?ym(a):ym(a)+'–'+ym(b);
        }else{
            const d=new Date(start);
            d.setDate(d.getDate()+i);
            const weekly=usageRange==='week';
            if(weekly)tick=weekLabels[i];
            else if(i%Math.ceil(n/8)===0)tick=d.getDate()+'日';
            label=(d.getMonth()+1)+'月'+d.getDate()+'日 '+weekLabels[(d.getDay()+6)%7];
            future=localDate(d.getTime()/1000).slice(0,10)>now.slice(0,10);
        }
        const value=future&&!v?'尚未开始':fmt(v)+' Token';
        return `<span class="sparkCell" role="img" tabindex="${i===0?0:-1}" data-index="${i}" data-range-key="${usageRange}" aria-label="${label} · ${value}">
            <span class="sparkBar"><i ${v?`style="height:${Math.max(5,v/peak*100)}%"`:'class="zero"'}></i></span>
            <span class="sparkTick">${tick}</span>
            <span class="sparkTip" aria-hidden="true">${label}<b>${value}</b></span></span>`;
    }).join('');
    return `<div class="spark" data-period="${usageRange}" role="group" aria-label="Token 用量趋势">${columns}</div>`;
}
function focusColumn(cell){
    cell.parentElement.querySelector('[tabindex="0"]').tabIndex=-1;
    cell.tabIndex=0;
    cell.focus({preventScroll:true});
}
$('tokenPanel').addEventListener('keydown',e=>{
    const cell=e.target.closest('.sparkCell');
    if(!cell)return;
    const dest={ArrowLeft:cell.previousElementSibling,ArrowRight:cell.nextElementSibling,
        Home:cell.parentElement.firstElementChild,End:cell.parentElement.lastElementChild}[e.key];
    if(dest){e.preventDefault();focusColumn(dest)}
});
function renderTokens(animate=true){
    const p=state.usage,x=p?.Windows?.[usageRange];
    const localStatus=p?.Error?'读取失败':!p?'正在建立索引…':p.Paused?'本机监测已暂停':clock(p.At)+' 更新';
    $('status').title='本机日志 · '+localStatus;
    $('status').innerHTML=`<span class="dot ${p?.Error||p?.Paused?'low':p?'good':'unknown'}"></span>${localStatus}`;
    $('refreshBtn').disabled=!!p?.Paused;
    $('refreshBtn').classList.remove('busy');
    $('refreshBtn').title='刷新本机用量';
    const periods={today:'今日',week:'本周',month:'本月',all:'全部'};
    const prev={today:'较昨日',week:'较上周',month:'较上月',all:''};
    const f=p?.Paused||p?.Error?{}:state.sessions||{};
    const active=[...(f.Active||[])].sort((a,b)=>Number(b.State==='waiting')-Number(a.State==='waiting')||b.Last-a.Last);
    const recent=(f.Recent||[]).slice(0,5);
    if(active.length<=3)showAllActive=false;
    const preview=active.length?2:0;
    const canExpand=recent.length>preview;
    if(!canExpand)showRecent=false;

    if(x){
        const percent=x.In?fmt(x.Cached/x.In*100)+'%':'—',total=fmt(x.Total);
        // Reserve room for details without shifting the total on hover.
        const totalSize=Math.min(32,Math.floor(350/total.length));
        updateSection('tokenSummary',`<div class="line tPicker">Token 用量<nav aria-label="用量时间范围">${Object.entries(periods).map(([k,v])=>`<button data-range="${k}" class="${k===usageRange?'on':''}" aria-pressed="${k===usageRange}">${v}</button>`).join('')}</nav></div>
        <div class="tHero"><div class="line"><strong style="font-size:${totalSize}px">${total}</strong><small>${usageRange==='all'?fmt(x.Requests)+' 次请求':prev[usageRange]+' <b>'+tokenChange(x.Total,x.Previous)+'</b>'}</small></div>
        ${sparkChart(x)}</div>
        <div class="tMeta" ${active.length?'hidden':''}>
          <span>输入<b>${compactTokens(x.In)}</b></span><span>输出<b>${compactTokens(x.Out)}</b></span>
          <span title="读取 ${fmt(x.Cached)} Token">缓存命中<b>${percent}</b></span><span title="${x.Missing?fmt(x.Missing)+' Token 未计价':'API 等值估算'}">等值费用<b>${esc(tokenPrice(x,p))}</b></span></div>`);
    }else updateSection('tokenSummary',`<div class="tBlank">${esc(p?.Error||'正在读取本机会话…')}</div>`);

    const counts=[f.Running?`<span class="good">${f.Running} 运行中</span>`:'',f.Waiting?`<span class="low">${f.Waiting} 等待输入</span>`:''].filter(Boolean).join(' · ');
    const more=active.length>3?`<button id="activeToggle" aria-expanded="${showAllActive}" aria-controls="activeList">${showAllActive?'收起':'展开其余 '+(active.length-3)+' 个'}${icon('chev')}</button>`:'';
    updateSection('activeGroup',active.length?`<div class="tTitle"><span class="activeTitle">当前会话 <b>${active.length}</b></span><small>${f.Waiting?counts:'用量 / 上下文'}</small></div>
       <div class="panelSessions" id="activeList">${(showAllActive?active:active.slice(0,3)).map(sessionEntry).join('')}</div>${more}`:'',animate);

    const projects=(x?.Top||[]).slice(0,5).map((r,i)=>`<div class="tRank"><i style="background:${r.Color||usageColors[i]}"></i><span title="${esc(r.Name)}">${esc(r.Name)}</span><b>${compactTokens(r.Tokens)}</b><small>${x.Total?(r.Tokens/x.Total*100).toFixed(1):'0.0'}%</small></div>`).join('');
    updateSection('projectRank',x&&!active.length?`<div class="tTitle">${p?.ByBot?'Bot 用量排行':'项目排行'}<small>占总用量</small></div>${projects||'<div class="tBlank">当前范围暂无项目记录</div>'}`:'');

    $('recentGroup').hidden=!recent.length;
    $('recentToggle').setAttribute('aria-expanded',String(showRecent));
    $('recentToggle').disabled=!canExpand;
    updateSection('recentToggle',`<span>最近会话 <small>${recent.length}</small></span>${canExpand?`<span>${showRecent?'收起':'查看全部'}${icon('chev')}</span>`:''}`);
    updateSection('recentList',(showRecent?recent:recent.slice(0,preview)).map(sessionEntry).join(''),animate);
    reportHeight();
}
setInterval(()=>{
    if(!tokenTab||document.hidden)return;
    updateWaitTimes($('tokenPanel'));
    for(const age of $('tokenPanel').querySelectorAll('.running .sAge,.recent .sAge')){
        if(age.closest('.recent'))age.textContent=sessionAge(+age.dataset.last);
        else if(+age.dataset.started)age.textContent='本轮 '+sessionAge(+age.dataset.started,true);
    }
},1000);
ask('panelReady');

