'use strict';
(() => {
  const form = $('#artifact-form');
  const list = $('#artifact-list');
  const dialog = $('#artifact-dialog');
  const directory = $('#artifact-directory');
  const save = form.querySelector('button[type="submit"]');
  let revision = 0, version = 0, context = '';
  let registryKey='';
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
  function renderDirectory() {
    const serial = revision;
    const teamID = activeTeam().team_id;
    const probes = [];
    directory.tBodies[0].replaceChildren();
    for (const config of teamRegistries) {
      const row = directory.tBodies[0].insertRow();
      for (const value of [config.registry_key, config.category === 'image' ? '镜像' : '其他', registryAddress(config), config.username || '匿名访问']) {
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
    }
    directory.hidden = !teamRegistries.length;
    $('#artifact-admin-status').textContent = teamRegistries.length ? '' : '当前团队暂无仓库。';
    $('#artifact-add').hidden = false;
    if (probes.length) {
      const checkAll = () => probes.forEach(probe => probe());
      checkAll();
      healthTimer = setInterval(checkAll, 60000);
    }
  }
  function addRepository(teamID, repo, serial) {
    const details = document.createElement('details');
    const heading = document.createElement('summary');
    const tags = document.createElement('div');
    details.className = 'artifact-entry';
    heading.textContent = repo;
    details.append(heading,tags);
    let loaded = false;
    details.addEventListener('toggle', async () => {
      if (!details.open || loaded) return;
      loaded = true;
      tags.textContent = '正在读取制品类型和标签…';
      const result = await api(teamID,'GET','/content?' + new URLSearchParams({registry_key:registryKey,repository:repo,view:'packages'}));
      if (serial !== revision) return;
      if (!result.ok) {tags.textContent = errorText(result); loaded = false; return;}
      tags.replaceChildren();
      const categories = {image:'容器镜像（Container Image）',helm:'Helm Chart',other:'其他 OCI 制品',unknown:'类型未识别'};
      for (const [kind, label] of Object.entries(categories)) {
        const packages = result.payload.data.filter(item => item.kind === kind);
        if (!packages.length) continue;
        const group = document.createElement('section');
        const title = document.createElement('h3');
        title.textContent = label + ' · ' + packages.length;
        group.append(title);
        for (const item of packages) {
          const tag = document.createElement('code');
          tag.textContent = item.tag;
          group.append(tag);
        }
        tags.append(group);
      }
      if (!tags.childElementCount) tags.textContent = '暂无标签。';
    });
    list.append(details);
  }
  async function load(force = false) {
    const path = location.pathname, team = activeTeam();
    const catalog = path === '/artifacts' && new URLSearchParams(location.search).get('view') === 'catalog';
    const key = [path, catalog, state.user?.id,team?.team_id,team?.role].join('|');
    if (!force && context === key) return;
    if(context!==key) registryKey='';
    context = key;
    const serial = ++revision;
    clearInterval(healthTimer);
    if (dialog.open) dialog.close();
    form.reset();
    teamRegistries = [];
    directory.hidden = true;
    directory.tBodies[0].replaceChildren();
    $('#artifact-add').hidden = true;
    $('#artifact-picker').replaceChildren();$('#artifact-picker').disabled=true;
    list.replaceChildren(); $('#artifact-origin').textContent = '';
    if (catalog || !['/team/artifacts','/artifacts'].includes(path)) return;
    const admin = path === '/team/artifacts';
    const status = $(admin ? '#artifact-admin-status' : '#artifact-status');
    if (!team || (admin && team.role !== 'admin')) {
      status.textContent = admin ? '请选择有管理员权限的团队。' : '请选择团队。';
      return;
    }
    status.textContent = '正在读取仓库配置…';
    const response = await api(team.team_id,'GET','?view=list');
    if (serial !== revision) return;
    if (!response.ok) {status.textContent = errorText(response);return;}
    const registries=response.payload.data;
    if (admin) {
      teamRegistries = registries;
      renderDirectory();
      return;
    }
    const picker=$('#artifact-picker');
    picker.replaceChildren(...registries.map(r=>new Option(r.registry_key+' · '+registryAddress(r),r.registry_key)));
    const config=registries.find(r=>r.registry_key===registryKey) || registries.find(r=>r.registry_key==='default') || registries[0];
    registryKey=config?.registry_key || '';
    picker.value=registryKey;
    picker.disabled=!config;
    if (!config) {status.textContent = '当前团队尚未配置制品仓库。';return;}
    $('#artifact-origin').textContent = registryAddress(config);
    status.textContent = '正在读取制品列表…';
    const result = await api(team.team_id,'GET','/content?'+new URLSearchParams({registry_key:registryKey}));
    if (serial !== revision) return;
    if (!result.ok) {status.textContent = errorText(result);return;}
    status.textContent = result.payload.data.length ? result.payload.data.length + ' 个制品仓库' : '当前命名空间暂无制品。';
    for (const repo of result.payload.data) addRepository(team.team_id,repo,serial);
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
  $('#artifact-refresh').addEventListener('click',()=>load(true));
  $('#artifact-picker').addEventListener('change',event=>{registryKey=event.target.value;load(true);});
  $('#artifact-add').addEventListener('click',()=>openEditor(null));
  $('#artifact-cancel').addEventListener('click',()=>dialog.close());
  dialog.addEventListener('cancel',event=>{if(save.disabled)event.preventDefault();});
  dialog.addEventListener('close',()=>{$('#artifact-password').value='';});
  $('#team-select').addEventListener('change',()=>load());
  for(const event of ['rock-navigation','rock-identity']) document.addEventListener(event,()=>load());
  load();
})();
