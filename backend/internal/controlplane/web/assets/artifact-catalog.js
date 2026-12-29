'use strict';
(() => {
  const root = $('#artifact-catalog'), content = $('#catalog-content'), status = $('#catalog-status');
  const form = $('#catalog-filter'), select = $('#team-select');
  const reasons = {
    POLICY_REQUIRED:'未配置验证策略', POLICY_CHANGED:'验证策略已变更', VERIFICATION_EXPIRED:'验证已过期',ACCESS_CHANGED:'授权或配置已变更',
    VERIFY_FAILED:'验证未通过', MISSING_EVIDENCE:'缺少有效验证证据', WORKFLOW_ERROR:'验证执行出错',ARGO_REJECTED:'验证请求或证据被拒绝',
    VERIFY_TIMEOUT:'验证超时',ARGO_UNAVAILABLE:'等待验证服务恢复',
    CHECK_REQUIRED:'等待仓库核验', VERIFICATION_REQUIRED:'等待项目验证', REGISTRY_CHANGED:'仓库配置已变更',
    REGISTRY_DENIED:'仓库拒绝访问', REGISTRY_ACCESS_FAILED:'无法读取仓库配置', INVALID_REFERENCE:'镜像引用无效',
    REGISTRY_UNREACHABLE:'仓库连接超时或不可达', REGISTRY_ERROR:'仓库响应异常', MANIFEST_MISSING:'仓库中找不到镜像',
    MANIFEST_TOO_LARGE:'清单超过大小限制', INVALID_MANIFEST:'清单格式无效', DIGEST_MISMATCH:'镜像摘要不一致'
  };
  const checks = {available:'可用',pending:'待核验',rejected:'已拒绝',unavailable:'不可用'};
  const verdicts = {pending:'等待中',running:'验证中',passed:'已通过',failed:'未通过',inconclusive:'无结论',canceled:'已取消'};
  const blocker = o => o.release_blocker ? '不可发布 · '+(reasons[o.release_blocker]||'验证未通过') : '';
  const date = value => value ? new Date(value).toLocaleString('zh-CN',{hour12:false}) : '';
  const url = params => '/artifacts?' + new URLSearchParams({view:'catalog',...params});
  let revision = 0, key = '';

  function node(tag, text, className = '') {
    const el = document.createElement(tag);
    el.textContent = text;
    el.className = className;
    return el;
  }
  function link(text, href) {
    const el = node('a', text);
    el.href = href;
    return el;
  }
  function checkBadge(check) {
    return node('span',checks[check]||'未知','badge '+(check==='available'?'success':check==='pending'?'warning':'error'));
  }
  function renderRunChecks(box, origin, team) {
    const checksLine=node('div','','ci-artifact-checks');
    checksLine.append('仓库核验',checkBadge(origin.availability));
    if(origin.checked_at)checksLine.append(node('time',date(origin.checked_at)));
    const params=new URLSearchParams({team,project:origin.project_id,view:'verification',run:origin.run_id});
    const verifyLine=node('div','','ci-artifact-checks');
    verifyLine.append(link('项目验证','/projects/detail?'+params),node('strong',verdicts[origin.verification_status]||'未验证'));
    if(origin.release_blocker)verifyLine.append(node('span',blocker(origin)));
    box.replaceChildren(checksLine,verifyLine);
  }
  window.RockArtifactCatalog={renderRunChecks};
  function table(labels) {
    const el = node('table', '');
    const row = el.createTHead().insertRow();
    for (const label of labels) row.append(node('th', label));
    content.append(el);
    return el.createTBody();
  }
  function renderImage(body, image, team) {
    const row = body.insertRow(), cell = row.insertCell();
    cell.append(link(image.repository, url({team,id:image.id})), node('small', image.registry_host));
    row.insertCell().append(node('code',image.digest));
    row.insertCell().textContent = date(image.created_at);
  }
  function renderHeader(image, team) {
    RockNavigation.detailTitle('/artifacts',image.registry_host+'/'+image.repository,url({team}));
    const line = node('div','','catalog-digest'), copy = node('button','复制摘要','button');
    copy.type = 'button';
    copy.onclick = async () => {
      try {await navigator.clipboard.writeText(image.digest);copy.textContent='已复制';}
      catch {copy.textContent='复制失败';}
    };
    line.append(node('code',image.digest),copy);
    content.append(link('全部已登记制品',url({team})),node('h2',image.registry_host+'/'+image.repository),line,node('h3','构建来源'));
  }
  function renderOrigin(body, origin, team) {
    const row = body.insertRow(), source = row.insertCell(), revision = row.insertCell(), run = row.insertCell();
    source.append(node('strong',origin.project_name || origin.project_id.slice(0,8)),node('small',origin.registry_key+' / v'+origin.registry_version));
    source.title = origin.image_reference;
    const sha = node('code',origin.commit_sha.slice(0,8));
    sha.title = origin.commit_sha;
    revision.append(sha,node('small',origin.branch));
    const params = new URLSearchParams({team,project:origin.project_id,view:'integration',run:origin.run_id});
    const sourceLabel=origin.workflow_template?.startsWith('team/')?origin.workflow_template.slice(5)+' / v'+origin.definition_version:'Rock 流水线';
    run.append(link('#'+origin.run_id.slice(0,8),'/projects/detail?'+params),node('small',sourceLabel));
    row.insertCell().append(checkBadge(origin.availability),node('small',date(origin.checked_at)));
    const result = row.insertCell();
    params.set('view','verification');
    result.append(link(verdicts[origin.verification_status]||'未验证','/projects/detail?'+params),node('small',blocker(origin)));
  }

  async function load(force = false) {
    const params = new URLSearchParams(location.search), team = select.value;
    const view = location.pathname==='/artifacts' ? params.get('view') : null;
    const catalog = view==='catalog';
    const next = [location.pathname,location.search,team,state.user?.id,state.authKey].join('|');
    if (!force && next===key) return;
    RockNavigation.detailTitle('/artifacts',null);
    key = next;
    const serial = ++revision;
    root.hidden = !catalog;
    const registries = view==='registries' || view==='platform';
    $('#artifact-live').hidden = catalog || registries;
    document.querySelectorAll('.catalog-tabs a').forEach(a=>{
      const active = new URL(a.href).searchParams.get('view') === (registries?'registries':null);
      if (active) a.setAttribute('aria-current','page');else a.removeAttribute('aria-current');
    });
    content.replaceChildren();status.textContent='';form.reset();
    if (!catalog) return;
    const id=params.get('id'), run=params.get('run_id');
    form.hidden = Boolean(id || run);
    if (!state.user || !state.teams.some(t=>t.team_id===team)) {status.textContent='请选择团队。';return;}
    if (params.get('team') && params.get('team')!==team) {
      content.append(link('查看当前团队制品',url({team})));status.textContent='制品链接属于其他团队。';return;
    }
    const filters = new URLSearchParams();
    for (const field of ['digest','registry_key','run_id','project_id']) {
      const value = params.get(field);
      if (value) filters.set(field,value);
      if (form.elements[field]) form.elements[field].value = value || '';
    }
    const base = '/v1/teams/'+encodeURIComponent(team)+'/artifacts';
    const read = suffix => request('已登记制品','GET',base+suffix,{auth:true,teamID:team,background:true});
    function valid(result) {
      if (serial!==revision || team!==select.value) return false;
      if (result.ok) return true;
      status.textContent = result.payload?.error?.message || '无法读取制品，请刷新重试。';
      if (!content.childElementCount) content.append(link('返回制品列表',url({team})));
      return false;
    }
    let body, imageID=id;
    async function page(cursor) {
      status.textContent='正在读取制品…';
      if (cursor) filters.set('cursor',cursor);
      if (run && !imageID) {
        const match = await read('?'+filters);
        if (!valid(match)) return;
        imageID=match.payload.data.items[0]?.id;
        if (!imageID) {content.append(link('返回制品列表',url({team})));status.textContent='本次运行未登记制品。';return;}
      }
      const result = await read((imageID?'/'+encodeURIComponent(imageID):'')+'?'+filters);
      if (!valid(result)) return;
      const data=result.payload.data, rows=imageID?data.origins:data.items;
      status.textContent='';
      if (!body) {
        if (imageID) renderHeader(data,team);
        if (!rows.length) {status.textContent=filters.size?'没有匹配的制品或来源。':'当前团队暂无已登记制品。';return;}
        body=table(imageID?['工程 / 仓库','提交 / 分支','运行记录','仓库核验','项目验证']:['镜像 / 仓库','摘要','首次登记时间']);
      }
      for (const item of rows) (imageID?renderOrigin:renderImage)(body,item,team);
      if (data.next_cursor) {
        const more=node('button','加载更多','button');
        more.onclick=()=>{more.remove();page(data.next_cursor);};
        content.append(more);
      }
    }
    await page();
  }
  form.onsubmit = event => {
    event.preventDefault();
    const params = new URLSearchParams({view:'catalog',team:select.value});
    for (const [k,v] of new FormData(form)) if (v.trim()) params.set(k,v.trim());
    RockNavigation.navigate('/artifacts',{search:'?'+params});
  };
  select.addEventListener('change',()=>{
    if (!root.hidden) RockNavigation.navigate('/artifacts',{search:'?view=catalog',replace:true});
  });
  $('#artifact-refresh').addEventListener('click',()=>load(true));
  for (const event of ['rock-navigation','rock-identity']) document.addEventListener(event,()=>load());
  load();

  const list=$('#verification-list'), notice=$('#verification-status');
  let epoch=0, timer;
  function evidence(v) {
    const details=node('details','');
    details.append(node('summary','验证证据 · #'+v.id.slice(0,8)));
    const fields=node('dl','','ci-inputs');
    for(const [label,value] of [['目标镜像',v.image],['策略版本','v'+v.policy_version],['策略摘要',v.policy_hash],['验证器',v.verifier],['验证步骤',v.step],['受理时间',date(v.created_at)],['结束时间',date(v.finished_at)],['有效期至',date(v.expires_at)],['原因',reasons[v.reason]]]){
      if(!value)continue;
      const group=node('div','');group.append(node('dt',label),node('dd',value));fields.append(group);
    }
    details.append(fields);return details;
  }
  async function loadVerifications(quiet=false) {
    clearTimeout(timer);
    const serial=++epoch, project=detailProject(),params=new URLSearchParams(location.search);
    if(!quiet){list.replaceChildren();notice.textContent='';}
    if(!project||params.get('view')!=='verification')return;
    const teamID=project.team_id, base='/v1/teams/'+encodeURIComponent(teamID);
    const selected=params.get('run');
    const canVerify=()=>teamID===select.value&&(RockRoles.canDevelop(selectedMembership())||RockRoles.has(selectedMembership(),'release_manager'));
    if(!quiet)notice.textContent='正在读取制品来源…';
    let pending=false;
    async function page(cursor='') {
      const query=new URLSearchParams();
      if(cursor)query.set('cursor',cursor);
      if(selected)query.set('run_id',selected);
      const result=await request('制品验证','GET',base+'/projects/'+encodeURIComponent(project.id)+'/artifact-origins?'+query,{auth:true,teamID,background:true});
      if(serial!==epoch||teamID!==select.value)return;
      if(!result.ok){list.replaceChildren();notice.textContent=result.payload?.error?.message||'读取验证记录失败。';return;}
      const {origins,next_cursor}=result.payload.data;
      const opened=new Set([...list.querySelectorAll('details[open]')].map(el=>el.parentElement.dataset.origin));
      if(!cursor)list.replaceChildren();
      notice.textContent=origins.length?'':'暂无已登记的制品来源。';
      if(selected&&!cursor)list.append(link('所有制品来源','/projects/detail?'+new URLSearchParams({team:teamID,project:project.id,view:'verification'})));
      for(const o of origins){
        const item=node('article','','verify-source'), line=node('div','','verify-line');
        item.dataset.origin=o.id;
        const name=node('div','');
        name.append(link(o.image_reference,url({team:teamID,run_id:o.run_id})),node('small',o.branch+' · '+o.commit_sha.slice(0,8)+' · '+date(o.created_at)));
        const active=['running','pending'].includes(o.verification_status);
        pending ||= active||o.availability==='pending';
        const verdict=node('div','');
        verdict.append(node('strong',verdicts[o.verification_status]||'未验证'),node('small',blocker(o)));
        line.append(name,node('span',checks[o.availability]||'未知','badge '+(o.availability==='available'?'success':'neutral')),verdict);
        const start=node('button',o.latest_verification?'重新验证':'运行验证','button');
        start.disabled=active||o.availability!=='available'||!o.policy_version||!canVerify();
        start.onclick=async()=>{
          if(start.disabled||serial!==epoch||!canVerify())return;
          start.disabled=true;clearTimeout(timer);
          const response=await request('运行验证','POST',base+'/artifact-origins/'+encodeURIComponent(o.id)+'/verifications',{auth:true,teamID,command:true,body:{policy_version:o.policy_version}});
          if(serial!==epoch)return;
          if(!response.ok){start.disabled=false;notice.textContent=response.payload?.error?.message||'提交失败。';return;}
          loadVerifications(true);
        };
        line.append(start);item.append(line);
        if(o.latest_verification){const info=evidence(o.latest_verification);info.open=opened.has(o.id);item.append(info);}
        list.append(item);
      }
      if(next_cursor){const more=node('button','加载更多','button');more.onclick=()=>{more.remove();page(next_cursor);};list.append(more);}
      if(pending&&!cursor&&!next_cursor)timer=setTimeout(()=>loadVerifications(true),5000);
    }
    await page();
  }
  $('#verification-refresh').onclick=()=>loadVerifications();
  document.addEventListener('rock-verification-context',()=>loadVerifications());
  document.addEventListener('rock-navigation',()=>{if(!detailProject())loadVerifications();});
  document.addEventListener('rock-identity',()=>loadVerifications());
  select.addEventListener('change',()=>loadVerifications());
  loadVerifications();
})();
