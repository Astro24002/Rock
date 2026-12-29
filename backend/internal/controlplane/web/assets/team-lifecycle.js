'use strict';
(() => {
  const page = $('#team-admin-section'), detail = $('#account-team-detail');
  const list = $('#account-teams-list'), close = $('#close-team-detail');
  const labels = {
    projects:'项目', applications:'应用', deployments:'部署', team_delivery_environments:'交付环境',
    project_ci_runs:'在途构建', verifications:'在途验证', workspaces:'开发空间', credentials:'有效凭证',
    application_bindings:'应用绑定', releases:'发布版本', team_deployment_targets:'部署目标',
    namespace_grants:'命名空间授权', namespace_lifecycle:'未完成的命名空间记录',
    development_environments:'开发环境', team_registries:'镜像仓库', model_providers:'模型服务',
    platform_registry_grants:'平台仓库授权', platform_image_copies:'进行中的镜像复制',
    model_bindings:'模型绑定', artifacts:'制品', resource_submissions:'资源操作', operations:'在途操作',
    outbox:'投递任务', team_workflow_definitions:'工作流', team_ci_secret_refs:'构建密钥引用',
    environment_type_teams:'环境类型授权'
  };
  const quotas = {total_limit:'总计',daily_limit:'每日（UTC）',monthly_limit:'每月（UTC）'};
  const currentPage = () => state.user?.platform_admin && location.pathname === '/admin/teams';
  const path = id => '/v1/admin/teams/' + encodeURIComponent(id);
  const quotaPath = id => '/v1/admin/settings/project-quotas/' + encodeURIComponent(id);
  let generation = 0, restoring = true, selected, busy = false;

  function node(tag, text = '', style = '') {
    const el = document.createElement(tag);
    el.className = style;
    el.textContent = text;
    return el;
  }
  function button(text, action, style = '') {
    const el = node('button',text,'button '+style);
    el.type = 'button';
    el.addEventListener('click',action);
    return el;
  }
  function field(id, label, value, properties) {
    const group = node('div','','field'), title = node('label',label), input = node('input');
    title.htmlFor = id;
    Object.assign(input,{id,value,...properties});
    group.append(title,input);
    return group;
  }
  function badge(team) {
    const active = team.status === 'active';
    return node('span',active?'已启用':team.status==='suspended'?'已暂停':'已禁用','badge '+(active?'success':'warning'));
  }
  function feedback(target, text, error = false) {
    target.textContent = text;
    target.hidden = !text;
    target.className = 'inline-feedback '+(error?'error':'success');
  }

  $('#team-create-feedback').before(field('account-team-note','备注（选填）','',{maxLength:500}));
  const overview = node('section','','team-overview'), extensions = node('div');
  extensions.id = 'team-lifecycle-extensions';
  detail.prepend(overview);
  detail.append(extensions);
  close.textContent = '返回列表';
  close.hidden = true;
  $('#open-create-team').before(close);
  const dialog = node('dialog','','admin-dialog'), title = node('h2'), form = node('form','','project-form');
  dialog.id = 'team-lifecycle-dialog';
  title.id = 'team-lifecycle-title';
  dialog.setAttribute('aria-labelledby',title.id);
  dialog.append(title,form);
  page.append(dialog);
  dialog.addEventListener('cancel',event => { if (busy) event.preventDefault(); });
  dialog.addEventListener('close',() => { form.replaceChildren(); form.onsubmit = null; });

  function open(action, team, values = {}) {
    if (busy || !currentPage() || team !== selected) return;
    const key = state.authKey, revision = generation;
    const captions = {edit:'编辑团队',disable:'禁用团队',enable:'启用团队',delete:'删除团队',resume:'确认恢复投递',quota:'项目配额'};
    const descriptions = {
      disable:'立即阻止团队访问和新投递。已运行的应用不受影响，在途操作只收集结果。',
      enable:'恢复有效成员的团队访问。暂停的任务仍需另行确认。',
      resume:'重新校验执行权限后，继续处理暂停的构建、验证和交付任务。',
      delete:'删除后将解除全部成员关系，保留用户账号和审计记录。团队标识不能再次使用。'
    };
    title.textContent = captions[action]+' · '+team.name;
    const warning = node('div'), actions = node('div','','dialog-actions');
    warning.setAttribute('role','alert');
    warning.hidden = true;
    const cancel = button('取消',() => dialog.close());
    const submit = node('button',action==='edit'||action==='quota'?'保存':captions[action],
      'button '+(['delete','disable'].includes(action)?'danger':'primary'));
    submit.type = 'submit';
    actions.append(cancel,submit);
    form.replaceChildren();
    if (descriptions[action]) form.append(node('p',descriptions[action]));
    if (action === 'edit') {
      form.append(field('team-edit-name','团队名称',team.name,{required:true,maxLength:32}),
        field('team-edit-note','备注（选填）',team.note||'',{maxLength:500}));
    } else if (action === 'quota') {
      for (const [name,label] of Object.entries(quotas)) {
        form.append(field('team-'+name,label,values[name],{type:'number',min:0,max:2147483647,step:1,required:true}));
      }
    } else if (action === 'delete') {
      form.append(field('team-confirm-name','输入团队名称确认删除','',{required:true,autocomplete:'off'}));
    }
    form.append(warning,actions);
    let previous, requestKey;
    form.onsubmit = async event => {
      event.preventDefault();
      if (busy || key !== state.authKey || !currentPage() || revision !== generation || selected !== team) return;
      let body = {expected_version:team.version};
      if (action === 'edit') {
        body.name = $('#team-edit-name').value.trim();
        body.note = $('#team-edit-note').value.trim();
        if (!body.name) return feedback(warning,'请输入团队名称。',true);
        if (body.name === team.name) delete body.name;
        else if (!/^[\p{L}\p{Nd}-]{1,32}$/u.test(body.name)) return feedback(warning,'团队名称最多 32 个字符，仅限文字、数字和连字符（-）。',true);
      } else if (action === 'quota') {
        body = Object.fromEntries(Object.keys(quotas).map(name => [name,$('#team-'+name).valueAsNumber]));
      } else if (action === 'delete') {
        body.confirm_name = $('#team-confirm-name').value;
        if (body.confirm_name !== team.name) return feedback(warning,'团队名称不匹配。',true);
      } else if (action === 'resume') body.confirm_resume = true;
      else body.status = action==='disable'?'disabled':'active';
      const payload = JSON.stringify(body);
      if (previous !== payload) requestKey = idempotencyKey();
      previous = payload;
      busy = true;
      form.inert = true;
      submit.setAttribute('aria-busy','true');
      const method = action==='quota'?'PUT':action==='delete'?'DELETE':'PATCH';
      const result = await request(captions[action],method,action==='quota'?quotaPath(team.id):path(team.id),
        {auth:true,command:true,key:requestKey,body});
      busy = false;
      form.inert = false;
      submit.removeAttribute('aria-busy');
      if (key !== state.authKey || !currentPage() || revision !== generation || !dialog.open) return;
      if (!result.ok) {
        const error = result.payload?.error;
        const reasons = Object.entries(error?.blockers||{}).map(([kind,count]) => (labels[kind]||kind)+'：'+count);
        feedback(warning,[error?.message||authMessage(result),...reasons].join(' '),true);
        return;
      }
      dialog.close();
      if (action === 'delete') close.click();
      feedback($('#teams-feedback'),action==='quota'?'项目配额已保存。':captions[action]+'成功。');
      if (['enable','disable','delete'].includes(action)) await loadIdentity();
      else $('#refresh-teams').click();
    };
    dialog.showModal();
    if (action==='disable'||action==='resume') cancel.focus();
  }

  async function showOverview(team, revision) {
    const key = state.authKey, active = team.status==='active';
    const heading = node('div','','section-heading'), identity = node('div','','team-identity');
    const actions = node('div','','admin-actions');
    identity.append(node('h2',team.name),badge(team),node('span',team.slug,'team-slug'));
    actions.append(button('编辑团队',() => open('edit',team)),
      button(active?'禁用团队':'启用团队',() => open(active?'disable':'enable',team)),
      button('删除团队',() => open('delete',team),'danger'));
    heading.append(identity,actions);
    const stats = node('div','正在读取资源统计…','team-stats'), config = node('div','正在读取项目配额…','team-config');
    overview.replaceChildren(heading);
    if (team.note) overview.append(node('p',team.note,'team-note'));
    overview.append(node('h3','资源统计'),stats,node('h3','项目配额'),config);
    const options = {auth:true,background:true};
    const [resources,quota] = await Promise.all([request('团队资源统计','GET',path(team.id)+'/resources',options),
      request('项目配额','GET',quotaPath(team.id),options)]);
    if (key !== state.authKey || revision !== generation || !currentPage()) return;
    const data = resources.payload?.data;
    if (!resources.ok || !data?.counts || data.version !== team.version) stats.textContent = '资源统计不可用，请刷新。';
    else {
      stats.replaceChildren();
      const kinds = new Set(['projects','applications','deployments','team_delivery_environments','workspaces',...Object.keys(data.counts)]);
      for (const kind of kinds) {
        const metric = node('div');
        metric.append(node('span',labels[kind]||kind),node('strong',String(data.counts[kind]??0)));
        stats.append(metric);
      }
      if (data.paused && active) actions.prepend(button('恢复投递（'+data.paused+'）',() => open('resume',team),'primary'));
    }
    const limits = quota.payload?.data;
    if (!quota.ok || !Object.keys(quotas).every(name => Number.isInteger(limits?.[name]))) config.textContent = '项目配额不可用，请刷新。';
    else {
      config.replaceChildren(...Object.entries(quotas).map(([name,label]) => node('span',label+' '+limits[name])),
        button('调整配额',() => open('quota',team,limits)));
    }
  }

  function setRoute(id) {
    if (!currentPage()) return;
    const search = id?'?id='+encodeURIComponent(id):'';
    if (location.search !== search) history.pushState(null,'',location.pathname+search);
  }
  list.addEventListener('click',event => {
    const id = event.target.closest('[data-manage-team]')?.dataset.manageTeam;
    if (id) {
      setRoute(id);
      queueMicrotask(() => { if (selected?.id === id) close.focus(); });
    }
  },true);
  close.addEventListener('click',() => setRoute(''),true);
  function render(teams, id) {
    if (!currentPage()) return;
    const revision = ++generation;
    if (dialog.open) dialog.close();
    const rows = new Map([...list.querySelectorAll('[data-account-team]')].map(row => [row.dataset.accountTeam,row]));
    for (const team of teams) {
      const row = rows.get(team.id);
      if (!row) continue;
      row.querySelector('strong').after(badge(team));
      row.querySelector('button').textContent = '查看详情';
    }
    if (restoring) {
      restoring = false;
      const requested = new URLSearchParams(location.search).get('id');
      if (requested && rows.has(requested) && requested !== id) {
        rows.get(requested).querySelector('button').click();
        return;
      }
      if (!rows.has(requested) && id) { close.click(); return; }
      if (requested && !rows.has(requested)) feedback($('#teams-feedback'),'团队不存在或已不可用。',true);
    }
    selected = teams.find(team => team.id === id);
    RockNavigation.detailTitle('/admin/teams', selected?.name);
    if (selected) setRoute(id);
    else if (!id && location.search) history.replaceState(null,'',location.pathname);
    list.hidden = Boolean(selected);
    close.hidden = !selected;
    page.classList.toggle('team-detail-open',Boolean(selected));
    $('#account-team-title').parentElement.hidden = list.hidden;
    $('#account-members-list').inert = Boolean(selected && selected.status!=='active');
    detail.querySelector('section.account-memberships').hidden = Boolean(selected && selected.status!=='active');
    detail.classList.toggle('team-inactive',Boolean(selected && selected.status!=='active'));
    overview.replaceChildren();
    if (selected) {
      $('#account-members-title').textContent = '团队成员';
      showOverview(selected,revision);
    }
    document.dispatchEvent(new CustomEvent('team-lifecycle:select',{detail:{teamID:selected?.id||''}}));
  }
  function reset() {
    RockNavigation.detailTitle('/admin/teams', null);
    generation++;
    restoring = true;
    selected = null;
    close.hidden = true;
    detail.hidden = true;
    page.classList.remove('team-detail-open');
    if (dialog.open) dialog.close();
    overview.replaceChildren();
  }
  document.addEventListener('rock-navigation',reset);
  document.addEventListener('rock-identity',reset);
  window.teamLifecycle = {render};
})();
