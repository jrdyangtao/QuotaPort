;(()=>{
'use strict';
const date=ms=>new Date(ms).toLocaleString('zh-CN',{hour12:false});
const value=v=>esc(v||'未知');
let sessions=[],name=()=>'',limit=12,book={},clearing=false;
function refreshDetails(id,html){
    const host=$(id),open=new Set([...host.querySelectorAll('details[open]')].map(x=>x.dataset.key));
    host.innerHTML=html;
    for(const item of host.querySelectorAll('details'))if(open.has(item.dataset.key))item.open=true;
}
function showSessions(){
    const unknown=r=>(r.Changes||[]).filter(x=>!x.Applied).length;
    const rows=sessions.filter(r=>!$('modelUnexplained').checked||unknown(r));
    $('modelSummary').textContent=sessions.length?`最近 ${sessions.length} 个会话 · ${sessions.filter(unknown).length} 个有原因未知的变化。参数记录不代表模型身份或能力。`:'暂无可识别的 Codex 记录。在用量设置中添加 Codex Home 或恢复监测。';
    refreshDetails('modelSessions',rows.slice(0,limit).map(r=>`<details data-key="${esc(r.Home+r.Session)}">
      <summary><span class="${unknown(r)?'attention':''}">${unknown(r)?unknown(r)+' 项待复核':date(r.At)}</span><b>${esc(name(r.Session)||'会话 '+r.Session.slice(0,8))}</b>　${value(r.Model)} · ${value(r.Effort)} · 窗口 ${value(r.Window)}</summary>
      <p>${date(r.At)} · Home ${value(r.Home)} · 提供方标记 ${value(r.Provider)} · 计量模型 ${value(r.Reported)} · 账号未知</p>
      ${[...(r.Changes||[])].reverse().map(c=>`<div>${date(c.At)}　${esc(c.Field)}　${esc(c.Before)} → ${esc(c.After)}　${c.Applied?'匹配主动设置记录':'原因未知'}</div>`).join('')||'尚未记录参数变化'}
      <p><button data-session-ledger="${esc(r.Session)}">查看该会话用量</button></p></details>`).join(''));
    $('modelMore').hidden=rows.length<=limit;
}
window.renderModels=(data,label)=>{sessions=data?.Models||[];name=label;showSessions()};
$('modelUnexplained').onchange=showSessions;
$('modelMore').onclick=()=>{limit+=30;showSessions()};
$('modelSessions').onclick=e=>{const id=e.target.dataset.sessionLedger;if(id)window.showLiveSession(id)};
const partNames={bank:'数字指纹',art:'鹈鹕骑行 SVG',style:'行为补证',ability:'推理',tool:'工具调用',stream:'流式兼容'};
const transportNames={auto:'自动',chanshui:'Chanshui 兼容 · 0.1.92 请求形态',strict:'原生严格 · v8',codex:'Codex 管理端'};
window.refreshProbeSites=()=>{windowSites();history(book.history||[])};
window.closeProbeForm=()=>{resetWin(true);windowControls()};
$('probeClear').onclick=()=>{
    if(clearing){clearing=false;post({action:'probeClear',probe:{Confirm:true}});return}
    clearing=true;$('probeClear').textContent='再次点击清除全部基线与历史';
    setTimeout(()=>{clearing=false;$('probeClear').textContent='清除检测历史…'},4500);
};
function labelFor(mark){
    const row=mark&&all.find(x=>x.probeMark===mark);
    return row?`${config(row.site)?.name||''} / ${row.name}`:mark?.slice(0,10)||'';
}
function attribution(r){
    if(r.Binding==='codex')return '已指定 CPA 凭据，非独立归属核验 · 缓冲 SSE，不测首字延迟';
    if(r.Binding!=='usage'&&r.Binding!=='dedicated')return '';
    const counts=new Map();
    for(const mark of r.Receipts||[])counts.set(mark,(counts.get(mark)||0)+1);
    const byAccount=[...counts].map(([m,n])=>`${esc(labelFor(m))} × ${n}`).join('、');
    const bill=r.CostReports?`站点实报费用 ${Number(r.Cost||0).toFixed(6)}（${r.CostReports}/${r.Requests}）`:'费用未知';
    return `${r.Binding==='dedicated'?'专组 · 已查到账号记录':'非指定路由 · 逐次用量匹配'} ${r.Receipts?.length||0}/${r.Requests} · ${byAccount||'实际账号未知'} · ${bill}`;
}
function metering(r){
    const part=(n,count)=>count?`${n}（${count} 次报告）`:'未知';
    return `${attribution(r)?attribution(r)+'<br>':''}计量 ${value(r.Usage)}（${r.Metered}/${r.Requests}） · 已报输入 ${r.Input} / 输出 ${r.Output} · 缓存读取 ${part(r.Cached,r.CacheReports)} / 写入 ${part(r.CacheWritten,r.WriteReports)} · 推理 ${part(r.Reasoning,r.ReasoningReports)}`;
}
function bars(rows){
    return (rows||[]).slice(0,5).map((x,i)=>`<div class="nativeBar"><span>${i+1} · ${esc(x.Label)}</span><progress max="1" value="${Number.isFinite(x.Match)?Math.max(0,Math.min(1,x.Match)):0}"></progress><b>${unit(x.Match)}</b></div>`).join('');
}
function nativeEvidence(r){
    const b=r.Bank,n=r.Dimensions;
    if(!b?.Planned||!n)return '';
    const pts=x=>Number.isFinite(x)?(x*100).toFixed(1)+' / 100':'未测或证据不足';
    const stat=b.Decisive>1?`${b.Agree}/${b.Decisive}（${unit(b.Agree/b.Decisive)}）`:'不足两轮，无法比较';
    const detail=(b.Rounds||[]).map((x,i)=>`<div>第 ${i+1} 轮 · ${known(x.Samples)}/3 份有效样本 · ${x.Samples===0?'证据不足':x.Samples===1?'仅单题参考':x.Samples===2&&b.Partial?.Round===i+1&&b.Partial.Reference?'双题参考候选 '+esc(b.Partial.Reference):x.Samples===2?'双题证据不足':'完整样本'} · ${value(x.Verdict)}${x.Leader?` · 领先 ${esc(x.Leader)} ${unit(x.Match)} · 库外 ${unit(x.Unknown)} · 差距 ${(100*x.Gap).toFixed(2)} 个百分点`:''}</div>`).join('');
    const style=b.Supplement;
    return `<section class="nativeEvidence"><b>${n.AccountVerified?'归属已核验':'仅脱敏报告 · 不计账号分'}${n.FingerprintOnly?' · 保留已完成指纹，仅作渠道观察':''}</b> · ${value(n.Engine)} · ${value(b.Version)} · ${esc((b.Digest||'').slice(0,12))}
      <div>数字指纹 ${known(b.Samples)}/${3*b.Planned} · ${b.Candidate&&(!r.Fault||n.FingerprintOnly)?'相似标签 '+esc(b.Candidate):'未判定候选'} · 模型身份匹配（请求标签） ${pts(n.Identity)} · ${value(b.Verdict)}</div>
      <div>推理能力 ${pts(n.Reasoning)}${n.Full||r.Plan?.Parts.some(x=>x.Kind==='ability'&&x.Planned)?` · 已答 ${known(r.Answered)}/3 · 数学 / 排序 / 最短路径：${(r.Results||[]).map(value).join(' / ')}`:r.Plan?' · 未选专项':' · 轻量未测'}</div>
      <div>渠道完整性 ${pts(n.Channel)}${n.Full||r.Plan?.Parts.some(x=>['tool','stream'].includes(x.Kind)&&x.Planned)?` · 已知项通过 ${known(n.ChannelPass)}/${known(n.ChannelChecks)} · 工具 ${value(r.Tool)} / 流式 ${value(r.Stream)} / 计量 ${value(r.Usage)}`:r.Plan?' · 未选专项':' · 轻量未测'}</div>
      <p>有效 ${known(b.Valid)}/${known(b.Planned)} 轮 · 缺失 ${b.Planned-b.Valid} · 可判 ${known(b.Decisive)} · 可判轮一致性 ${stat}</p>${detail}
      ${b.Top?.length?`<p>Top 5 · 有效轮平均匹配度，非身份概率。前两名差距 ${(100*b.Gap).toFixed(2)} 个百分点 · 库外 ${unit(b.Unknown)}</p>${bars(b.Top)}<p>每轮须有 3 份不同的有效样本，严格判定通过、首位 ≥60%、≥次位 3.5 倍且 ≥库外 2 倍；所有轮次均可判且同一标签才接受。</p>`:''}
      ${b.Partial?.Top?.length?`<p>${b.Partial.Samples===1?'单题参考':b.Partial.Reference?'双题参考候选 '+esc(b.Partial.Reference):'双题证据不足'} · 参考 Top 5 · 仅第 ${known(b.Partial.Round)} 轮的 ${known(b.Partial.Samples)}/3 份有效样本。未达到完整轮门槛，不作身份判定或账号计分。库外 ${unit(b.Partial.Unknown)}</p>${bars(b.Partial.Top)}`:''}
      ${style?`<p>${value(style.Version)} · 拒答、格式和不确定性 6 维余弦 · ${value(style.Note)}${style.Top?.length>1?' · 前两名差距 '+(100*(style.Top[0].Match-style.Top[1].Match)).toFixed(2)+' 个百分点':''}</p>${bars(style.Top)}`:''}</section>`;
}
function timing(q){
    const d=q.Timing,frames=(q.Quarantine||[]).map(v=>`隔离 ${value(v.Class)} × ${known(v.Count)} · 首次 #${known(v.First)} / 末次 #${known(v.Last)}`);
    if(d){
        const left=[['目标',d.TargetMS],['批次',d.BatchMS],['用户授权',d.SessionMS],['临时授权',d.KeyMS]].filter(([,v])=>v!=null).map(([k,v])=>`${k} ${known(v)} ms`);
        frames.push(`题初可用：${left.join(' / ')||'未记录'} · 余题与收尾预留 ${known(d.ReserveMS)} ms`);
        for(const x of d.Legs||[]){
            const received=x.Layer==='中继准入'?'':` · ${x.Headers?'已收头':'未收头'} / ${x.FirstByte?'已收正文首字节':'未收正文首字节'}`;
            const h=x.Hop,ms=v=>v==null?'未知':known(v)+' ms';
            if(h&&x.Layer!=='中继准入'){
                const offsets=[['起点',h.BeginMS],['写毕',h.WroteMS],['首网络字节',h.NetworkMS],['完整头',h.HeadersMS],['首正文',h.BodyMS],['最近数据',h.LastMS],['终态',h.TerminalMS],['EOF',h.EOFMS]];
                frames.push(`${value(x.Layer)} · ${value(h.Protocol||'协议未知')} · ${h.Reused==null?'复用未知':h.Reused?'复用连接':'新连接'} · 相对本题：`+offsets.map(([k,v])=>`${k} ${ms(v)}`).join(' / ')+(h.TerminalSource?'（'+esc(h.TerminalSource)+'）':''));
            }
            if(h?.FaultMS!=null){
                const labels={go_header_timeout:'Go 等头超时',os_timeout:'系统网络超时',request_deadline:'请求总截止',linked_abort:'联动中止',user_cancel:'用户主动取消',cancelled:'取消（来源未确认）',network_timeout:'网络超时，来源未知'};
                frames.push(`${value(labels[x.Category]||x.Category)} · ${value(h.ErrorLayer||'层级未知')} ${esc(h.ErrorOp||'')} · 故障 ${ms(h.FaultMS)} · 当时阶段余量 ${ms(h.RemainingMS)} / 等头余量 ${ms(h.HeaderLeftMS)} / 总余量 ${ms(h.TotalLeftMS)}`);
            }
            frames.push(`${value(x.Layer)} · ${value(x.Phase)} · 配置${x.HeadMS?'等头 '+known(x.HeadMS)+' / ':''}总计 ${known(x.TotalMS)} ms${x.HeaderEffectiveMS!=null?' · 等头有效 '+known(x.HeaderEffectiveMS)+' ms（'+value(x.HeaderSource)+'）':''} · 阶段起点 +${known(x.StartMS)} ms，有效上限 ${known(x.EffectiveMS)} ms（${value(x.Source)}）${received}${x.Category?' · '+esc(x.Category):''}${x.RawClass?' / '+esc(x.RawClass):''}`);
        }
    }
    if(q.Subcode==='TIMEOUT'||q.Subcode==='HTTP_TIMEOUT')frames.push((!d?'旧记录未保存有效时限；':'')+'仅能定位观测层，不能据耗时确定网关或上游责任。');
    return frames.length?'<div class="nativeTrace">'+frames.join('<br>')+'</div>':'';
}
function scoreCards(r){
    if(!r.Plan?.Parts)return '';
    const d=r.Dimensions,b=r.Bank,a=r.Art,style=b?.Supplement||r.Plan.Behavior,v=r.NativeCheck;
    const detail={bank:`${known(b?.Samples||0)} 份有效样本 · ${b?.Candidate?'候选 '+esc(b.Candidate):'未判定候选'} · 请求标签匹配 ${d?.Identity!=null?(100*d.Identity).toFixed(1)+' / 100':'证据不足'}`,
        art:`${value(a?.Note||'无安全作品')}${a?.Ref?` <button data-preview-art="${esc(a.Ref)}">安全预览 / 导出</button>`:''}`,
        style:`${value(style?.Note)}${bars(style?.Top)}`,ability:`答对 ${known(r.Passed)} / 已判 ${known(r.Answered)} · ${(r.Results||[]).map(x=>esc(x||'未执行')).join(' / ')}`,
        tool:value(r.Tool),stream:value(r.Stream)};
    const parts=r.Plan.Parts.map(x=>`<section class="nativePart${x.State==='未选'?' muted':''}"><b>${value(partNames[x.Kind])}</b> · ${value(x.State)}${x.Planned?` · 已发 ${known(x.Sent)}/${known(x.Planned)}`:''}${x.Sent?`<div>${Object.hasOwn(detail,x.Kind)?detail[x.Kind]:''}</div>`:''}${x.Note?`<div class="attention">${esc(x.Note)}</div>`:''}</section>`);
    const cost=r.CostReports?`$${Number(r.Cost||0).toFixed(6)}（${known(r.CostReports)}/${known(r.Requests)}${r.CostReports<r.Requests?'，仅已核部分，其余费用未知':''}）`:'费用未知';
    parts.push(`<section class="nativePart"><b>用量与费用</b> · ${v?'精确核验 '+known(v.Passed)+'/'+known(r.Requests):'计量 '+known(r.Metered)+'/'+known(r.Requests)}<div>${cost}</div></section>`);
    parts.push(`<section class="nativePart"><b>调度恢复</b> · ${r.Binding==='window'?value(r.RecoveryFault||r.Recovery):'直连，不涉及调度'}<div>${d?.AccountVerified?'已满足账号核验条件':'独立观察，不计可信账号分'}</div></section>`);
    return `<b>分项成绩卡 · ${r.Plan.Policy==='stop'?'失败立即停止':r.Plan.Policy==='legacy'?'旧方案':'安全时跳过失败项'} · 实发 ${known(r.Requests)} / 计划 ${r.Plan.Parts.reduce((n,x)=>n+Number(x.Planned||0),0)}</b><div class="nativeCards">${parts.join('')}</div>`;
}
$('modelPage').addEventListener('click',e=>{
    const ref=e.target.dataset.previewArt;if(!ref||!book.history?.some(r=>r.Art?.Ref===ref))return;
    const gallery=$('artGallery'),pick=panes[0].pick;pick.value=ref;if(pick.value!==ref)return;
    gallery.open=true;pick.onchange();gallery.scrollIntoView({block:'center'});
});

function diagnostics(r){
    const names={bank:'数字',style:'行为补证',ability:'推理',stream:'流式验证',tool:'工具',art:'绘图',numbers:'数字偏好',behavior:'选择',token:'分词',cache:'缓存'};
    const rows=(r.Steps||[]).map((q,i)=>{
        const meter=q.Meter==='已校验'?`输入 ${known(q.Input)} / 输出 ${known(q.Output)}${q.Reasoning!=null?'（推理 '+known(q.Reasoning)+'）':''}`:`计量 ${value(q.Meter)} · 不等于免费`;
        const ev=q.Events?Object.entries(q.Events).map(([k,n])=>esc(k)+'×'+known(n)).join(' / '):'';
        const stream=[q.InputShape?esc(q.InputShape)+' / '+esc(q.CapField)+' · store:false':'',q.Requested?'请求 '+esc(q.Requested):'',q.Format?'实际 '+esc(q.Format):'',q.Subcode?'子码 '+esc(q.Subcode):'',q.Phase?'阶段 '+esc(q.Phase):'',q.Terminal?'终态 '+esc(q.Terminal):'',ev?'事件 '+ev:'',q.Indexes?.length?'索引 '+esc(q.Indexes.join(',')):'',q.Disconnect?'断流':q.EOF?'EOF':q.Format==='SSE'&&q.Phase?'未观察到 EOF':'',q.StreamError?'流内错误 '+esc(q.StreamError):''].filter(Boolean).join(' · ');
        const rd=q.Diagnostics,st=rd?.Stages||{},stageNames={received:'已收到',not_received:'未收到',not_received_before_deadline:'截止前未收到',not_started:'未开始',headers_only:'仅收到响应头',interrupted:'正文中断',complete:'已完成',cancelled:'已取消',uncertain:'不确定',effective:'有效截止'};
        const stage=(k,label)=>{const x=st[k];if(!x)return '';return `${label} ${esc(stageNames[x.State]||x.State||'未知')}${x.ElapsedMS!=null?' '+known(x.ElapsedMS)+' ms':''}${x.Source?'（'+esc(x.Source)+'）':''}`};
        const response=[stage('header_wait','等头'),stage('first_byte','头后首正文'),stage('body_read','读正文'),stage('total_deadline','总截止'),stage('usage_pending','用量待入库'),stage('usage_unmatched','用量未匹配')].filter(Boolean).join(' · ');
        const uncertainty=rd?.Uncertainty?.length?'<br><span class="attention">'+rd.Uncertainty.map(esc).join(' · ')+'</span>':'';
        return `<li><b>${esc(names[q.Kind]||'请求')}</b> · ${value(q.State)} · ${known(q.Millis)} ms · HTTP ${q.HTTP?known(q.HTTP):'未知'} ${esc(q.Format||'')}${q.HeaderMS!=null?' · 响应头 '+known(q.HeaderMS)+' ms · 正文首字节 '+(q.BodyMS==null?'未收到':known(q.BodyMS)+' ms'):q.HTTP===0&&q.HeaderMS==null?' · 本机未收到响应头':''} · ${meter} · 上限 ${known(q.Limit)} · ${value(q.Attribution)}${response?'<br>'+response:''}${rd?.DeadlineSource?'<br>有效截止来源 '+esc(rd.DeadlineSource)+' · 实际 '+known(rd.ActualMS)+' ms':''}${stream?'<br>'+stream:''}${q.Sample?'<br>'+esc(q.Sample):''}${q.Problem?'<br>'+esc(q.Problem):''}${uncertainty}${timing(q)}</li>`;
    }).join('');
    const versions=r.Build?`<p>构建 ${esc(r.Build)} · 传输 ${value(transportNames[r.Strategy]||r.Strategy)} / ${value(r.FormatMode)} · 分类器 ${value(r.Classifier||'未用')} · 库 ${value(r.Bank?.Version||'未用')}</p>`:'';
    return `${versions}${scoreCards(r)}${r.FirstIssue?'<p class="attention">首个异常 · '+esc(r.FirstIssue)+'</p>':''}${rows?'<ol class="stepList">'+rows+'</ol>':r.Bank?'<p>旧记录或请求前中止，未记录逐题诊断，不能据此回推失败原因。</p>':''}${r.Art?'<p>绘图 · '+value(r.Art.Note)+' · 不参与评分</p>':''}`;
}
function entry(r){
    if(r.SelfTest)return `<div class="evidence"><b>${date(r.At)}　${esc(r.Fault||'管理自检通过')}</b> · ${r.Requests?'已调用测试':'仅预检'}</div>`;
    const f=r.Features||{},bpe=!r.Vocabulary||!f.Tokenizer?'未知':`${esc(r.Vocabulary)} · ${r.Expected.join('/')===f.Delta.join('/')?'吻合':'不吻合'}（期望 ${esc(r.Expected.join('/'))}）`;
    const fault=r.Incomplete||r.Fault==='已取消'?esc(r.Fault):r.Fault?'渠道异常 · '+esc(r.Fault):'无已知传输错误';
    const hint=r.Fault==='HTTP 401'?'请核对本次是否填写本站推理 Key、网关前缀，以及代理是否传递 Bearer 认证。':r.Fault==='连接失败或请求超时'?'旧记录无法区分超时阶段，请核对网关耗时和日志。':'';
    if(r.Plan)return `<div class="evidence"><b>${date(r.At)} · 原生分项</b> ${esc(r.Fault||'')}<div>${metering(r)}</div>${diagnostics(r)}${nativeEvidence(r)}</div>`;
    if(r.Art&&!r.Bank)return `<div class="evidence"><b>${date(r.At)} · 绘图专项</b> ${esc(r.Fault||'')}<div>${metering(r)}</div>${diagnostics(r)}</div>`;
    if(r.Bank){
        const b=r.Bank,prob=x=>(100*x).toFixed(2)+'%';
        const scores=!b.Planned&&!r.Fault&&b.Samples===3&&b.Probability>0?` · 最高分 ${prob(b.Probability)} · 库外 ${prob(b.Unknown)}`:'';
        return `<div class="evidence"><b>${date(r.At)}　${r.Fault?fault+(r.Dimensions?.Identity!=null?' · 仅展示已完成项':' · 未评分'):value(b.Verdict)}</b> ${esc(hint)}
          <div>${value(b.Version)} · 有效 ${b.Samples}/${3*(b.Planned||1)}${(!r.Fault||r.Dimensions?.FingerprintOnly)&&b.Candidate?' · 相似标签 '+esc(b.Candidate):''}${scores}</div>
          <div>${metering(r)}</div>${diagnostics(r)}${nativeEvidence(r)}</div>`;
    }
    return `<div class="evidence"><b>${date(r.At)}　${r.Fault?fault:r.Reference?'基线样本':`参考 ${r.Baseline}/3`}</b> ${esc(hint)}
      <div>身份：${value(r.Identity)}${r.ReviewIdentity?'（复核再现）':''}　能力：${value(r.Ability)}${r.ReviewAbility?'（复核再现）':''}</div>
      <div>数字分布：${value(r.Numbers)} · 行为选择：${value(r.Behavior)} · 分词差分：${value(r.Tokens)}</div>
      <div>十区间频数 ${f.Numeric?esc(f.Histogram.join(' / ')):'未知'} · 选择位型 ${f.Behavior?esc(Number(f.Choices).toString(2).padStart(12,'0')):'未知'}</div>
      <div>输入差分 ${f.Tokenizer?esc(f.Delta.join('/')):'未知'} · 本地 BPE ${bpe}</div>
      <div>${r.Binding==='dedicated'&&!r.Fault&&r.Answered===3?`可验题答对 ${r.Passed}/3 · `:''}数学 / 排序逻辑 / 最短路径：${esc(r.Results.join(' / '))}　工具 ${value(r.Tool)} · 流式 ${value(r.Stream)}</div>
      <div>${metering(r)} · ${value(r.Cache)}</div>${diagnostics(r)}</div>`;
}
// Stable, live maintenance window selections never rely on the dashboard order.
let scan=null,winSignature='';
const ws=()=>config($('winSite').value),wcpa=()=>ws()?.platform==='cpa',we=()=>$('winEngine').value;
const wchecks=()=>[...$('winAccounts').querySelectorAll('input:checked')].map(x=>x.value);
const wsection=()=>[...$('winCustom').querySelectorAll('input:checked')].map(x=>x.value);
const wplain=()=>ws()?.root?.startsWith('http:');
const guardSections=['fingerprint','injection','tools','tokenizer'];
const winSections={fingerprint:'指纹',injection:'注入',cache:'缓存',tools:'工具',web:'联网',tokenizer:'分词',identity_signals:'物理信号',knowledge:'知识',token_inflation:'计量',gpt_official:'GPT 协议',iq:'推理',vision:'识图'};
$('winCustom').innerHTML=Object.entries(winSections).map(([k,v])=>`<label><input type="checkbox" value="${k}">${v}</label>`).join('');
let refreshAfter=0,seq=0,loading=false,discovery=null,selectedBefore=[],priorGroup=0,refreshTimer,modelTimer,review='',mfa=false;
const groupID=()=>wcpa()?0:Number($('winGroup').value);
const signed=()=>discovery?.Authorized&&Date.now()<discovery.Until;
const locked=()=>book.busy||book.blocked||book.pending;
function dropReview(){
    if($('winConfirm').open)$('winConfirm').close();review='';$('winExtend').checked=$('winDrawConsent').checked=$('winTerms').checked=$('winPublic').checked=false;
}
function clearLogin(){
    $('winEraseBox').hidden=$('winLoginBox').hidden=true;$('winRemember').checked=false;$('winDestination').textContent='';for(const id of ['winEmail','winPassword','winOTP'])$(id).value='';mfa=false;
}
function clearScope(){
    clearTimeout(refreshTimer);clearTimeout(modelTimer);dropReview();refreshAfter=0;scan=null;discovery=null;loading=false;seq++;
    $('winAccounts').replaceChildren();$('winPool').hidden=true;$('winSecret').value='';$('winSnapshot').textContent='';
    $('winCandidates').replaceChildren(new Option('自定义精确 ID',''));$('winModelNote').textContent='';
}
// A completed window or explicit recovery consumes the entire ticket. Only
// refresh the still-visible selection; never restore checks, keys or consent.
function consumeWindow(){ if($('winMode').value==='solo')$('winMode').value='fast';$('winLease').value='10';$('winAutoRead').checked=$('winAutoVerify').checked=false;$('winPelican').checked=false;
    $('winDrawConsent').checked=false;clearScope();clearLogin();selectedBefore=[];priorGroup=0;
    if(ws()&&!$('winForm').hidden)refreshAfter=seq;
    windowControls();
}
function resetWin(clear=false){
    dropReview();if(!clear)return;stopEditing();
    if(loading||discovery||mfa)post({action:'windowDismiss'});
    clearScope();clearLogin();$('winPlain').checked=false;$('winGroup').replaceChildren(new Option('选择站点后自动读取',''));selectedBefore=[];priorGroup=0;
}
function windowSites(){
    const sites=(prefs.sites||[]).filter(s=>!s.disabled&&!demo),sig=JSON.stringify(sites.map(s=>[s.id,s.platform,s.name,s.root,s.manage,s.manageRoute,s.httpConsent,station(s.id)?.version]));
    if(sig===winSignature)return;winSignature=sig;
    const old=$('winSite').value;$('winSite').replaceChildren(new Option('选择已连接站点',''),...sites.map(s=>new Option(`${s.name} · ${s.platform==='cpa'?'CPA':'Sub2API'}`,s.id)));
    if(sites.some(s=>s.id===old))$('winSite').value=old;resetWin(true);windowControls();
    if(ws()&&!$('winForm').hidden)browse();
}
// The backend owns the question revision. A start message carries its ID only.
const isQuick=()=>we()==='quick';
const question=()=>(book.questions||[]).find(q=>q.ID===$('quickPick').value);
const nonStreamQuick=()=>$('winProtocol').value==='responses'&&$('quickNonStream').checked;
const quickProtocol=(proto,q)=>proto==='responses'?(q.NonStream?'Responses · 请求 JSON':'Responses · 请求流式'):'Chat Completions';
const quickCount=()=>Number($('quickBox').querySelector('input[name=quickN]:checked')?.value);
const matchName=k=>({contains:'包含关键词',exact:'完全一致',plain:'忽略标点、表情及空白',any:'任一关键词',regex:'正则表达式'})[k]||'未知';
let editingQuestion=null,questionSignature='',savingQuestion=false;
function stopEditing(){
    editingQuestion=null;$('quickEditor').hidden=true;
    $('quickText').value=$('quickName').value=$('quickExpected').value='';
    $('quickDelete').textContent='删除';
}
function syncQuestions(){
    const list=book.questions||[],select=$('quickPick'),sig=JSON.stringify(list.map(x=>x.Revision));
    if(questionSignature!==sig||savingQuestion){
        const old=select.value;
        questionSignature=sig;
        select.replaceChildren(...list.map(x=>new Option(x.Name+(x.ID==='dingdong-v1'?' · 内置':''),x.ID)));
        const choice=savingQuestion&&book.quickSelected||old;
        if(list.some(q=>q.ID===choice))select.value=choice;
        if(savingQuestion&&book.quickSelected)stopEditing();
        savingQuestion=false;
    }
    $('quickNote').textContent=book.quickNote||'';
}
function editQuick(q){
    dropReview();editingQuestion=q||{};
    $('quickEditor').hidden=false;
    $('quickText').value=q?.Prompt||'';$('quickName').value=q?.Name||'';
    $('quickExpected').value=q?.Expected||'';$('quickMode').value=q?.Mode||'contains';
    windowControls();$('quickName').focus();
}
$('quickAdd').onclick=()=>editQuick(null);
$('quickEdit').onclick=()=>editQuick(question());
$('quickDiscard').onclick=()=>{stopEditing();windowControls()};
function changeQuestion(action,q){
    if(locked()||savingQuestion||book.quickBlocked)return;
    dropReview();savingQuestion=true;
    post({action,probe:{Confirm:true,Question:q}});
}
$('quickSave').onclick=()=>{
    if(!editingQuestion)return;
    changeQuestion('quickSave',{ID:editingQuestion.ID||'',Revision:editingQuestion.Revision||'',Name:$('quickName').value.trim(),Mode:$('quickMode').value,Prompt:$('quickText').value,Expected:$('quickExpected').value});
};
$('quickDelete').onclick=()=>{
    const q=question();if(!q||q.ID==='dingdong-v1')return;
    const btn=$('quickDelete');
    if(btn.textContent==='删除'){
        btn.textContent='确认删除此题';
        setTimeout(()=>btn.textContent='删除',4500);
    }else changeQuestion('quickDelete',{ID:q.ID,Revision:q.Revision});
};
function quickControls(n){
    const on=isQuick(),q=question();
    $('quickBox').hidden=!on;
    $('quickTransport').hidden=$('winProtocol').value!=='responses';
    for(const id of ['winPingBox','winModeBox','winChanshuiTimes','winChanshuiKey'])$(id).hidden=on;
    for(const id of ['winAutoRead','winAutoVerify','winConcurrency','winPelican','winReadSec','winDrawing','winVerify','winWorkers'])$(id).closest('label').hidden=on;
    if(!on)return;
    $('winGuardBox').hidden=$('winHostBox').hidden=$('winLimitBox').hidden=$('winCustom').hidden=true;
    $('winPing').disabled=true;
    const busy=!!locked()||savingQuestion||!!book.quickBlocked;
    $('quickEdit').hidden=$('quickDelete').hidden=!q||q.ID==='dingdong-v1';
    $('quickEdit').disabled=$('quickDelete').disabled=$('quickAdd').disabled=busy||!!editingQuestion;
    $('quickPick').disabled=!!editingQuestion||!!book.busy;
    $('quickSave').disabled=busy||['quickName','quickText','quickExpected'].some(id=>!$(id).value.trim());
    $('quickHint').textContent=({any:'每行填写一个关键词，任意一个出现即命中。',regex:'使用 Go 正则语法，不支持回溯引用或空匹配。',plain:'去掉标点、表情符号及空白后比较全文。',exact:'逐字比较全文，保留空格和标点。'})[$('quickMode').value]||'最终回复连续包含预期答案即命中。';
    $('quickPrompt').textContent=q?.Prompt||'请选择题目';
    $('quickRule').textContent='本机匹配 · '+matchName(q?.Mode);
    $('quickAnswer').textContent=q?.Expected||'';
    $('quickEstimate').textContent=`${n} 个账号 × ${quickCount()} 次 · 共 ${n*quickCount()} 次请求`;
    $('winServiceNote').textContent='直连所选站点，不经过 Chanshui。每次独立提问，仅匹配最终可见回复。命中不能证明模型身份，未命中不会自动停用账号。';
}
function quickOptions(Times){
    const q=question();
    return {Engine:'quick',API:'quick',Group:groupID(),Limit:quickCount(),
        Times:{Request:Times.Request,Normal:Times.Normal,...(wcpa()?{}:{Lease:Times.Lease})},
        Quick:{ID:q?.ID,Revision:q?.Revision,Effort:$('quickEffort').value,...(nonStreamQuick()?{NonStream:true}:{})}};
}
function showBatchKey(n,minutes){
    if(wcpa())return;
    const line=document.createElement('span');
    line.className='batchKey';
    const title=document.createElement('strong');
    title.textContent=n>1?`${n} 个账号共用 1 把临时 Key`:'本批创建 1 把临时 Key';
    const detail=document.createElement('span');
    detail.textContent=`整批授权上限 $${Number($('winQuota').value).toFixed(2)} · 有效期 ${minutes} 分钟 · 不续签`;
    line.append(title,detail);
    if(n>1){
        const note=document.createElement('small');
        const slow=!isQuick()&&(n-1)*61+15>=minutes*60;
        note.textContent=slow?'当前有效期不足以完成全部提交，请延长或分批检测。':
            isQuick()?'切换账号不重置额度和有效期，整批结束后删除。':'Chanshui 提交间隔至少 61 秒，等待计入有效期。';
        if(slow)note.className='attention';
        if(we()==='public')note.textContent+='官网会收到同一把 Key，每次启用时均可使用剩余额度。';
        line.append(note);
    }
    $('winBudget').prepend(line);
}
function quickConfirm(input,names){
    const o=input.Window,t=o.Times,q=question(),n=names.length;
    $('winScope').textContent=[ws().name+' · '+ws().root,wcpa()?'CPA 独立实例':$('winGroup').selectedOptions[0].text,
        `${input.Model} · ${quickProtocol(input.Protocol,o.Quick)} · ${o.Quick.Effort} · 每账号 ${o.Limit} 次`,
        `快速检测 · ${q.Name} · ${matchName(q.Mode)}`,`仅发送以下问题给本站\n${q.Prompt}`,
        `每次暂停同池其他 ${scan.Members.length-1} 个可用账号，所选目标如下`,...names].join('\n');
    $('winBudget').textContent=`共 ${n*o.Limit} 次独立付费请求，单次输出上限 2,048 Token（含推理）。每请求 ${t.Request} 秒，每账号最多 ${Math.min(wcpa()?8:30,t.Normal)} 分钟。`+
        (wcpa()?'CPA 使用本站推理 Key，费用以账单为准。':'额度或时间不足会停止。')+
        '回复在本机加密保存，清除检测历史时删除。取消后停止后续请求并恢复调度，已发送的请求可能计费。';
}


function winOptions(){
    const solo=$('winMode').value==='solo',custom=solo||$('winMode').value==='custom',remote=we()==='public';
    const Times={Request:+$('winRequest').value,Normal:+$('winNormal').value,Drawing:+$('winDrawing').value,Read:+$('winReadSec').value,AutoRead:$('winAutoRead').checked};
    if(!wcpa())Object.assign(Times,{Lease:+$('winLease').value,Verify:+$('winVerify').value,Workers:+$('winWorkers').value,AutoVerify:$('winAutoVerify').checked});
    if(isQuick())return quickOptions(Times);
    return {Engine:we(),Address:remote?'https://chanshui.dev':$('winHost').value.trim(),Times,Preset:solo?'custom':$('winMode').value,
        API:custom?'v1':'web',Concurrency:custom?0:Number($('winConcurrency').value),Pelican:solo||$('winPelican').checked,
        Group:groupID(),Transfer:false,Sections:solo?['pelican']:custom?wsection():[],Limit:remote&&!wcpa()?100:Number($('winLimit').value)};
}
function winInput(){return {Site:$('winSite').value,Model:$('winModel').value.trim(),Protocol:$('winProtocol').value,PlainHTTP:$('winPlain').checked,Browse:{Seq:seq,Root:ws()?.root},Window:winOptions()}}
function readProblem(){
    if(book.busy)return '正在执行任务，请等待完成或取消';if(book.pending)return '有待恢复项，请先紧急恢复';if(book.blocked)return '请先处理检测历史权限';
    const s=ws();if(!s)return '请先选择站点';
    if(wcpa()?!s.manage:!s.manageRoute)return wcpa()?'请在站点设置允许 CPA 账号管理':'请在站点设置允许 Sub2API 调度管理';
    if(wplain()&&!$('winPlain').checked)return '请先确认本站 HTTP 明文风险';
    return '';
}
function browse(action='windowBrowse',checkGuard=false){
    if(readProblem()){windowControls();return}
    const group=groupID(),s=ws(),credentials={};
    if(action==='windowLogin')Object.assign(credentials,{Email:$('winEmail').value.trim(),Password:$('winPassword').value,Remember:$('winRemember').checked});
    if(action==='windowSavedLogin'||action==='windowEraseLogin'){
        if(!discovery?.Remembered||loading||mfa)return;
        credentials.Previous=discovery.Seq;
    }
    if(action==='windowOTP')credentials.OTP=$('winOTP').value;
    if(scan){selectedBefore=wchecks();priorGroup=scan.Group}
    clearScope();clearLogin();loading=true;
    const probe={Site:s.id,PlainHTTP:$('winPlain').checked,Window:{Group:group},Browse:{Seq:seq,Root:s.root,...credentials}};
    if(wcpa()){probe.Model=$('winModel').value.trim();if(checkGuard)probe.Browse.CheckGuard=true}
    post({action,probe});windowControls();
}
function applyBrowse(r){
    if(!loading||!r||r.Seq!==seq||r.Site!==$('winSite').value)return;
    loading=false;discovery=r;
    if(!wcpa()&&groupID()&&groupID()!==r.Group)$('winModel').value=isQuick()?'gpt-6.3-astra':'';
    const groups=r.Groups||[],models=r.Models||[];
    $('winGroup').replaceChildren(new Option(groups.length?'请选择分组':'暂无可用分组',''),...groups.map(g=>new Option(`${g.Name} · #${g.ID}`,String(g.ID))));
    if(r.Group)$('winGroup').value=String(r.Group);
    $('winCandidates').replaceChildren(new Option('自定义精确 ID',''),...models.map(m=>new Option(m,m)));
    if(models.includes($('winModel').value))$('winCandidates').value=$('winModel').value;
    $('winModelNote').textContent=r.ModelNote||(models.length?'候选来自站点配置，不保证每个账号都可用。':'');
    mfa=!!r.MFA;if(mfa)showLogin();
    const v=r.Preview;
    if(v&&v.Site===r.Site&&v.Group===groupID()&&(!wcpa()||v.Model===$('winModel').value.trim())){
        scan=v;renderPool(priorGroup===v.Group?selectedBefore:[]);
    }
    selectedBefore=[];priorGroup=0;
    if(scan||r.Authorized){
        const until=Math.min(scan?scan.At+300000:Infinity,r.Authorized?r.Until:Infinity);
        refreshTimer=setTimeout(()=>{dropReview();windowControls();if(!locked()&&!$('winForm').hidden&&!document.hidden&&$('winLoginBox').hidden&&$('winEraseBox').hidden)browse()},Math.max(10,until-Date.now()+10));
    }
}
function renderPool(keep){
    if(!scan)return;
    const records=scan.Members||[],model=$('winModel').value.trim();$('winPool').hidden=false;
    $('winAccounts').innerHTML=records.map(m=>{
        const q=question();
        const prev=[...(book.history||[])].reverse().find(r=>r.Binding==='window'&&(isQuick()?r.Quick&&r.Quick.Revision===q?.Revision&&r.Quick.Effort===$('quickEffort').value&&!!r.Quick.NonStream===nonStreamQuick()&&r.Quick.Group===groupID()&&r.Quick.Planned===quickCount():!r.Quick)&&r.Target===m.Mark&&r.Model===model&&r.Protocol===$('winProtocol').value);
        const state=prev?.Quick?quickState(prev):!prev||!prev.Requests?'未测':!verified(prev)?'渠道异常 / 待核验':prev.Audit?.Suspect||prev.Bank?.Candidate&&prev.Bank.Candidate!==model?'模型疑点':prev.Audit?`${prev.Audit.Score}/${prev.Audit.Max}`:'已测';
        return `<label class="probeTarget"><input type="checkbox" ${keep.includes(m.Mark)?'checked':''} value="${esc(m.Mark)}" data-new="${!!m.New}" data-untested="${state==='未测'}" data-issue="${!!prev?.Fault||state==='模型疑点'||!!prev?.Quick&&quickIssue(prev)}"> ${esc(m.Name)} · ${esc(m.Mark.slice(0,10))} · ${m.New?'新增 · ':''}${esc(state)}</label>`;
    }).join('')||'当前池无可用账号，请检查状态或切换分组';
}
function showLogin(){
    $('winEraseBox').hidden=true;$('winLoginBox').hidden=false;$('winCredentials').hidden=$('winRememberBox').hidden=mfa;$('winOTPBox').hidden=!mfa;
    $('winDestination').textContent=mfa?`仅向 ${ws().root} 提交本次动态验证码，不保存验证码。`:
        `仅向 ${ws().root} 提交本站邮箱和密码。勾选后，完整登录成功才会保存${discovery?.Remembered?'并替换已记住的账号和密码':''}；不勾选仅临时登录，不修改本地加密库。`;
    $(mfa?'winOTP':'winEmail').focus();windowControls();
}
function localAddress(raw){try{const u=new URL(raw);return ['http:','https:'].includes(u.protocol)&&!u.username&&!u.password&&!u.search&&!u.hash&&u.pathname==='/'&&!!u.port&&/^(?:localhost|127(?:\.\d{1,3}){3}|\[::1\])$/.test(u.hostname)}catch{return false}}
function windowControls(){
    const s=ws(),cpa=wcpa(),pub=$('winEngine').querySelector('[value=public]');const guard=!!(cpa&&discovery?.GuardReady&&scan?.Scope&&scan.Model===$('winModel').value.trim()&&Date.now()-scan.At<300000);
    pub.disabled=!!s&&(!s.root.startsWith('https:')||cpa&&!guard);
    const remote=we()==='public',restricted=cpa&&remote;
    if(restricted&&$('winMode').value!=='custom'){
        $('winMode').value='custom';for(const item of $('winCustom').querySelectorAll('input'))item.checked=item.value==='fingerprint';
    }
    const solo=$('winMode').value==='solo';if(restricted||solo)$('winPelican').checked=solo;
    $('winSubTimes').hidden=cpa;
    const input=winInput(),opt=input.Window,n=wchecks().length,quota=Number($('winQuota').value),read=readProblem(),r=discovery;
    $('winConcurrency').disabled=opt.API==='v1';$('winPelican').disabled=restricted||solo;$('winExtendBox').hidden=cpa||!(opt.Times.Lease>10);$('winDrawingBox').hidden=!opt.Pelican;
    $('winServiceNote').textContent=(solo?'仅发送 pelican 板块，另建付费任务，不复测其他板块、不评分。':'')+(opt.API==='v1'?'自定义使用 v1，不支持指定并发，由服务调度。':'Web 接口：并发只作用于同一账号的单次检测，账号始终串行。')+
        (restricted?' CPA 官网限安全板块，不支持并发设置和绘图。':'')+
        (remote?' 官网将接收网关与短效授权；Web 报告和作品可能公开。':' 本地仅连接同机回环服务，需要允许回环转发；请在高级设置中指定端口。')+
        (remote&&pub.disabled?' 当前站点未满足公网保护条件，请核验组件或手动选择本地。':'');
    for(const option of $('winMode').options)option.disabled=cpa&&remote&&option.value!=='custom';
    for(const item of $('winCustom').querySelectorAll('input'))item.disabled=cpa&&remote&&!guardSections.includes(item.value);
    $('winGuardBox').hidden=!cpa;$('winGuardTerms').hidden=!cpa;
    $('winGuard').disabled=!cpa||!!read||loading||!s.root.startsWith('https://')||!input.Model;
    $('winGuardNote').textContent=!cpa?'':!s.root.startsWith('https://')?'内网或 HTTP 不支持公网，请用本地。':r?.GuardNote||'公网需独立 v8、公网 HTTPS 和同源限时组件。选模型后核验，仅访问本站，不提交任务。';
    $('winGroupBox').hidden=$('winQuotaBox').hidden=cpa;$('winPlainBox').hidden=!wplain();$('winRoot').textContent=s?`${s.root}${remote&&cpa?'/qp-audit':''}/v1/${input.Protocol==='chat'?'chat/completions':'responses'} · ${cpa?'CPA 仅限独立实例，公网须核验限时组件':'普通池 · 暂停调度会影响账号所在的其他分组'}`:'请先选择站点。';
    $('winCPAKey').hidden=!cpa||remote;$('winHostBox').hidden=remote;$('winLimitBox').hidden=remote&&!cpa;$('winCustom').hidden=solo||opt.Preset!=='custom';$('winPublicBox').hidden=!remote;
    $('winOpen').disabled=!!locked()&&$('winForm').hidden;$('winPending').hidden=!book.pending||book.busy;if(!book.pending)$('winRenew').value='';$('winRecover').disabled=!!book.busy;$('winCancel').hidden=!book.busy||!!book.area&&book.area!=='window';
    $('winRead').disabled=!!(read||loading);$('winRead').textContent=loading?'正在读取…':cpa?'刷新账号与模型':'刷新分组和账号';
    $('winSnapshot').textContent=read||(loading?'正在核验范围，未开始检测':r?.Problem||(scan?`${date(scan.At)} · 可选 ${scan.Members?.length||0} · 跳过 ${scan.Skipped||0} · 5 分钟有效`:r?.Groups?.length?'请选择分组':cpa?'请选择或填写精确模型':'请刷新范围'));
    $('winChecks').textContent=[r?.AdminNote,r?.UserNote].filter(Boolean).join(' · ');$('winCheckAdmin').disabled=$('winCheckUser').disabled=mfa;
    $('winAuth').hidden=!s||cpa||!!read||loading;
    const saved=r?.Remembered,editing=!$('winLoginBox').hidden,erasing=!$('winEraseBox').hidden;
    $('winAuthState').textContent=r?.Notice||(signed()?`已授权 ${r.ActiveEmail||'本站用户'} · 已核对可绑定分组`:'可先只读选账号；开始前需登录本站用户以申请和回收临时 Key。');
    $('winSignIn').hidden=editing||erasing;$('winSignIn').textContent=saved?'更换账号或密码…':signed()?'重新授权…':'登录本站…';
    $('winForget').hidden=!signed()||editing||erasing;
    $('winSaved').hidden=!saved||editing;$('winSavedLabel').textContent=saved?`本机已记住 ${saved} · ${s.root}`:'';
    $('winUseSaved').hidden=$('winErase').hidden=erasing;$('winUseSaved').textContent=signed()?'用已记住的账号重新授权':'使用已记住的账号登录';
    $('winLoginNote').hidden=!r?.LoginNote;$('winLoginNote').textContent=r?.LoginNote||'';
    const missing=mfa?!/^\d{6}$/.test($('winOTP').value):!$('winEmail').value.trim()||!$('winEmail').validity.valid||!$('winPassword').value;
    $('winLogin').disabled=missing||!!read||loading;$('winLoginWhy').textContent=missing?(mfa?'请输入六位动态码':'请填写有效邮箱和密码'):'';
    const custom=opt.Preset==='custom'&&!opt.Sections.length,host=!isQuick()&&!remote&&!localAddress(opt.Address);
    const pingIssue=book.busy?'请等待任务结束或取消':custom?'请选择自定义板块':host?'请输入回环服务地址及端口':'';
    $('winPing').disabled=!!pingIssue;$('winPing').textContent=remote?'测试官网连接':'测试本机连接';
    $('winPingWhy').textContent=pingIssue||(remote?'点击仅向 chanshui.dev 查询元数据和 Web 公钥；不传站点、模型或 Key。':'仅检查本机服务与强度，无需登录或选择账号。');
    $('winPingFix').hidden=!pingIssue;$('winPingFix').onclick=()=>focusWin(book.busy?'winCancel':custom?'winCustom':'winHost');
    quickControls(n);
    const issues=[];
    if(read)issues.push([read,book.busy?'winCancel':book.pending?'winRecover':book.blocked?'probeClear':!s?'winSite':wplain()&&!input.PlainHTTP?'winPlain':'winSettings']);
    else if(loading)issues.push(['正在读取，请稍候','winSite']);
    else {
        if(r?.Problem)issues.push([r.Problem,'winRead']);
        else if(!cpa&&!opt.Group)issues.push(['选择分组',r?.Groups?.length?'winGroup':'winRead']);
        if(!/^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,95}$/.test(input.Model)||/sk-|bearer|apikey|:\/\//i.test(input.Model))issues.push(['填写精确模型','winModel']);
        if(isQuick()&&(editingQuestion||!question()||savingQuestion))issues.push(['请先保存或选择题目','quickPick']);
        if(!['public','local','quick'].includes(we()))issues.push(['请重新选择检测服务','winEngine']);
        if(remote&&pub.disabled)issues.push(['公网需要 HTTPS 和适用的保护组件，请核验或手动选本地',cpa?'winGuard':'winEngine']);
        for(const id of ['winRequest','winNormal',...(isQuick()?[]:['winDrawing','winReadSec']),...(cpa?[]:isQuick()?['winLease']:['winLease','winVerify','winWorkers'])]){
            const el=$(id);if(!el.value||!el.validity.valid||!Number.isInteger(+el.value))issues.push([`请核对${el.parentNode.textContent}`,id]);
        }
        if(opt.API==='web'&&(!Number.isInteger(opt.Concurrency)||opt.Concurrency<1||opt.Concurrency>32))issues.push(['并发须为 1–32 的整数','winConcurrency']);
        if(host||custom)issues.push([pingIssue,host?'winHost':'winCustom']);
        if(!r?.Problem&&(cpa||opt.Group)&&(!scan||!scan.Scope||Date.now()-scan.At>=300000||scan.Group!==opt.Group||scan.Site!==input.Site||cpa&&scan.Model!==input.Model))issues.push(['刷新账号范围','winRead']);
        else if(scan&&(!n||n>20))issues.push([scan.Members?.length?'勾选 1–20 个账号':'无可用账号，请刷新或换组',scan.Members?.length?'winAccounts':'winRead']);
        if(cpa&&remote&&(!guard||opt.Preset!=='custom'||opt.Sections.some(k=>!guardSections.includes(k))))issues.push(['公网组件仅支持自定义指纹、注入、工具和分词','winMode']);
        if(cpa&&!remote&&$('winSecret').value.length<8)issues.push(['填写本站推理 Key','winSecret']);
        if(!cpa&&!signed())issues.push(['登录本站用户',mfa?'winOTP':saved&&!editing&&!erasing?'winUseSaved':'winSignIn']);
        if(!cpa&&!(quota>=.01&&quota<=10&&$('winQuota').validity.valid))issues.push(['整批额度须为 $0.01–10，最多两位小数','winQuota']);
        if(!Number.isInteger(opt.Limit)||opt.Limit<1||opt.Limit>100)issues.push(['转发上限须为 1–100 整数','winLimit']);
    }
    $('winRun').disabled=!!issues.length;$('winRun').textContent=`开始检测 ${n} 个账号`;
    $('winWhy').textContent=issues.map(x=>x[0]).join(' · ')||'下一步核对范围与费用，确认前不会推理或停流。';
    $('winFix').hidden=!issues.length;$('winFix').onclick=()=>focusWin(issues[0][1]);
    if($('winConfirm').open&&(issues.length||review!==reviewKey()))dropReview();
    const extend=opt.Times.Lease>10&&!$('winExtend').checked,terms=!$('winTerms').checked,draw=opt.Pelican&&!$('winDrawConsent').checked,transfer=remote&&!$('winPublic').checked;
    $('winSubmit').disabled=!!issues.length||terms||draw||transfer||extend||!review;$('winSubmitWhy').textContent=terms?'请确认费用、停流及恢复授权':draw?'请单独确认绘图费用':transfer?'请单独确认公网传输':extend?'请单独确认延长临时 Key':'';
}
function focusWin(id){
    if(id==='winSignIn'){showLogin();return}
    if(id==='winSettings'){window.openPreferences();return}
    const el=$(id),advanced=el.closest('details');if(advanced)advanced.open=true;
    el.scrollIntoView({block:'center'});(el.querySelector('input')||el).focus();
}
function reviewKey(){return JSON.stringify([winInput(),wchecks(),scan?.Scope,$('winQuota').value])}
$('winFilters').onclick=e=>{$('winDrawConsent').checked=false;const mode=e.target.dataset.win;if(!mode)return;for(const x of $('winAccounts').querySelectorAll('input'))x.checked=mode==='all'||x.dataset[mode]==='true';dropReview();windowControls()};
$('winForm').oninput=e=>{
    const id=e.target.id;
    if(['winTerms','winPublic','winDrawConsent','winExtend'].includes(id)){windowControls();return}
    if(['winSite','winEngine','winMode'].includes(id))$('winPelican').checked=false;
    dropReview();
    if(id==='winEngine'){stopEditing();if(isQuick()&&!$('winModel').value.trim())$('winModel').value='gpt-6.3-astra'}
    if(['quickPick','quickEffort','quickNonStream','winEngine'].includes(id)||e.target.name==='quickN'){
        $('quickDelete').textContent='删除';renderPool(wchecks());
    }
    if(id==='winPlain'&&wplain()&&$('winPlain').checked&&selectedBefore.length&&!scan&&!loading){
        browse();return;
    }
    if(id==='winSite'||id==='winPlain'){
        const trust=id==='winPlain'&&$('winPlain').checked;resetWin(true);$('winPlain').checked=trust;
        if(id==='winSite')$('winModel').value=isQuick()?'gpt-6.3-astra':'';browse();return;
    }
    if(id==='winGroup'){$('winModel').value=isQuick()?'gpt-6.3-astra':'';browse();return}
    if(id==='winCandidates'){$('winModel').value=$('winCandidates').value;if(!$('winModel').value)$('winModel').focus()}
    if(id==='winModel')$('winCandidates').value=discovery?.Models?.includes($('winModel').value)?$('winModel').value:'';
    if(id==='winModel'||id==='winCandidates'){
        if(wcpa()){
            clearTimeout(modelTimer);if(loading){seq++;loading=false;post({action:'windowDismiss'})}
            scan=null;$('winPool').hidden=true;$('winAccounts').replaceChildren();$('winSecret').value='';
            modelTimer=setTimeout(()=>browse(),450);
        }else renderPool(wchecks());
    }else if(id==='winProtocol')renderPool(wchecks());
    if(id==='winEngine'&&wcpa()&&we()==='public'){$('winMode').value='custom';for(const item of $('winCustom').querySelectorAll('input'))item.checked=item.value==='fingerprint'}
    if(['winEngine','winHost'].includes(id))$('winSecret').value='';
    if(id==='winEngine'&&isQuick()&&wcpa()&&scan?.Model!==$('winModel').value.trim()){browse();return}
    windowControls();
};
$('winOpen').onclick=()=>{const open=$('winForm').hidden;windowSites();$('winForm').hidden=!open;$('winOpen').textContent=open?'收起':'选择站点与账号…';if(!open)resetWin(true);else if(ws())browse();windowControls()};
$('winGuard').onclick=()=>browse('windowBrowse',true);
$('winCheckAdmin').onclick=()=>browse('windowCheckAdmin');$('winCheckUser').onclick=()=>browse('windowCheckUser');
$('winRead').onclick=()=>browse();$('winSettings').onclick=()=>{clearLogin();window.openPreferences()};
$('winUseSaved').onclick=()=>browse('windowSavedLogin');
$('winErase').onclick=()=>{dropReview();$('winEraseBox').hidden=false;windowControls()};
$('winEraseNo').onclick=()=>{$('winEraseBox').hidden=true;windowControls()};
$('winEraseYes').onclick=()=>{if(!$('winEraseBox').hidden)browse('windowEraseLogin')};
$('winSignIn').onclick=showLogin;$('winLoginCancel').onclick=()=>{const otp=mfa;clearLogin();if(otp)browse();windowControls()};
$('winLogin').onclick=()=>{if(!$('winLogin').disabled)browse(mfa?'windowOTP':'windowLogin')};$('winForget').onclick=()=>browse('windowForget');
$('winPing').onclick=()=>{const {Engine,Address,Preset,Sections,API,Concurrency,Pelican}=winOptions();post({action:'windowPing',probe:{Window:{Engine,Address,Preset,Sections,API,Concurrency,Pelican,Metadata:true}}})};
$('winRun').onclick=()=>{
    windowControls();if($('winRun').disabled)return;
    dropReview();clearLogin();const input=winInput(),o=input.Window,marks=wchecks(),n=marks.length;
    const names=scan.Members.filter(m=>marks.includes(m.Mark)).map(m=>`${m.Name} · ${m.Mark.slice(0,10)}`);
    if(isQuick())quickConfirm(input,names);
    else {
    $('winScope').textContent=[`${ws().name} · ${ws().root}`,wcpa()?'CPA 独立实例':$('winGroup').selectedOptions[0].text,`${input.Model} · ${$('winProtocol').selectedOptions[0].text}`,`${$('winEngine').selectedOptions[0].text} · ${$('winMode').selectedOptions[0].text} · ${o.API==='web'?'Web 单次并发 '+o.Concurrency:'v1 服务自行调度（不支持指定并发）'} · ${o.Pelican?'画鹈鹕':'不绘图'} ${o.Sections.join(' / ')}`,o.Address,`检测 ${n} 个账号，每次暂停同池其他 ${scan.Members.length-1} 个可用账号：`,...names].filter(Boolean).join('\n');
    $('winBudget').textContent=`${we()==='public'&&!wcpa()?'官网直连，次数与模型限制依赖第三方':`整轮最多 ${n*o.Limit} 次转发，每次输出上限 32,768 Token`}。${wcpa()?`${we()==='public'?`组件每账号最多 ${o.Limit} 次转发，单次请求体 ≤2 MiB。`:''}CPA 按实际 Token 扣费，无美元硬上限。`:'额度或时间不足会停止。'}`;
    $('winBudget').textContent+=` 账号串行；${o.Pelican?'启用绘图，可能增加费用。':''}${o.API==='web'?'Web 报告、模型和作品可能进入服务历史及图集。':'v1 不进入公共报告流。'}取消会撤权恢复，但不能撤回已发内容或保证远程任务停止。`;
    const t=o.Times,minutes=Math.min(wcpa()?8:30,o.Pelican?t.Drawing:t.Normal),batch=Math.min(180,Math.ceil(n*(minutes+6+((t.Verify||300)+t.Read)/60+(t.AutoRead?3:0)+(t.AutoVerify?t.Verify/60:0))));
    $('winBudget').textContent+=` 每请求 ${t.Request} 秒，账号 ${minutes} 分钟，批次最多 ${batch} 分钟；每次读取 ${t.Read} 秒。${wcpa()?'CPA 授权仍受 8 分钟上限约束。':`核费 ${t.Verify} 秒，并发 ${t.Workers}，${t.AutoVerify?'额外自动复核一次':'无额外自动复核'}。`}会话与授权以先到为准，预留恢复时间。${t.AutoRead?'恢复后自动只读续取最多 6 轮 / 3 分钟。':'不自动续取。'}`;
    }
    showBatchKey(n,o.Times.Lease);
    review=reviewKey();$('winConfirm').showModal();windowControls();
};
$('winBack').onclick=dropReview;$('winConfirm').oncancel=dropReview;
$('winSubmit').onclick=()=>{
    windowControls();if(!$('winConfirm').open||$('winSubmit').disabled||review!==reviewKey())return;
    const probe=winInput();probe.Window.Times.Extend=probe.Window.Times.Lease>10&&$('winExtend').checked;Object.assign(probe,{Confirm:true,Accounts:wchecks()});Object.assign(probe.Window,{Drained:true,Billing:true,Scope:scan.Scope,DrawConsent:probe.Window.Pelican&&$('winDrawConsent').checked,Transfer:we()==='public'&&$('winPublic').checked});
    if(wcpa()){if(we()==='public')probe.Window.GuardConsent=$('winPublic').checked;else probe.Secret=$('winSecret').value}else probe.Window.Quota=Number($('winQuota').value);
    consumeWindow();post({action:'windowStart',probe});
};
$('winCancel').onclick=()=>post({action:'probeCancel'});$('winRecover').onclick=()=>{const UserToken=$('winRenew').value;$('winRenew').value='';consumeWindow();post({action:'windowRecover',probe:{Window:{UserToken}}})};
for(const x of ['Copy','Docs','Source'])$('win'+x).onclick=()=>post({action:'audit'+x});
window.auditCopied=ok=>$('winCopyResult').textContent=ok?' 已复制，不含站点或密钥':' 复制失败';
const verifyNames={unknown:'归属或费用未知',complete:'完全核验',partial:'部分核验',mixed:'混号或非本轮请求',missing:'缺少用量',permission:'权限或原站点异常',fields:'字段缺失或冲突',duplicate:'重复或不唯一',interrupted:'核验中止',unverified:'未核验'};
function verified(r){return (!r.Dimensions||r.Dimensions.AccountVerified===true)&&!r.Incomplete&&!r.RecoveryFault&&(!r.NativeCheck||r.NativeCheck.State==='complete'&&r.NativeCheck.Passed===r.Requests&&['已撤权并恢复','已停用批次 Key 并恢复调度'].includes(r.Recovery))&&!!r.Account&&r.Account===r.Target&&!r.Fault&&r.Requests>0&&r.Receipts?.length===r.Requests&&r.Receipts.every(x=>x===r.Target)&&(!r.Audit?.Document||r.Audit.Verification?.State==='complete'&&r.Audit.Verification.Passed===r.Requests)}
function auditText(r){if(r.Quick)return quickState(r);if(!verified(r))return '未归入账号 · 不评分';if(r.Audit?.Max)return `${r.Audit.Suspect?'模型疑点 · ':''}${r.Audit.Mode==='ability'?'能力':'渠道'} ${r.Audit.Score}/${r.Audit.Max}`;return r.Bank?.Verdict||'未评分'}
const known=n=>Number.isFinite(n)&&n>=0?String(n):'未知';
const unit=n=>Number.isFinite(n)&&n>=0&&n<=1?`${Number((n*100).toPrecision(6))}%`:'未知';
function fingerprintLine(r){if(r.Plan&&!r.Bank)return r.Plan.Parts.filter(x=>x.Planned).map(x=>partNames[x.Kind]+' '+x.State).join(' · ');if(r.Audit?.Sections?.length===1&&r.Audit.Sections[0]==='pelican')return '仅画鹈鹕 · 不评分';if(r.Art&&!r.Bank&&!r.Audit)return '绘图专项 · 不评分';if(r.Bank?.Planned)return `${r.Model} → ${r.Bank.Candidate&&(!r.Fault||r.Dimensions?.FingerprintOnly)?r.Bank.Candidate:'未判定候选'} · ${auditText(r)}`;const f=r.Audit?.Document?.Fingerprint;if(!f)return r.Audit?'旧记录 · 无独立报告':auditText(r);const top=f.top_model;return `声称 ${r.Model} → 最接近 ${top||'未知'} · ${!top?'关系未知':top===r.Model?'名称一致':'名称不同'}${f.low_confidence===true?' · 证据偏弱':''}`}
function fingerprintDetails(r){
    const d=r.Audit.Document,f=d.Fingerprint||{},numeric=f.basis==='numeric',behavior=f.basis==='behavioral',results=f.results||[],evidence=f.evidence||[];
    const metric=numeric?`数字指纹 · 库内候选权重 ${unit(f.top_prob)}`:behavior?`行为指纹 · 余弦相似度 ${unit(f.top_similarity)}`:'归因方法及分值未知';
    const ranks=results.map((c,i)=>`<li>${esc(c.model||'未知')} · ${numeric?'库内权重 '+unit(c.probability)+' · JS 相似度 '+unit(c.similarity):behavior?'余弦相似度 '+unit(c.similarity):'指标未知'}</li>`).join('');
    return `<section class="auditFp"><b>${esc(fingerprintLine(r))}</b><div>${metric} · 有效样本 ${known(f.used_outputs)} · 请求 ${known(f.requests)} · 最低样本 ${known(f.sample_min)}</div>
    <p>${numeric?'数字权重仅在参考库候选间归一化，JS 相似度比较数字分布。':behavior?'相似度衡量行为特征接近程度，不是概率。':''}百分比由 0–1 换算。只比较名称，不推断别名、真实身份或账号。${f.low_confidence==null?'未提供置信标记。':''}</p>
    <details data-key="rank-${esc(r.Audit.Ref)}"><summary>候选排名与证据 · ${results.length} 个候选</summary>${ranks?`<ol>${ranks}</ol>`:'未返回候选排名'}
    <div>按服务返回顺序 · 指纹库版本未知 · 参考训练样本 ${known(f.reference?.training_samples)} · 评分规则 ${esc(d.Scoring||'未知')}（不是库版本）</div>
    ${evidence.map((e,i)=>`<div>样本 ${i+1} · ${e.usable==null?'可用性未知':e.usable?'有效':'未采用'} · 解析数 ${known(e.parsed_count)} / 期望 ${known(e.expected_count)}</div>`).join('')||'无逐样本证据'}</details></section>`;
}
const auditSections={...winSections,thinking:'思维链',deepseek_official:'DeepSeek 协议',kimi_kvv:'Kimi 协议',strictness:'协议校验',deep:'深度体检',forcecache:'强制缓存',integrity:'完整性',anticheat:'反作弊',capability:'能力',usage:'第三方计量',total:'总分',timing:'时间',pelican:'绘图',hidden:'隐藏信号'};
const sectionTitle=k=>Object.hasOwn(auditSections,k)?auditSections[k]:k||'未知';
function scoreDetails(score,title,ref){
    if(!score)return '';const valid=score.Max>0&&Number.isFinite(score.Score)&&score.Score>=0&&score.Score<=score.Max;
    return `<details data-key="${esc(ref+title)}"><summary>${esc(title)} · ${valid?`${score.Score}/${score.Max} 分`:'总分未知'}</summary>${(score.Parts||[]).map(p=>{
        const desc=p.Applicable===false?'不适用 / 跳过':!p.Applicable||!p.Known||!Number.isFinite(p.Points)||p.Points<0||!(p.max_points>0)||p.Points>p.max_points?'未知':`${p.Points}/${p.max_points} 分 · 加权贡献 ${known(p.Contribution)} 分`;
        return `<div>${esc(sectionTitle(p.Key))} · ${desc}</div>`;
    }).join('')||(score.iq_score!=null||score.vision_score!=null?`推理 ${known(score.iq_score)} 分 · 识图 ${known(score.vision_score)} 分 · 精读 ${known(score.vision_read)}/${known(score.vision_read_max)}`:'未返回分项')}</details>`;
}
function drawingDetails(a){
    if(!a.Pelican)return '';
    const d=a.Drawing||{},flag=x=>x===true?'是':x===false?'否':'未知',status={queued:'排队',running:'执行中',done:'探针完成',skipped:'已跳过',failed:'失败',error:'错误',invalid_svg:'SVG 无效',blocked:'被拦截',ok:'已产出'};
    return `<div class="auditDrawing"><b>鹈鹕绘图 · ${esc(status[d.Stage]||'状态未知')} / ${esc(status[d.Status]||'结果未知')}</b><br>截断：${flag(d.Truncated)} · 停止原因：${esc(d.Stop||'未知')} · 含 SVG：${flag(d.SVG)}<br>源码 ${known(d.Bytes)} B · 耗时 ${known(d.MS)} ms · 输出 ${known(d.Tokens)} Token · K 线绑定：${esc(d.KLine||'未知')}</div>`;
}
function auditEntry(r){
    const a=r.Audit,d=a.Document,v=a.Verification||{},ref=esc(a.Ref||''),n=known(d.Requests),state=verifyNames[v.State]||'未核验',cpa=r.Platform==='cpa',retry=v.RetryUntil>Date.now()/1000&&!book.busy&&!book.pending&&!book.blocked;
    const resume=a.ReadUntil>Date.now()/1000&&!book.busy&&!book.pending&&!book.blocked;
    const mode=d.Total?.Mode==='channel'?'渠道':d.Total?.Mode==='ability'?'能力':'模式未知';
    const btn=(id,label)=>`<button data-audit="${id}">${label}</button>`;
    return `<div class="evidence auditEntry" data-ref="${ref}">${fingerprintDetails(r)}
    <div>${date(r.At)} · ${r.Engine==='embedded'?esc(r.Build)+' · '+esc(r.Strategy):a.Public?'官方公网 Chanshui':'本机 Chanshui'} · ${esc(a.Profile)}${a.API?' · '+(a.API==='web'?'Web 请求并发 '+known(a.Concurrency):'v1 并发由服务决定')+(a.Pelican?' · 已请求画鹈鹕':' · 未选绘图'):''} · ${esc(d.Status==='done'?'报告完成':d.Status||'状态未知')} · 完成 ${known(a.Completed)}/${known(a.Total)} 项</div>
    <p>第三方汇总 · 请求 ${n} 次 · 输入含缓存 ${known(d.Input)} / 输出 ${known(d.Output)} Token（缓存读 ${known(d.CacheRead)}、写 ${known(d.CacheWrite)}）</p>
    <div class="${verified(r)?'':'attention'}"><b>账号核验 · ${esc(state)}</b> · ${esc(auditText(r))}</div>
    <div>${cpa?'CPA 追踪与成功计数':'Sub2API 已有用量'} · ${v.Listed?(cpa?'实际查到 ':'账单 ')+known(v.Found):'未取得有效列表'} · 逐条检查 ${known(v.Checked)} · 通过 ${known(v.Passed)}/${n} ${!v.Checked&&!verified(r)?'· 首条核验前中止或未开始':''}</div>
    ${v.TokenRows?`<div>已核验计量 · ${known(v.TokenRows)} 条 · 站点输入 ${known(v.Input)} / 输出 ${known(v.Output)} · 缓存读 ${known(v.CacheRead)} / 建立 ${known(v.CacheWrite)} Token</div>`:'<div>站点 Token 计量未知</div>'}
    <div>${r.CostReports?`已核对 ${known(r.CostReports)} 条${v.State==='complete'&&r.CostReports===d.Requests?'费用合计':'费用小计'} $${Number(r.Cost).toFixed(6)}`:'费用未知'}${v.State==='complete'&&r.CostReports>0&&r.CostReports===d.Requests?'':' · 总额未知'}${!verified(r)?' · 未通过不代表零请求或零账单':''} ${esc(r.Fault||'')}</div>
    ${retry?`<div>原站点只读复核至 ${date(v.RetryUntil*1000)} · 不补发推理、不建 Key、不改调度。</div>`:''}
    ${drawingDetails(a)}${a.ReadNote?`<p class="attention">${esc(a.ReadNote)}</p>`:''}
    ${resume?`<p>原任务只读续取至 ${date(a.ReadUntil*1000)}，仅向原服务 GET，绝不重提任务或补账号分。</p>`:''}
    ${r.Art?`<p>${esc(r.Art.Note)} ${r.Art.Ref?`<button data-preview-art="${esc(r.Art.Ref)}">查看净化作品</button>`:''}</p>`:''}
    ${scoreDetails(d.Total,'第三方总分 · '+mode,ref)}${scoreDetails(d.Capability,'独立能力评估',ref)}
    <div>已选：${esc((d.Selected||a.Sections||[]).map(sectionTitle).join('、')||'未知')} · 跳过：${esc((d.Skipped||[]).map(sectionTitle).join('、')||'未报告')}</div>
    <p>报告创建 ${esc(d.Created||'未知')} · ${r.Engine==='embedded'?'进程已结束，无外部链接':'原站过期 '+(d.Expires?date(d.Expires*1000):'未知')} · 本地副本随历史保留，最多 100 条。原文、自由文本和敏感字段已移除。</p>
    ${ref?`<div class="auditActions">${btn('auditRead','离线查看完整脱敏 JSON')}${btn('auditJSON','导出 JSON')}${btn('auditMD','导出 Markdown')}${r.Engine!=='embedded'&&(!d.Expires||d.Expires>Date.now()/1000)?btn('auditOpen','在浏览器打开原报告…'):''}${resume?btn('auditResume','仅续取报告 / 本人作品…'):''}${retry?btn('auditVerify','仅复核已有用量…'):''}</div><div class="auditFeedback" role="status"></div><div class="auditSections"></div><pre class="auditRaw" hidden></pre>`:'本地完整报告未保存'}</div>`;
}
function recoveryLine(r){
    if(r.RecoveryFault)return `<p class="attention restoreAlert"><b>撤权或恢复异常 · 请先检查紧急恢复</b><br>${esc(r.RecoveryFault)}</p>`;
    return r.Recovery?`<p>恢复状态 · ${esc(r.Recovery)}</p>`:'';
}
function nativeCheck(r){
    const v=r.NativeCheck,active=v.RetryUntil>Date.now()/1000&&v.Ref&&!book.busy&&!book.blocked;
    const state=!v.Attempted?'未执行核验':verifyNames[v.State]||'未知';
    const cost=r.CostReports?`已核对 ${known(r.CostReports)} 条费用合计 $${Number(r.Cost||0).toFixed(6)}`:'费用未知';
    return `<div class="nativeCheck" data-ref="${esc(v.Ref||'')}">
    <b>Sub2API · 账号用量核验：${esc(state)}</b> · 尝试转发 ${known(r.Requests)} 次 · ${v.Attempted?'逐条核查 '+known(v.Checked)+' 次':'未发起用量查询'} · 精确匹配 ${known(v.Passed)}/${known(r.Requests)}
    <div>${cost}${r.CostReports===r.Requests&&r.Requests?'':' · 未匹配或缺报部分费用未知，不等于免费'}</div>
    ${active?`<p>加密绑定有效至 ${date(v.RetryUntil*1000)}。仅查询既有用量，不发推理、不建 Key、不改调度、不补分。</p>${book.pending?'请先恢复':`<button data-native="nativeReview">只读复核用量…</button>`} <button data-native="nativeForget">清除复核绑定…</button>`:''}</div>`;
}
$('probeHistory').addEventListener('click',e=>{
    const btn=e.target.closest('[data-native]');if(!btn||book.busy||book.blocked)return;
    const ref=btn.closest('.nativeCheck').dataset.ref,action=btn.dataset.native;
    const v=book.history?.find(r=>r.NativeCheck?.Ref===ref)?.NativeCheck;
    if(!v||v.RetryUntil<=Date.now()/1000||action==='nativeReview'&&book.pending)return;
    const plain=action==='nativeReview'&&!!v.Plain;
    if(btn.dataset.ready!=='yes'){
        const label=btn.textContent;btn.textContent=action==='nativeForget'?'确认清除绑定，保留历史':plain?'确认明文 HTTP 传输管理凭据并只读查询原站':'确认只读查询原站用量';btn.dataset.ready='yes';
        setTimeout(()=>{btn.textContent=label;delete btn.dataset.ready},6500);return;
    }
    delete btn.dataset.ready;post({action,probe:{ReportRef:ref,Confirm:true,PlainHTTP:plain}});
});
function windowEntry(r){if(r.Audit?.Document)return recoveryLine(r)+auditEntry(r);return `<div class="evidence"><b>${date(r.At)}　${esc(auditText(r))}</b> ${esc(r.Fault||'')}${recoveryLine(r)}${r.NativeCheck?nativeCheck(r):`<div>${verified(r)?'已核验实际账号':'未核验'} · ${r.Platform==='cpa'?'CPA 追踪与计数':'Sub2API 请求、Key 与用量'} ${r.Receipts?.length||0}/${known(r.Requests)} · ${r.CostReports?'已报 $'+Number(r.Cost).toFixed(6):'费用未知'}</div>`}${r.Audit?`<p>旧记录未保存完整报告，不能恢复候选、补分或重新核验。回执数不等于账单数。</p><div>${esc(r.Audit.Profile)} · 完成 ${known(r.Audit.Completed)}/${known(r.Audit.Total)} 项 · 第三方已报输入 ${known(r.Input)} / 输出 ${known(r.Output)}</div><div>${(r.Audit.Parts||[]).map(p=>`${esc(sectionTitle(p.Key))} ${known(p.Points)}/${known(p.max_points)}`).join(' · ')}</div>`:''}${diagnostics(r)}${r.Bank?.Planned?nativeEvidence(r):r.Bank&&!r.Fault?`<div>原生指纹 ${known(r.Bank.Samples)}/3 · ${esc(r.Bank.Candidate||'无候选')}</div>`:''}</div>`}
function winHistory(key,rows){const r=rows[0],trend=rows.slice(0,30).reverse().map(x=>{const n=!verified(x)?null:x.Audit?.Max?x.Audit.Score:x.Dimensions?x.Dimensions.Identity==null?null:x.Dimensions.Identity*100:x.Bank?.Probability!=null?x.Bank.Probability*100:null;return `<i class="${n==null?'gap':''}" title="${esc(date(x.At)+' · '+auditText(x))}" style="height:${n==null?2:3+Number(n)*.32}px"></i>`}).join('');return `<details data-key="${esc(key)}"><summary><b>${rows.some(x=>x.RecoveryFault)?'<strong class="attention">恢复异常 · </strong>':''}${esc(fingerprintLine(r))}</b><span>${esc(r.Model)} · ${esc(r.Protocol)} · ${esc(r.Engine)} · ${verified(r)?'已核验 '+esc(labelFor(r.Account)):'预定目标 '+esc(labelFor(r.Target))+'（未归属）'} · ${r.NativeCheck?.Attempted?'用量精确匹配 '+known(r.NativeCheck.Passed)+'/'+known(r.Requests)+' · ':''}${r.Audit?esc(auditText(r))+' · ':''}${rows.length} 次</span></summary><p>左早右新，灰线未评分。渠道分、能力分、原生请求标签匹配度均不证明真实模型身份。</p><div class="probeTrend">${trend}</div>${rows.map(windowEntry).join('')}</details>`}
$('probeHistory').addEventListener('click',e=>{
    const btn=e.target.closest('[data-audit]');if(!btn)return;const row=btn.closest('.auditEntry'),ref=row.dataset.ref,action=btn.dataset.audit;
    const a=book.history?.find(r=>r.Audit?.Ref===ref)?.Audit;if(!a)return;
    const pre=row.querySelector('.auditRaw');if(action==='auditRead'&&!pre.hidden){pre.hidden=true;pre.textContent='';row.querySelector('.auditSections').replaceChildren();btn.textContent='离线查看完整脱敏 JSON';return}
    const plain=action==='auditVerify'&&!!a.Verification?.Plain;
    if(['auditVerify','auditOpen','auditResume'].includes(action)&&btn.dataset.ready!=='yes'){
        const label=btn.textContent;btn.textContent=action==='auditResume'?'确认仅向原服务 GET，不重测':action==='auditOpen'?'确认打开原站（敏感链接会进入浏览器记录）':plain?'确认明文 HTTP 传输管理凭据并只读查询原站':'确认只读查询原站点用量';btn.dataset.ready='yes';setTimeout(()=>{btn.textContent=label;delete btn.dataset.ready},6500);return;
    }
    delete btn.dataset.ready;post({action,probe:{ReportRef:ref,Confirm:true,PlainHTTP:plain}});
});
window.auditResponse=(ref,message,data)=>{
    const row=[...document.querySelectorAll('.auditEntry')].find(x=>x.dataset.ref===ref);if(!row)return;
    row.querySelector('.auditFeedback').textContent=message;
    if(data){
        const sections=row.querySelector('.auditSections');sections.replaceChildren();
        for(const [key,body] of Object.entries({probes:data.probes,...data.verdict})){
            if(body==null||typeof body!=='object')continue;
            const detail=document.createElement('details'),title=document.createElement('summary'),content=document.createElement('pre');
            title.textContent=key==='probes'?'探针进度与耗时':sectionTitle(key);detail.append(title,content);sections.append(detail);
            detail.ontoggle=()=>{content.textContent=detail.open?JSON.stringify(body,null,2):''};
        }
        const pre=row.querySelector('.auditRaw');pre.textContent=JSON.stringify(data,null,2);pre.hidden=false;row.querySelector('[data-audit="auditRead"]').textContent='收起脱敏 JSON';
    }
};
function compareOptions(list){for(const kind of ['cpa','sub']){const input=$(kind==='cpa'?'winLeft':'winRight');const map=new Map();for(const r of list)if(r.Binding==='window'&&verified(r)&&r.Platform===kind)map.set(r.Account,labelFor(r.Account));input.replaceChildren(new Option(kind==='cpa'?'选择 CPA 账号':'选择 Sub2API 账号',''),...[...map].map(([k,v])=>new Option(v+' · '+k.slice(0,8),k)))}$('winPair').checked=false;$('winDiff').textContent=''}
$('winCompare').oninput=()=>{const a=$('winLeft').value,b=$('winRight').value;if(!a||!b||!$('winPair').checked){$('winDiff').textContent='';return}const rows=[...(book.history||[])].reverse().filter(r=>r.Binding==='window'&&verified(r)),found=new Map();for(const x of rows.filter(r=>r.Account===a)){const sig=r=>JSON.stringify([r.Model,r.Protocol,r.FormatMode,r.Strategy,r.Build,r.Classifier,r.Engine,r.Quick?.Revision,r.Quick?.Effort,!!r.Quick?.NonStream,r.Quick?.Planned,r.Audit?.Profile,r.Audit?.Mode,r.Audit?.Sections,r.Bank?.Digest,r.Bank?.Version,r.Dimensions?.Engine,r.Bank?.Planned,r.Dimensions?.Full,r.Bank?.Supplement?.Version,r.Plan?.Parts?.map(v=>[v.Kind,v.Planned]),r.Plan?.Policy]);const y=rows.find(r=>r.Account===b&&sig(r)===sig(x));if(y&&!found.has(sig(x)))found.set(sig(x),`${x.Model} · ${x.Protocol} · ${x.Quick?x.Quick.Name+' · '+x.Quick.Effort+' · '+quickProtocol(x.Protocol,x.Quick):x.Audit?.Profile||'原生'}：CPA ${auditText(x)}（${date(x.At)}），Sub2API ${auditText(y)}（${date(y.At)}）`)}$('winDiff').textContent=[...found.values()].join('\n')||'无同模型、协议和强度的已核验记录。'};
for(const id of ['winLeft','winRight'])$(id).oninput=()=>{$('winPair').checked=false};

function timeline(list){
    const groups=new Map();
    for(const r of list){
        if(!r.Bank&&!r.Audit)continue;
        const bound=r.Binding==='window'?verified(r):!!r.Dimensions?.AccountVerified;
        // Unknown history cannot be spliced into an attributable account series.
        const key=JSON.stringify([r.SiteScope||'legacy-or-manual',bound?'account':'channel',bound&&r.SiteScope?r.Account:r.Channel,bound?null:r.Target]);
        if(!groups.has(key))groups.set(key,[]);groups.get(key).push(r);
    }
    const fields=r=>[r.Model,r.Protocol||'chat',r.Dimensions?.Engine||r.Engine||'旧版原生',r.Bank?.Version||(r.Audit?.Document?.Scoring?'库版本未知 · 评分 '+r.Audit.Document.Scoring:'库版本未知'),r.Bank?.Digest||'',r.Bank?.Supplement?.Version||'',r.Build||'',r.Strategy||'',r.FormatMode||'',r.Classifier||''];
    const candidate=r=>r.Fault&&!r.Dimensions?.FingerprintOnly?'':r.Bank?.Candidate||r.Audit?.Document?.Fingerprint?.top_model||'';
    refreshDetails('nativeTimeline',[...groups].reverse().map(([key,rows])=>{
        const last=rows.at(-1),bound=last.Binding==='window'?verified(last):last.Dimensions?.AccountVerified;
        const desc=rows.map((r,i)=>{
            const prev=rows[i-1],sig=fields(r),prior=prev&&fields(prev);
            const diff=prior?['模型','协议','引擎','库版本或评分规则','库摘要','行为库','构建','传输策略','手选格式','分类器'].filter((_,j)=>sig[j]!==prior[j]):[];
            const change=diff.length?`${diff.join('、')}变化 · 不直接比较`:prev&&candidate(prev)&&candidate(r)&&candidate(prev)!==candidate(r)?'候选变化 · 请复核':'';
            return `<div class="evidence"><b>${date(r.At)} · ${value(candidate(r)||'拒判 / 无候选')}</b> ${esc(change)}${r.Bank?.Top?.length?' · 领先 '+esc(r.Bank.Top[0].Label)+' '+unit(r.Bank.Top[0].Match):''}<br>${esc(sig.slice(0,4).join(' · '))} ${esc(sig[4].slice(0,10))} ${esc(sig[5])} ${esc(sig.slice(6).filter(Boolean).join(' · '))}</div>`;
        }).reverse().join('');
        return `<details data-key="${esc(key)}"><summary>指纹时间线 · ${bound?'账号 '+esc(labelFor(last.Account)):'独立渠道 '+esc((last.Channel||'').slice(0,10))} · ${last.SiteScope?'站点 '+esc(last.SiteScope.slice(0,8)):'旧记录或手动端点'} · ${rows.length} 次</summary>${desc}</details>`;
    }).join(''));
}
// Only the Go-validated, digest-checked SVG is ever decoded. Use the browser's
// image decoder, not innerHTML, DOMParser, a frame, an object or a WebView.
const panes=[];
for(const side of ['左','右']){
    const el=document.createElement('div');el.className='artPane';
    el.innerHTML=`<select aria-label="${side}侧作品"></select><div class="artFrame"></div><div class="winLine"><button>播放</button><button>放大</button><button>导出 SVG</button><button>清理作品…</button></div><details><summary>挑战要求与只读代码</summary><p></p><pre></pre></details>`;
    $('artPanes').append(el);
    const pick=el.querySelector('select'),img=document.createElement('img'),[play,zoom,save,remove]=el.querySelectorAll('button');
    let svg='',playing=false,started=0,elapsed=0,timer;
    const send=action=>{if(pick.value)post({action,probe:{Confirm:true,ReportRef:pick.value}})};
    function render(){
        // Freeze the permitted linear transforms at the chosen phase; model
        // markup never enters the document, including when paused or zoomed.
        const data=svg.replace(/<animateTransform [^>]+>/g,tag=>{
            const attr=k=>tag.match(new RegExp(` ${k}="([^"]+)"`))?.[1]||'';
            const dur=parseFloat(attr('dur'))*1000,t=(elapsed%dur)/dur;
            if(playing)return tag.slice(0,-1)+` begin="-${t*dur/1000}s">`;
            const values=k=>attr(k).split(/[ ,]+/).map(Number),a=values('from'),b=values('to');
            if(a.length!==b.length)return tag.replace(/ to="[^"]+"/,' to="'+attr('from')+'"');
            const at=a.map((x,i)=>x+(b[i]-x)*t).join(' ');return tag.replace(/ (from|to)="[^"]+"/g,(_,k)=>` ${k}="${at}"`);
        });
        img.alt='鹈鹕骑行净化作品';el.querySelector('.artFrame').append(img);img.src='data:image/svg+xml;base64,'+btoa(data);img.hidden=false;play.textContent=playing?'暂停':'播放';
    }
    function clear(){clearTimeout(timer);timer=null;remove.textContent='清理作品…';img.remove();img.removeAttribute('src');img.hidden=true;svg='';elapsed=0;playing=false;el.querySelector('pre').textContent='';el.querySelector('p').textContent='';el.classList.remove('zoom');zoom.textContent='放大';for(const b of [play,zoom,save,remove])b.disabled=true}
    clear();pick.onchange=()=>{clear();if(pick.value)send('artRead')};
    play.onclick=()=>{if(playing)elapsed+=performance.now()-started;else started=performance.now();playing=!playing;render()};
    zoom.onclick=()=>{zoom.textContent=el.classList.toggle('zoom')?'还原':'放大'};
    save.onclick=()=>send('artExport');remove.onclick=()=>{if(!timer){remove.textContent='确认清理';timer=setTimeout(()=>{timer=null;remove.textContent='清理作品…'},4500);return}send('artRemove')};
    panes.push({pick,clear,show:(data,a)=>{clear();svg=atob(data);el.querySelector('pre').textContent=svg;el.querySelector('p').textContent=a.Challenge;play.disabled=!a.Animated;zoom.disabled=save.disabled=remove.disabled=false;render()}});
}
window.artResponse=(ref,message,data)=>{
    const a=book.history?.find(r=>r.Art?.Ref===ref)?.Art;if(!a)return;
    $('artStatus').textContent=message;
    if(data)for(const x of panes)if(x.pick.value===ref)x.show(data,a);
};
function gallery(list){
    const rows=list.filter(r=>r.Art?.Ref).reverse();$('artGallery').hidden=!rows.length;
    for(const x of panes){const prev=x.pick.value;x.pick.replaceChildren(new Option('选择一件作品',''),...rows.map(r=>new Option(`${date(r.At)} · ${r.Model} · ${r.Protocol} · ${(r.Binding==='window'?verified(r):r.Account&&r.Account===r.Target&&!r.Fault&&r.Receipts?.length===r.Requests)?labelFor(r.Account):'未归属渠道 '+(r.Channel||'').slice(0,8)}`,r.Art.Ref)));if(rows.some(r=>r.Art.Ref===prev))x.pick.value=prev;else x.clear()}
}

window.quickOrigins=sites=>book.quickSites=sites;
function quickValid(r){
    const q=r.Quick;
    return verified(r)&&r.Engine==='quick'&&!!r.Recovery&&q.Planned===r.Requests&&q.Trials?.length===q.Planned&&q.Trials.filter(t=>t.Hit).length===q.Hits;
}
function quickState(r){
    const q=r.Quick;
    if(!quickValid(r)){
        if(r.RecoveryFault)return '恢复异常';
        if(r.Incomplete||r.Fault==='已取消')return '未完成';
        return (q.Trials?.length||0)<q.Planned?'检测失败':'归属未核实';
    }
    return `${q.Hits}/${q.Planned} · ${Math.round(100*q.Hits/q.Planned)}% · ${q.Hits===q.Planned?'全部命中':q.Hits?'部分命中':'未命中'}`;
}
const quickIssue=r=>!quickValid(r)||r.Quick.Hits!==r.Quick.Planned;
const quickTone=r=>quickValid(r)?quickIssue(r)?'attention':'quickPass':'';
const quickTime=r=>r.Quick.Trials?.length?(r.Quick.Trials.reduce((s,t)=>s+t.MS,0)/r.Quick.Trials.length/1000).toFixed(2)+' s':'—';
function quickLatest(list){
    const head=[...list].reverse().find(r=>r.Quick);
    $('quickLatest').hidden=!head;
    if(!head){$('quickLatest').replaceChildren();return}
    const batch=list.filter(r=>r.Quick?.Batch===head.Quick.Batch&&r.Quick&&r.SiteScope===head.SiteScope);
    const issues=batch.filter(quickIssue);
    const line=batch.map(r=>`<div class="quickRow"><strong>${esc(labelFor(r.Target))}</strong><small>均耗时 ${quickTime(r)}</small><b class="${quickTone(r)}">${quickState(r)}</b><button data-quick="details" data-ref="${esc(r.Quick.Ref)}">详情</button></div>`).join('');
    $('quickLatest').innerHTML=`<div class="uHead"><h3>最近快速检测 · ${esc(head.Quick.Name)}</h3><small>${date(head.At)}</small></div>
        <p>${esc(head.Model)} · ${quickProtocol(head.Protocol,head.Quick)} · ${esc(head.Quick.Effort)} · 已记录 ${batch.length} 个账号，${batch.length-issues.length} 个全部命中，${issues.length} 个需复核</p>
        ${line}${issues.length?`<div class="quickActions"><button data-quick="retry" data-ref="${esc(head.Quick.Ref)}">复测本批异常账号…</button><button data-quick="deepBatch" data-ref="${esc(head.Quick.Ref)}">转入 Chanshui 深度复核…</button></div>`:''}`;
}
function quickStreamInfo(r){
    const q=r.Quick,parts=[];
    if(q.Metadata)parts.push(`元数据 ${known(q.Metadata)} 条`);
    if(q.RateLimits)parts.push(`额度通知 ${known(q.RateLimits)} 条`);
    const notes=parts.length?`<p>已识别${parts.join('、')}，不参与答案匹配或计量。</p>`:'';
    if(!r.Fault)return notes;
    if(!r.Fault.includes('SSE_UNKNOWN_EVENT'))return notes+`<p class="attention">${esc(r.Fault)}</p>`;
    const frames=(q.Quarantine||[]).map(f=>{
        const label=f.Class==='response_extension'?'Responses 扩展':f.Class==='missing_name'?'无类型事件':'网关扩展';
        return `${label} × ${known(f.Count)}（首次 #${known(f.First)}）`;
    });
    const tip=r.Protocol!=='responses'?'请检查网关的流式响应格式。':q.NonStream?'已请求 JSON，站点仍返回流式数据。请检查网关。':'若站点支持 JSON，可在复测时勾选「非流式兼容模式」。';
    return notes+`<p class="attention">遇到无法核实的流式事件（SSE_UNKNOWN_EVENT），本轮未判定命中。<br>${frames.length?frames.join(' · ')+'<br>':''}${tip} 复测会重新发送付费请求。</p>`;
}
function quickEntry(r){
    const q=r.Quick;
    const trials=(q.Trials||[]).map((t,i)=>`<div class="quickTrial"><div><b>第 ${i+1} 次</b><small>${(t.MS/1000).toFixed(2)} s · ${t.Input?'输入 '+t.Input+' / 输出 '+t.Output:'用量未知'}</small><b class="${quickValid(r)?t.Hit?'quickPass':'attention':''}">${quickValid(r)?t.Hit?'命中':'未命中':'未计入'}</b></div>
        <pre hidden>${t.Saved?'读取中…':'无可用回复副本'}</pre></div>`).join('');
    return `<section class="quickItem" data-quick-ref="${esc(q.Ref)}"><b class="${quickTone(r)}">${quickState(r)}</b> · ${date(r.At)}
        ${recoveryLine(r)}${quickStreamInfo(r)}
        <p>请求 ${r.Requests}/${q.Planned} · 计量 ${r.Metered}/${r.Requests} · 已报输入 ${r.Input} / 输出 ${r.Output} Token · 平均 ${quickTime(r)}</p>
        ${r.NativeCheck?nativeCheck(r):'<p>站点费用未知，请以账单为准。</p>'}
        ${trials}
        <div class="quickActions">${trials?'<button data-quick="read">查看实际回复</button>':''}
        <button data-quick="repeat">复测此账号…</button><button data-quick="deep">Chanshui 深度复核…</button></div></section>`;
}
function quickHistory(key,rows){
    const r=rows[0],q=r.Quick;
    const trend=rows.slice(0,12).reverse().map(x=>`<b title="${date(x.At)}" class="${quickTone(x)}">${quickValid(x)?x.Quick.Hits+'/'+x.Quick.Planned:'—'}</b>`).join('');
    return `<details data-key="${esc(key)}"><summary><b>快速检测 · ${esc(q.Name)} · ${esc(labelFor(r.Target))}</b>　${esc(r.Model)} · ${quickProtocol(r.Protocol,q)} · ${esc(q.Effort)} · ${rows.length} 轮
        <span class="${quickTone(r)}">${quickState(r)} · ${date(r.At)}</span></summary>
        <p>${matchName(q.Mode)} · 同题同配置，按时间从早到晚 · “—” 表示未核实</p>
        <div class="quickTrend">${trend}</div>${rows.map(quickEntry).join('')}</details>`;
}
function quickCard(ref){
    return [...$('probeHistory').querySelectorAll('[data-quick-ref]')].find(el=>el.dataset.quickRef===ref);
}
window.quickAnswers=(ref,answers)=>{
    const card=quickCard(ref);
    if(!card||!card.hasAttribute('data-reading'))return;
    card.querySelectorAll('pre').forEach((el,i)=>el.textContent=answers?.[i]||'未保存或无法读取本机回复');
};
function prepareRepeat(r,mode){
    const feedback=$('quickFeedback');
    if(locked()){feedback.textContent='请先完成当前检测或恢复待处理项。';return}
    const q=r.Quick,site=book.quickSites?.[r.SiteScope],deep=mode.startsWith('deep');
    const targets=['retry','deepBatch'].includes(mode)?book.history.filter(x=>x.Quick&&x.Quick.Batch===q.Batch&&x.SiteScope===r.SiteScope&&quickIssue(x)):[r];
    if(!site||!config(site)||!targets.length||![...$('winSite').options].some(o=>o.value===site)){
        feedback.textContent='原站点已更改或没有可复测目标，请手动选择。';return;
    }
    if(!deep&&!book.questions?.some(x=>x.ID===q.ID&&x.Revision===q.Revision)){
        feedback.textContent='原题已更改或删除，请重新选择测试题。';return;
    }
    const count=$('quickBox').querySelector(`input[value="${Number(q.Planned)}"]`);
    if(!deep&&!count)return;
    resetWin(true);stopEditing();feedback.textContent='';
    $('winForm').hidden=false;$('winOpen').textContent='收起';$('winSite').value=site;
    $('winEngine').value=deep?'local':'quick';$('winMode').value=deep?'deep':'fast';
    $('winModel').value=r.Model;$('winProtocol').value=r.Protocol;
    $('winPelican').checked=$('winAutoVerify').checked=$('winAutoRead').checked=false;
    if(!deep){$('quickPick').value=q.ID;$('quickEffort').value=q.Effort;$('quickNonStream').checked=!!q.NonStream;count.checked=true}
    if(!wcpa())$('winGroup').replaceChildren(new Option('待核对原分组',String(q.Group)));
    selectedBefore=targets.map(x=>x.Target);priorGroup=q.Group;
    $('winForm').scrollIntoView({block:'start'});
    windowControls();browse();
}
$('modelPage').addEventListener('click',e=>{
    const btn=e.target.closest('button[data-quick]');if(!btn)return;
    const mode=btn.dataset.quick,ref=btn.dataset.ref||btn.closest('[data-quick-ref]')?.dataset.quickRef;
    const r=book.history?.find(x=>x.Quick&&x.Quick.Ref===ref);if(!r)return;
    const card=quickCard(ref);
    if(mode==='details'&&card){card.closest('details').open=true;card.scrollIntoView({block:'center'});return}
    if(mode==='read'&&card){
        const show=card.toggleAttribute('data-reading');
        btn.textContent=show?'收起回复':'查看实际回复';
        card.querySelectorAll('pre').forEach(el=>{el.hidden=!show;el.textContent=show?'读取中…':''});
        if(show)post({action:'quickRead',probe:{ReportRef:ref}});
        return;
    }
    prepareRepeat(r,mode);
});

function history(list){
    quickLatest(list);
    gallery(list);timeline(list);
    compareOptions(list);
    const groups=new Map();let requests=0,tokens=0,metered=0,checks=0,third=0,audits=0,unreported=0;
    for(const r of [...list].reverse()){
        const key=JSON.stringify([r.SiteScope,r.Binding,r.Target,r.Account,r.Bank?'bank':r.Art?'art':'personal',r.Protocol||'chat',r.Channel,r.Model,r.FormatMode,r.Strategy,r.Build,r.Classifier,r.Engine,r.Bank?.Digest,r.Dimensions?.Engine,r.Bank?.Planned,r.Dimensions?.Full,r.Bank?.Supplement?.Version,r.Plan?.Parts?.map(v=>[v.Kind,v.Planned]),r.Plan?.Policy]);if(!groups.has(key))groups.set(key,[]);groups.get(key).push(r);
        if(r.SelfTest){checks++;continue}
        if(r.Audit){if(!r.Audit.Reported)unreported++;third+=r.Audit.Reported||0;audits++;continue}requests+=r.Requests;tokens+=r.Input+r.Output;metered+=r.Metered;
    }
    $('probeTotals').textContent=`最近 ${list.length} 次检测 · ${checks} 条管理自检 · ${requests} 次推理请求 · 已报 ${tokens.toLocaleString()} Token（${requests-metered} 次计量未知）。${audits?`另有 ${audits} 份 Chanshui 摘要，第三方已报 ${third} 次${unreported?`，另有 ${unreported} 份请求数未知`:""}，不作为核验账单。`:""}不计入普通会话。`;
    refreshDetails('probeHistory',[...groups].map(([key,rows])=>{
        const r=rows[0],samples=rows.filter(x=>x.Reference).length,trend=rows.slice(0,30).reverse().map(x=>`<i class="${!x.Fault&&x.Answered===3?'':'gap'}" title="${date(x.At)} · ${!x.Fault&&x.Answered===3?x.Passed+'/3':'未知'}" style="height:${!x.Fault&&x.Answered===3?3+x.Passed*10:2}px"></i>`).join('');
        if(r.Quick)return quickHistory(key,rows);
        if(r.Binding==='window')return winHistory(key,rows);
        const who=labelFor(r.Account);
        const target=r.Binding==='dedicated'?` · 专组目标 ${esc(labelFor(r.Target))} · ${r.Requests>0&&r.Receipts?.length===r.Requests&&r.Receipts.every(x=>x===r.Target)?'逐题用量已核对':'未通过核验 · 未评分'}`:r.Binding==='codex'?` · 已指定 CPA 凭据 ${esc(who)}（未独立核验）`:r.Binding==='usage'?` · 非指定路由 · ${who?'用量匹配 '+esc(who):'归属未确认'}`:r.Account?` · 目标 ${esc(who)}（渠道级，归属未验证）`:'';
        if(r.SelfTest)return `<details data-key="${esc(key)}"><summary><b>${esc(who)}</b> · ${r.SelfTest==='cpa'?'CPA 额度自检':(r.SelfTest==='cpa-verify'?'CPA v8 推理自检':'Sub2API 管理测试')+' · '+esc(r.Model)} · ${rows.length} 次 · ${esc(r.Fault||'通过')}</summary><p>仅说明该管理记录的自检结果，不是完整模型指纹。</p>${rows.map(entry).join('')}</details>`;
        if(r.Plan&&!r.Bank)return `<details data-key="${esc(key)}"><summary>原生分项 · ${esc(r.Model)} · ${value(r.Protocol)}${target} · ${rows.length} 次</summary>${rows.map(entry).join('')}</details>`;
        if(r.Art&&!r.Bank)return `<details data-key="${esc(key)}"><summary>绘图专项 · ${esc(r.Model)} · ${value(r.Protocol)}${target} · ${rows.length} 次</summary>${rows.map(entry).join('')}</details>`;
        if(r.Bank)return `<details data-key="${esc(key)}"><summary><span>${value(r.Fault||r.Bank.Verdict)}</span><b>${esc(r.Model)}</b> · ${r.Protocol==='responses'?'Responses':'Chat'} · 内置库 · 渠道 ${esc(r.Channel.slice(0,10))}${target} · ${rows.length} 次</summary>
          <p>${r.Binding?'':'账户未知。'}分数是库内算法的输出，不是身份认证或实测准确率。异常请手动复核。</p>${rows.map(entry).join('')}</details>`;
        return `<details data-key="${esc(key)}"><summary><span>${r.Fault?esc(r.Fault):value(r.Identity)+' · '+value(r.Ability)}</span><b>${esc(r.Model)}</b> · ${r.Protocol==='responses'?'Responses':'Chat'} · 渠道 ${esc(r.Channel.slice(0,10))}${target} · ${rows.length} 次 · 基线 ${Math.min(samples,3)}/3</summary>
          <p>${r.Binding?'':'账号未绑定（未知） · '}近 30 次答对题数，左早右新，灰线为证据不足。相符不证明真实身份；异常请手动复核。</p><div class="probeTrend">${trend}</div>${rows.map(entry).join('')}</details>`;
    }).join(''));
}
window.probePulse=p=>{
    if(!book.busy||!p||!p.Stage)return;
    const win=book.area==='window',node=$('winStatus');
    if(win&&$('winSite').value&&p.Site!==$('winSite').value){node.textContent='其他站点的任务仍在运行，可取消并恢复';return}
    const now=Date.now(),seconds=Math.max(0,Math.floor((now-p.Started)/1000));
    const label=p.Target?labelFor(p.Target):'当前渠道';
    node.textContent=[`目标 ${p.Number}/${p.Count} · ${label}`,p.Model+' / '+p.Protocol,partNames[p.Kind]?`${partNames[p.Kind]} ${p.PartStep||1}/${p.PartTotal||1}`:'',p.Requested?'请求 '+p.Requested:'',p.Step?`第 ${p.Step}/${p.Total} 题`:'',p.Stage,p.HTTP?'HTTP '+p.HTTP:'',`已用 ${seconds} 秒`,p.Until>0?`本阶段剩余至多 ${Math.max(0,Math.ceil((p.Until-now)/1000))} 秒`:''].filter(Boolean).join(' · ');
};
window.receiveProbes=b=>{
    const finished=book.busy&&!b.busy;
    book=b;syncQuestions();
    if(finished&&refreshAfter&&refreshAfter===seq){
        refreshAfter=0;
        if(!locked()&&!$('winForm').hidden&&!$('modelPage').hidden&&!document.hidden&&!readProblem())browse();
    }
    applyBrowse(b.browse);windowControls();$('winStatus').textContent=b.message||'';$('winOutstanding').textContent=b.outstanding||'';
    $('probeClear').hidden=b.busy||(!b.history?.length&&!b.blocked);
    if(!b.step)history(b.history||[]);
};
history([]);
})();
