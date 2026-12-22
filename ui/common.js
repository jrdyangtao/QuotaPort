'use strict';
const $=id=>document.getElementById(id);
const sec=()=>Math.floor(Date.now()/1000);
const esc=v=>String(v??'').replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;').replaceAll("'",'&#39;');
const icon=id=>`<svg aria-hidden="true"><use href="#${id}"/></svg>`;
const fmt=n=>Number(n.toFixed(2)).toLocaleString('en-US',{maximumFractionDigits:2});
const pad=n=>String(n).padStart(2,'0');
const weekLabels=['周一','周二','周三','周四','周五','周六','周日'];
const hourRange=h=>pad(h)+':00–'+pad(h+1)+':00';
function localDate(t) {
    const d=new Date(t*1000);
    return `${d.getFullYear()}-${pad(d.getMonth()+1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
const full=t=>t?localDate(t).replace('T',' '):'未提供';
const short=t=>full(t).slice(5).replace('-','/');
const clock=t=>full(t).slice(-5);
function countdown(t) {
    const m=Math.ceil((t-sec())/60);
    if(m<=0)return '已到期';
    if(m<60)return m+' 分钟';
    if(m<1440)return Math.floor(m/60)+' 小时 '+m%60+' 分';
    return Math.floor(m/1440)+' 天 '+Math.floor(m%1440/60)+' 小时';
}
const statuses={unavailable:'暂不可用',active:'正常',rate_limited:'限流',inactive:'停用',disabled:'停用',paused:'暂停',error:'异常',expired:'已过期'};
const live=(r,k)=>!!r[k]&&!r.offline&&!r.problem&&(!r[k].reset||r[k].reset>sec());
const low=r=>['five','week'].some(k=>live(r,k)&&r[k].left<=20);
function cardCount(r){
    if(!r.cards)return null;
    return Math.max(0,r.cards.count-(r.cards.dates||[]).filter(t=>t<=sec()).length);
}

function quotaColor(r,k){
    if(!live(r,k))return 'unknown';
    const left=r[k].left;
    return left===0?'none':left<=20?'low':left<=50?'mid':'good';
}

const uid=r=>r.site?r.site+':'+r.id:String(r.id);
const online=s=>s.at&&!s.error;
const colors={blue:'#5082e6',teal:'#19ab95',purple:'#9871de',amber:'#de9335',rose:'#df6b89',slate:'#8190a8'};
const siteBadge=s=>s?`<span class="badge" title="${esc(s.name)}"><span style="background:${colors[s.color]||colors.blue}"></span>${esc(s.name)}</span>`:'';
const timeLabel=s=>s.at?(s.error?'缓存于 '+short(s.at):'更新于 '+clock(s.at)):'尚未同步';

// The server-side groups are opaque, snapshot-local numbers. Pick a fresh
// value for each metric, even if it comes from a different copy of an account.
let enabledOnly=false,routingOnly=false;
const statisticsMode=()=>routingOnly?'routing':enabledOnly?'enabled':'all';
const statsPayload=mode=>({action:'statistics',enabledOnly:mode!=='all',...(mode==='routing'?{routingOnly:true}:{})});
function includesAccount(r){
    if(!enabledOnly&&!routingOnly)return true;
    if(r.excluded||r.disabled||['disabled','inactive','expired'].includes(r.status)||r.validUntil>0&&r.validUntil<=sec())return false;
    if(!routingOnly)return true;
    if(r.limited||r.status!=='active'||r.retry>sec()||kindOf(r)!=='cpa'&&r.schedulable!==true)return false;
    const windows=[r.five,r.week].filter(Boolean);
    return windows.length>0&&windows.every(w=>w.left>0&&(!w.reset||w.reset>sec()));
}
const kindOf=t=>t?.platform==='cpa'?'cpa':'sub';
const kindName=t=>kindOf(t)==='cpa'?'CPA':'SUB';
const kindTitle=t=>kindOf(t)==='cpa'?'CLIProxyAPI':'Sub2API';
const kindTag=t=>`<span class="kind ${kindOf(t)}Tag">${kindName(t)}</span>`;
const platformScope=s=>s==='@cpa'||s==='@sub';
const matchesScope=(s,scope)=>!scope||s.id===scope||'@'+kindOf(s)===scope;
const platforms=sites=>['sub','cpa'].filter(p=>sites.some(s=>kindOf(s)===p)).map(p=>({id:'@'+p,name:p==='sub'?'Sub2API':'CPA'}));
const cooldown=s=>s.retryAt>sec()?'限流至 '+clock(s.retryAt):'';
function scopedRows(all,site){
    const single=site&&!platformScope(site);
    const rows=all.filter(r=>!site||r.site===site||'@'+kindOf(r)===site).map(r=>({...r,key:(single?r.local:r.group)||uid(r)}));
    const seen=new Set(),duplicates=new Set();
    for(const r of rows){
        if(seen.has(r.key))duplicates.add(r.key);
        seen.add(r.key);
    }
    for(const r of rows)r.shared=duplicates.has(r.key);
    return rows;
}
function aggregate(rows){
    const groups=new Map();
    for(const r of rows){
        r.included={};
        if(r.offline||r.duplicate||!includesAccount(r))continue;
        if(!groups.has(r.key))groups.set(r.key,{});
        const group=groups.get(r.key);
        if(r.problem)continue;
        for(const k of ['five','week','cards']){
            if(k==='cards'?(!r.cards||r.cards.cached):!live(r,k))continue;
            const old=group[k];
            if(!old||(r.sample||0)>(old.sample||0)){
                if(old)old.included[k]=false;
                group[k]=r;r.included[k]=true;
            }
        }
    }
    return Array.from(groups.values(),g=>({five:g.five?.five,week:g.week?.week,cards:g.cards?.cards}));
}
function subtotal(unique,k){
    const good=unique.filter(r=>live(r,k));
    return good.length?fmt(good.reduce((a,r)=>a+r[k].left,0))+'%':'—';
}

const compactTokens=n=>n>=1e9?(+(n/1e9).toFixed(2))+'B':n>=1e6?(+(n/1e6).toFixed(2))+'M':n>=1e3?(+(n/1e3).toFixed(1))+'K':fmt(n);
function tokenPrice(r,c){
    if(r.Total&&r.Missing===r.Total)return '未计价';
    const cny=c.Currency==='CNY',v=r.USD*(cny?c.Rate:1);
    return (cny?'¥':'$')+(v>0&&v<0.01?'<0.01':v.toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:2}))+(r.Missing?' *':'');
}
const tokenChange=(value,prev)=>!prev?'—':(value>prev?'↑ ':value<prev?'↓ ':'')+fmt(Math.abs(value/prev-1)*100)+'%';
const usageColors=['#149d87','#5c7fdf','#956bcd','#e69b42','#499cc3','#d46884'];


function sessionAge(at,elapsed=false){
    const age=Math.max(0,sec()-at);
    if(!at)return '—';
    if(age<60)return elapsed?age+' 秒':'刚刚';
    const n=age<3600?Math.floor(age/60)+' 分钟':age<86400?Math.floor(age/3600)+' 小时':Math.floor(age/86400)+' 天';
    return n+(elapsed?'':'前');
}
function sessionCounts(f){
    return [f?.Running?f.Running+' 运行中':'',f?.Waiting?f.Waiting+' 等待输入':''].filter(Boolean).join(' · ');
}
const sessionName=v=>v.Bot||v.Title||v.Name||'未分类';
const sessionModel=v=>[v.Model+(v.Models>1?' +'+(v.Models-1):''),v.Effort].filter(Boolean).join(' · ');
function sessionContext(v){
    if(!v.Window||!v.Used)return '';
    const ratio=v.Used/v.Window, pct=Math.round(ratio*100);
    const level=ratio>.90?'high':ratio>=.70?'medium':'normal';
    return `<span class="contextMeter" data-level="${level}" title="上下文占用 ${fmt(v.Used)} / ${fmt(v.Window)} Token"><span><i style="width:${Math.min(100,pct)}%"></i></span>${pct}%</span>`;
}
function sessionHint(v){
    return [sessionName(v),v.ChatTitle,v.Tool+' · '+v.Name+' · '+v.ID.slice(0,8),sessionModel(v),v.Tokens?fmt(v.Tokens)+' Token（会话累计）':'等待用量记录','最后活动 '+full(v.Last)].filter(Boolean).map(esc).join('&#10;');
}


// Only the same reading that contributed to the total can trigger a warning
// in this scope. The native timer also runs when the web views are hidden.
let expiringCards={};
const cardDue=r=>r.included?.cards?(expiringCards[uid(r)]||[]).filter(t=>t>sec()):[];
const cardRisk=r=>cardDue(r).length>0;
const dueCount=rows=>rows.reduce((n,r)=>n+cardDue(r).length,0);
const dueText=t=>t-sec()<60?'不足 1 分钟':countdown(t);
let weekOutlook={};
const forecastFor=r=>weekOutlook[uid(r)];
const weekRisk=r=>!!forecastFor(r)?.Level;
const riskCount=rows=>new Set(rows.filter(weekRisk).map(r=>r.key||uid(r))).size;
function weekSummary(a,brief=false){
    const amount=v=>v>0&&v<0.05?'不足 0.1':fmt(Math.round(v*10)/10);
    if(brief){
        switch(a.Level){
            case 'miss':return '周额度预计剩 '+amount(a.Miss)+'%';
            case 'now':return '本窗 5h 需用约 '+amount(a.Need)+'%';
            case 'next':return '下窗开始需抓紧使用';
            case 'check':return '仅余一次 5h 重置';
            case 'last':return '周重置前仅余本窗';
        }
    }
    switch(a.Level){
        case 'miss':return '周额度预计用不完 · 约剩 '+amount(a.Miss)+'%';
        case 'now':return '本窗需用掉约 '+amount(a.Need)+'% 的 5h 总额';
        case 'next':return '下个 5h 窗口开始就需抓紧使用';
        case 'check':return '仅余一次 5h 重置 · 每满窗需用周额 '+amount(a.Required)+'%';
        case 'last':return '周重置前只剩本窗 · 比例采集中';
        default:return a.Source==='learning'?'正在学习窗口比例':'按额度上限估算，仍有机会用完';
    }
}
function weeklyDetail(r){
    const a=forecastFor(r);if(!a||!r.five||!r.week)return '';
    const ratio=a.Source==='manual'?'手动设置':a.Source==='demo'?'演示比例':'根据本账号 '+a.Samples+' 组用量变化估算';
    if(a.WeekLeft===0)return '';
    const detail=a.Rate?`每用完一窗 5h，约消耗周额度 ${fmt(a.Rate)}%（${ratio}）。按满窗计算，最多还能使用约 ${fmt(a.Capacity)}% 的周额度。`:
        a.Level==='miss'?'5h 已用尽，下一次 5h 重置不早于周重置。':'两种额度的换算比例尚不明确。可在「菜单栏与启动」手动设置。';
    return `<div class="weekDetail ${a.Level||'normal'}">
        <strong>${weekSummary(a)}</strong>
        <span>周重置前还有 ${a.Windows} 次 5h 重置 · 5h 余 ${fmt(a.FiveLeft??r.five.left)}% · 7D 余 ${fmt(a.WeekLeft??r.week.left)}%</span>
        <span>${detail}</span></div>`;
}
function turnProgress(v){
    if(v.State==='recent')return '';
    const waiting=v.State==='waiting';
    const action=waiting?(v.WaitingSince?'已等待 '+sessionAge(v.WaitingSince,true):'等待回答'):
        v.Quiet?'已超过 2 分钟无新活动':(v.Activity||'活动未知')+(v.File?' · '+v.File:'');
    const metrics=['工具 '+(v.Calls||0)+' 次',v.Agents?'子任务 '+v.Agents:'',v.TurnTokens?'本轮 +'+compactTokens(v.TurnTokens):'本轮待计数',v.TurnTokens?compactTokens(v.MinuteTokens||0)+' / 分':''].filter(Boolean);
    const fullMetrics=`工具 ${v.Calls||0} 次 · 派发子任务 ${v.Agents||0} 次 · 本轮新增 ${fmt(v.TurnTokens||0)} Token · 近 60 秒 ${fmt(v.MinuteTokens||0)} Token`;
    return `<span class="turnProgress${waiting||v.Quiet?' attention':''}"><span class="activity" ${waiting&&v.WaitingSince?'data-wait="'+v.WaitingSince+'"':''} title="${esc(action)}">${esc(action)}</span><span class="turnMetrics" title="${fullMetrics}">${metrics.join(' · ')}</span></span>`;
}
function updateWaitTimes(root){
    for(const el of root.querySelectorAll('[data-wait]')){
        el.title=el.textContent='已等待 '+sessionAge(+el.dataset.wait,true);
    }
}


// Counts, filters, tooltips and both account views share these rules.
// Multiple reasons for a single account still count as one affected row.
function attentionReasons(r,notes){
    const reasons=[],now=sec();
    const add=(label,detail=label)=>reasons.push({label,detail});
    if(r.offline)add('站点离线','站点离线，正在显示缓存数据');
    if(r.problem)add('读取异常','未计入合计，额度读取失败 · '+r.problem);
    const disabled=r.disabled||['inactive','disabled'].includes(r.status);
    if(disabled)add('账号已停用');
    if(r.schedulable===false||r.status==='paused')add('暂停调度','账号已暂停调度');
    const retry=r.retry>now;
    if(r.limited||r.status==='rate_limited'){
        const label=r.status==='rate_limited'?'账号限流':'额度受限';
        add(label,(r.reason||label)+(retry?' · '+full(r.retry)+' 后重试':''));
    }else if(retry){
        add('等待重试',(kindOf(r)==='cpa'?'CPA 下次重试':'临时限制至')+' · '+full(r.retry));
    }
    if(!['active','inactive','disabled','paused','rate_limited'].includes(r.status)){
        const label=r.status==='expired'?'账号已过期':r.status==='unavailable'?'暂不可用':r.status==='error'?'账号异常':'状态未知';
        add(label,r.reason?label+' · '+r.reason:label);
    }
    // A failed read already explains both unavailable windows.
    if(!r.offline&&!r.problem){
        const missing=[],stale=[];
        for(const [key,label] of [['five','5h'],['week','7D']]){
            if(!r[key])missing.push(label);
            else if(!live(r,key))stale.push(label);
        }
        if(missing.length)add(missing.join('/')+' 缺失','未返回 '+missing.join('、')+' 额度');
        if(stale.length)add(stale.join('/')+' 待刷新',stale.join('、')+' 已到重置时间，请刷新额度');
    }
    const note=notes?.[uid(r)],date=note||r.renew||r.ends;
    if(date&&date<=now+3*86400){
        const past=date<=now;
        if(note)add(past?'备注日期已过':'续期备注临近','手动续期备注'+(past?'已到期':'将在 3 天内到期')+' · '+full(date));
        else if(r.renew)add(past?'续期日已过':'即将续期',(past?'已到续期日':'将在 3 天内续期')+' · '+full(date));
        else add(past?'订阅已到期':'订阅将到期',(past?'订阅已到期':'订阅将在 3 天内到期')+' · '+full(date));
    }
    const due=cardDue(r);
    if(due.length)add('重置卡临期',due.length+' 张重置卡将在 7 天内到期 · 最早 '+full(Math.min(...due)));
    if(weekRisk(r))add('周额度提醒',weekSummary(forecastFor(r)));
    if(r.unknown)add('身份待确认','账号身份信息不完整，可手动关联同一个账号');
    if(r.shared||r.duplicate)add('重复账号','同一账号有多条记录，合计仅取各项最新有效读数');
    return reasons;
}
const needsAttention=(r,notes)=>attentionReasons(r,notes).length>0;
function attentionTag(r,notes){
    const reasons=attentionReasons(r,notes);
    if(!reasons.length)return '';
    const more=reasons.length>1?' +'+(reasons.length-1):'';
    const hint=esc(reasons.map(a=>a.detail).join('\n'));
    const first=reasons[0].label;
    const label=first==='订阅将到期'?'订阅 '+short(r.ends).slice(0,5)+' 到期':
        first==='即将续期'?short(r.renew).slice(0,5)+' 续期':first;
    return `<span class="attentionTag" title="${hint}" aria-label="需关注，${hint}">${warningIcon}${esc(label)}${more}</span>`;
}
function attentionDetail(r,notes){
    const reasons=attentionReasons(r,notes);
    if(!reasons.length)return '';
    return `<section class="attentionDetail"><strong>${warningIcon}关注原因</strong><ul>${reasons.map(a=>'<li>'+esc(a.detail)+'</li>').join('')}</ul></section>`;
}
function siteAttention(rows,notes){
    const lines=[];
    let count=0;
    for(const r of rows){
        const reasons=attentionReasons(r,notes);
        if(!reasons.length)continue;
        count++;
        if(lines.length<6)lines.push(r.name+' · '+reasons.map(a=>a.detail).join('，'));
    }
    if(count>lines.length)lines.push('另有 '+(count-lines.length)+' 个账号，点击「需关注」查看');
    return {count,details:lines.join('\n')};
}
const warningIcon='<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M10.4 4a1.85 1.85 0 0 1 3.2 0l8 14a1.85 1.85 0 0 1-1.6 2.8H4A1.85 1.85 0 0 1 2.4 18zM12 9v4m0 3.6v.2"/></svg>';

function siteHeading(site,all,visible,closed,notes,compact){
    // The local aggregate works on copies. The account detail and card
    // alerts must continue to reflect inclusion in the global totals.
    const local=aggregate(all.map(r=>({...r,key:r.local||uid(r)})));
    const {count:attention,details}=siteAttention(all,notes);
    const hint=`本站有 ${attention} 个账号需关注\n${details}`;
    const error=site.missing?'缺密钥':site.error?'离线':cooldown(site);
    const status=error||(!site.at&&!all.length?'同步中':timeLabel(site));
    const count=all.length===visible?String(visible):visible+'/'+all.length;
    const warn=attention?`<span class="groupAlert" title="${esc(hint)}" aria-label="${esc(hint)}">${warningIcon}${attention}</span>`:'';
    const cards=local.filter(r=>r.cards&&!r.cards.cached);
    const n=cards.reduce((a,r)=>a+cardCount(r),0);
    const sums=['five','week'].map(k=>{
        const total=subtotal(local,k);
        return `<b class="siteAmount${total.length>7?' wide':''}" title="本站 ${k==='five'?'5h':'7d'} 合计 ${total}">${total}</b>`;
    }).join('');
    const label=`${site.name} · ${kindTitle(site)} · ${all.length} 个账号 · ${attention} 个需关注 · ${status}`;
    const title=`${label}${site.error?' · '+site.error:''}${attention?'\n'+details:''}\n按站点独立统计，筛选明细不改变合计`;
    return `<button type="button" class="groupRow grid" data-fold="${esc(site.id)}" aria-expanded="${!closed}" title="${esc(title)}">
        <span class="siteTitle">${icon('chev')}${siteBadge(site)}${kindTag(site)}
        <span class="siteCount">${compact&&error?esc(error==='离线'||error==='缺密钥'?error:'限流'):count+' 个'}</span>${compact?warn:''}</span>
        ${sums}${compact?'':`<span class="siteTime ${error?'bad':''}">${esc(status)}${warn}</span><span class="siteCards">${cards.length?n+' 张':'—'}</span>`}
    </button>`;
}

// The saved set applies to both windows. Searches and warning filters
// get their own temporary layout, so revealing an alert is reversible.
function createQuotaList({host,viewport,toggle,compact,redraw,send}){
    let saved=new Set(),temporary=new Set(),filter='',scopeKey='',ids=[],position=0;
    const folded=()=>filter?temporary:saved;
    function update(keys,collapse){
        for(const id of keys){
            if(collapse)folded().add(id);else folded().delete(id);
        }
        redraw();
        if(!filter)send({action:'foldSites',siteIDs:keys,collapse});
    }
    toggle.onclick=()=>update(ids,ids.some(id=>!folded().has(id)));
    host.addEventListener('click',e=>{
        const b=e.target.closest('[data-fold]');
        if(!b)return;
        const id=b.dataset.fold;
        // If a long section is partly scrolled away, collapse it in place.
        const section=b.parentElement;
        const offset=viewport.getBoundingClientRect().top-section.getBoundingClientRect().top;
        const y=viewport.scrollTop;
        update([id],!folded().has(id));
        if(offset>0)viewport.scrollTop=y-offset;
    });
    return {
        restore(ids){if(ids!==undefined)saved=new Set(ids||[])},
        render({sites,scope,rows,list,key,notes,row,empty,showSites=true}){
            const active=document.activeElement;
            const focus=host.contains(active)?active.dataset:null;
            let y=viewport.scrollTop;
            const changed=scope!==scopeKey;
            if(changed){scopeKey=scope;position=0;y=0}
            if(filter!==key||changed){
                if(!filter&&!changed)position=y;
                filter=key;temporary.clear();
                y=filter?0:position;
            }
            const groups=new Map();
            if(showSites)for(const s of sites){
                if(matchesScope(s,scope))groups.set(s.id,{site:s,all:[],shown:[]});
            }
            const only=groups.size===1?[...groups.values()][0]:null;
            const find=r=>groups.get(r.site)||(!r.site?only:null);
            const extra=[];
            for(const r of rows)find(r)?.all.push(r);
            for(const r of list)(find(r)?.shown||extra).push(r);
            ids=[];
            const parts=[];
            for(const [id,g] of groups){
                if(!g.shown.length&&filter)continue;
                ids.push(id);
                const closed=folded().has(id);
                const contents=closed?'':g.shown.length?g.shown.map(row).join(''):
                    `<div class="groupEmpty">${esc(g.site.error||(!g.site.at?'正在等待站点同步…':'本站暂无 ChatGPT 账号'))}</div>`;
                parts.push(`<section class="siteGroup">${siteHeading(g.site,g.all,g.shown.length,closed,notes,compact)}${contents}</section>`);
            }
            toggle.hidden=!ids.length;
            toggle.textContent=ids.some(id=>!folded().has(id))?'全部收起':'全部展开';
            toggle.title=filter?'仅临时改变匹配站点的展开状态':'展开或收起当前范围内的所有站点';
            const html=parts.join('')+extra.map(row).join('')||empty;
            if(host._quotaHTML!==html){
                host.innerHTML=html;
                host._quotaHTML=html;
                if(focus){
                    const attr=focus.fold!==undefined?'fold':'id';
                    const target=[...host.querySelectorAll('[data-'+attr+']')].find(el=>el.dataset[attr]===focus[attr]);
                    target?.focus({preventScroll:true});
                }
            }
            viewport.scrollTop=y;
        }
    };
}

