// Background snapshots update the live reference book, never the user's draft.
function pricingPanel(c, snapshot, sync) {
    const host=$('pricePanel');
    c.Prices??={};
    c.PriceAliases??={};
    const own=(obj,k)=>Object.hasOwn(obj||{},k)?obj[k]:undefined;
    const put=(obj,k,v)=>Object.defineProperty(obj,k,{value:v,enumerable:true,writable:true,configurable:true});
    const meta=()=>snapshot().Pricing||{};
    const rate=(q,i)=>!q?.Price||(q.Missing&(1<<i))?'—':String(+q.Price[i].toPrecision(10));
    const toggle=(id,label,v)=>`<label class="costToggle"><input type="checkbox" id="${id}" ${v?'checked':''}><span></span>${label}</label>`;
    const labels=['普通输入','缓存读取','输出','缓存写入 5 分钟','缓存写入 1 小时'];
    const number=(id,label,value,min=0)=>`<label>${label}<input id="${id}" type="number" required min="${min}" max="10000000" step="any" value="${esc(value)}"></label>`;
    const stamp=t=>t?short(t):'尚未同步';
    const warning=t=>{$('uProblem').textContent=t;return false};
    host.innerHTML=`<div class="costSync">
        <span class="costIcon">${icon('refresh')}</span>
        <div class="grow"><b>模型价格</b><small id="priceStatus" role="status"></small></div>
        ${toggle('autoPrices','每日同步',c.AutoPrices)}
        <button type="button" id="syncPrices" title="立即获取公开价格和美元兑人民币汇率">立即同步</button>
      </div>
      <small id="priceProblem" role="alert"></small>
      <div id="priceBrowser">
       <div class="costTools">
        <nav id="priceFilter" aria-label="模型筛选"></nav>
        <label class="costSearch">${icon('search')}<input id="priceQuery" type="search" aria-label="搜索模型" placeholder="搜索模型"></label>
       </div>
       <div class="costTable"><div class="costGrid costLabels"><span>模型 · 美元 / 百万 Token</span><span>输入</span><span>缓存读取</span><span>输出</span><span>价格来源</span><span></span></div>
        <div id="priceRows"></div></div>
      </div>
      <section id="priceDetail" hidden></section>
      <div class="costBasis">
       <div><b>历史费用</b><small id="basisHelp"></small></div>
       <select id="costBasis" aria-label="历史费用计算方式">
        <option value="when">按用量发生时的单价</option><option value="latest">按最新单价重算全部</option>
       </select>
      </div>
      <div class="priceFields costMoney">
       <label>显示货币<select id="currency"><option value="USD">美元 USD</option><option value="CNY">人民币 CNY</option></select></label>
       ${number('subscription','每月订阅费（美元）',c.Subscription)}
       <div class="costFX">${number('rate','1 美元兑人民币',c.Rate,.0001)}${toggle('autoRate','自动',c.AutoRate)}</div>
      </div>
      <small id="rateStatus"></small>
      <small class="costPrivacy">同步仅下载公共价目表和汇率，模型匹配在 Mac 上完成。费用为 API 等值估算。</small>`;
    $('currency').value=c.Currency;
    $('rate').max='10000';
    $('costBasis').value=c.LatestPrices?'latest':'when';
    let manualRate=c.Rate,mode='used',editing='',scroll=0;
    const alias=m=>own(c.PriceAliases,m);
    const custom=m=>own(c.Prices,m);
    const auto=m=>own(meta().Automatic,m);
    const logged=m=>own(meta().References,m)||[];
    const override=(v,m)=>({Price:v,Model:m,Source:'自定义'});
    function card(m){
        const target=alias(m)||m;
        if(custom(m))return override(custom(m),m);
        if(custom(target))return override(custom(target),target);
        const current=own(meta().Current,target);
        if(!alias(m)&&!own(snapshot().Config.PriceAliases,m)&&current?.Source==='自定义'&&current.Model!==m&&custom(current.Model))return override(custom(current.Model),current.Model);
        return auto(target);
    }
    function currency(){
        const fx=meta(),autoFX=$('autoRate').checked;
        $('rate').disabled=autoFX;
        if(autoFX)$('rate').value=fx.CNY||manualRate;
        $('rateStatus').textContent=autoFX?(fx.CNY?`汇率来自 ExchangeRate-API · ${stamp(fx.RateAt)} 更新`:
          $('currency').value==='CNY'?'保存后自动获取汇率，成功前使用本机汇率。':'切换到人民币并保存后，每 24 小时更新汇率。'):'使用手动汇率。';
    }
    $('autoRate').onchange=()=>{
        if(!$('autoRate').checked)$('rate').value=manualRate;
        currency();
    };
    $('rate').oninput=()=>{if($('rate').validity.valid)manualRate=$('rate').value};
    $('currency').onchange=currency;
    $('costBasis').onchange=()=>{
        $('basisHelp').textContent=$('costBasis').value==='when'?'首次匹配补算更早用量，后续调价按本机记录时间生效。':'以当前价格重新估算全部用量，保留原价格记录。';
    };
    $('costBasis').onchange();
    $('syncPrices').onclick=()=>{
        $('syncPrices').disabled=true;
        $('priceStatus').textContent='正在同步价格和汇率…';
        sync();
    };
    function rows(){
        const used=[...new Set(snapshot().Rows.map(r=>r.Model))];
        const names=[...new Set([...used,...Object.keys(c.Prices),...Object.keys(c.PriceAliases)])];
        const missing=m=>!card(m)&&(own(meta().Unresolved,m)||!logged(m).length||logged(m).some(n=>!card(n)));
        const candidates={
            used,missing:used.filter(missing),
            custom:names.filter(n=>custom(n)||alias(n)),all:[...new Set([...names,...Object.keys(meta().Automatic||{})])]
        };
        const filter=[['used','已用模型'],['missing','待匹配'],['custom','自定义 / 别名'],['all','参考库']];
        $('priceFilter').innerHTML=filter.map(([k,t])=>`<button type="button" data-price-filter="${k}" aria-pressed="${mode===k}" class="${mode===k?'on':''}">${t} ${candidates[k].length}</button>`).join('');
        const query=$('priceQuery').value.toLowerCase().trim();
        const list=candidates[mode].filter(m=>[m,alias(m),card(m)?.Model].some(n=>n?.toLowerCase().includes(query)));
        const order=m=>missing(m)?0:custom(m)||alias(m)?1:2;
        list.sort((a,b)=>order(a)-order(b)||a.localeCompare(b,undefined,{numeric:true}));
        $('priceRows').innerHTML=list.map(m=>{
            const q=card(m),src=q?.Source;
            const detail=alias(m)?' → '+alias(m):q?.Model&&q.Model!==m?' → '+q.Model:'';
            const state=missing(m)?'missing':alias(m)?'alias':src==='自定义'?'manual':src==='内置'?'local':'live';
            const source=state==='missing'?'待匹配':state==='alias'?'别名':src||'按请求';
            return `<button type="button" class="costGrid" data-price="${esc(m)}" title="${esc(m+detail)} · 查看单价、修改或设置别名">
                <b class="truncate">${esc(m)}<em>${esc(detail)}</em></b>
                <span>${rate(q,0)}</span><span>${rate(q,1)}</span><span>${rate(q,2)}</span>
                <span class="costTag ${state}">${esc(source)}</span>${icon('chev')}</button>`;
        }).join('')||`<div class="costEmpty">${query?'没有符合搜索条件的模型':mode==='missing'?'所有已用模型均已匹配':mode==='custom'?'在模型详情中可设置单价或别名':'尚无用量，可先查看参考库'}</div>`;
    }
    $('priceFilter').onclick=e=>{
        const v=e.target.closest('button')?.dataset.priceFilter;
        if(v){mode=v;rows();$('priceRows').scrollTop=0}
    };
    $('priceQuery').oninput=()=>{rows();$('priceRows').scrollTop=0};
    function showDetail(m){
        editing=m;
        scroll=$('priceRows').scrollTop;
        $('priceBrowser').hidden=true;
        $('usageDialog').scrollTop=0;
        $('priceDetail').hidden=false;
        $('uProblem').textContent='';
        const targets=Object.keys({...meta().Automatic,...c.Prices}).filter(k=>k!==m&&!alias(k)).sort();
        $('priceDetail').innerHTML=`<div class="costBar"><button type="button" id="priceBack">返回</button><strong class="truncate" title="${esc(m)}">${esc(m)}</strong>
            <select id="priceMethod" aria-label="取价方式"><option value="auto">自动匹配</option><option value="manual">自定义单价</option><option value="alias">设置别名</option></select>
            <button type="button" class="link" id="resetPrice">恢复自动</button></div>
            <label id="aliasBox" hidden>将此名称的用量按以下模型计价<input type="text" list="priceTargets" id="priceAlias" maxlength="160" value="${esc(alias(m)||'')}" placeholder="输入完整模型 ID 或选择模型"></label>
            <datalist id="priceTargets">${targets.map(k=>`<option value="${esc(k)}"></option>`).join('')}</datalist>
            <div class="priceFields" id="rates"></div><small id="priceState"></small>
            <details id="priceLog"><summary>本机单价变更记录</summary><div></div></details>
            <div class="costApply"><button type="button" id="priceDiscard">取消本次编辑</button><button type="button" id="priceApply">应用到列表</button></div>`;
        const method=$('priceMethod'),aliasInput=$('priceAlias');
        method.value=custom(m)?'manual':alias(m)?'alias':'auto';
        function renderFields(){
            const manual=method.value==='manual';
            const linked=method.value==='alias',target=linked?aliasInput.value.trim():m;
            const v=manual?card(m):linked&&custom(target)?override(custom(target),target):auto(target);
            $('aliasBox').hidden=!linked;
            aliasInput.disabled=!linked;
            aliasInput.required=linked;
            $('rates').innerHTML=labels.map((label,i)=>manual?number('unit'+i,label,v?.Price?.[i]??(i>2?0:'')):
                `<div>${label}<strong>${rate(v,i)}</strong></div>`).join('');
            const detail=v?[v.Source,[v.Provider,v.Model].filter(Boolean).join('/'),'美元 / 百万 Token']:['未匹配，可指定别名或自定义单价'];
            if(!manual&&v?.Higher?.length)detail.push(...v.Higher.map(t=>`输入超过 ${fmt(t.Above)} 时，输入 ${rate(t,0)}，输出 ${rate(t,2)}`));
            if(!manual&&v?.Priority)detail.push(`Fast 输入 ${rate(v.Priority,0)}，输出 ${rate(v.Priority,2)}`);
            if(!linked&&!manual&&logged(m).length){
                detail[0]='按每次请求的实际模型计价';
                detail.push('日志中的实际模型 '+logged(m).join('、'));
            }
            if(!linked&&!manual&&own(meta().Unresolved,m))detail.push('缺少底层模型的请求仍未计价');
            $('priceState').textContent=manual?'固定单价适用于所有档位，按美元 / 百万 Token 填写。未用的缓存项可以填 0。':detail.join(' · ');
        }
        method.onchange=renderFields;
        aliasInput.oninput=renderFields;
        $('resetPrice').onclick=()=>{method.value='auto';renderFields()};
        const line=own(meta().History,m)||[];
        $('priceLog').querySelector('div').innerHTML=line.slice().reverse().map(x=>
          `<small>${full(x.At/1000)} · ${esc(x.Card.Source||'未计价')} · 输入 ${rate(x.Card,0)} / 读取 ${rate(x.Card,1)} / 输出 ${rate(x.Card,2)}</small>`).join('')||'<small>本机暂无价格记录</small>';
        $('priceBack').onclick=$('priceApply').onclick=()=>{if(commit())closeDetail()};
        $('priceDiscard').onclick=closeDetail;
        renderFields();
    }
    function closeDetail(){
        $('uProblem').textContent='';
        editing='';
        $('priceBrowser').hidden=false;
        $('priceDetail').hidden=true;
        $('priceDetail').replaceChildren();
        rows();$('priceRows').scrollTop=scroll;
    }
    function commit(){
        if(!editing)return true;
        if(!$('uForm').reportValidity())return false;
        const method=$('priceMethod').value;
        const target=$('priceAlias').value.trim();
        if(method==='alias'){
            if(!/^[a-z0-9][a-z0-9_.:/@+-]{0,159}$/i.test(target)||/^sk-|:\/\//i.test(target)||target.toLowerCase()===editing.toLowerCase()||alias(target)||Object.values(c.PriceAliases).includes(editing))
                return warning('请填写其他模型的有效 ID，不能关联到另一个别名。');
            if(!alias(editing)&&Object.keys(c.PriceAliases).length>=500)return warning('最多设置 500 个别名。');
        }
        if(method==='manual'&&!custom(editing)&&Object.keys(c.Prices).length>=500)return warning('最多自定义 500 个模型单价。');
        delete c.PriceAliases[editing];delete c.Prices[editing];
        if(method==='manual')put(c.Prices,editing,labels.map((_,i)=>Number($('unit'+i).value)));
        if(method==='alias')put(c.PriceAliases,editing,target);
        return true;
    }
    $('priceRows').onclick=e=>{
        const m=e.target.closest('button')?.dataset.price;
        if(m)showDetail(m);
    };
    function refresh(){
        if(!host.isConnected||!$('usageDialog').open)return;
        const v=meta();
        $('priceProblem').textContent=v.Problem||'';
        $('syncPrices').disabled=!!v.Busy;
        $('priceStatus').textContent=v.Busy?'正在同步…':`${v.Mode||'models.dev · LiteLLM'}   /   ${stamp(v.Synced)}`;
        currency();
        if(!editing)rows();
        else if($('priceMethod').value!=='manual')$('priceMethod').onchange();
    }
    refresh();
    return {refresh,read(){
        if(!commit())return false;
        c.Currency=$('currency').value;
        c.Subscription=Number($('subscription').value);
        c.AutoPrices=$('autoPrices').checked;
        c.AutoRate=$('autoRate').checked;
        if(!c.AutoRate)c.Rate=Number($('rate').value);
        c.LatestPrices=$('costBasis').value==='latest';
        return true;
    }};
}
