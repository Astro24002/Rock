'use strict';
(() => {
  const overview = $('#platform-overview'), admin = $('#admin-content');
  const panels = document.createElement('div');
  panels.className = 'ps-overview';
  panels.innerHTML = `
    <section class="ps-pending work-surface">
      <div class="section-heading"><h2>待处理事项</h2><a href="/admin/reclaims">资源回收站 ${ROCK_ICONS.ChevronRight}</a></div>
      <dl id="ps-pending"></dl>
    </section>
    <section class="ps-setup work-surface">
      <div class="section-heading"><h2>初始化清单</h2><button type="button" id="ps-skip" aria-controls="ps-steps"></button></div>
      <ul id="ps-steps"></ul>
    </section>`;
  panels.prepend($('#delivery-activity'));
  panels.insertBefore($('#overview-health').closest('.platform-services'), panels.lastElementChild);
  overview.append(panels);

  const probes = admin.querySelector('.admin-health-grid');
  const tabBar = admin.querySelector('.surface-tabs');
  tabBar.insertAdjacentHTML('afterbegin', `
    <div class="ps-tabs" role="group" aria-label="系统运行状态">
      <button type="button" data-ps="summary">运行概览</button>
      <button type="button" data-ps="tasks">后台任务</button>
      <button type="button" data-ps="permissions">权限自检</button>
      <button type="button" data-ps="logs">服务日志</button>
    </div>`);
  tabBar.insertAdjacentHTML('afterend', `
    <div id="ps-summary"><dl id="ps-build"></dl></div>
    <div class="section-heading" id="ps-header"><h2></h2><div><span id="ps-update" role="status"></span>
      <button type="button" class="button" id="ps-copy" title="复制脱敏诊断" aria-label="复制脱敏诊断">${ROCK_ICONS.Copy}</button></div>
    </div>
    <div id="ps-grid"></div>
    <div id="ps-logs" hidden>
      <div class="ps-tools">
        <select id="ps-container" aria-label="服务容器"><option>server</option><option>migrate</option><option>wait-database</option></select>
        <select id="ps-tail" aria-label="日志窗口">${[200,500,1000,2000,5000].map(n=>`<option value="${n}">最近 ${n} 行</option>`).join('')}</select>
        <select id="ps-level" aria-label="日志等级"><option value="">全部等级</option><option>ERROR</option><option>WARN</option><option>INFO</option><option>DEBUG</option></select>
        <input type="search" id="ps-query" aria-label="搜索日志" placeholder="搜索日志" maxlength="200" autocomplete="off">
        <label><input type="checkbox" id="ps-follow" checked> 跟随</label>
        <button type="button" class="button" id="ps-copy-log" title="复制筛选日志" aria-label="复制筛选日志">${ROCK_ICONS.Copy}</button>
      </div>
      <pre tabindex="0" aria-label="本实例服务日志" id="ps-output"></pre>
      <div class="ps-caption"><span id="ps-stream" role="status"></span><span id="ps-matches"></span></div>
    </div>`);
  $('#ps-summary').prepend(probes);

  const labels = {ok:'正常', degraded:'降级', error:'异常', disabled:'禁用', unconfigured:'未配置', unknown:'未知'};
  const reasons = {
    OK:'检查通过', CLEAN:'迁移完成', DIRTY:'迁移未完成', DISABLED:'已禁用', NOT_CONFIGURED:'尚未配置',
    CHECK_FAILED:'依赖检查失败', INVALID_CONFIG:'配置无效', UNAVAILABLE:'无法核实', ALLOWED:'已授权', DENIED:'未授权',
    NO_HEARTBEAT:'未收到心跳', NO_SCHEDULE:'无调度时间', OVERDUE:'心跳逾期', REPEATED_FAILURE:'连续失败', CYCLE_FAILED:'本次失败',
    NO_SERVICE_ACCOUNT:'服务账号不可用', NO_POD_IDENTITY:'缺少实例信息', REVIEW_FORBIDDEN:'自检权限不足', REVIEW_FAILED:'自检失败'
  };
  const names = {
    database:'数据库', schema:'数据库结构', kubernetes:'Kubernetes · SA', argo:'Argo Workflows', prometheus:'Prometheus',
    repository_sync:'代码仓库同步', history_watch:'资源历史监听', history_cleanup:'资源历史清理', project_ci:'项目 CI',
    artifact_check:'制品检测', verification:'部署验证', runtime_observer:'运行采集', deployment:'应用部署',
    oci_copy:'镜像复制', oci_health:'平台仓库检测', oci_snapshot:'镜像目录同步',
    environment_lifecycle:'环境回收与恢复', retention_cleanup:'审计记录清理'
  };
  const titles = {summary:'依赖与服务', tasks:'后台任务', permissions:'服务账号权限'};
  const tabs = [...admin.querySelectorAll('[data-ps]')];
  const node = (tag,text) => { const n=document.createElement(tag); n.textContent=text; return n; };
  const count = n => Number.isSafeInteger(n) && n>=0 ? n.toLocaleString() : '未知';
  const date = value => value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString('zh-CN',{hour12:false}) : '未知';
  const badge = (key,text) => {
    const el=node('span',text || labels[key] || '未知');
    el.className='ps-state'; el.dataset.state=key || 'unknown';
    return el;
  };
  function fact(target,label,value) {
    const pair=document.createElement('div'), dd=document.createElement('dd');
    dd.append(value); pair.append(node('dt',label),dd); target.append(pair);
  }
  let tab='summary', owner='', skipped=false, pending, timer, copyText='', lines=[], truncated=false;
  const skipKey=()=>`rock:setup:${state.user?.id}`;
  function showSetup(){
    $('#ps-steps').hidden=skipped;
    $('#ps-skip').textContent=skipped?'显示清单':'跳过';
    $('#ps-skip').setAttribute('aria-expanded',String(!skipped));
  }
  $('#ps-skip').onclick=()=>{
    skipped=!skipped;
    try { localStorage.setItem(skipKey(),skipped?'1':'0'); } catch {}
    showSetup();
  };
  function renderOverview(data){
    const a=data?.actions || {}, checks=Array.isArray(data?.checks)?data.checks:[];
    const status=name=>checks.find(c=>c.name===name)?.state;
    const counts=$('#ps-pending'), steps=$('#ps-steps');
    counts.replaceChildren(); steps.replaceChildren();
    const runtimeCount=n=>data?.observer_enabled===false ? badge('disabled','采集已禁用') : count(n);
    fact(counts,'运行异常',runtimeCount(a.runtime_issues));
    fact(counts,'运行状态未知',runtimeCount(a.runtime_unknown));
    fact(counts,'待回收命名空间',count(a.pending_reclaims));
    for(const [label,key,href] of [
      ['修改初始密码',a.password_changed],['连接服务账号',status('kubernetes'),'/admin/status'],
      ['创建首个团队',a.first_team,'/admin/teams'],['添加首位成员',a.first_member,'/admin/teams'],['配置 CI',status('argo'),'/admin/settings/integrations']
    ]){
      const li=document.createElement('li'), name=node(href?'a':'span',label);
      if(href) name.href=href;
      const done=key===true || key==='ok';
      li.append(name,done?badge('ok','已完成'):key===false?badge('degraded','待完成'):badge(key));
      steps.append(li);
    }
    showSetup();
  }
  function renderStatus(data){
    const build=$('#ps-build'), grid=$('#ps-grid');
    build.replaceChildren(); grid.replaceChildren();
    const summary=tab==='summary', checks=summary?data?.checks:data?.items;
    if(!Array.isArray(checks) || !checks.length) throw Error();
    if(summary){
      const b=data.build || {}, seconds=b.uptime_seconds;
      fact(build,'服务版本',b.version || '未知');
      fact(build,'提交',b.commit?.slice(0,12) || '未知');
      fact(build,'构建时间',date(b.built_at));
      fact(build,'运行时长',Number.isSafeInteger(seconds)?`${Math.floor(seconds/86400)} 天 ${Math.floor(seconds/3600)%24} 时 ${Math.floor(seconds/60)%60} 分 ${seconds%60} 秒`:'未知');
      fact(build,'Schema',count(data.schema_version));
    }
    const table=document.createElement('table'); table.setAttribute('aria-label',titles[tab]);
    const head=table.createTHead().insertRow(), body=table.createTBody();
    const headers={summary:['服务','状态','延迟','检查结果','检查时间'],tasks:['任务','状态','最近心跳','最后成功','连续失败','下次执行'],permissions:['范围','资源','动作','权限','检查结果','检查时间']};
    for(const text of headers[tab]) head.append(node('th',text));
    for(const item of checks){
      const tr=body.insertRow(), stateLabel=badge(item.state), reason=reasons[item.reason] || '未知';
      stateLabel.title=reason;
      const row=summary?[names[item.name],stateLabel,Number.isFinite(item.latency_ms)?`${item.latency_ms} ms`:'-',reason,date(item.checked_at)]:
        tab==='tasks'?[names[item.name],stateLabel,date(item.heartbeat),date(item.last_success),count(item.consecutive_failures),date(item.next_run)]:
        [{self:'本实例',cluster:'集群',all:'所有命名空间'}[item.scope],item.name+(item.group?' · '+item.group:''),item.verb,stateLabel,reason,date(item.checked_at)];
      for(const cell of row) tr.insertCell().append(cell || '未知');
    }
    grid.append(table);
    // Keep overview actions and future unrelated response fields off the clipboard.
    const fields=['name','state','reason','latency_ms','checked_at','heartbeat','last_success','consecutive_failures','next_run','scope','group','verb'];
    const pick=(item,keys)=>Object.fromEntries(keys.map(key=>[key,item[key]]));
    const report=summary?{build:pick(data.build || {},['version','commit','built_at','uptime_seconds']),schema_version:data.schema_version}:{};
    report[summary?'checks':'items']=checks.map(item=>pick(item,fields));
    copyText=JSON.stringify(report,null,2);
    $('#ps-copy').disabled=false;
    $('#ps-update').textContent='更新于 '+new Date().toLocaleTimeString('zh-CN');
  }

  const logs=$('#ps-output'), follow=$('#ps-follow'), message=$('#ps-stream');
  function drawLogs(){
    const level=$('#ps-level').value, q=$('#ps-query').value.toLowerCase();
    const visible=lines.filter(line=>(!level || line.split(' ',2)[1]===level) && line.toLowerCase().includes(q));
    const bottom=logs.scrollHeight-logs.clientHeight-logs.scrollTop<24;
    logs.textContent=visible.join('\n');
    if(bottom && follow.checked) logs.scrollTop=logs.scrollHeight;
    $('#ps-copy-log').disabled=!visible.length;
    $('#ps-matches').textContent=`${visible.length} / ${lines.length} 行`+(truncated?' · 已截断':'');
  }
  function clearLogs(){ lines=[]; truncated=false; message.textContent=''; drawLogs(); }
  function batch(data){
    if(data.error) throw data.error;
    if(typeof data.logs!=='string') throw Error();
    if(data.logs) lines.push(...data.logs.split('\n'));
    const tail=Number($('#ps-tail').value);
    truncated ||= data.truncated || lines.length>tail;
    lines=lines.slice(-tail);
    let size=0;
    for(let i=lines.length-1;i>=0;i--){
      size+=lines[i].length+1;
      if(size>2*1024*1024){lines=lines.slice(i+1);truncated=true;break;}
    }
    message.textContent=follow.checked?'跟随中':'快照';
    drawLogs();
  }
  async function loadLogs(signal){
    clearLogs(); message.textContent='正在连接…';
    const path='/v1/admin/status/logs/'+$('#ps-container').value+'?tailLines='+$('#ps-tail').value;
    const res=await fetch(path,{cache:'no-store',signal,headers:{Accept:follow.checked?'text/event-stream':'application/json'}});
    if(!res.ok) throw res.status;
    if(!follow.checked){
      const data=(await res.json()).data;
      if(!signal.aborted) batch(data);
      return;
    }
    const reader=res.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf='';
    try {
      while(!signal.aborted){
        const {value,done}=await reader.read();
        if(done || signal.aborted) break;
        buf+=value;
        let end;
        while((end=buf.indexOf('\n\n'))>=0){
          const frame=buf.slice(0,end); buf=buf.slice(end+2);
          if(frame.startsWith('data: ')) batch(JSON.parse(frame.slice(6)));
        }
        if(buf.length>3*1024*1024) throw Error();
      }
    } finally { reader.cancel().catch(()=>{}); }
    if(signal.aborted) return;
    if($('#ps-container').value!=='server') {message.textContent='日志已结束';return;}
    message.textContent='连接已结束，正在重连…';
    timer=setTimeout(refresh,3000);
  }
  async function copy(value,feedback){
    try {await navigator.clipboard.writeText(value);feedback.textContent='已复制';}
    catch {feedback.textContent='复制失败';}
  }
  $('#ps-copy').onclick=()=>copy(copyText,$('#ps-update'));
  $('#ps-copy-log').onclick=()=>copy(logs.textContent,message);
  $('#ps-query').oninput=$('#ps-level').onchange=drawLogs;
  $('#ps-container').onchange=()=>{follow.checked=$('#ps-container').value==='server';refresh();};
  $('#ps-tail').onchange=follow.onchange=refresh;

  function stop(){
    clearTimeout(timer);pending?.abort();pending=null;
    copyText=''; $('#ps-copy').disabled=true;
  }
  function reset(){
    stop();clearLogs();$('#ps-query').value='';$('#ps-level').value='';
    $('#ps-container').value='server';$('#ps-tail').value='200';follow.checked=true;
    $('#ps-build').replaceChildren();$('#ps-grid').replaceChildren();$('#ps-update').textContent='';
    $('#ps-pending').replaceChildren();$('#ps-steps').replaceChildren();
  }
  function current(){
    return state.authKey && state.user?.platform_admin && !document.hidden && ['/admin','/admin/status'].includes(location.pathname);
  }
  async function refresh(){
    stop();
    if(!current()) return;
    const home=location.pathname==='/admin', logTab=!home && tab==='logs';
    pending=new AbortController();const {signal}=pending;
    try {
      if(logTab) return await loadLogs(signal);
      if(!home) $('#ps-update').textContent='正在更新…';
      const path='/v1/admin/status'+(home || tab==='summary'?'':'/'+tab);
      const res=await fetch(path,{signal,cache:'no-store',headers:{Accept:'application/json'}});
      if(!res.ok) throw res.status;
      const data=(await res.json()).data;
      if(signal.aborted) return;
      if(home) renderOverview(data); else renderStatus(data);
    } catch(error){
      if(signal.aborted) return;
      if(error===401 || error===403){
        reset();
        if(error===401) document.dispatchEvent(new Event('rock-session-expired'));
        else RockNavigation.navigate('/workbench',{replace:true});
        return;
      }
      if(logTab){
        clearLogs();
        message.textContent=({404:'本实例没有该容器',409:'实例身份已变更',503:'日志不可用，请检查实例和服务账号权限'})[error] || '日志读取失败';
        if(typeof error!=='number' && follow.checked) timer=setTimeout(refresh,5000);
        return;
      }
      if(home) renderOverview(null);
      else {$('#ps-build').replaceChildren();$('#ps-grid').replaceChildren();$('#ps-update').textContent='状态未知，请刷新重试';}
    }
    if(!signal.aborted) timer=setTimeout(refreshActive,30000);
  }
  function refreshActive(){
    if(!current()) return;
    // Reuse the overview's existing generation guard for totals and health.
    if(location.pathname==='/admin' && !$('#refresh-overview').disabled) {
      $('#refresh-overview').click();
      return;
    }
    if(tab==='summary') checkHealth();
    refresh();
  }
  function select(next){
    tab=next;
    for(const button of tabs) button.setAttribute('aria-pressed',String(button.dataset.ps===tab));
    $('#ps-summary').hidden=tab!=='summary';
    $('#ps-logs').hidden=tab!=='logs';
    $('#ps-grid').hidden=$('#ps-header').hidden=tab==='logs';
    $('#ps-header h2').textContent=titles[tab] || '';
    $('#ps-grid').replaceChildren();clearLogs();refresh();
  }
  function activate(){
    if(!current()){reset();owner='';return;}
    const key=state.authKey+':'+state.user.id+':'+location.pathname;
    if(owner===key && pending) return;
    reset();owner=key;
    try {skipped=localStorage.getItem(skipKey())==='1';} catch {skipped=false;}
    if(location.pathname==='/admin'){ renderOverview(null);refresh(); }
    else select('summary');
  }
  for(const button of tabs) button.onclick=()=>select(button.dataset.ps);
  $('#refresh-admin-health').addEventListener('click',refresh);
  $('#refresh-overview').addEventListener('click',refresh);
  for(const event of ['rock-navigation','rock-identity']) document.addEventListener(event,activate);
  document.addEventListener('visibilitychange',()=>{
    if(document.hidden){stop();clearLogs();}
    else if(!owner) activate();
    else refreshActive();
  });
  window.addEventListener('pagehide',reset);
  window.addEventListener('pageshow',activate);
  window.RockIdentityReady.then(activate);
})();
