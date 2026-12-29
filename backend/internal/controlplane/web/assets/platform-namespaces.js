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
  const panel = document.getElementById('namespace-panel');
  const addSection = document.getElementById('namespace-add');
  const teamQuery = addSection.querySelector('input');
  const candidates = document.getElementById('namespace-candidates');
  const dialog = mount.querySelector('.admin-dialog');
  const form = dialog.querySelector('form');
  const cancel = form.querySelector('[type=button]');
  const confirm = form.querySelector('[type=submit]');
  const error = form.querySelector('[role=alert]');
  const statuses = {
    available:'未授权', assigned:'已授权', managed:'已绑定环境', reserved:'系统保留',
    pending:'待回收', protected:'受保护', stale:'已失效', unknown:'状态未知'
  };
  const hints = {
    forbidden:'无权列出集群命名空间，可输入完整名称精确查询。',
    limit:'命名空间数量超出上限，列表可能不完整。可输入完整名称精确查询。',
    unavailable:'暂时无法连接集群，仅显示平台已有记录。'
  };
  const tabs = new Map();
  let generation = 0, name = '', status = '', items = null, partial = false;
  for (const value of ['', 'managed', 'assigned', 'available']) {
    const tab = node('button', statuses[value] || '全部');
    tab.type = 'button';
    tab.append(node('span','0'));
    tab.onclick = () => {
      status = value;
      filter.value = '';
      render();
    };
    tabs.set(value,tab);
    filter.before(tab);
  }
  for (const [value,label] of Object.entries(statuses)) {
    if (!tabs.has(value)) filter.add(new Option(label,value));
  }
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

  function ownership(item) {
    if (item.source !== 'environment') return;
    const owner = node('div','','namespace-owner');
    const tags = [
      ['所属团队', item.team_name || item.team_id, 'namespace-team', ROCK_ICONS.Users],
      ['关联环境', item.environment_name || item.environment_id, 'namespace-environment', ROCK_ICONS.Layers]
    ];
    for (const [label,value,style,icon] of tags) {
      if (!value) continue;
      const tag = node('span',value,style);
      tag.title = label + '：' + value;
      tag.insertAdjacentHTML('afterbegin',icon);
      owner.append(tag);
    }
    if (owner.childElementCount) return owner;
  }

  function action(text, icon, className, click) {
    const button = node('button',text,className);
    button.type = 'button';
    if (icon) button.insertAdjacentHTML('afterbegin',icon);
    button.onclick = click;
    return button;
  }

  function canAdd(item) {
    return item.source === 'external' && item.uid && ['available','assigned'].includes(item.status);
  }

  function badge(item) {
    const el = node('span',statuses[item.status] || statuses.unknown,'namespace-status');
    el.dataset.status = item.status;
    return el;
  }

  function authorizations(item) {
    if (!item.grants.length) return;
    const group = node('div','','namespace-grants');
    for (const grant of item.grants.slice(0,2)) {
      const name = grant.team_name || grant.team_id;
      const team = node('span',name);
      team.title = name;
      group.append(team);
    }
    if (item.grants.length > 2) {
      const more = action('+' + (item.grants.length - 2),null,'namespace-more',()=>openPanel(item));
      more.title = '查看全部 ' + item.grants.length + ' 个团队';
      group.append(more);
    }
    return group;
  }

  const pager = tablePager(render);
  list.after(pager.bar);
  function render() {
    const query = input.value.trim().toLowerCase();
    reset.hidden = !query && !status && !name;
    if (!items) return;
    const matches = items.filter(item => !query ||
      [item.name,item.uid,item.team_name,item.environment_name,...item.grants.map(g=>g.team_name || g.team_id)]
        .some(value => value?.toLowerCase().includes(query)));
    for (const [key,tab] of tabs) {
      tab.setAttribute('aria-pressed', String(key === status));
      tab.lastChild.textContent = key ? matches.filter(item=>item.status === key).length : matches.length;
    }
    filter.classList.toggle('selected', !!filter.value);
    const rows = pager.slice(matches.filter(item => !status || item.status === status),JSON.stringify([query,status,name]));
    if (!rows.length) {
      list.replaceChildren(node('p', query || status ? '没有匹配的命名空间' : '暂无命名空间记录', 'empty-content'));
      return;
    }
    const table = node('table', '', 'namespace-table');
    const head = table.createTHead().insertRow();
    const headers = ['命名空间','归属状态','所属团队 / 环境','授权团队','操作'];
    for (const title of headers) head.append(node('th', title));
    const body = table.createTBody();
    for (const item of rows) {
      const row = body.insertRow();
      const identity = action('',ROCK_ICONS.Box,'namespace-name',()=>openPanel(item));
      identity.append(node('strong',item.name));
      identity.title = item.name + (item.uid ? '\nUID: ' + item.uid : '');
      const editable = canAdd(item) || item.source === 'external' && item.grants.some(g=>g.revision);
      const label = editable ? item.grants.length ? '管理授权' : '添加团队' : '查看详情';
      const control = action(label, editable && !item.grants.length ? ROCK_ICONS.Plus : null,
        editable ? 'namespace-action' : 'namespace-action readonly',()=>openPanel(item));
      const cells = [identity, badge(item), ownership(item), authorizations(item), control];
      cells.forEach((value,i) => {
        const cell = row.insertCell();
        cell.dataset.label = headers[i];
        cell.append(value || node('span','—','namespace-empty'));
      });
    }
    list.replaceChildren(table);
  }

  function teamRow(team) {
    const row = node('div','','namespace-team-row');
    row.insertAdjacentHTML('afterbegin',ROCK_ICONS.Users);
    row.append(node('strong',team.team_name || team.name || team.team_id));
    return row;
  }

  async function openPanel(item) {
    if (!active() || panel.open) return;
    const current = ++generation;
    document.getElementById('namespace-panel-name').textContent = item.name;
    const meta = document.getElementById('namespace-meta');
    meta.replaceChildren(badge(item));
    const owner = ownership(item);
    if (owner) meta.append(owner);
    if (item.uid) {
      const uid = node('div','UID: ','namespace-uid');
      const value = node('code',item.uid);
      const copy = action('',ROCK_ICONS.Copy,'',async () => {
        try {
          await navigator.clipboard.writeText(item.uid);
          copy.innerHTML = ROCK_ICONS.Check;
          copy.title = '已复制';
        } catch {
          const range = document.createRange();
          range.selectNodeContents(value);
          window.getSelection().removeAllRanges();
          window.getSelection().addRange(range);
          uid.append(node('small','请手动复制选中的 UID'));
          copy.hidden = true;
        }
      });
      copy.title = '复制 UID';
      copy.setAttribute('aria-label',copy.title);
      uid.append(value,copy);
      meta.append(uid);
    }
    document.getElementById('namespace-grant-count').textContent = item.grants.length;
    const grants = document.getElementById('namespace-current');
    grants.replaceChildren();
    for (const grant of item.grants) {
      const row = teamRow(grant);
      if (item.source === 'external' && grant.revision) {
        const revoke = action('解除授权',null,'button danger',()=>edit(item,grant,true));
        revoke.setAttribute('aria-label','解除授权：' + (grant.team_name || grant.team_id));
        row.append(revoke);
      } else if (item.source === 'environment') {
        row.append(node('small','随环境绑定'));
      }
      grants.append(row);
    }
    if (!item.grants.length) grants.append(node('p','暂无授权团队'));
    addSection.hidden = !canAdd(item);
    panel.showModal();
    if (addSection.hidden) return;
    teamQuery.value = '';
    teamQuery.disabled = true;
    candidates.replaceChildren(node('p','正在加载团队…'));
    const response = await request('查询团队','GET','/v1/admin/teams',{auth:true,background:true});
    if (current !== generation || !panel.open) return;
    const granted = new Set(item.grants.map(g => g.team_id));
    const teams = response.ok ? (response.payload.data || []).filter(t => t.status === 'active' && !granted.has(t.id)) : [];
    if (!teams.length) {
      candidates.replaceChildren(node('p',response.ok ? '暂无可添加的启用团队。' : failure(response)));
      return;
    }
    teamQuery.disabled = false;
    teamQuery.oninput = () => {
      const query = teamQuery.value.trim().toLowerCase();
      candidates.replaceChildren();
      for (const team of teams) {
        if (![team.name,team.slug].some(s=>s?.toLowerCase().includes(query))) continue;
        const row = teamRow(team);
        const add = action('授权',ROCK_ICONS.Plus,'namespace-action',()=>edit(item,team,false));
        add.setAttribute('aria-label','授权：' + team.name);
        row.append(add);
        candidates.append(row);
      }
      if (!candidates.childElementCount) candidates.append(node('p','未找到匹配的团队'));
    };
    teamQuery.oninput();
  }

  function edit(item, grant, revoke) {
    if (!active() || dialog.open) return;
    const current = generation;
    const teamName = grant.team_name || grant.name || grant.team_id;
    document.getElementById('namespace-action-title').textContent = revoke ? '解除授权' : '添加团队';
    document.getElementById('namespace-target').textContent = item.name;
    document.getElementById('namespace-description').textContent = revoke
      ? `仅撤销「${teamName}」的访问权限，不影响其他团队，也不会删除 Kubernetes 命名空间或其中的资源。`
      : `确认将此命名空间授权给「${teamName}」？成员权限沿用各自的团队角色。`;
    error.hidden = true;
    confirm.textContent = revoke ? '确认解除授权' : '确认授权';
    confirm.className = revoke ? 'button danger' : 'button primary';
    confirm.disabled = false;
    cancel.disabled = false;
    dialog.showModal();
    cancel.focus();
    form.onsubmit = async event => {
      event.preventDefault();
      if (!active() || !dialog.open || current !== generation || confirm.disabled) return;
      const body = revoke ? {revision:grant.revision} : {uid:item.uid,team_id:grant.id};
      cancel.disabled = confirm.disabled = true;
      error.hidden = true;
      const response = await request('命名空间授权', revoke ? 'DELETE' : 'PUT',
        '/v1/admin/namespace-grants/' + encodeURIComponent(item.name), {auth:true,command:true,body,background:true});
      if (current !== generation || !dialog.open) return;
      if (response.status === 200 || response.status === 409) {
        if (response.status === 409) return load('命名空间或授权已变更，请核对最新记录。', 'error');
        return load(item.name + (revoke ? ` 已解除对「${teamName}」的授权。` : ` 已授权给「${teamName}」。`), 'success');
      }
      error.textContent = failure(response);
      error.hidden = cancel.disabled = confirm.disabled = false;
    };
  }

  async function load(message = '', tone = '') {
    const current = ++generation;
    dialog.close();
    panel.close();
    document.getElementById('namespace-time').textContent = '';
    items = null;
    pager.bar.hidden = true;
    list.replaceChildren();
    discovery.hidden = true;
    result.hidden = !message;
    result.className = 'inline-feedback ' + tone;
    result.textContent = message;
    reset.hidden = !input.value && !status;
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
    partial = !!name || !discovery.hidden;
    input.placeholder = partial ? '输入完整命名空间名称后查询' : '搜索命名空间、团队或环境';
    items = (data.items || []).map(item=>({...item,grants:item.grants || []}));
    document.getElementById('namespace-time').textContent = '更新于 ' + new Date().toLocaleTimeString('zh-CN',{hour12:false});
    render();
  }

  cancel.onclick = () => dialog.close();
  dialog.oncancel = event => { if (cancel.disabled) event.preventDefault(); };
  panel.querySelector('header button').onclick = () => panel.close();
  panel.onclick = event => {
    if (event.target === panel && event.clientX < panel.getBoundingClientRect().left) panel.close();
  };
  filter.onchange = () => { status = filter.value; render(); };
  input.oninput = () => {
    if (name && !input.value.trim()) { name = ''; load(); }
    else render();
  };
  search.onsubmit = event => {
    event.preventDefault();
    if (partial) { name = input.value.trim(); load(); }
    else render();
  };
  search.onreset = () => {
    const reload = !!name;
    status = name = input.value = filter.value = '';
    if (reload) load(); else render();
  };
  document.getElementById('namespace-refresh').onclick = () => load();
  function navigate() {
    status = name = input.value = filter.value = '';
    load();
  }
  document.addEventListener('rock-navigation', navigate);
  document.addEventListener('rock-identity', navigate);
})();
