(() => {
  'use strict';
  const mount = document.getElementById('platform-namespaces');
  const search = mount.querySelector('form[role=search]');
  const input = search.elements.namedItem('name');
  const filter = search.elements.status;
  const reset = search.querySelector('[type=reset]');
  const result = document.getElementById('namespace-result');
  const discovery = document.getElementById('namespace-discovery');
  const list = document.getElementById('namespace-list');
  const dialog = mount.querySelector('dialog');
  const form = dialog.querySelector('form');
  const team = form.elements.team_id;
  const cancel = form.querySelector('[type=button]');
  const confirm = form.querySelector('[type=submit]');
  const error = form.querySelector('[role=alert]');
  const statuses = {
    available:'未授权', assigned:'已授权团队', managed:'已绑定环境', reserved:'系统保留',
    pending:'待回收', protected:'受保护', stale:'已失效', unknown:'状态未知'
  };
  const tones = {assigned:'success', managed:'success', pending:'warning', stale:'error', unknown:'warning'};
  const hints = {
    forbidden:'无权列出集群命名空间，可输入完整名称精确查询。',
    limit:'命名空间数量超出上限，列表可能不完整。可输入完整名称精确查询。',
    unavailable:'暂时无法连接集群，仅显示平台已有记录。'
  };
  for (const [value,label] of Object.entries(statuses)) filter.add(new Option(label,value));
  let generation = 0, name = '', items = null;
  const active = () => location.pathname === '/admin/namespaces' && state.user?.platform_admin === true;

  function node(tag, text, className) {
    const el = document.createElement(tag);
    el.textContent = text;
    if (className) el.className = className;
    return el;
  }

  function failure(response) {
    const message = response.payload?.error?.message;
    switch (response.status) {
      case 403: return message || '没有权限执行此操作。';
      case 400:
      case 422: return message || '请求参数无效，请核对命名空间和团队。';
      case 503: return message || '服务暂不可用，请稍后刷新核对。';
      default: return message || '操作失败，请刷新核对。';
    }
  }

  function render() {
    reset.hidden = !name && !filter.value;
    if (!items) return;
    const rows = items.filter(item => !filter.value || item.status === filter.value);
    if (!rows.length) {
      list.replaceChildren(node('p', name || filter.value ? '没有匹配的命名空间' : '暂无命名空间记录', 'empty-content'));
      return;
    }
    const table = node('table', '', 'platform-env-table');
    const head = table.createTHead().insertRow();
    const headers = ['命名空间 / UID','归属状态','所属团队','关联环境','操作'];
    for (const title of headers) head.append(node('th', title));
    const body = table.createTBody();
    for (const item of rows) {
      const row = body.insertRow();
      const identity = node('div','');
      identity.append(node('strong',item.name));
      if (item.uid) identity.append(node('small',item.uid));
      const badge = node('span',statuses[item.status] || statuses.unknown, 'badge ' + (tones[item.status] || ''));
      let action = null;
      if (item.source === 'external') {
        if (item.revision) {
          action = node('button','解除授权','button danger');
          action.onclick = () => edit(item, true);
        } else if (item.status === 'available' && item.uid) {
          action = node('button','分配团队','button');
          action.onclick = () => edit(item, false);
        }
      }
      const cells = [identity, badge, item.team_name || item.team_id, item.environment_name || item.environment_id, action];
      cells.forEach((value,i) => {
        const cell = row.insertCell();
        cell.dataset.label = headers[i];
        cell.append(value || '－');
      });
    }
    list.replaceChildren(table);
  }

  async function edit(item, revoke) {
    if (!active() || dialog.open) return;
    const current = ++generation;
    document.getElementById('namespace-action-title').textContent = revoke ? '解除授权' : '分配团队';
    document.getElementById('namespace-target').textContent = item.name;
    document.getElementById('namespace-description').textContent = revoke
      ? `仅撤销「${item.team_name || item.team_id || '当前团队'}」的访问权限，不会删除 Kubernetes 命名空间或其中的资源。`
      : '每个命名空间只能授权给一个团队。成员权限沿用已有团队角色。';
    team.closest('label').hidden = revoke;
    team.replaceChildren(new Option('正在加载团队…',''));
    team.disabled = true;
    error.hidden = true;
    confirm.textContent = revoke ? '确认解除授权' : '确认分配';
    confirm.className = revoke ? 'button danger' : 'button primary';
    confirm.disabled = !revoke;
    cancel.disabled = false;
    dialog.showModal();
    cancel.focus();
    form.onsubmit = async event => {
      event.preventDefault();
      if (!active() || !dialog.open || current !== generation || confirm.disabled) return;
      const body = revoke ? {revision:item.revision} : {uid:item.uid,team_id:team.value};
      team.disabled = cancel.disabled = confirm.disabled = true;
      error.hidden = true;
      const response = await request('命名空间授权', revoke ? 'DELETE' : 'PUT',
        '/v1/admin/namespace-grants/' + encodeURIComponent(item.name), {auth:true,command:true,body,background:true});
      if (current !== generation || !dialog.open) return;
      if (response.status === 200 || response.status === 409) {
        if (response.status === 409) return load('命名空间或授权已变更，请核对最新记录。', 'error');
        return load(item.name + (revoke ? ' 已解除授权。' : ` 已分配给「${team.selectedOptions[0].text}」。`), 'success');
      }
      error.textContent = failure(response);
      error.hidden = cancel.disabled = confirm.disabled = false;
      team.disabled = revoke;
    };
    if (revoke) return;
    const response = await request('查询团队','GET','/v1/admin/teams',{auth:true,background:true});
    if (current !== generation || !dialog.open) return;
    const teams = response.ok ? (response.payload.data || []).filter(t => t.status === 'active') : [];
    team.replaceChildren(new Option('请选择团队',''));
    if (!teams.length) {
      error.textContent = response.ok ? '暂无可分配的启用团队。' : failure(response);
      error.hidden = false;
      return;
    }
    for (const t of teams) team.add(new Option(t.name,t.id));
    team.disabled = false;
    team.focus();
  }

  async function load(message = '', tone = '') {
    const current = ++generation;
    dialog.close();
    items = null;
    list.replaceChildren();
    discovery.hidden = true;
    result.hidden = !message;
    result.className = 'inline-feedback ' + tone;
    result.textContent = message;
    reset.hidden = !name && !filter.value;
    if (!active()) return;
    list.append(node('p','正在加载命名空间…','empty-content'));
    const query = name ? '?' + new URLSearchParams({name}) : '';
    const response = await request('命名空间管理','GET','/v1/admin/namespaces' + query,{auth:true,background:true});
    if (current !== generation || !active()) return;
    if (!response.ok) {
      list.replaceChildren(node('p',failure(response),'inline-feedback error'));
      return;
    }
    const data = response.payload.data;
    discovery.textContent = hints[data.discovery] || '';
    discovery.hidden = !discovery.textContent;
    items = data.items || [];
    render();
  }

  cancel.onclick = () => dialog.close();
  dialog.oncancel = event => { if (cancel.disabled) event.preventDefault(); };
  team.onchange = () => { confirm.disabled = !team.value; };
  filter.onchange = render;
  search.onsubmit = event => {
    event.preventDefault();
    name = input.value.trim();
    load();
  };
  search.onreset = () => {
    const reload = !!name;
    name = input.value = filter.value = '';
    if (reload) load(); else render();
  };
  document.getElementById('namespace-refresh').onclick = () => load();
  function navigate() {
    name = input.value = filter.value = '';
    load();
  }
  document.addEventListener('rock-navigation', navigate);
  document.addEventListener('rock-identity', navigate);
})();
