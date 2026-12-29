(() => {
  'use strict';
  const catalogue = document.getElementById('environment-types');
  const recycle = document.getElementById('environment-reclaims');
  const statusNames = {pending:'待回收', reclaiming:'回收中', completed:'已回收', exception:'异常'};
  let generation = 0, poll, modal, teamID = '', filterTeam = '', filterStatus = '';
  function node(tag, text, className) {
    const el = document.createElement(tag);
    if (text != null) el.textContent = text;
    if (className) el.className = className;
    return el;
  }
  function button(label, click, primary = false) {
    const el = node('button', label, primary ? 'button primary' : 'button');
    el.type = 'button'; el.onclick = click;
    return el;
  }
  function field(title, input) {
    const label = node('label', title, 'field'); label.append(input); return label;
  }
  function select(label, options, current) {
    const el = node('select'); el.setAttribute('aria-label', label);
    for (const [id, name] of options) el.add(new Option(name, id));
    el.value = current; return el;
  }
  function pagedList(mount, headers) {
    let rows = [], scope;
    const pager = tablePager(renderPage);
    const table = node('table', null, 'platform-env-table');
    const titles = table.createTHead().insertRow();
    for (const text of headers) titles.append(node('th', text));
    const body = table.createTBody();
    function renderPage() {
      body.replaceChildren();
      for (const row of pager.slice(rows,scope)) {
        const tr = body.insertRow();
        for (const value of row) tr.insertCell().append(value || '－');
      }
    }
    return (items, key) => {
      rows = items;
      scope = key;
      renderPage();
      mount.append(table);
      if (!rows.length) mount.append(node('div', '暂无记录', 'empty-content'));
      mount.append(pager.bar);
    };
  }
  const listTypes = pagedList(catalogue,['环境类型','标识','来源','授权团队','备注','操作']);
  const listReclaims = pagedList(recycle,['Namespace / UID','原团队','删除人','删除时间','状态','操作']);
  async function api(path, method = 'GET', body) {
    const result = await request('环境管理', method, '/v1/admin' + path, {auth:true, command:method !== 'GET', body, background:true});
    if (!result.ok) throw new Error(result.payload?.error?.message || '操作失败，请刷新核对。');
    return result.payload.data;
  }
  function editor(title, submit, save) {
    modal?.close();
    const dialog = node('dialog', null, 'admin-dialog platform-env-dialog');
    const form = node('form', null, 'project-form');
    const body = node('div', null, 'platform-env-fields');
    const error = node('div'); error.setAttribute('role', 'alert');
    const actions = node('div', null, 'dialog-actions');
    const cancel = button('取消', () => dialog.close());
    const confirm = node('button', submit, 'button primary');
    actions.append(cancel, confirm); form.append(body, error, actions);
    dialog.setAttribute('aria-label', title); dialog.append(node('h2', title), form);
    document.body.append(dialog); modal = dialog;
    dialog.onclose = () => { if (modal === dialog) modal = null; dialog.remove(); };
    dialog.oncancel = e => { if (cancel.disabled) e.preventDefault(); };
    form.onsubmit = async e => {
      e.preventDefault();
      if (confirm.disabled || cancel.disabled || !dialog.open || !state.user?.platform_admin) return;
      cancel.disabled = confirm.disabled = true; error.textContent = '';
      try {
        await save();
        if (dialog.open) {dialog.close(); refresh();}
      } catch (err) {
        error.textContent = err.message;
        cancel.disabled = confirm.disabled = false;
      }
    };
    dialog.showModal();
    return {body, confirm};
  }
  function checks(values, chosen) {
    const group = node('div', null, 'platform-env-checks');
    for (const entry of values) {
      const input = node('input'); input.type = 'checkbox'; input.value = entry.id;
      input.checked = chosen.includes(entry.id);
      const label = node('label'); label.append(input, `${entry.name} · ${entry.slug}`); group.append(label);
    }
    if (!values.length) group.textContent = '暂无可选项';
    return group;
  }
  const checked = group => Array.from(group.querySelectorAll('input:checked'), input => input.value);
  function typeDialog(teams, item, owner) {
    const name = node('input'), slug = node('input'), note = node('textarea');
    name.required = slug.required = true; name.maxLength = 80; slug.maxLength = 63;
    name.value = item?.name || ''; slug.value = item?.slug || ''; slug.readOnly = !!item;
    note.maxLength = 500; note.rows = 2; note.value = item?.note || '';
    const builtin = !!item?.builtin;
    let members;
    const {body} = editor(owner ? '新增并授权' : item ? '编辑环境类型' : '创建环境类型', '保存', () => {
      const data = {name:name.value.trim(), note:note.value.trim(), scope:builtin?'global':'teams',
        team_ids:owner ? [owner.id] : members ? checked(members) : []};
      if (item) return api('/environment-types/'+item.id, 'PATCH', {...data,expected_version:item.version});
      return api('/environment-types', 'POST', {...data,slug:slug.value.trim()});
    });
    body.append(field('类型名称', name), field('类型标识', slug));
    if (owner) body.append(node('p', '仅授权给 '+owner.name));
    else if (!builtin) {
      const options = teams.filter(t=>t.status==='active' || item?.team_ids?.includes(t.id));
      const selected = item?.scope==='global' ? options.map(t=>t.id) : item?.team_ids || [];
      members = checks(options, selected);
      const group = node('fieldset', null, 'platform-env-teams');
      group.append(node('legend','授权团队'), members);
      body.append(group);
    }
    body.append(field('备注（可选）', note));
    name.focus();
  }
  function renderTypes(types, teams) {
    const add = document.getElementById('type-add'); add.disabled = false;
    add.onclick = () => typeDialog(teams);
    catalogue.replaceChildren();
    listTypes(types.map(t => {
      const actions = node('div', null, 'team-directory-actions');
      const remove = button('删除', () => {
        const {body} = editor('删除环境类型', '确认删除', () => api('/environment-types/'+t.id, 'DELETE', {expected_version:t.version}));
        body.append(node('p', `确认删除 ${t.name}（${t.slug}）？`));
      });
      remove.disabled = t.builtin || t.in_use;
      if (remove.disabled) remove.title = t.builtin ? '内置类型不可删除' : '使用中的类型不可删除';
      actions.append(button('编辑', () => typeDialog(teams,t)), remove);
      const names = teams.filter(team => t.team_ids?.includes(team.id)).map(team => team.name);
      return [node('strong',t.name),node('code',t.slug),t.builtin?'内置':'自定义',t.scope==='global'?'所有团队':names.join('、') || '未授权',t.note,actions];
    }));
  }
  function renderTeam(mount, types, teams) {
    const owner = teams.find(t => t.id === teamID);
    if (!owner) return;
    const assigned = types.filter(t => t.team_ids?.includes(teamID));
    const global = types.filter(t => t.scope === 'global');
    const head = node('div', null, 'section-heading');
    const actions = node('div', null, 'team-directory-actions');
    actions.append(button('选择环境类型', () => {
      const options = checks(types.filter(t => t.scope === 'teams'), assigned.map(t => t.id));
      const {body} = editor('授权环境类型 · '+owner.name, '保存', () => api('/teams/'+owner.id+'/environment-types', 'PUT', {type_ids:checked(options)}));
      body.append(options);
    }), button('新增并授权', () => typeDialog(teams,null,owner), true));
    head.append(node('h3','环境类型'),actions);
    mount.replaceChildren(head, node('p','全局可用：'+(global.map(t => t.name).join('、') || '无')),node('p','单独授权：'+(assigned.map(t => t.name).join('、') || '无')));
  }
  async function preflight(row, trigger) {
    const current = generation;
    clearTimeout(poll); trigger.disabled = true;
    const path = '/reclaims/'+row.id;
    try {
      const plan = await api(path+'/preflight','POST',{});
      if (current !== generation || plan.name !== row.name) return;
      const confirmation = node('input'); confirmation.required = true;
      const {body, confirm} = editor('回收 Namespace', '确认回收', () => {
        if (confirmation.value !== plan.name || Date.now() >= Date.parse(plan.expires_at)) throw new Error('名称不符或预检已过期，请重新预检。');
        return api(path+'/confirm','POST',{plan_id:plan.plan_id,confirm_name:confirmation.value});
      });
      confirm.disabled = true; confirmation.oninput = () => {confirm.disabled = confirmation.value !== plan.name;};
      body.append(node('strong',`${row.team_name} · ${plan.name}`),node('code','UID: '+row.uid),
        node('p', plan.pvc_risk ? '包含 PVC，回收可能永久删除持久化数据。' : '将永久删除此 Namespace 及其中的所有资源。','platform-env-danger'));
      const summary = node('div',null,'platform-env-counts');
      for (const [resource,count] of Object.entries(plan.counts)) if (count) summary.append(node('div',`${resource} · ${count}`));
      body.append(summary,node('small','预检有效至 '+new Date(plan.expires_at).toLocaleString()),field('输入完整名称 '+plan.name+' 确认', confirmation));
      confirmation.focus();
    } catch (e) {
      if (current === generation) recycle.prepend(node('p', e.message, 'platform-env-danger'));
    } finally {trigger.disabled = false;}
  }
  function renderReclaims(rows,teams) {
    const filters = node('div',null,'team-directory-actions');
    const team = select('所属团队',[['','全部团队'],...teams.map(t=>[t.id,t.name])],filterTeam);
    const status = select('回收状态',[['','全部状态'],...Object.entries(statusNames)],filterStatus);
    team.onchange = status.onchange = () => {filterTeam = team.value; filterStatus = status.value; refresh();};
    filters.append(team,status); recycle.replaceChildren(filters);
    listReclaims(rows.map(row => {
      const identity = node('div'); identity.append(node('strong',row.name),node('small',row.uid));
      const user = node('code',row.deleted_by.slice(0,8)); user.title = row.deleted_by;
      const action = row.status === 'pending' ? button('回收预检',e=>preflight(row,e.currentTarget)) : '';
      return [identity,row.team_name,user,new Date(row.deleted_at).toLocaleString(),statusNames[row.status],action];
    }),filterTeam+'|'+filterStatus);
    if (rows.some(r=>r.status==='reclaiming')) poll = setTimeout(refresh, 5000);
  }
  async function refresh() {
    const current = ++generation;
    clearTimeout(poll); modal?.close();
    const path = location.pathname;
    if (!state.user?.platform_admin) {
      catalogue.replaceChildren(); recycle.replaceChildren(); filterTeam = filterStatus = teamID = ''; return;
    }
    const isRecycle = path === '/admin/reclaims';
    let mount = path === '/admin/environment-types' ? catalogue : isRecycle ? recycle : null;
    if (path === '/admin/teams' && teamID) {
      const container = document.getElementById('team-lifecycle-extensions');
      if (!container) return;
      mount = document.getElementById('team-env-types') || node('section');
      mount.id = 'team-env-types'; container.append(mount);
      mount.replaceChildren();
    }
    if (!mount) return;
    document.getElementById('type-add').disabled = true;
    const query = new URLSearchParams({team_id:filterTeam,status:filterStatus});
    try {
      const [data,teams] = await Promise.all([api(isRecycle ? '/reclaims?'+query : '/environment-types'),api('/teams')]);
      if (generation !== current || path !== location.pathname) return;
      if (isRecycle) renderReclaims(data.reclaims || [],teams);
      else if (mount === catalogue) renderTypes(data.types,teams);
      else renderTeam(mount,data.types,teams);
    } catch (e) {
      if (generation === current) mount.replaceChildren(node('p',e.message,'platform-env-danger'),button('重试',refresh));
    }
  }
  document.getElementById('reclaim-refresh').onclick = refresh;
  document.addEventListener('rock-navigation',refresh);
  document.addEventListener('rock-identity',refresh);
  document.addEventListener('team-lifecycle:select',e=>{
    teamID = e.detail.teamID; document.getElementById('team-env-types')?.remove();
    if (location.pathname === '/admin/teams') refresh();
  });
})();
