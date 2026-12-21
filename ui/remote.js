// Both windows use the native record digest, never a caller-supplied URL.
const routeText=r=>r.schedulable===false?'已暂停':r.schedulable===true?'已开启':'未提供';
const accountText=r=>r.disabled?'已停用':r.baseStatus==='active'||r.status==='active'?'已启用':statuses[r.status]||'未知';
function rowStatus(r){
    if(r.offline)return ['offline','离线缓存'];
    if(r.disabled||r.status==='inactive')return ['disabled','已停用'];
    if(r.status==='expired'||r.validUntil&&r.validUntil<=sec())return ['error','已过期'];
    if(r.schedulable===false||r.status==='paused')return ['paused','暂停调度'];
    if(r.status==='rate_limited'||r.limited||['five','week'].some(k=>live(r,k)&&r[k].left===0))return ['limited','限流'];
    if(r.status==='unavailable'||r.retry>sec())return ['limited','暂不可用'];
    if(r.problem)return ['error','读取异常'];
    if(r.status==='error')return ['error','账号异常'];
    if(r.status==='active')return ['normal','正常'];
    return ['offline','未知'];
}
function remoteControls(redraw,submit){
    let current=null,confirming=null,submitting=false;
    const markFor=(r,route)=>!route&&r.statusOnce?r.statusOnce:r.operationMark;
    const reset=()=>{confirming=null;current=null};
    function view(r,site,busy,demo){
        const route=r.canRoute&&typeof r.schedulable==='boolean',status=r.canManage||!!r.statusOnce;
        const offline=r.offline||site?.missing||site?.error||cooldown(site||{});
        const ready=!busy&&!submitting&&!offline&&!demo&&!!(r.operationMark||r.statusOnce);
        current={r,site,ready,route,status};
        if(confirming&&(confirming.mark!==markFor(r,confirming.route)||confirming.uid!==uid(r)||!ready||
            !(confirming.route?route:status)))confirming=null;
        if(demo)return '';
        if(!route&&!status&&kindOf(r)==='sub')
            return '<div class="creditHint">'+(offline?'站点离线或限流，请刷新后再试。':'账号状态异常或标识不完整，请先在 Sub2API 核对。')+'</div>';
        if(!route&&!status&&!site?.manage&&!site?.manageRoute)
            return '<div class="creditHint">远程管理已关闭，可在站点编辑中开启</div>';
        const verb=schedule=>schedule?(r.schedulable?'暂停调度':'开启调度'):(r.disabled?'启用账号':'停用账号');
        const button=schedule=>`<button type="button" id="${schedule?'changeSchedule':'changeStatus'}"
            class="${schedule?'routeBtn':r.disabled?'enableBtn':'stopBtn'}" ${ready?'':'disabled'}>${verb(schedule)}</button>`;
        const hint=offline?'站点离线或限流，请刷新后核对':!route&&!status?'账号状态或标识不完整，暂不可操作':
            submitting?'正在核对远程状态…':r.operationNote||'';
        const actions=`<div class="remoteActions">${route?button(true):''}${status?button(false):''}</div>`;
        let html=actions;
        if(confirming){
            const schedule=confirming.route;
            const note=schedule?(r.disabled?'此账号仍处于停用状态。':'只修改调度开关，保留账号状态。'):
                kindOf(r)==='cpa'?'将影响本站的请求分配。':
                r.schedulable===false?'调度仍为已暂停状态。':r.schedulable===true?'保留当前的调度开关设置。':'只更改账号状态。';
            const once=!schedule&&!!r.statusOnce;
            const grant=once?'仅授权本次启停，需 accounts.status 权限。不更改站点设置。':'';
            const impact=!confirming.target?'限流、异常和有效期限制仍然生效。':'';
            html=`<div id="confirmRemote"><p id="confirmText">确认在「${esc(site.name)}」对「${esc(r.name)}」${verb(schedule)}？</p>
            <div class="remoteHelp">${grant}${note}${impact}</div><div class="remoteActions">
            <button type="button" id="dismissRemote">取消</button>
            <button type="button" id="applyRemote" class="${confirming.target?'stopBtn':'enableBtn'}">${once?'授权本次并':'确认'}${verb(schedule)}</button></div></div>`;
        }
        return `<section id="remote">${html}<div id="remoteMsg" role="status">${esc(hint)}</div></section>`;
    }
    document.addEventListener('click',e=>{
        const b=e.target.closest('#remote button');
        if(!b||b.disabled||submitting||!current?.ready)return;
        const {r,status,route}=current;
        if(b.id==='dismissRemote'){confirming=null;redraw();return}
        const schedule=b.id==='changeSchedule';
        if(schedule||b.id==='changeStatus'){
            if(!(schedule?route:status))return;
            confirming={uid:uid(r),route:schedule,mark:markFor(r,schedule),target:schedule?r.schedulable:!r.disabled,until:sec()+90};
            redraw();
            $('confirmRemote')?.scrollIntoView({block:'nearest'});
            $('dismissRemote')?.focus({preventScroll:true});
            return;
        }
        if(b.id!=='applyRemote'||!confirming)return;
        const pending=confirming;
        confirming=null;
        if(pending.mark!==markFor(r,pending.route)||pending.uid!==uid(r)||pending.until<=sec()){
            redraw();
            if($('remoteMsg'))$('remoteMsg').textContent='确认已失效，请重新操作';
            return;
        }
        submitting=true;
        b.disabled=true;
        submit({action:pending.route?'accountSchedule':'accountStatus',site:r.site,id:r.id,
            ...(r.statusOnce&&!pending.route?{authorizeOnce:true}:{}),operationMark:pending.mark,target:pending.target});
    });
    return {view,reset,finish(){if(submitting)reset();submitting=false}};
}

