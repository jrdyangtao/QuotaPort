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
window.closeProbeForm=()=>{
    $('probeKey').value='';$('probeAccept').checked=$('probeEnroll').checked=false;
    $('probeRun').disabled=true;$('probeForm').hidden=true;$('probeOpen').textContent='手动检测 / 复核…';
};
$('probeOpen').onclick=()=>{
    if(!$('probeForm').hidden)return window.closeProbeForm();
    $('probeForm').hidden=false;$('probeOpen').textContent='收起';$('probeURL').focus();
};
$('probeAccept').onchange=()=>{$('probeRun').disabled=!$('probeAccept').checked||book.busy};
const builtin=()=>$('probeMode').value==='bank';
for(const id of ['probeMode','probeProtocol','probeURL','probeModel','probeKey','probeVocabulary','probeEnroll'])$(id).oninput=()=>{$('probeAccept').checked=false;$('probeRun').disabled=true};
$('probeMode').onchange=()=>{
    for(const id of ['probeEnrollRow','probeVocabularyRow','probePersonalCost'])$(id).hidden=builtin();
    $('probeBankInfo').hidden=!builtin();$('probeEnroll').checked=false;
    $('probeModel').setAttribute('list',builtin()?'probeLabels':'');
};
$('probeRun').onclick=()=>{
    if(book.busy||!$('probeAccept').checked)return;
    const probe={Builtin:builtin(),Protocol:$('probeProtocol').value,Endpoint:$('probeURL').value.trim(),Model:$('probeModel').value.trim(),Secret:$('probeKey').value,Vocabulary:builtin()?'':$('probeVocabulary').value.trim(),Enroll:!builtin()&&$('probeEnroll').checked,Confirm:true};
    window.closeProbeForm();post({action:'probeStart',probe});
};
$('probeCancel').onclick=()=>post({action:'probeCancel'});
$('probeClear').onclick=()=>{
    if(clearing){clearing=false;post({action:'probeClear',probe:{Confirm:true}});return}
    clearing=true;$('probeClear').textContent='再次点击清除全部基线与历史';
    setTimeout(()=>{clearing=false;$('probeClear').textContent='清除检测历史…'},4500);
};
function metering(r){
    const part=(n,count)=>count?`${n}（${count} 次报告）`:'未知';
    return `计量 ${value(r.Usage)}（${r.Metered}/${r.Requests}） · 已报输入 ${r.Input} / 输出 ${r.Output} · 缓存读取 ${part(r.Cached,r.CacheReports)} / 写入 ${part(r.CacheWritten,r.WriteReports)} · 推理 ${part(r.Reasoning,r.ReasoningReports)}`;
}
function entry(r){
    const f=r.Features,bpe=!r.Vocabulary||!f.Tokenizer?'未知':`${esc(r.Vocabulary)} · ${r.Expected.join('/')===f.Delta.join('/')?'吻合':'不吻合'}（期望 ${esc(r.Expected.join('/'))}）`;
    const fault=r.Incomplete||r.Fault==='已取消'?esc(r.Fault):r.Fault?'渠道异常 · '+esc(r.Fault):'无已知传输错误';
    if(r.Bank){
        const b=r.Bank,prob=x=>(100*x).toFixed(2)+'%';
        const scores=b.Samples===3&&b.Probability>0?` · 最高分 ${prob(b.Probability)} · 库外 ${prob(b.Unknown)}`:'';
        return `<div class="evidence"><b>${date(r.At)}　${value(b.Verdict)}</b>　${fault}
          <div>${value(b.Version)} · 有效 ${b.Samples}/3${b.Candidate?' · 相似标签 '+esc(b.Candidate):''}${scores}</div>
          <div>${metering(r)}</div></div>`;
    }
    return `<div class="evidence"><b>${date(r.At)}　${r.Reference?'基线样本':`参考 ${r.Baseline}/3`}</b>　${fault}
      <div>身份：${value(r.Identity)}${r.ReviewIdentity?'（复核再现）':''}　能力：${value(r.Ability)}${r.ReviewAbility?'（复核再现）':''}</div>
      <div>数字分布：${value(r.Numbers)} · 行为选择：${value(r.Behavior)} · 分词差分：${value(r.Tokens)}</div>
      <div>十区间频数 ${f.Numeric?esc(f.Histogram.join(' / ')):'未知'} · 选择位型 ${f.Behavior?esc(Number(f.Choices).toString(2).padStart(12,'0')):'未知'}</div>
      <div>输入差分 ${f.Tokenizer?esc(f.Delta.join('/')):'未知'} · 本地 BPE ${bpe}</div>
      <div>数学 / 排序逻辑 / 最短路径：${esc(r.Results.join(' / '))}　工具 ${value(r.Tool)} · 流式 ${value(r.Stream)}</div>
      <div>${metering(r)} · ${value(r.Cache)}</div></div>`;
}
function history(list){
    const groups=new Map();let requests=0,tokens=0,metered=0;
    for(const r of [...list].reverse()){
        const key=(r.Bank?'bank:':'personal:')+(r.Protocol||'chat')+':'+r.Channel+':'+r.Model;if(!groups.has(key))groups.set(key,[]);groups.get(key).push(r);
        requests+=r.Requests;tokens+=r.Input+r.Output;metered+=r.Metered;
    }
    $('probeTotals').textContent=`最近 ${list.length} 次检测 · ${requests} 次请求 · 已报 ${tokens.toLocaleString()} Token（${requests-metered} 次计量未知）。不计入普通会话。`;
    refreshDetails('probeHistory',[...groups].map(([key,rows])=>{
        const r=rows[0],samples=rows.filter(x=>x.Reference).length,trend=rows.slice(0,30).reverse().map(x=>`<i class="${x.Answered===3?'':'gap'}" title="${date(x.At)} · ${x.Answered===3?x.Passed+'/3':'未知'}" style="height:${x.Answered===3?3+x.Passed*10:2}px"></i>`).join('');
        if(r.Bank)return `<details data-key="${esc(key)}"><summary><span>${value(r.Fault||r.Bank.Verdict)}</span><b>${esc(r.Model)}</b> · ${r.Protocol==='responses'?'Responses':'Chat'} · 内置库 · 渠道 ${esc(r.Channel.slice(0,10))} · ${rows.length} 次</summary>
          <p>账户未知。分数是库内算法的输出，不是身份认证或实测准确率。异常请手动复核。</p>${rows.map(entry).join('')}</details>`;
        return `<details data-key="${esc(key)}"><summary><span>${r.Fault?esc(r.Fault):value(r.Identity)+' · '+value(r.Ability)}</span><b>${esc(r.Model)}</b> · ${r.Protocol==='responses'?'Responses':'Chat'} · 渠道 ${esc(r.Channel.slice(0,10))} · ${rows.length} 次 · 基线 ${Math.min(samples,3)}/3</summary>
          <p>账号未绑定（未知） · 近 30 次答对题数，左早右新，灰线为证据不足。相符不证明真实身份；异常请手动复核。</p><div class="probeTrend">${trend}</div>${rows.map(entry).join('')}</details>`;
    }).join(''));
}
window.receiveProbes=b=>{
    if(b.bankVersion && !b.step){
        const ids=b.bankModels||[];
        $('probeCoverage').textContent=`${b.bankVersion} · ${ids.length} 个参考标签`;
        $('probeSupported').textContent=ids.join('、')||'内置库不可用';
        $('probeLabels').replaceChildren(...ids.map(id=>new Option(id,id)));
    }
    book=b;$('probeOpen').disabled=!!(b.busy||b.blocked);$('probeCancel').hidden=!b.busy;
    $('probeStatus').textContent=b.message||(b.busy?`检测中 · ${b.step}/${b.total||12}`:'未运行 · 无自动请求');
    $('probeClear').hidden=b.busy||(!b.history?.length&&!b.blocked);
    if(!b.step)history(b.history||[]);
};
history([]);
})();
