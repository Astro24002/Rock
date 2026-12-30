'use strict';

(() => {
  const detailPath = '/admin/users/detail';
  const devicesPath = '/settings/identity';
  const resetDialog = $('#account-reset-dialog');
  const detail = $('#account-detail-content');
  const devices = $('#account-devices');
  const list = $('#account-device-list');
  const others = $('#account-devices-others');
  const refresh = $('#account-devices-refresh');
  let generation = 0, selected = null, saving = false;
  const actions = {
    'user.end_protection':'解除只读保护', 'user.admin_unlock':'运维命令解除管理员保护',
    login:'登录', logout:'退出登录', 'password.change':'修改密码', 'user.create':'创建用户',
    'user.update':'修改用户', 'user.reset_password':'重置密码', 'user.revoke_sessions':'强制下线',
    'session.revoke':'退出设备', 'session.revoke_others':'退出其他设备'
  };
  function errorText(result) {
    return ({
      LAST_PLATFORM_ADMIN:'至少需要保留一名有效的平台管理员。',
      SELF_DISABLE:'不能停用自己的账号。',
      ACCOUNT_NOT_FOUND:'用户或设备不存在，请刷新后重试。',
      CONCURRENT_MODIFICATION:'账号已变更，请刷新页面后重试。',
      INVALID_ACCOUNT_INPUT:'请检查账号信息和平台密码策略。',
      ACCOUNTS_UNAVAILABLE:'暂时无法访问账号服务，请稍后重试。'
    })[result.payload?.error?.code] || authMessage(result);
  }
  function feedback(target, text = '', failed = false) {
    const box = $('#account-' + target + '-feedback');
    box.hidden = !text;
    box.className = 'inline-feedback ' + (failed ? 'error' : 'success');
    box.textContent = text;
    if (failed) box.focus();
  }
  function date(value) {
    return value ? new Date(value).toLocaleString('zh-CN', {hour12:false}) : '未知';
  }
  function element(tag, text, style = '') {
    const node = document.createElement(tag);
    node.textContent = text;
    node.className = style;
    return node;
  }
  function row(title, description, badge, active = false) {
    const item = element('article', '', 'project-row team-directory-row');
    const info = element('div', ''), heading = element('div', '', 'workspace-actions');
    heading.append(element('strong', title));
    if (badge) heading.append(element('span', badge, 'badge ' + (active ? 'success' : 'neutral')));
    info.append(heading, element('p', description));
    item.append(info);
    return item;
  }
  function logout() {
    clearIdentity();
    RockNavigation.navigate('/login', {replace:true});
  }
  async function loadDevices() {
    const serial = ++generation;
    refresh.disabled = others.disabled = true;
    list.textContent = '正在查询设备…';
    const result = await request('登录设备', 'GET', '/v1/me/sessions', {auth:true, background:true});
    if (serial !== generation) return;
    refresh.disabled = false;
    list.replaceChildren();
    if (!result.ok) return feedback('devices', errorText(result), true);
    const items = result.payload.data.items;
    accountPasswordMinimum('#password-next', result.payload.data.min_password_length);
    others.disabled = !!state.user?.protected_until || !items.some(item => !item.current);
    if (!items.length) list.textContent = '没有有效的登录设备。';
    for (const item of items) {
      const line = row(item.device || '未知设备', (item.ip || '地址未知') + ' / 登录 ' + date(item.created_at) + ' / 最近活动 ' + date(item.last_active_at), item.current ? '当前设备' : '', true);
      const button = element('button', item.current ? '退出当前设备' : '退出设备', 'button');
      button.type = 'button';
      button.disabled = !!state.user?.protected_until && !item.current;
      button.addEventListener('click', () => {
        if (state.user?.protected_until && item.current) $('#logout-button').click();
        else revoke(item);
      });
      line.append(button);
      list.append(line);
    }
  }
  async function revoke(item) {
    const what = !item ? '其他所有设备' : item.current ? '当前设备' : (item.device || '该设备') + '（' + (item.ip || '地址未知') + '）';
    if (saving || !confirm('确定退出' + what + '？')) return;
    const serial = generation;
    saving = devices.inert = true;
    try {
      const suffix = item ? encodeURIComponent(item.id) : 'revoke-others';
      const result = await request('退出设备', item ? 'DELETE' : 'POST', '/v1/me/sessions/' + suffix, {auth:true, command:true, background:true});
      if (serial !== generation) return;
      if (result.ok && result.payload.data.logged_out) return logout();
      feedback('devices', result.ok ? '已退出' + what + '。' : errorText(result), !result.ok);
      await loadDevices();
    } finally { saving = devices.inert = false; }
  }
  refresh.addEventListener('click', () => { feedback('devices'); loadDevices(); });
  others.addEventListener('click', () => revoke(null));

  function events(selector, entries) {
    const target = $(selector);
    target.replaceChildren();
    for (const event of entries.slice(0, 5)) {
      const succeeded = event.result === 'succeeded';
      target.append(row(actions[event.action] || event.action, [date(event.created_at), event.device, event.ip].filter(Boolean).join(' / '), succeeded ? '成功' : '失败', succeeded));
    }
    if (!entries.length) target.append(element('p', '暂无记录。', 'field-help'));
  }
  async function loadDetail() {
    const id = new URLSearchParams(location.search).get('id');
    const serial = ++generation;
    selected = null;
    detail.hidden = true;
    if (!id || !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id)) return feedback('detail', '用户链接无效。', true);
    const result = await request('用户详情', 'GET', '/v1/admin/users/' + id, {auth:true, background:true});
    if (serial !== generation || !state.user?.platform_admin) return;
    if (!result.ok) return feedback('detail', errorText(result), true);
    selected = result.payload.data;
    const active = selected.status === 'active';
    $('#account-detail-name').textContent = selected.display_name;
    RockNavigation.detailTitle(detailPath, selected.display_name || selected.email);
    $('#account-detail-email').textContent = selected.email;
    $('#account-edit-name').value = selected.display_name;
    $('#account-edit-role').value = selected.platform_admin ? 'platform_admin' : 'user';
    const badges = $('#account-detail-badges');
    badges.replaceChildren(element('span', active ? '已启用' : selected.status === 'disabled' ? '已停用' : '已暂停', 'badge ' + (active ? 'success' : 'neutral')));
    if (selected.locked_until && Date.parse(selected.locked_until) > Date.now()) badges.append(element('span', '登录锁定至 ' + date(selected.locked_until), 'badge neutral'));
    const readOnly = !!state.user.protected_until;
    if (Date.parse(selected.protected_until) > Date.now()) {
      badges.append(element('span', '只读保护至 ' + date(selected.protected_until), 'badge warning'));
      if (active && !readOnly && id !== state.user.id) {
        const unlock = element('button', '解除保护', 'button');
        unlock.type = 'button';
        unlock.addEventListener('click', () => {
          if (confirm('确认已核实 ' + selected.email + ' 的身份，立即恢复该账号的原有权限？')) {
            change('/end-protection', {confirm:true}, '已解除只读保护。');
          }
        });
        badges.append(unlock);
      }
    }
    $('#account-edit-form').inert = readOnly;
    $('#account-force-logout').disabled = $('#account-open-reset').disabled = readOnly;
    const toggle = $('#account-toggle-status');
    toggle.disabled = readOnly || id === state.user.id;
    toggle.textContent = active ? '停用账号' : '启用账号';
    toggle.className = active ? 'button danger' : 'button';
    const teams = $('#account-detail-teams');
    teams.replaceChildren();
    for (const team of selected.teams) teams.append(row(team.name, team.role.split(',').map(role => teamRoleNames[role]).join('、'), team.status === 'active' ? '' : '已停用'));
    if (!selected.teams.length) teams.append(element('p', '尚未分配团队。', 'field-help'));
    events('#account-detail-logins', selected.logins);
    events('#account-detail-events', selected.events);
    $('#account-login-history').href = '/admin/audit?view=logins&actor_id=' + id;
    $('#account-action-history').href = '/admin/audit?actor_id=' + id;
    detail.hidden = false;
  }
  async function change(suffix, body, success) {
    if (!selected || saving || !state.user?.platform_admin) return;
    const user = selected, serial = generation;
    body.expected_version = user.version;
    saving = detail.inert = $('#account-reset-form').inert = true;
    try {
      const result = await request('账号管理', suffix ? 'POST' : 'PATCH', '/v1/admin/users/' + user.id + suffix, {auth:true, command:true, background:true, body});
      if (serial !== generation) return;
      if (!result.ok) return feedback(resetDialog.open ? 'reset' : 'detail', errorText(result), true);
      resetDialog.close();
      if (user.id === state.user.id) {
        if (suffix) return logout();
        await loadIdentity();
      } else await loadDetail();
      if (selected?.id === user.id) feedback('detail', success);
    } finally {
      saving = detail.inert = $('#account-reset-form').inert = false;
    }
  }
  $('#account-edit-form').addEventListener('submit', event => {
    event.preventDefault();
    if (!selected) return;
    const body = {display_name:$('#account-edit-name').value.trim()};
    const grant = $('#account-edit-role').value === 'platform_admin';
    if (grant !== selected.platform_admin) {
      if (!confirm('确定' + (grant ? '授予' : '撤销') + selected.display_name + ' 的平台管理员权限？')) return;
      body.platform_admin = grant;
    }
    change('', body, '用户资料已保存。');
  });
  $('#account-toggle-status').addEventListener('click', () => {
    const active = selected.status === 'active';
    if (confirm((active ? '停用账号并退出所有设备：' : '启用账号：') + selected.email + '？')) change('', {status:active ? 'disabled' : 'active'}, active ? '账号已停用。' : '账号已启用。');
  });
  $('#account-force-logout').addEventListener('click', () => {
    if (confirm('确定让 ' + selected.email + ' 的所有设备下线？')) change('/revoke-sessions', {}, '所有设备已下线。');
  });
  $('#account-open-reset').addEventListener('click', () => {
    if (!selected || saving) return;
    feedback('reset');
    $('#account-reset-email').textContent = selected.email;
    resetDialog.showModal();
  });
  $('#account-reset-cancel').addEventListener('click', () => resetDialog.close());
  resetDialog.addEventListener('cancel', event => { if (saving) event.preventDefault(); });
  resetDialog.addEventListener('close', () => $('#account-reset-email').replaceChildren());
  $('#account-reset-form').addEventListener('submit', event => {
    event.preventDefault();
    change('/reset-password', {confirm:true}, '密码已重置，所有设备已下线。');
  });

  function reset() {
    RockNavigation.detailTitle(detailPath, null);
    generation++;
    selected = null;
    devices.hidden = detail.hidden = true;
    resetDialog.close();
    $('#account-reset-form').reset();
    $('#account-edit-form').reset();
    $('#password-change-form').reset();
    for (const id of ['name','email','badges','teams','logins','events']) $('#account-detail-' + id).replaceChildren();
    for (const id of ['login','action']) $('#account-' + id + '-history').removeAttribute('href');
    list.replaceChildren();
    feedback('detail'); feedback('devices');
  }
  function render() {
    reset();
    if (!state.user || !state.sessionID) return;
    if (location.pathname === detailPath && state.user.platform_admin) loadDetail();
    if (location.pathname === devicesPath) { devices.hidden = false; loadDevices(); }
  }
  document.addEventListener('rock-identity', render);
  document.addEventListener('rock-navigation', render);
  window.addEventListener('pagehide', reset);
  if (state.user) render();
})();
