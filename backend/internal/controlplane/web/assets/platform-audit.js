'use strict';

(() => {
  const results = {succeeded:'成功', failed:'失败', denied:'拒绝', pending:'处理中'};
  const colors = {succeeded:'success', failed:'error', denied:'warning', pending:'neutral'};
  const actions = {
    login:'登录', logout:'退出登录', 'password.change':'修改密码', 'session.revoke':'退出设备',
    'session.revoke_others':'退出其他设备', 'user.create':'创建用户', 'user.update':'更新用户', 'user.reset_password':'重置密码',
    'user.revoke_sessions':'强制下线', 'membership.grant':'授予成员角色', 'membership.revoke':'撤销成员角色',
    'team.create':'创建团队', 'team.update':'更新团队', 'team.disable':'禁用团队', 'team.enable':'启用团队',
    'team.delete':'删除团队', 'team.resume':'恢复投递', 'settings.general':'常规设置',
    'settings.security':'安全策略', 'settings.retention':'数据保留', 'settings.resource_history':'资源历史设置',
    'retention.cleanup':'保留期清理', 'type.create':'创建环境类型', 'type.update':'更新环境类型',
    'type.delete':'删除环境类型', 'type.grant':'授权环境类型', 'environment.create':'创建环境',
    'environment.delete':'删除环境', 'reclaim.preflight':'回收预检', 'reclaim.confirm':'确认回收',
    'credential.register':'登记凭证', 'credential.revoke':'撤销凭证', 'secret.reveal':'揭示 Secret',
    'resource.change':'资源变更', 'resource.logs':'资源日志', 'runtime.logs':'实例日志',
    'telemetry.logs':'观测日志', 'deployment.request':'部署请求', 'bindings.rollbacks.post':'回滚请求'
  };
  const fields = {
    version:'版本', session_hours:'会话时长（小时）', min_password_length:'密码最短长度',
    max_failed_attempts:'失败次数上限', lockout_minutes:'锁定时长（分钟）',
    total_limit:'项目总限额', daily_limit:'每日限额', monthly_limit:'每月限额',
    announcement_enabled:'公告启用', announcement_version:'公告版本', logo:'标志', favicon:'站点图标',
    versions:'资源版本数', days:'保留天数', deleted_days:'删除后保留天数',
    login_days:'登录记录天数', audit_days:'操作审计天数', logins_deleted:'清理登录记录', events_deleted:'清理操作记录'
  };
  const format = new Intl.DateTimeFormat('zh-CN', {year:'numeric',month:'2-digit',day:'2-digit',
    hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23'});
  const uuid = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i;
  const actor = item => item.actor || item.actor_id || (item.action === 'retention.cleanup' ? '系统' : '未识别用户');
  function node(tag, text = '', style = '') {
    const el = document.createElement(tag);
    el.className = style;
    el.textContent = text;
    return el;
  }
  function iconButton(icon, label, handler) {
    const button = node('button', '', 'button audit-icon');
    button.type = 'button';
    button.title = label;
    button.setAttribute('aria-label', label);
    button.innerHTML = ROCK_ICONS[icon];
    button.onclick = handler;
    return button;
  }
  function badge(value) {
    return node('span', results[value] || value, 'badge ' + colors[value]);
  }

  function renderDetail(body, item) {
    const heading = node('div', '', 'audit-heading');
    heading.append(node('h3', actions[item.action] || item.action), badge(item.result));
    const metadata = node('dl');
    const add = (label, value) => metadata.append(node('dt', label), node('dd', value || '暂无'));
    add('操作时间', format.format(new Date(item.created_at)));
    add('操作者', actor(item));
    if (item.actor_id) add('用户 ID', item.actor_id);
    add('来源 IP', item.ip);
    if (item.device) add('登录设备', item.device);
    if (item.team || item.team_id) add('团队', [item.team, item.team_id].filter(Boolean).join(' / '));
    add('操作类型', item.action);
    add('目标 ID', item.target_id);
    if (item.phase) add('阶段', ({request:'请求', result:'结果'})[item.phase] || item.phase);
    if (item.http_status) add('HTTP 状态', item.http_status);
    add('请求 ID', item.request_id);
    if (item.operation_id) add('操作 ID', item.operation_id);
    body.replaceChildren(heading, metadata);

    const table = node('table', '', 'audit-diff');
    const head = table.createTHead().insertRow();
    for (const label of ['字段','变更前','变更后']) head.append(node('th',label));
    const rows = table.createTBody();
    for (const [key,label] of Object.entries(fields)) {
      const before = item.before?.[key], after = item.after?.[key];
      if (!Number.isInteger(before) && !Number.isInteger(after)) continue;
      const row = rows.insertRow();
      row.append(node('th',label));
      for (const value of [before,after]) row.append(node('td',Number.isInteger(value) ? value : '暂无'));
      if (before !== after) row.className = 'audit-changed';
    }
    body.append(node('h3','字段差异'), rows.rows.length ? table : node('p','无可展示的字段差异','audit-note'));
  }

  function renderRows(container, items, logins, open) {
    const table = node('table', '', 'audit-list');
    const head = table.createTHead().insertRow();
    for (const label of ['时间','用户',logins ? '设备' : '团队',logins ? '来源 IP' : '操作类型','结果','详情']) {
      head.append(node('th',label));
    }
    const body = table.createTBody();
    for (const item of items) {
      const row = body.insertRow();
      const stamp = format.format(new Date(item.created_at));
      const title = logins ? item.ip || '未知 IP' : actions[item.action] || item.action;
      const type = node('td', title, 'audit-type');
      if (!logins && actions[item.action]) type.append(node('code',item.action));
      const status = node('td');
      status.append(badge(item.result));
      const more = node('td');
      more.append(iconButton('ChevronRight', '查看详情：' + stamp + ' ' + title, () => open(item.id)));
      row.append(node('td',stamp), node('td',actor(item)), node('td',logins ? item.device || '未知设备' :
        item.team || item.team_id || '无关联团队'), type, status, more);
      row.onclick = event => {
        if (!event.target.closest('button') && !window.getSelection().toString()) more.firstChild.click();
      };
    }
    container.replaceChildren(table);
  }

  function errorText(status) {
    if (status === 401 || status === 403) return '当前账号无权查看这些记录。';
    if (status === 404) return '记录已过期或不存在。';
    if (status === 422) return '筛选条件无效或分页已过期，请重新查询。';
    return '无法读取审计记录，请重试。';
  }

  function mount(root, teamID) {
    const params = new URLSearchParams(location.search);
    const logins = !teamID && params.get('view') === 'logins';
    const path = teamID ? '/v1/teams/' + encodeURIComponent(teamID) + '/audit' :
      logins ? '/v1/admin/logins' : '/v1/admin/audit';
    const get = suffix => request('审计记录', 'GET', path + suffix, {auth:true, teamID, background:true});
    const page = node('div', '', 'audit-page');
    root.replaceChildren(page);

    if (!teamID) {
      const tabs = node('nav', '', 'audit-tabs');
      tabs.setAttribute('aria-label','审计视图');
      for (const [label,login] of [['操作记录',false],['登录记录',true]]) {
        const link = node('a',label);
        const query = new URLSearchParams();
        if (login) query.set('view','logins');
        link.href = '/admin/audit' + (query.size ? '?' + query : '');
        if (login === logins) link.setAttribute('aria-current','page');
        tabs.append(link);
      }
      page.append(tabs);
    }
    const form = node('form','','audit-filters');
    function field(name, text, type, placeholder = '') {
      const label = node('label',text);
      const input = node(type === 'select' ? 'select' : 'input');
      input.name = name;
      if (type !== 'select') {
        Object.assign(input,{type,placeholder,maxLength:128});
        input.autocomplete = 'off';
      }
      label.append(input);
      form.append(label);
      return input;
    }
    const from = field('from','开始时间','datetime-local');
    const until = field('until','结束时间（不含）','datetime-local');
    const user = field('user','用户','search','姓名或用户 ID');
    if (!teamID && uuid.test(params.get('actor_id'))) user.value = params.get('actor_id');
    if (!logins && !teamID) {
      const team = field('team','团队','search','名称、标识或 ID');
      if (uuid.test(params.get('team_id'))) team.value = params.get('team_id');
    }
    if (!logins) {
      const type = field('type','操作类型','search','全部类型');
      const types = node('datalist');
      types.id = 'audit-action-options';
      for (const [key,label] of Object.entries(actions)) {
        if (key !== 'login') types.append(new Option(label,key));
      }
      type.setAttribute('list',types.id);
      page.append(types);
    }
    const result = field('result','结果','select');
    result.append(new Option('全部结果',''));
    for (const [key,label] of Object.entries(results)) result.append(new Option(label,key));
    const controls = node('div','','audit-controls');
    const submit = node('button','查询','button primary'), reset = node('button','重置','button');
    submit.type = 'submit';
    reset.type = 'reset';
    controls.append(submit,reset);
    form.append(controls);
    const message = node('p','','audit-note');
    message.setAttribute('role','status');
    const list = node('div'), pager = node('div','','audit-pager');
    const drawer = node('dialog','','audit-drawer'), body = node('div');
    const header = node('div','','audit-heading');
    const title = logins ? '登录详情' : '操作详情';
    drawer.setAttribute('aria-label',title);
    header.append(node('h2',title),iconButton('X','关闭详情',() => drawer.close()));
    drawer.append(header,body);
    page.append(form,message,list,pager,drawer);

    let pending = 0, filters, cursors;
    async function open(id) {
      const ticket = ++pending;
      body.textContent = '正在读取详情…';
      drawer.showModal();
      const response = await get('/' + encodeURIComponent(id));
      if (!page.isConnected || !drawer.open || ticket !== pending) return;
      if (response.status === 401 || response.status === 403) {
        drawer.close();
        body.replaceChildren();
        list.replaceChildren();
        pager.replaceChildren();
        message.hidden = false;
        message.textContent = errorText(response.status);
        return;
      }
      if (response.ok && response.payload?.data?.id === id) renderDetail(body,response.payload.data);
      else body.textContent = errorText(response.status);
    }
    async function load(index, paging = false) {
      const ticket = ++pending;
      list.replaceChildren();
      pager.replaceChildren();
      message.hidden = false;
      message.textContent = '正在读取记录…';
      const query = new URLSearchParams(filters);
      if (index) query.set('cursor',cursors[index]);
      const response = await get('?' + query);
      if (!page.isConnected || ticket !== pending) return;
      const data = response.payload?.data;
      if (!response.ok || !Array.isArray(data?.items)) {
        message.textContent = errorText(response.status);
        return;
      }
      if (!data.items.length) message.textContent = '没有符合条件的记录。';
      else {
        message.hidden = true;
        renderRows(list,data.items,logins,open);
      }
      const previous = iconButton('ArrowLeft','上一页',() => load(index - 1,true));
      const next = iconButton('ChevronRight','下一页',() => load(index + 1,true));
      previous.disabled = index === 0;
      next.disabled = !data.next_cursor;
      cursors[index + 1] = data.next_cursor;
      pager.append(previous,node('span','第 ' + (index + 1) + ' 页'),next);
      pager.hidden = !index && !data.next_cursor;
      if (paging) {
        list.querySelector('button')?.focus({preventScroll:true});
        list.scrollIntoView({block:'start'});
      }
    }
    function search() {
      filters = new URLSearchParams();
      for (let [key,raw] of new FormData(form)) {
        let value = raw.trim();
        if (!value) continue;
        if (key === 'from' || key === 'until') value = new Date(value).toISOString();
        if (key === 'user' && uuid.test(value)) key = 'actor_id';
        if (key === 'team' && uuid.test(value)) key = 'team_id';
        if (key === 'type') value = Object.keys(actions).find(k => actions[k] === value) || value;
        filters.set(key,value);
      }
      for (const link of page.querySelectorAll('.audit-tabs a')) {
        const url = new URL(link.href);
        if (filters.has('actor_id')) url.searchParams.set('actor_id',filters.get('actor_id'));
        else url.searchParams.delete('actor_id');
        link.href = url.href;
      }
      cursors = [''];
      load(0);
    }
    form.onsubmit = event => {
      event.preventDefault();
      if (from.value && until.value && from.value >= until.value) {
        until.setCustomValidity('结束时间须晚于开始时间');
        until.reportValidity();
        return;
      }
      search();
    };
    form.oninput = () => until.setCustomValidity('');
    form.onreset = event => {
      event.preventDefault();
      if (!teamID) history.replaceState(null, '', '/admin/audit' + (logins ? '?view=logins' : ''));
      mount(root,teamID);
      root.querySelector('input').focus();
    };
    search();
  }

  function sync() {
    const admin = $('#platform-audit'), team = $('#team-audit');
    for (const root of [admin,team]) {
      root.querySelector('dialog[open]')?.close();
      root.replaceChildren();
    }
    if (!state.user) return;
    if (location.pathname === '/admin/audit' && state.user.platform_admin) mount(admin,'');
    if (location.pathname === '/team/audit') {
      const membership = selectedMembership();
      if (membership && !membership.platform && RockRoles.has(membership,'admin')) mount(team,membership.team_id);
    }
  }
  document.addEventListener('team-lifecycle:select', event => {
    const root = $('#team-lifecycle-extensions');
    root.querySelector('.audit-history')?.remove();
    const id = event.detail.teamID;
    if (!id || !state.user?.platform_admin) return;
    const link = node('a','操作记录','audit-history');
    link.href = '/admin/audit?team_id=' + encodeURIComponent(id);
    link.insertAdjacentHTML('beforeend',ROCK_ICONS.ChevronRight);
    root.append(link);
  });
  document.addEventListener('rock-navigation',sync);
  document.addEventListener('rock-identity',sync);
  $('#team-select').addEventListener('change',sync);
  sync();
})();
