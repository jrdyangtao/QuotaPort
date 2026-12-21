
// Shared by the two CSP-protected views. The native worker retains the
// actual provider identifiers, validates the preview, and serializes writes.
function createCardUI(panel){
    const dialog=document.createElement('dialog');
    dialog.id='cardDialog';
    dialog.className=panel?'cardCompact':'';
    dialog.setAttribute('aria-labelledby','cardHeading');
    document.body.append(dialog);
    let log=[],pending=false,preview=null,target=null,resolving='',showingHistory=false;
    const labels={changed:'操作成功',unchanged:'未变更',unverified:'结果未确认',preview:'确认使用重置卡',done:'用卡成功',seen:'卡片已兑换',pending:'结果待确认',failed:'未能用卡',checked:'已人工核对'};
    const send=req=>window.webkit?.messageHandlers?.[panel?'panel':'quota']?.postMessage(JSON.stringify(req));
    const amount=w=>w?fmt(w.left)+'%':'—';
    const change=(record,key)=>{
        const before=record.Before?.[key],after=record.After?.[key];
        const format=v=>key==='Cards'?(v?v.count+' 张':'—'):amount(v);
        return format(before)+(record.After?' → '+format(after):'');
    };
    const stampRow=r=>`<div class="creditTarget"><b>${esc(r.Account)}</b><span>${esc(r.Site)} · ${r.Platform==='cpa'?'CPA':'Sub2API'}</span></div>`;
    const comparison=r=>`<div class="creditValues">${[['Five','5h 剩余'],['Week','7d 剩余'],['Cards','重置卡']].map(([k,label])=>
        `<div><span>${label}</span><strong>${change(r,k)}</strong></div>`).join('')}</div>`;
    const btn=(id,text,cls='')=>`<button type="button" id="${id}" class="${cls}">${text}</button>`;
    const dismiss=(label='关闭')=>btn('dismissCard',label);
    function show(title,html,actions=''){
        dialog.innerHTML=`<h2 id="cardHeading">${icon(title==='操作记录'?'clock':'ticket')}${title}</h2>${html}${actions?`<div class="creditActions">${actions}</div>`:''}`;
        if(!dialog.open)dialog.showModal();
        dialog.scrollTop=0;
        $('dismissCard')?.focus({preventScroll:true});
    }
    function working(req,heading){
        if(pending)return;
        pending=true;
        show(heading,`<div class="creditMessage" role="status">${req.action==='cardUse'?'正在提交 1 张卡并核对最新额度。请勿重复操作。':'正在核对本机记录和账号信息…'}</div>`);
        send(req);
    }
    function controls(r,site,busy,demo){
        const n=cardCount(r);
        if(!n||demo)return '';
        if(!site?.allowCards)return '<div class="creditHint">手动用卡已关闭 · 可在站点编辑中开启</div>';
        const why=r.cardBlock||((r.offline||site.error||site.missing||r.problem||r.cards.cached||!r.cardMark||cooldown(site))?'请先刷新并获取实时卡片信息':
          r.disabled||r.status==='paused'||r.status==='expired'?'账号已停用、暂停或过期':
          n!==r.cards.dates?.length||r.cards.dates.some(t=>t<=sec())?'卡片日期不完整或已到期，请刷新':'');
        const button=(choice,text,cls)=>`<button type="button" class="${cls}" data-prepare="${choice}" data-card-mark="${esc(r.cardMark)}" data-card-site="${esc(r.site)}" data-card-account="${r.id}" ${busy||why?'disabled':''}>${text}</button>`;
        const list=kindOf(r)==='cpa'&&!why&&n>1?r.cards.dates.map((t,i)=>
          `<div class="pickCard"><span>${i+1} · ${full(t)} 到期</span>${button(i,'使用','pickOne')}</div>`).join(''):'';
        return `<section class="creditBox">${list}${button(0,n===1?'使用重置卡…':kindOf(r)==='cpa'?'使用最早到期的卡…':'使用重置卡 · 站点优先选最早到期…','prepareCard')}
          ${why?`<div class="creditHint">${esc(why)}</div>`:''}</section>`;
    }
    document.addEventListener('click',e=>{
        const b=e.target.closest('[data-prepare]');
        if(!b||b.disabled||pending||dialog.open)return;
        target={site:b.dataset.cardSite,id:Number(b.dataset.cardAccount)};
        preview=null;showingHistory=false;
        working({action:'cardPreview',...target,cardMark:b.dataset.cardMark,choice:Number(b.dataset.prepare)},'核对重置卡');
    });
    function confirmCard(r){
        preview=r;
        const cards=r.Before.Cards, cpa=r.Platform==='cpa';
        const choices=cpa?`<select aria-label="选择重置卡" id="chosenCard">${cards.dates.map((t,i)=>
            `<option value="${i}" ${i===r.Choice?'selected':''}>${i+1} · ${full(t)} 到期${i===0?'（最早）':''}</option>`).join('')}</select>`:
            `<strong>${full(cards.dates[0])} 到期</strong><small>由 Sub2API 选卡，优先使用最早到期的一张。</small>`;
        const high=[r.Before.Five,r.Before.Week].some(w=>w&&w.left>=50);
        show(labels.preview,stampRow(r)+comparison(r)+
            `<div class="creditChoice"><span>${cpa?'选择重置卡':'预计使用'} · 使用后预计剩余 ${cards.count-1} 张</span>${choices}</div>
            <div class="creditWarning">${high?'仍有额度窗口剩余至少 50%，现在使用可能浪费额度。<br>':''}将消耗 1 张卡，无法撤销。实际重置范围以上游结果为准。${cpa?'成功后将尝试恢复 CPA 调度。':''}</div>
            <div id="cardDeadline"></div>`,dismiss('取消')+btn('useCard','确认使用 1 张','creditSubmit'));
        deadline();
    }
    function deadline(){
        if(!preview||!dialog.open||!$('cardDeadline'))return;
        const left=preview.Until-sec();
        $('cardDeadline').textContent=left>0?'请在 '+left+' 秒内确认':'确认已失效，请关闭并重新核对';
        const index=Number($('chosenCard')?.value||0);
        $('useCard').disabled=left<=0||preview.Before.Cards.dates[index]<=sec();
    }
    setInterval(deadline,1000);
    window.receiveCard=r=>{
        if(!!r.Panel!==panel)return;
        pending=false;
        if(r.Status==='preview'&&target&&r.Ticket)return confirmCard(r);
        preview=null;
        show(labels[r.Status]||'重置卡结果',
            (r.Account?stampRow(r):'')+(r.Before?comparison(r):'')+
            `<div role="status" class="${r.Status==='done'||r.Status==='checked'?'creditMessage':'creditWarning'}">${esc(r.Note)}</div>`,
            (!panel?btn('viewCardLog','操作记录'):'')+dismiss('完成'));
    };
    function history(entries){
        log=entries;
        if(panel)return;
        const n=log.filter(e=>e.Status==='pending').length;
        $('cardHistoryBtn').textContent='操作记录'+(n?' · '+n+' 待确认':'');
        $('cardHistoryBtn').classList.toggle('bad',n>0);
    }
    function showLog(){
        showingHistory=true;resolving='';
        const rows=log.map(e=>`<section class="creditRecord">
            <div class="creditStamp"><span>${full(e.At)}</span><b class="${['done','changed'].includes(e.Status)?'creditOK':'creditOther'}">${labels[e.Status]||'待核对'}</b></div>
            ${stampRow(e)}${e.Operation?`<div class="changeText"><b>${esc(e.Operation)}</b><span>${esc(e.From)} → ${esc(e.Actual||'待核对')}</span></div>`:comparison(e)}
            <small>${e.Operation?'':'使用重置卡 · '}${e.Expires?'卡片到期 '+full(e.Expires)+' · ':''}${esc(e.Note)}</small>
            ${e.Status==='pending'?`<button type="button" data-check-card="${esc(e.ID)}">我已在站点核对…</button>`:''}
            </section>`).join('');
        show('操作记录',`<p>仅显示本机发起的操作。结果未确认时，请刷新站点核对。</p>
            <div class="creditLog">${rows||'<div class="creditMessage">暂无操作记录</div>'}</div>`,dismiss());
    }
    if(!panel)$('cardHistoryBtn').onclick=showLog;
    dialog.oncancel=e=>{if(pending)e.preventDefault()};
    dialog.onclose=()=>{preview=null;target=null;resolving='';showingHistory=false};
    dialog.onclick=e=>{
        const b=e.target.closest('button');
        if(!b||b.disabled||pending)return;
        if(b.id==='dismissCard'){dialog.close();return}
        if(b.id==='viewCardLog'){showLog();return}
        if(b.id==='useCard'&&preview&&target){
            deadline();if(b.disabled)return;
            const choice=Number($('chosenCard')?.value||0),ticket=preview.Ticket;
            preview=null;
            working({action:'cardUse',...target,ticket,choice},'正在用卡');
        }
        if(!panel&&showingHistory&&b.dataset.checkCard){
            const item=log.find(r=>r.ID===b.dataset.checkCard&&r.Status==='pending');
            if(!item)return;
            resolving=item.ID;
            show('确认已核对',stampRow(item)+`<div class="creditWarning">如果站点仍在处理，请稍后再核对。此操作会解除本机的重复用卡保护，不会再次使用重置卡。提交未满两分钟时无法解除。</div>`,
                btn('viewCardLog','返回')+btn('resolveCard','已核对，解除保护','creditSubmit'));
        }
        if(!panel&&b.id==='resolveCard'&&resolving)working({action:'cardResolve',ticket:resolving},'更新本机记录');
    };
    return {controls,history};
}

