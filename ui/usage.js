
;(()=>{
'use strict';
let liveFeed={},liveMap=new Map(),showRecent=false;
let data=null,page='quota',notice='',pending='',period='today',historyPeriod='30',year=null;
let project='',model='',tool='',session='',start='',end='',selectedDay='',sortKey='Total',descending=true,hidden=false;
let chat='',expandedBots=new Set();
let breakdown='Project',limit=12,reportLimit=31,draft;
const today=()=>localDate(sec()).slice(0,10);
const asDate=s=>new Date(s+'T12:00:00');
const iso=d=>localDate(d.getTime()/1000).slice(0,10);
function step(s,n){const d=asDate(s);d.setDate(d.getDate()+n);return iso(d)}
const spanning=(a,b)=>Math.round((asDate(b)-asDate(a))/86400000)+1;
const monthStart=(s,n=0)=>{let d=asDate(s);d.setDate(1);d.setMonth(d.getMonth()+n);return iso(d)};
const ranges={today:'今日',yesterday:'昨日',week:'本周',lastWeek:'上周','7':'近 7 天','30':'近 30 天','90':'近 90 天',month:'本月',lastMonth:'上月',year:'今年',all:'全部时间',custom:'自定义'};
const order=['today','yesterday','week','lastWeek','7','30','90','month','lastMonth','year','all','custom'];
const current=()=>page==='history'?historyPeriod:period;
const isCalendarWeek=()=>['week','lastWeek'].includes(current());
const first=()=>data.Rows.at(-1)?.Day||today();
function span(k=current()){
    const d=today(),m=monthStart(d),w=step(d,-((asDate(d).getDay()+6)%7));
    let a=d,b=d;
    switch(k){
        case 'yesterday':a=b=step(d,-1);break;
        case 'week':a=w;break;
        case 'lastWeek':a=step(w,-7);b=step(w,-1);break;
        case 'month':a=m;break;
        case 'lastMonth':a=monthStart(d,-1);b=step(m,-1);break;
        case 'year':a=d.slice(0,4)+'-01-01';break;
        case 'all':a=first();break;
        case 'custom':a=start||d;b=end||d;break;
        default:if(+k)a=step(d,1-Number(k));
    }
    let prev=step(a,-spanning(a,b));
    if(k==='week')prev=step(a,-7);
    if(k==='month'||k==='lastMonth')prev=monthStart(a,-1);
    if(k==='year')prev=(+d.slice(0,4)-1)+'-01-01';
    return {a,b,prev};
}
const stats=()=>({Total:0,In:0,Out:0,Cached:0,Write:0,Reason:0,Other:0,Missing:0,Requests:0,USD:0,Last:0});
const measures=['Total','In','Out','Cached','Write','Reason','Other','Missing','Requests','USD'];
function add(t,r){for(const k of measures)t[k]+=r[k]||0;t.Last=Math.max(t.Last,r.Last||0);return t}
const sum=rows=>rows.reduce(add,stats());
function groups(rows,key){
    const map=new Map();
    for(const row of rows){
        const k=typeof key==='function'?key(row):row[key];
        if(!map.has(k))map.set(k,{...stats(),key:k});
        add(map.get(k),row);
    }
    return [...map.values()].sort((a,b)=>b.Total-a.Total);
}
const botKey=p=>p?.startsWith('@bot/')?p.slice(5):'';
const hasBots=()=>Object.keys(data?.Orca?.Bots||{}).length>0;
const byBot=()=>hasBots()&&!data.Config.Orca?.DirectoryMode;
const orcaChat=id=>data?.Orca?.Chats?.[id];
const sessionChat=id=>orcaChat(data?.Orca?.Links?.[id]);
const chatLabel=c=>c?data.Orca.Bots[c.Bot]+' · '+c.Title:'';
const name=p=>botKey(p)?data.Orca?.Bots[botKey(p)]||'Orca Bot':p?(data.Config.Projects[p]?.Alias||p.split('/').at(-1)):'未分类';
const color=(p,i=0)=>botKey(p)?usageColors[parseInt(botKey(p).slice(0,6),16)%usageColors.length]:data.Config.Projects[p]?.Color||usageColors[(data.Projects.indexOf(p)>=0?data.Projects.indexOf(p):i)%usageColors.length];
const dot=c=>`<i class="uDot" style="background:${c}"></i>`;
const label=(key,v)=>key==='Project'?name(v):key==='Session'?(chatLabel(sessionChat(v))||liveMap.get(v)?.Title||'会话 '+v.slice(0,8)):v;
const money=r=>esc(tokenPrice(r,data.Config));
const projectValue=v=>v||'@none';
const pathValue=v=>v==='@none'?'':v;
const filtered=()=>data.Rows.filter(r=>(!project||r.Project===pathValue(project))&&(!tool||r.Tool===tool)&&(!model||r.Model===model)&&(!chat||r.Chat===chat)&&(!session||r.Session===session));
const visible=(rows,{a,b}=span())=>rows.filter(r=>r.Day>=a&&r.Day<=b);
const unique=(rows,k)=>[...new Set(rows.map(x=>x[k]))].sort();
const select=(id,values,selected,title)=>`<select id="${id}" aria-label="${title}" title="${title}">${values.map(([k,v])=>`<option value="${esc(k)}" ${String(k)===String(selected)?'selected':''}>${esc(v)}</option>`).join('')}</select>`;
const button=(k,v,on=false)=>`<button data-do="${k}" class="${on?'on':''}">${v}</button>`;
const help=t=>`<small>${esc(t)}</small>`;
const head=(a,b='')=>`<div class="uHead"><h2>${a}</h2>${b}</div>`;
function toolbar(){
    const k=current(),showDates=page!=='projects'||project,proj=unique(data.Rows,'Project'),names=proj.map(name);
    const filter=(key,value,title)=>select('u'+key,[['',title],...unique(data.Rows,key).map(x=>[x,x])],value,title);
    const periods=page==='history'?['7','30','90','month','year']:['today','yesterday','week','month','all'];
    $('usageToolbar').innerHTML=`
      ${showDates?`<nav>${periods.map(x=>button('range-'+x,ranges[x],x===k)).join('')}</nav>
        ${select('uRange',[['','更多时间'],...order.map(x=>[x,ranges[x]])],periods.includes(k)?'':k,'时间范围')}`:'<h1>项目统计</h1>'}
      ${page==='projects'&&!project&&hasBots()?`<nav class="orcaMode">${button('byBot','按 Bot',byBot())}${button('byPath','按工作目录',!byBot())}</nav>`:''}
      <div class="grow"></div>
      ${filter('Tool',tool,'全部工具')}${filter('Model',model,'全部模型')}
      ${page!=='projects'?select('uProject',[['','全部项目'],...proj.map((p,i)=>[projectValue(p),names.indexOf(name(p))!==names.lastIndexOf(name(p))?(botKey(p)?name(p)+' · '+botKey(p).slice(0,5):p):name(p)])],project,'全部项目'):''}
      ${page==='history'?button('export','导出 CSV'):page==='projects'&&!project?button('hidden',hidden?'隐藏已隐藏项目':'显示已隐藏项目',hidden):''}
      ${k==='custom'&&showDates?`<div class="datePair"><input aria-label="起始日期" type="date" id="fromDate" min="2000-01-01" max="${end}" value="${start}"> 至 <input aria-label="结束日期" type="date" id="toDate" min="${start}" max="${today()}" value="${end}"></div>`:''}
      ${chat?button('clearChat',esc(orcaChat(chat)?.Title||'聊天')+' ×'):''}
      ${session?button('clearSession',esc(label('Session',session))+' ×'):''}
      ${session&&hasBots()?button('fixSession','修正关联'):''}`;
}
function chart(rows,a,b,title='用量趋势',weekly=isCalendarWeek()){
    // Keep Monday through Sunday on the axis, even on Monday itself.
    if(weekly)b=step(a,6);
    const hours=a===b,monthly=spanning(a,b)>120,now=localDate(sec());
    const keyed=new Map(groups(rows,r=>hours?r.Hour:monthly?r.Day.slice(0,7):r.Day).map(r=>[r.key,r]));
    const keys=[];
    if(hours){for(let h=0;h<24;h++)keys.push(h)}
    else for(let s=a;s<=b&&keys.length<1300;s=monthly?monthStart(s,1):step(s,1))keys.push(monthly?s.slice(0,7):s);
    const peak=Math.max(1,...keys.map(k=>keyed.get(k)?.Total||0));
    const max=Number((peak*1.1).toPrecision(2));
    const tick=Math.max(1,Math.ceil(keys.length/8));
    return `<article class="uCard uChart">${head(title,`<small>${dot('var(--teal)')}输入　${dot('var(--blue)')}输出　·　${hours?'按小时':monthly?'按月':'按天'}</small>`)}
      <div class="chartWrap">
       <div class="yLabels">${[1,.75,.5,.25,0].map(v=>`<span>${compactTokens(Math.round(v*max))}</span>`).join('')}</div>
       <div class="plot">${keys.map((k,i)=>{
          const r=keyed.get(k)||stats();
          const t=hours?hourRange(k):weekly?k+' '+weekLabels[i]:k;
          const future=!r.Total&&(hours?a+'T'+pad(k)+':00'>now:k>now.slice(0,10));
          const value=future?'尚未开始':fmt(r.Total)+' Token';
          const tip=t+' · '+value+(future?'':`&#10;输入 ${fmt(r.In)}　输出 ${fmt(r.Out)}　${money(r)}`);
          const align=i<keys.length/3?'left':i>=keys.length*2/3?'right':'center';
          return `<button class="uBar" ${hours||future?'':'data-point="'+k+'"'} aria-label="${t} · ${value}" data-tip="${tip}" data-align="${align}">
            <b style="height:${r.Out/max*100}%;background:var(--blue)"></b><b style="height:${(r.In+r.Other)/max*100}%"></b>
            ${i%tick===0?`<span>${hours?pad(k)+':00':weekly?weekLabels[i]:monthly?k.slice(2):k.slice(5).replace('-','/')}</span>`:''}</button>`
        }).join('')}</div>
      </div></article>`;
}
function rank(rows,key,title){
    const gs=groups(rows,key).filter(x=>key!=='Project'||!data.Config.Projects[x.key]?.Hidden).slice(0,5),total=sum(rows).Total;
    return `<article class="uCard uRank">${head(title,help('占总用量'))}
      ${gs.map((r,i)=>{
       const pct=r.Total/total*100,c=key==='Project'?color(r.key,i):usageColors[i];
       return `<button data-kind="${key}" data-value="${esc(r.key)}" title="${esc(label(key,r.key)||'未分类')} · ${fmt(r.Total)} Token">
        <span class="truncate">${dot(c)}${esc(label(key,r.key))}</span><b>${compactTokens(r.Total)}</b><small>${pct.toFixed(1)}%</small>
        <span class="rankTrack"><i style="background:${c};width:${pct}%"></i></span></button>`
      }).join('')||'<div class="uBlank">暂无可展示的记录</div>'}</article>`;
}
function metrics(rows,base){
    const x=sum(rows),{a,prev}=span();
    const n=sum(base.filter(r=>r.Day>=prev&&r.Day<a)).Total;
    const compare={today:'较昨日',yesterday:'较前日',week:'较上周',month:'较上月',lastMonth:'较前月',year:'较上年'}[current()]||'较上一周期';
    const change=current()==='all'?unique(rows,'Day').length+' 个活跃日':compare+' '+tokenChange(x.Total,n);
    const metric=(title,value,desc,accent)=>`<article class="uCard metric" style="--accent:${accent}"><h3>${title}</h3><strong title="${value}">${value}</strong><small>${desc}</small></article>`;
    const cache=x.In?(100*x.Cached/x.In).toFixed(1)+'%':'—';
    let cost=x.Missing?compactTokens(x.Missing)+' Token 未计价':'按 API 标准单价估算';
    if(data.Config.Subscription){
       const monthly=sum(visible(data.Rows,span('month'))),diff=monthly.USD-data.Config.Subscription;
       cost=monthly.Missing?'本月计价不完整，暂无差额':'本月全部用量 − 月费 '+(diff<0?'−':'+')+money({USD:Math.abs(diff)});
    }
    return `<div class="metrics">
      ${metric('总 Token',fmt(x.Total),change,'var(--teal)')}
      ${metric('输入 Token',fmt(x.In),'缓存命中 '+cache+' · '+compactTokens(x.Cached),'var(--teal)')}
      ${metric('输出 Token',fmt(x.Out),'含推理 '+compactTokens(x.Reason),'var(--blue)')}
      ${metric('API 等值费用',money(x),cost,'var(--warn)')}
     </div><div class="uFacts">
      ${[fmt(x.Requests)+' 次请求',unique(rows,'Session').length+' 个会话',unique(rows,'Project').length+' 个项目','未命中缓存 '+fmt(x.In-x.Cached),'缓存写入 '+fmt(x.Write),x.Other?'未分类 Token '+fmt(x.Other):'',x.Missing?'* 未计价 '+fmt(x.Missing):''].filter(Boolean).map(s=>`<span>${s}</span>`).join('')}
     </div>`;
}
function table(cols,body){
    return `<table><thead><tr>${cols.map(x=>`<th>${x}</th>`).join('')}</tr></thead><tbody>${body||`<tr><td colspan="${cols.length}" class="uBlank">所选范围暂无记录</td></tr>`}</tbody></table>`;
}
const cell=(key,v)=>`<button data-kind="${key}" data-value="${esc(v)}" title="${esc(label(key,v))}">${key==='Project'?dot(color(v)):''}<span class="truncate">${esc(label(key,v))}</span></button>`;
function details(rows,k=breakdown,fixed=false){
    const titles={Project:byBot()?'Bot / 项目':'项目',Model:'模型',Tool:'工具',Session:'会话'};
    const items=groups(rows,k).filter(r=>k!=='Project'||!data.Config.Projects[r.key]?.Hidden);
    if(k==='Session')items.sort((a,b)=>b.Last-a.Last);
    const nav=`<nav>${Object.entries(titles).map(([key,t])=>button('group-'+key,t,key===k)).join('')}</nav>`;
    return `<article class="uCard uTable">${head(fixed?'最近会话':'用量明细',fixed?help('按最后活动时间排序'):nav)}
      ${table([titles[k],k==='Session'?'最后活动':'请求数','输入','缓存读取','输出','总 Token','等值费用'],items.slice(0,limit).map(r=>`<tr><td>${cell(k,r.key)}</td><td>${k==='Session'?full(r.Last).slice(5):fmt(r.Requests)}</td><td>${fmt(r.In)}</td><td>${fmt(r.Cached)}</td><td>${fmt(r.Out)}</td><td><b>${fmt(r.Total)}</b></td><td>${money(r)}</td></tr>`).join(''))}
      ${items.length>limit?button('more','加载更多'):''}</article>`;
}
function overview(base,rows,isProject){
    const {a,b}=span(),p=pathValue(project),bot=botKey(p);
    const info=isProject?`<div class="projectTitle">${button('back','‹ 全部项目')}<div><h2>${dot(color(p))}${esc(name(p))}</h2>${help(bot?(orcaChat(chat)?.Title||'Orca Bot'):p||'日志未提供工作目录')}</div><div class="grow"></div>${help(unique(rows,'Day').length+' 个活跃日')}${chat?button('chatHistory','历史趋势'):''}${bot?button('editBot','编辑别名'):p?button('edit','编辑项目'):''}</div>`:'';
    const key=project?'Model':'Project';
    return info+metrics(rows,base)+`<div class="uSplit">${chart(rows,a,b)}${rank(rows,key,project?'模型分布':byBot()?'Bot 用量排行':'项目排行')}</div>`+
       details(rows,isProject?'Session':breakdown,isProject);
}


function projects(rows){
    const grouped=byBot(),list=new Map(),d=today(),week=grouped?span('week').a:step(d,-6),month=monthStart(d);
    function count(map,key,text,r){
        if(!map.has(key))map.set(key,{...stats(),key,Today:0,Week:0,Month:0,Name:text,children:new Map()});
        const x=map.get(key);
        add(x,r);
        if(r.Day===d)x.Today+=r.Total;
        if(r.Day>=week&&r.Day<=d)x.Week+=r.Total;
        if(r.Day>=month&&r.Day<=d)x.Month+=r.Total;
        return x;
    }
    for(const r of rows){
        const item=count(list,r.Project,name(r.Project),r);
        if(grouped&&r.Chat)count(item.children,r.Chat,orcaChat(r.Chat).Title,r);
    }
    const items=[...list.values()].filter(r=>hidden||!data.Config.Projects[r.key]?.Hidden);
    const cmp=(a,b)=>(descending?-1:1)*(sortKey==='Name'?a.Name.localeCompare(b.Name):a[sortKey]-b[sortKey]);
    items.sort(cmp);
    const labels={Name:grouped?'Bot / 项目':'项目',Today:'今日',Week:grouped?'本周':'近 7 天',Month:'本月',Total:'累计 Token',USD:'累计等值费用'};
    const cols=Object.entries(labels).map(([key,t])=>button('sort-'+key,t+' '+(sortKey===key?descending?'↓':'↑':'↕')));
    const total=sum(rows).Total;
    const amounts=(r,main)=>`<td>${fmt(r.Today)}</td><td>${fmt(r.Week)}</td><td>${fmt(r.Month)}</td>
        <td><b>${fmt(r.Total)}</b>${main?`<div class="share"><i style="width:${r.Total/(total||1)*100}%;background:${color(r.key)}"></i></div>`:''}</td><td>${money(r)}</td>`;
    const bots=items.filter(r=>botKey(r.key)).length;
    const title=grouped?bots+' 个 Bot · '+(items.length-bots)+' 个其他项目':items.length+' 个项目';
    const row=r=>{
        const id=botKey(r.key),open=expandedBots.has(id);
        if(!id)return `<tr><td>${cell('Project',r.key)}${data.Config.Projects[r.key]?.Hidden?' <small>已隐藏</small>':''}<small class="truncate" title="${esc(r.key)}">${esc(r.key||'无项目路径')}</small></td>${amounts(r,true)}
            <td>${r.key?`<button data-edit="${esc(r.key)}">编辑</button>`:'—'}</td></tr>`;
        const chats=[...r.children.values()].sort((a,b)=>Number(orcaChat(b.key).Home)-Number(orcaChat(a.key).Home)||cmp(a,b));
        return `<tr class="botRow"><td><button class="botToggle" data-expand-bot="${id}" aria-expanded="${open}" title="${esc(r.Name)} · ${id.slice(0,6)}">
            <span class="expander">${open?'▾':'▸'}</span>${dot(color(r.key))}<b class="truncate">${esc(r.Name)}</b></button>
            <small class="botCount">${chats.length} 个聊天 · Orca</small></td>${amounts(r,true)}
            <td><button data-kind="Project" data-value="${r.key}">明细</button><button data-edit-bot="${id}">别名</button></td></tr>`+
            (open?chats.map(c=>`<tr class="chatRow"><td><button data-chat="${c.key}" title="${esc(c.Name)} · ${c.key.slice(0,6)}"><span class="chatBranch" aria-hidden="true"></span><span class="truncate">${esc(c.Name)}</span></button></td>${amounts(c,false)}
                <td><button data-chat="${c.key}">查看</button></td></tr>`).join(''):'');
    };
    return `<article class="uCard uTable projs">${head(title,grouped?button('mapList','会话关联'):help('点击项目查看历史、模型和会话'))}
       ${table([...cols,'管理'],items.map(row).join(''))}</article>
       <div class="uSplit">${chart(visible(rows,span('30')),step(d,-29),d,'近 30 天用量',false)}${rank(rows,'Tool','工具分布')}</div>`;
}
function heat(rows){
    const y=year||today().slice(0,4);
    const dates=new Map(groups(rows,'Day').filter(x=>x.key.startsWith(y+'-')).map(x=>[x.key,x]));
    const max=Math.max(1,...[...dates.values()].map(r=>r.Total));
    const firstDay=y+'-01-01',last=y+'-12-31',offset=(asDate(firstDay).getDay()+6)%7;
    const size=spanning(firstDay,last),cols=Math.ceil((size+offset)/7);
    let squares='',months='';
    for(let i=0;i<size;i++){
        const day=step(firstDay,i),r=dates.get(day),n=i+offset;
        const level=!r?0:Math.max(1,Math.ceil(Math.sqrt(r.Total/max)*4));
        const col=Math.floor(n/7)+2;
        if(day.endsWith('-01'))months+=`<span style="grid-column:${col}/span 3;grid-row:1">${+day.slice(5,7)}月</span>`;
        const txt=day+' · '+fmt(r?.Total||0)+' Token'+(r?' · '+tokenPrice(r,data.Config):'');
        squares+=`<button class="heatCell lv${level} ${selectedDay===day?'picked':''}" data-day="${day}" aria-label="${esc(txt)}" title="${esc(txt)}" style="grid-column:${col};grid-row:${n%7+2}" ${day>today()?'disabled':''}></button>`;
    }
    const years=[...new Set([today().slice(0,4),...rows.map(r=>r.Day.slice(0,4)),y])].sort().reverse();
    return `<article class="uCard heat">${head('年度活跃度　'+help(dates.size+' 天有用量'),select('uYear',years.map(v=>[v,v+' 年']),y,'年份'))}
      <div class="heatGrid" style="--cols:${cols}">
      ${months}${['一','三','五','日'].map((x,i)=>`<span style="grid-column:1;grid-row:${i*2+2}">周${x}</span>`).join('')}${squares}
      </div>
      <div class="uLegend"><span id="heatTip">悬停查看用量，点击查看当天的项目和模型</span><div class="grow"></div>少 ${[0,1,2,3,4].map(k=>`<i class="lv${k}"></i>`).join('')} 多</div></article>`;
}
function history(base,rows){
    const {a,b}=span(),days=groups(rows,'Day').sort((x,y)=>y.key.localeCompare(x.key));
    const counts=new Map();
    for(const r of rows){
        if(!counts.has(r.Day))counts.set(r.Day,new Set());
        counts.get(r.Day).add(r.Project);
    }
    const one=base.filter(r=>r.Day===selectedDay);
    const report=`<article class="uCard uTable">${head('每日报表',help(a+' 至 '+b+'　·　'+fmt(sum(rows).Total)+' Token'))}
      ${table(['日期','总 Token','输入','输出','活跃项目','请求数','等值费用'],days.slice(0,reportLimit).map(r=>`<tr>
        <td><button data-day="${r.key}">${r.key}</button></td><td><b>${fmt(r.Total)}</b></td><td>${fmt(r.In)}</td><td>${fmt(r.Out)}</td><td>${counts.get(r.key).size}</td><td>${fmt(r.Requests)}</td><td>${money(r)}</td></tr>`).join(''))}
      ${days.length>reportLimit?button('moreDays','加载更多'):''}</article>`;
    return heat(base)+(selectedDay?
      `<div class="uHead dayTitle"><h2>${selectedDay}　·　${fmt(sum(one).Total)} Token</h2>${button('dayRange','仅看当天')}${button('clearDay','收起')}</div><div class="uSplit dayBreak">${rank(one,'Project','当日项目')}${rank(one,'Model','当日模型')}</div>`:'')+
      chart(rows,a,b,'历史用量　'+help(compactTokens(sum(rows).Total)+' Token'))+report;
}
function render(){
    drawSessions();
    if(page==='quota')return;
    $('localStatus').textContent=pending||(!data?'正在建立本机索引…':data.Config.Paused?'已暂停监测':'本机 · '+data.Files+' 个日志文件');
    const warning=data?.Problems?data.Problems+' 个目录或文件读取不完整，请检查路径、权限或日志格式。':'';
    $('usageNotice').textContent=[notice,warning].filter(Boolean).join('　');
    $('usageNotice').hidden=!$('usageNotice').textContent;
    $('usagePrefs').disabled=!data;
    $('scanUsage').disabled=!!data?.Config.Paused;
    if(page==='models')return window.renderModels(data,id=>chatLabel(sessionChat(id)));
    if(!data){
        $('usageBody').innerHTML=`<div class="uBlank">${esc(pending||notice||'正在读取本机记录…')}</div>`;
        return;
    }
    const base=filtered(),rows=visible(base);
    toolbar();
    const empty=`<article class="uCard uBlank"><h2>${data.Config.Paused?'本机监测已暂停':'尚未找到本机用量记录'}</h2>
      <p>${data.Config.Paused?'在用量设置中恢复监测，即可重新导入本机日志。':'使用 Codex 或 Claude Code 后，已有的本机会话会自动显示在这里。'}</p>
      ${button('settings','用量设置')}</article>`;
    $('usageBody').innerHTML=(!data.Rows.length&&!(page==='tokens'&&liveFeed.Active?.length&&!data.Config.Paused)?empty:page==='history'?history(base,rows):
       page==='projects'&&!project?projects(base):overview(base,rows,page==='projects'))+
       `<small class="uFoot">仅统计本机日志 · 按本机日期归类 · 估算费用不代表订阅账单　${data.Config.Paused?'已暂停':'每 8 秒检查更新'}</small>`;
}
function navigate(to,reset=true){
    if(reset){chat='';project='';model='';tool='';session='';selectedDay='';limit=12;reportLimit=31}
    if(page==='models'&&to!=='models')window.closeProbeForm();
    page=to;
    $('modelPage').hidden=to!=='models';
    $('usageToolbar').hidden=$('usageBody').hidden=to==='models';
    $('pageTitle').textContent={quota:'账号额度',tokens:'Token 用量',projects:'项目统计',history:'历史趋势',models:'模型检测'}[page];
    const q=to==='quota';
    document.body.classList.toggle('usingTokens',!q);
    $('usagePage').hidden=q;$('quotaPage').hidden=!q;
    for(const k of ['localStatus','scanUsage','usagePrefs'])$(k).hidden=q;
    for(const b of $('pages').children)b.classList.toggle('on',b.dataset.page===page);
    $('usagePage').scrollTop=0;
    render();
}
function send(action,payload={}){
    if(window.webkit?.messageHandlers?.quota)post({action,...payload});
}
function requestScan(action='usageRefresh'){
    pending='正在刷新…';notice='';render();send(action);
}
function usePeriod(k){
    if(!k)return;
    if(k==='custom'&&(!start||!end)){start=step(today(),-6);end=today()}
    if(page==='history')historyPeriod=k;else period=k;
    selectedDay='';reportLimit=31;limit=12;
}
window.receiveUsage=e=>{
    if(e.data){
        data=e.data;pending='';notice=e.message||'';
        // Keep the ledger keyed by the original directories and sessions.
        if(data.Orca){
            const grouping=byBot();
            data.Rows=data.Rows.map(r=>{
                const id=data.Orca.Links[r.Session],c=orcaChat(id);
                if(!c||data.Config.Projects[r.Project]?.Hidden)return r;
                return {...r,Chat:id,Directory:r.Project,Project:grouping?'@bot/'+c.Bot:r.Project};
            });
        }
        if(chat&&(!byBot()||!orcaChat(chat)))chat='';
        if(project&&!data.Rows.some(r=>r.Project===pathValue(project)))project='';
    }
    if(e.error||e.message){pending='';notice=e.error||e.message}
    if(e.progress)pending=e.progress;
    render();
};
function openPage(k){
    if($('setup').open&&!busy)$('setup').close();
    if($('detail').open&&!busy)$('detail').close();
    if($('usageDialog').open)$('usageDialog').close();
    navigate(k);
}
window.showUsage=k=>{if(['today','week','7','month','all'].includes(k))period=k;openPage('tokens')};
window.showModels=()=>openPage('models');
window.showQuota=()=>openPage('quota');
window.showLiveSession=id=>{
    if(typeof id!=='string'||!/^[a-f0-9]{32}$/.test(id))return;
    openPage('tokens');
    session=id;period='all';breakdown='Model';render();
};
$('pages').onclick=e=>{const target=e.target.closest('[data-page]');if(target)navigate(target.dataset.page)};
$('localOnly').onclick=window.showUsage;
$('usagePrefs').onclick=()=>settings();
$('scanUsage').onclick=()=>requestScan();
$('usagePage').onmouseover=e=>{if(e.target.classList.contains('heatCell'))$('heatTip').textContent=e.target.title};
$('usagePage').onchange=e=>{
    const v=e.target.value;
    switch(e.target.id){
        case 'uTool':tool=v;break;
        case 'uModel':model=v;break;
        case 'uProject':project=v;chat='';break;
        case 'uRange':usePeriod(v);break;
        case 'uYear':year=v;selectedDay='';break;
        case 'fromDate':if(v&&e.target.validity.valid)start=v;break;
        case 'toDate':if(v&&e.target.validity.valid)end=v;break;
        default:return;
    }
    limit=12;reportLimit=31;render();
};
$('usagePage').onclick=e=>{
    const b=e.target.closest('button');if(!b)return;
    const {do:act,kind,value,edit,point,day}=b.dataset;
    if(b.dataset.expandBot){
        const id=b.dataset.expandBot;
        if(expandedBots.has(id))expandedBots.delete(id);else expandedBots.add(id);
        render();return;
    }
    if(b.dataset.editBot)return editBot(b.dataset.editBot);
    if(b.dataset.chat){
        chat=b.dataset.chat;project='@bot/'+orcaChat(chat).Bot;session='';period='all';
        return navigate('projects',false);
    }
    if(edit)return editProject(edit);
    if(kind){
        if(kind==='Project'){if(page==='projects'&&!project)period='all';project=projectValue(value);if(page==='history'){period=historyPeriod;if(selectedDay){start=end=selectedDay;period='custom'}}return navigate('projects',false)}
        if(kind==='Session'){session=value;breakdown='Model';return navigate('tokens',false)}
        if(kind==='Tool')tool=value;
        if(kind==='Model'&&page==='history'&&selectedDay){model=value;start=end=selectedDay;period='custom';return navigate('tokens',false)}
        if(kind==='Model')model=value;
    }else if(day){
        selectedDay=selectedDay===day?'':day;
        year=day.slice(0,4);
    }else if(point||act==='dayRange'){
        const v=point||selectedDay;
        start=v.length===7?v+'-01':v;end=v.length===7?step(monthStart(start,1),-1):start;
        if(end>today())end=today();
        usePeriod('custom');
    }else if(act?.startsWith('range-'))usePeriod(act.slice(6));
    else if(act?.startsWith('group-')){breakdown=act.slice(6);limit=12}
    else if(act?.startsWith('sort-')){
        const key=act.slice(5);descending=key===sortKey?!descending:key!=='Name';sortKey=key;
    }else switch(act){
        case 'byBot':case 'byPath':
            if(byBot()===(act==='byBot'))return;
            draft=clone();draft.Orca.DirectoryMode=act==='byPath';
            return save();
        case 'mapList':draft=clone();return mappings();
        case 'fixSession':draft=clone();return mappings(session);
        case 'editBot':return editBot(botKey(project));
        case 'edit':return editProject(pathValue(project));
        case 'back':project='';chat='';session='';break;
        case 'chatHistory':historyPeriod=period;return navigate('history',false);
        case 'clearChat':chat='';session='';break;
        case 'hidden':hidden=!hidden;break;
        case 'clearSession':session='';break;
        case 'more':limit+=50;break;
        case 'moreDays':reportLimit+=90;break;
        case 'clearDay':selectedDay='';break;
        case 'settings':return settings();
        case 'export':{
            const {a,b}=span();
            send('usageExport',{filter:{Start:a,End:b,Tool:tool,Model:model,ByProject:!!project,Project:pathValue(project),Session:session,Chat:chat}});
            return;
        }
        default:return;
    }
    render();
    if(day&&selectedDay)document.querySelector('.dayTitle')?.scrollIntoView({block:'center'});
};
document.addEventListener('keydown',e=>{
    if(page==='quota'||!e.metaKey||$('usageDialog').open||$('setup').open)return;
    if(e.key==='r'){e.preventDefault();if(!data?.Config.Paused)requestScan()}
    if(e.key===','){e.preventDefault();settings()}
});


function dialog(body){
    $('usageForm').innerHTML=body;
    if(!$('usageDialog').open)$('usageDialog').showModal();
    $('usageDialog').scrollTop=0;
}
$('closeUsage').onclick=()=>$('usageDialog').close();
const clone=()=>JSON.parse(JSON.stringify(data.Config));
function save(action='usageSave'){
    pending='正在更新…';notice='';
    $('usageDialog').close();
    send(action,{usage:draft});
}
function editProject(p){
    draft=clone();
    const r=draft.Projects[p]||{};
    const choices=data.Projects.filter(x=>x!==p&&!draft.Projects[x]?.Merge);
    const children=data.Projects.filter(x=>draft.Projects[x]?.Merge===p);
    dialog(`<h1>编辑项目</h1>${help(p)}<form id="pEdit">
     <label>项目别名<input id="pAlias" maxlength="60" placeholder="${esc(p.split('/').at(-1))}" value="${esc(r.Alias)}"></label>
     <div class="line"><label for="pColor">标记颜色</label><input type="color" id="pColor" value="${color(p)}"></div>
     <label>合并历史用量到 ${select('pMerge',[['','保持独立'],...choices.map(x=>[x,name(x)+' · '+x])],r.Merge||'','合并目标')}</label>
     ${help('合并只改变本机统计归属。目录迁移后可在目标项目中解除合并。')}
     ${children.map((x,i)=>`<div class="line"><small>${esc(x)}</small><label><input type="checkbox" id="detach${i}">解除合并</label></div>`).join('')}
     <div class="line"><label><input type="checkbox" id="pHidden" ${r.Hidden?'checked':''}>在项目列表和排行中隐藏</label></div>
     ${help('隐藏的项目仍会计入总量。')}
     <div class="actions"><button type="submit" class="primary">保存项目</button></div></form>`);
    $('pEdit').onsubmit=e=>{
        e.preventDefault();
        const dest=$('pMerge').value;
        draft.Projects[p]={Alias:$('pAlias').value.trim(),Color:$('pColor').value,Merge:dest,Hidden:$('pHidden').checked};
        children.forEach((x,i)=>draft.Projects[x].Merge=$('detach'+i).checked?'':dest||p);
        if(project===p&&dest)project=dest;
        save();
    };
}
function editBot(id){
    draft=clone();
    const o=draft.Orca;
    dialog(`<h1>Bot 别名</h1>${help(data.Orca.Bots[id]+' · '+id.slice(0,6))}
        <form id="aliasForm"><label>在 QuotaPort 中显示为
        <input id="botAlias" maxlength="70" placeholder="留空跟随 Orca 名称" value="${esc(o.Aliases?.[id])}"></label>
        ${help('仅在本机生效。清空别名即可恢复跟随 Orca 重命名。')}
        <div class="actions"><button class="primary">保存别名</button></div></form>`);
    $('aliasForm').onsubmit=e=>{
        e.preventDefault();
        o.Aliases??={};
        const text=$('botAlias').value.trim();
        if(text)o.Aliases[id]=text;else delete o.Aliases[id];
        save();
    };
}
function mappingRows(){
    const list=new Map(),custom=data.Config.Orca?.Rules||{};
    function put(id,tool,dir,at,model){
        if(!id||list.has(id))return;
        const c=sessionChat(id),conflict=!!data.Orca?.Conflicts[id],manual=custom[id];
        const text=c?chatLabel(c):conflict?'归属冲突，待确认':manual?.Ignore?'保留工作目录':'未关联';
        const status=manual?'手动':c?'自动':conflict?'冲突':'未关联';
        const info=[tool,dir||'未分类',model,id.slice(0,8),at?short(at):''].filter(Boolean).join(' · ');
        list.set(id,{id,info,text,status,matched:!!c,conflict});
    }
    for(const v of liveMap.values())put(v.ID,v.Tool,v.Name,v.Last,v.Model);
    for(const r of data.Rows)put(r.Session,r.Tool,name(r.Directory??r.Project),r.Last,r.Model);
    return [...list.values()];
}
function orcaSettings(o){
    const rows=mappingRows(),linked=rows.filter(r=>r.matched).length,conflicts=rows.filter(r=>r.conflict).length;
    const toggle=(id,text,checked)=>`<label><input type="checkbox" id="${id}" ${checked?'checked':''}>${text}</label>`;
    const status=data.Config.Paused?'本机监测已暂停':o.Disabled?'已关闭':data.Orca?.Status||'保存后检测';
    return `<div class="orcaSettings">
        <div class="orcaInfo"><div><b>Orca</b>${help(status)}</div>
        <div class="orcaStats"><span>Bot <b>${Object.keys(data.Orca?.Bots||{}).length}</b></span>
        <span>已关联 <b>${linked}</b></span><span>未关联 <b>${rows.length-linked}</b></span></div></div>
        ${conflicts?help(conflicts+' 个会话归属冲突，请在会话关联中确认。'):''}
        <div class="orcaOptions">
        ${toggle('detectOrca','自动识别 Orca Bot',!o.Disabled)}
        ${toggle('showOrcaTitles','显示主聊天和支线名称',!o.HideTitles)}
        ${toggle('watchOrca','自动同步名称变更',!o.ManualSync)}
        ${toggle('groupOrca','按 Bot 汇总用量',!o.DirectoryMode)}
        </div>
        ${help('只读本机元数据，约每 10 秒检查变更。聊天标题可能包含敏感信息。关闭按 Bot 汇总后，项目统计按原工作目录显示。')}
        <label>Orca 数据目录<input id="orcaPath" value="${esc(o.Path)}" maxlength="2048" placeholder="自动检测 · 可填写 ~/ 开头的目录"></label>
        ${help('支持 Orca 数据根目录或单个配置目录。留空自动检测。仅手动关联与别名会保存到 QuotaPort。')}
        <div class="line"><button type="button" id="orcaRefresh">保存并重新扫描</button>
        <button type="button" id="orcaLinks" ${rows.length?'':'disabled'}>查看会话关联 ›</button></div>
    </div>`;
}
function mappings(selected=''){
    const rows=mappingRows(),o=draft.Orca;
    const bots=Object.entries(data.Orca?.Bots||{}).sort((a,b)=>a[1].localeCompare(b[1]));
    const edit=r=>{
        const current=sessionChat(r.id),old=o.Rules?.[r.id];
        const choices=[['','跟随自动识别'],['-','仅使用工作目录'],...bots.map(([k,v])=>[k,v+' · '+k.slice(0,6)])];
        dialog(`<h1>修正会话关联</h1>${help(r.info)}
           <div class="mapCurrent">当前归属　${esc(r.text)}</div>
           <form id="mapForm"><label>归属 Bot ${select('linkBot',choices,old?.Ignore?'-':old?.Bot||'','归属 Bot')}</label>
           <div id="chatChoice"></div>
           ${help('仅调整本机这条会话的统计归属，不改动 Orca 或原始日志。选择跟随自动识别可撤销手动设置。')}
           <div class="actions"><button type="button" id="backMaps">返回列表</button>
           <button class="primary">保存关联</button></div></form>`);
        function choose(){
            const id=$('linkBot').value;
            if(!id||id==='-'){$('chatChoice').innerHTML='';return}
            const items=Object.entries(data.Orca.Chats).filter(([,c])=>c.Bot===id&&!c.Manual)
                .sort((a,b)=>Number(b[1].Home)-Number(a[1].Home)||a[1].Title.localeCompare(b[1].Title));
            const opts=[['','作为单独的聊天'],...items.map(([k,c])=>[k,c.Title+' · '+k.slice(0,6)])];
            $('chatChoice').innerHTML=`<label>主聊天或支线 ${select('linkChat',opts,old?.Bot===id?old.Chat:current?.Bot===id?data.Orca.Links[r.id]:'','聊天')}</label>
               <label id="customTitle">聊天名称<input id="linkTitle" maxlength="70" placeholder="留空使用会话短 ID" value="${esc(old?.Title)}"></label>`;
            $('linkChat').onchange=()=>{$('customTitle').hidden=!!$('linkChat').value};
            $('linkChat').onchange();
        }
        $('linkBot').onchange=choose;choose();
        $('backMaps').onclick=()=>mappings();
        $('mapForm').onsubmit=e=>{
            e.preventDefault();
            o.Rules??={};
            const bot=$('linkBot').value,key=$('linkChat')?.value||'';
            if(!bot)delete o.Rules[r.id];
            else if(bot==='-')o.Rules[r.id]={Ignore:true};
            else o.Rules[r.id]={Bot:bot,Chat:key,Title:key?'':$('linkTitle').value.trim()};
            if(r.id===session){chat=project=''}
            save();
        };
    };
    const found=selected&&rows.find(r=>r.id===selected);
    if(found)return edit(found);
    dialog(`<h1>会话关联</h1>${help('按本机会话 ID 匹配。点击任意一行即可指定 Bot、选择聊天或恢复自动识别。')}
        <div class="line mapFilters"><input type="search" id="mapFind" placeholder="搜索 Bot、聊天、项目或短 ID">
        ${select('mapKind',[['','全部会话'],['none','未关联'],['manual','手动设置'],['conflict','归属冲突']],'','会话类型')}</div>
        <div id="mapRows"></div><div class="actions"><button id="backToOrca">返回 Orca 设置</button></div>`);
    const draw=(limit=60)=>{
        const q=$('mapFind').value.toLowerCase().trim(),view=$('mapKind').value;
        const filtered=rows.filter(r=>(r.text+' '+r.info).toLowerCase().includes(q)&&(!view||(view==='none'&&!r.matched)||(view==='manual'&&o.Rules?.[r.id])||(view==='conflict'&&r.conflict)));
        $('mapRows').innerHTML=filtered.slice(0,limit).map(r=>`<button data-link="${esc(r.id)}"><span class="truncate">${esc(r.text)}</span><small>${r.status} ›</small><small class="truncate">${esc(r.info)}</small></button>`).join('')||
           '<p class="uBlank">没有匹配的会话</p>';
        if(filtered.length>limit)$('mapRows').insertAdjacentHTML('beforeend','<button id="mapMore">加载更多</button>');
        if($('mapMore'))$('mapMore').onclick=()=>draw(limit+60);
    };
    $('mapFind').oninput=$('mapKind').onchange=()=>draw();draw();
    $('mapRows').onclick=e=>{
        const id=e.target.closest('[data-link]')?.dataset.link;
        if(id)edit(rows.find(r=>r.id===id));
    };
    $('backToOrca').onclick=()=>settings('orca',true);
}
function settings(view='source',preserve=false){
    if(!data)return;
    if(!preserve)draft=clone();
    const c=draft;
    const nav=`<h1>用量设置</h1><nav id="uTabs">${button('source','本机日志',view==='source')}${button('orca','Orca',view==='orca')}${button('price','费用估算',view==='price')}</nav>`;
    const source=`<div class="line"><label><input id="uMonitor" type="checkbox" ${c.Paused?'':'checked'}>自动监测本机用量</label>${help('每 8 秒检查一次')}</div>
     <div class="sessionOptions">
       <label><input type="checkbox" id="followSessions" ${c.DisableSessions?'':'checked'}>监测运行中的会话</label>
       <label><input type="checkbox" id="showTitles" ${c.SessionTitles?'checked':''}>显示原始会话标题</label>
       ${help('每 2 秒检查近期会话。原始标题仅在内存中使用。Orca 标题单独设置。')}
     </div>
     <div class="sourceList">
     <label><input id="cCodex" type="checkbox" ${c.Codex?'checked':''}> Codex · CLI 与桌面客户端</label>
     ${help('~/.codex/sessions　·　~/.codex/archived_sessions')}
     <label><input id="cClaude" type="checkbox" ${c.Claude?'checked':''}> Claude Code</label>
     ${help('~/.claude/projects')}</div>
     <label>额外 Codex Home（每行一个）<textarea id="uHomes" rows="2" placeholder="~/Work/.codex">${esc((c.CodexHomes||[]).join('\n'))}</textarea></label>
     ${help('自动读取每个 Home 的 sessions 和 archived_sessions；不读取密钥。')}
     <label><input type="checkbox" id="modelNotify" ${c.ModelNotify?'checked':''}>模型检测异常通知（不含会话或渠道名）</label>
     <label>其他日志目录<textarea id="uPaths" rows="3" placeholder="每行一个完整目录，例如 ~/Work/.codex/sessions">${esc((c.Paths||[]).join('\n'))}</textarea></label>
     ${help('只选择存放会话日志的文件夹。用量、模型、时间与项目路径仅保存在本机，不保存对话正文。取消勾选或移除日志后，已导入的历史仍会保留。')}
     <div class="line"><button type="button" id="rebuild">${c.Paused?"恢复并重新扫描":"重新扫描全部日志"}</button><button class="danger" id="clearUsage" type="button">清除本机统计…</button></div>`;
    const amount=(id,t,v,min='0')=>`<label>${t}<input id="${id}" type="number" min="${min}" max="10000000" step="any" required value="${v}"></label>`;
    const names=[...new Set([...unique(data.Rows,'Model'),...Object.keys(c.Prices),...Object.keys(data.Prices)])];
    const price=`<div class="priceFields">
      <label>显示货币${select('currency',[['USD','美元 USD'],['CNY','人民币 CNY']],c.Currency,'货币')}</label>
      ${amount('rate','1 美元兑人民币',c.Rate,'0.0001')}${amount('subscription','每月订阅费（美元）',c.Subscription)}
      </div>${help('汇率手动设置。填写订阅费后，可对比本月全部用量的 API 等值费用与订阅费。')}
      <div class="line"><b>模型单价</b><small>美元 / 百万 Token</small></div>
      ${select('modelPricing',names.map(m=>[m,m]),names[0],'模型名称')}
      <div class="priceFields" id="rates"></div>
      <div class="line"><span id="priceState"></span><button type="button" id="resetPrice">恢复默认单价</button></div>
      ${help('基于 LiteLLM 公开基础单价快照（2026-12-20）。修改单价会重新估算全部历史。未设置单价的模型单独标记，实际费用请以账单为准。')}`;
    dialog(nav+`<form id="uForm">${view==='source'?source:view==='orca'?orcaSettings(c.Orca??={}):price}<p class="bad" id="uProblem"></p><div class="actions"><button type="submit" class="primary">保存设置</button></div></form>`);
    let activeModel='',touched=false;
    function readPrice(){
        if(!touched)return true;
        const inputs=[...$('rates').querySelectorAll('input')];
        if(!inputs.every(x=>x.value!==''&&x.validity.valid)){
            $('uProblem').textContent='请将各项单价填写完整。未使用的缓存写入单价可填 0。';return false;
        }
        Object.defineProperty(c.Prices,activeModel,{value:inputs.map(x=>Number(x.value)),enumerable:true,configurable:true,writable:true});
        return true;
    }
    function showPrice(){
        activeModel=$('modelPricing').value;touched=false;
        const base=activeModel.replace(/-(?:20\d\d-\d\d-\d\d|20\d{6})$/,'');
        const own=Object.hasOwn(c.Prices,activeModel);
        const p=own?c.Prices[activeModel]:Object.hasOwn(c.Prices,base)?c.Prices[base]:Object.hasOwn(data.Prices,base)?data.Prices[base]:null;
        $('rates').innerHTML=['普通输入','缓存读取','输出','缓存写入 5 分钟','缓存写入 1 小时'].map((t,i)=>amount('unit'+i,t,p?p[i]:i>=3?0:'').replace('required','')).join('');
        $('priceState').textContent=own?'自定义单价':p?'基础单价':'未计价，填写后生效';
        $('rates').oninput=()=>{touched=true;$('priceState').textContent='自定义单价'};
        $('uProblem').textContent='';
    }
    if(view==='orca'){
        $('detectOrca').onchange=()=>{$('orcaRefresh').disabled=!$('detectOrca').checked||!!c.Paused};
        $('detectOrca').onchange();
        $('orcaRefresh').onclick=()=>{if(read())save()};
        $('orcaLinks').onclick=()=>{if(read())mappings()};
    }else if(view==='price'){
        $('rate').max=10000;
        showPrice();
        $('modelPricing').onchange=()=>{if(readPrice())showPrice();else $('modelPricing').value=activeModel};
        $('resetPrice').onclick=()=>{delete c.Prices[activeModel];showPrice()};
    }else{
        $('followSessions').onchange=()=>{$('showTitles').disabled=!$('followSessions').checked};
        $('followSessions').onchange();
        $('rebuild').onclick=()=>{if(read()){c.Paused=false;save('usageRebuild')}};
        $('clearUsage').onclick=()=>dialog(`<h1>清除本机统计？</h1><p>这会清除用量索引、Orca 手动关联、别名和项目合并关系，并暂停监测。原始会话日志、导出的 CSV、账号和密钥都会保留。若原始日志已删除，相关历史将无法恢复。</p><div class="actions"><button id="noClear">取消</button><button id="yesClear" class="danger">清除并暂停</button></div>`);
    }
    function read(){
        if(!$('uForm').reportValidity())return false;
        if(view==='orca'){
            const o=c.Orca;
            o.Disabled=!$('detectOrca').checked;
            o.HideTitles=!$('showOrcaTitles').checked;
            o.ManualSync=!$('watchOrca').checked;
            o.DirectoryMode=!$('groupOrca').checked;
            o.Path=$('orcaPath').value.trim();
            if(o.Path&&(!/^~?\/.+/.test(o.Path)||o.Path.includes('..')||o.Path==='~/')){
                $('uProblem').textContent='请填写绝对路径或 ~/ 开头的目录，也可留空自动检测。';return false;
            }
        }else if(view==='source'){
            c.DisableSessions=!$('followSessions').checked;c.SessionTitles=$('showTitles').checked;
            c.Codex=$('cCodex').checked;c.Claude=$('cClaude').checked;c.Paused=!$('uMonitor').checked;
            c.ModelNotify=$('modelNotify').checked;
            c.CodexHomes=[...new Set($('uHomes').value.split('\n').map(x=>x.trim()).filter(Boolean))];
            c.Paths=[...new Set($('uPaths').value.split('\n').map(x=>x.trim()).filter(Boolean))];
            if(c.CodexHomes.length>32||c.Paths.length>32||[...c.CodexHomes,...c.Paths].some(x=>!/^~?\/.+/.test(x)||x.includes('..')||x.length>2048)){
                $('uProblem').textContent='请填写不超过 32 个目录，使用绝对路径或 ~/ 开头的路径。';return false;
            }
        }else{
            if(!readPrice())return false;
            c.Currency=$('currency').value;c.Rate=Number($('rate').value);c.Subscription=Number($('subscription').value);
        }
        return true;
    }
    $('uTabs').onclick=e=>{if(e.target.dataset.do&&read())settings(e.target.dataset.do,true)};
    $('uForm').onsubmit=e=>{e.preventDefault();if(read())save()};
}
$('usageForm').onclick=e=>{
    if(e.target.id==='noClear')settings();
    if(e.target.id==='yesClear'){
        $('usageDialog').close();project=model=tool=session=selectedDay=chat='';send('usageClear');
    }
};


function sessionRow(v){
    const stateLabel={running:'运行中',waiting:'等待输入',recent:'最近'}[v.State];
    const when=v.State==='recent'?sessionAge(v.Last):v.Started?'本轮 '+sessionAge(v.Started,true):sessionAge(v.Last);
    const context=sessionContext(v);
    return `<button class="activeRow ${v.State}" data-session-id="${v.ID}" title="${sessionHint(v)}">
      <span class="turnState"><i></i>${stateLabel}</span>
      <span class="turnName"><b>${esc(sessionName(v))}</b><small>${v.ChatTitle?esc(v.ChatTitle):esc(v.Tool)+' · '+(v.Title?esc(v.Name)+' · ':'')+v.ID.slice(0,8)}</small></span>
      <span class="turnModel">${v.Bot?esc(v.Tool)+' · ':''}${esc(sessionModel(v))}</span>
      <span class="turnContext">${context||'—'}</span>
      <span class="turnWhen" data-since="${v.State!=='recent'&&v.Started||0}" data-last="${v.Last}">${when}</span>
      <strong>${v.Tokens?fmt(v.Tokens):'等待计数'}</strong>${icon('chev')}${turnProgress(v)}
    </button>`;
}
function drawSessions(){
    const box=$('liveSessions'),badge=$('mainLiveBadge');
    const enabled=data&&!data.Config.Paused&&!data.Config.DisableSessions;
    const active=enabled?(liveFeed.Active||[]):[],recent=enabled?(liveFeed.Recent||[]):[];
    badge.hidden=!active.length;
    badge.textContent=active.length;
    badge.title=sessionCounts(liveFeed);
    badge.classList.toggle('awaiting',!!liveFeed.Waiting);
    box.hidden=!enabled||page!=='tokens'||!(active.length||recent.length);
    if(box.hidden){box.innerHTML='';return}
    const selected=session?liveMap.get(session):null;
    const list=selected?[selected]:active.concat(showRecent?recent:[]);
    const nav=selected?button('allSessions','所有会话'):recent.length?button('recentSessions',showRecent?'收起最近 ↑':'最近 '+recent.length+' 个 ↓'):'';
    const status=selected?'当前会话':sessionCounts(liveFeed)||'暂无运行中的会话';
    box.innerHTML=`<div class="liveTitle"><h2>${selected?'会话详情':'本机会话'}</h2><span>${status}</span><div class="grow"></div>
      ${list.length?help('上下文占用　 /　时间　 /　会话累计 Token'):''}${nav}</div>
      <div class="sessionRows">${list.map(sessionRow).join('')}</div>`;
}
window.receiveSessions=feed=>{
    const had=liveFeed.Active?.length;
    liveFeed=feed||{};
    liveMap=new Map([...(liveFeed.Active||[]),...(liveFeed.Recent||[])].map(x=>[x.ID,x]));
    if(data&&!data.Rows.length&&had!==liveFeed.Active?.length)render();else drawSessions();
};
$('liveSessions').onclick=e=>{
    const b=e.target.closest('button');
    if(!b)return;
    if(b.dataset.sessionId){window.showLiveSession(b.dataset.sessionId);return}
    if(b.dataset.do==='allSessions'){session='';render();return}
    showRecent=!showRecent;drawSessions();
};
setInterval(()=>{
    if($('liveSessions').hidden)return;
    updateWaitTimes($('liveSessions'));
    for(const el of $('liveSessions').querySelectorAll('[data-last]')){
        const since=+el.dataset.since;
        el.textContent=since?'本轮 '+sessionAge(since,true):sessionAge(+el.dataset.last);
    }
},1000);
})();

