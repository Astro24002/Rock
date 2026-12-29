'use strict';
(() => {
  const form = $('#artifact-form');
  const dialog = $('#artifact-dialog');
  const directory = $('#artifact-directory');
  const save = form.querySelector('button[type="submit"]');
  let revision = 0, version = 0, context = '';
  let originalRegistryKey = '';
  const registryAddress = config => [config.endpoint, config.namespace].filter(Boolean).join('/');
  let teamRegistries = [];
  let healthTimer;

  function activeTeam() {
    return state.teams.find(t => t.team_id === $('#team-select').value);
  }
  function api(teamID, method, suffix = '', body) {
    const path = '/v1/teams/' + encodeURIComponent(teamID) + '/artifact-registry' + suffix;
    return request('团队制品仓库', method, path, {auth:true, teamID, body, background:true, command:method !== 'GET'});
  }
  function errorText(result) {
    return result.payload?.error?.message || authMessage(result);
  }
  function openEditor(config) {
    if (activeTeam()?.role !== 'admin') return;
    form.reset();
    version = config?.version || 0;
    $('#artifact-category').value = config?.category || 'image';
    $('#artifact-category').disabled = !!config;
    $('#artifact-key').value = config?.registry_key || (teamRegistries.length ? '' : 'default');
    originalRegistryKey = config?.registry_key || '';
    $('#artifact-endpoint').value = config?.endpoint || '';
    $('#artifact-namespace').value = config?.namespace || '';
    $('#artifact-user').value = config?.username || '';
    $('#artifact-form-error').hidden = true;
    $('#artifact-dialog-title').textContent = config ? '编辑仓库' : '新增仓库';
    $('#artifact-password').placeholder = config?.username ? '留空保留当前密码' : '';
    save.disabled = false;
    $('#artifact-cancel').disabled = false;
    dialog.showModal();
    $(config ? '#artifact-endpoint' : '#artifact-key').focus();
  }
  let rows = [];
  const pager = tablePager(showRows);
  directory.parentElement.after(pager.bar);
  function showRows() {
    directory.tBodies[0].replaceChildren(...pager.slice(rows,activeTeam().team_id));
  }
  function renderDirectory() {
    clearInterval(healthTimer);
    const serial = revision;
    const teamID = activeTeam().team_id;
    const probes = [];
    rows = teamRegistries.map(config => {
      const row = document.createElement('tr');
      for (const value of [config.registry_key, {image:'Container Registry（镜像仓库）',helm:'Helm Chart Registry',other:'其他'}[config.category], registryAddress(config), config.username || '匿名访问']) {
        const cell = row.insertCell();
        cell.textContent = value;
        cell.title = value;
      }
      const health = row.insertCell();
      health.setAttribute('aria-live','polite');
      const badge = document.createElement('span');
      badge.className = 'badge neutral';
      badge.textContent = '待检测';
      health.append(badge);
      const quantity = row.insertCell();
      quantity.textContent = '—';
      const check = document.createElement('button');
      check.type = 'button';
      check.className = 'button';
      check.textContent = '健康检测';
      check.setAttribute('aria-label', '健康检测 ' + config.registry_key);
      async function probe() {
        if (check.disabled || revision !== serial) return;
        check.disabled = true;
        badge.className = 'badge neutral';
        badge.textContent = '检测中';
        let message = '';
        try {
          const result = await api(teamID, 'GET', '/content?' + new URLSearchParams({registry_key:config.registry_key}));
          if (serial !== revision) return;
          const entries = result.payload?.data;
          const readable = result.ok && Array.isArray(entries);
          badge.className = readable ? 'badge success' : 'badge error';
          badge.textContent = readable ? '正常' : '异常';
          quantity.textContent = readable ? String(entries.length) : '—';
          message = readable ? '目录可读' : errorText(result);
        } catch {
          badge.className = 'badge error';
          badge.textContent = '异常';
          quantity.textContent = '—';
          message = '检测请求失败';
        } finally {
          badge.title = message + ' · ' + new Date().toLocaleString('zh-CN',{hour12:false});
          check.disabled = false;
        }
      }
      check.addEventListener('click', probe);
      probes.push(probe);
      const edit = document.createElement('button');
      edit.type = 'button';
      edit.className = 'button';
      edit.textContent = '编辑';
      edit.setAttribute('aria-label','编辑仓库 ' + config.registry_key);
      edit.addEventListener('click',()=>openEditor(config));
      row.insertCell().append(check, edit);
      return row;
    });
    showRows();
    directory.hidden = !teamRegistries.length;
    $('#artifact-admin-status').textContent = teamRegistries.length ? '' : '当前团队暂无仓库。';
    $('#artifact-add').hidden = false;
    if (probes.length) {
      const checkAll = () => probes.forEach(probe => probe());
      checkAll();
      healthTimer = setInterval(checkAll, 60000);
    }
  }
  async function load(force = false) {
    const path = location.pathname, team = activeTeam();
    const key = [path,state.user?.id,state.authKey,team?.team_id,team?.role].join('|');
    if (!force && context === key) return;
    context = key;
    const serial = ++revision;
    clearInterval(healthTimer);
    if (dialog.open) dialog.close();
    form.reset();
    teamRegistries = [];
    rows = [];
    pager.bar.hidden = true;
    directory.hidden = true;
    directory.tBodies[0].replaceChildren();
    $('#artifact-add').hidden = true;
    if (path !== '/team/artifacts') return;
    const status = $('#artifact-admin-status');
    if (team?.role !== 'admin') {
      status.textContent = '请选择有管理员权限的团队。';
      return;
    }
    status.textContent = '正在读取仓库配置…';
    const response = await api(team.team_id,'GET','?view=list');
    if (serial !== revision) return;
    if (!response.ok) {status.textContent = errorText(response);return;}
    teamRegistries = response.payload.data;
    renderDirectory();
  }
  form.addEventListener('submit',async event => {
    event.preventDefault();
    const team = activeTeam();
    if (team?.role !== 'admin' || !dialog.open || save.disabled) return;
    const serial = revision;
    save.disabled = true;
    $('#artifact-cancel').disabled = true;
    const body = {registry_key:$('#artifact-key').value,endpoint:$('#artifact-endpoint').value.trim(),namespace:$('#artifact-namespace').value.trim(),
      username:$('#artifact-user').value.trim(),password:$('#artifact-password').value,expected_version:version};
    $('#artifact-password').value = '';
    body.category = $('#artifact-category').value;
    if (originalRegistryKey) body.original_registry_key = originalRegistryKey;
    const result = await api(team.team_id,'PUT','',body);
    body.password = '';
    if (serial !== revision) return;
    save.disabled = false;
    $('#artifact-cancel').disabled = false;
    if (!result.ok) {
      $('#artifact-form-error').textContent = errorText(result);
      $('#artifact-form-error').hidden = false;
      return;
    }
    await load(true);
    if (serial+1 === revision && !directory.hidden) $('#artifact-admin-status').textContent = '团队制品仓库已保存。';
  });
  $('#artifact-add').addEventListener('click',()=>openEditor(null));
  $('#artifact-cancel').addEventListener('click',()=>dialog.close());
  dialog.addEventListener('cancel',event=>{if(save.disabled)event.preventDefault();});
  dialog.addEventListener('close',()=>{$('#artifact-password').value='';});
  $('#team-select').addEventListener('change',()=>load());
  for(const event of ['rock-navigation','rock-identity']) document.addEventListener(event,()=>load());
  load();
})();
