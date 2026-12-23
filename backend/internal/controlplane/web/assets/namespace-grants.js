'use strict';
(() => {
  const form = $('#ns-search'), search = form.querySelector('input');
  const list = $('#ns-list'), status = $('#ns-status');
  const active = () => location.pathname === '/admin/namespaces' && state.user?.platform_admin;
  const message = result => result.payload?.error?.message || '请求失败，请刷新后重试。';
  const read = path => request('命名空间', 'GET', '/v1/admin/' + path, {auth:true, background:true});
  let generation = 0;

  async function write(name, body, revoke) {
    if (!active() || list.inert) return;
    const serial = generation;
    list.inert = form.inert = true;
    status.textContent = '正在保存…';
    const result = await request('命名空间授权', revoke ? 'DELETE' : 'PUT',
      '/v1/admin/namespace-grants/' + encodeURIComponent(name), {auth:true, body, background:true});
    if (serial !== generation || !active()) return;
    await load(result.ok ? `${name} ${revoke ? '已撤销授权' : '已保存'}。` : message(result));
  }

  function entry(name, live, current, teams) {
    const row = $('#ns-row').content.firstElementChild.cloneNode(true);
    const team = row.querySelector('select'), logs = row.querySelector('[name=logs]');
    const secrets = row.querySelector('[name=secret_metadata]');
    const save = row.querySelector('[data-save]'), revoke = row.querySelector('[data-revoke]');
    const replaced = live && current && live.uid !== current.uid;
    const owner = teams.find(t => t.id === current?.team_id)?.name || current?.team_id;
    row.querySelector('strong').textContent = name;
    const description = row.querySelector('p');
    description.textContent = [owner || '未分配', !live ? '未核实' : replaced ? 'UID 已变化' : live.uid.slice(0,8)].join(' · ');
    description.title = live?.uid || current.uid;
    team.add(new Option('选择业务团队', ''));
    for (const t of teams) team.add(new Option(t.name, t.id));
    team.value = current?.team_id || '';
    logs.checked = Boolean(current?.logs);
    secrets.checked = Boolean(current?.secret_metadata);
    team.disabled = logs.disabled = secrets.disabled = !live;
    const update = () => {
      const transfer = current && current.team_id !== team.value;
      save.textContent = !current ? '分配' : replaced ? '重新授权' : transfer ? '转移' : '保存';
      save.disabled = !live || !team.value || (current && !transfer && !replaced &&
        logs.checked === current.logs && secrets.checked === current.secret_metadata);
    };
    team.onchange = () => { logs.checked = secrets.checked = false; update(); };
    logs.onchange = secrets.onchange = update;
    update();
    revoke.hidden = !current;
    revoke.onclick = () => {
      if (confirm(`撤销「${owner}」对 ${name} 的访问并解除环境绑定？`)) write(name, {revision:current.revision}, true);
    };
    save.onclick = () => {
      if (current && (replaced || current.team_id !== team.value) &&
          !confirm(`将 ${name} 授权给「${team.selectedOptions[0].text}」？原授权和环境绑定将失效。`)) return;
      write(name, {team_id:team.value, uid:live.uid, logs:logs.checked, secret_metadata:secrets.checked, revision:current?.revision}, false);
    };
    return row;
  }

  async function load(note = '') {
    const serial = ++generation;
    list.replaceChildren();
    list.inert = form.inert = false;
    status.textContent = '';
    if (!active()) { search.value = ''; return; }
    status.textContent = '正在读取…';
    const name = search.value.trim();
    const [teams, grants, cluster] = await Promise.all([read('teams'), read('namespace-grants'),
      read('namespaces' + (name ? '?name=' + encodeURIComponent(name) : ''))]);
    if (serial !== generation || !active()) return;
    if (!grants.ok || !teams.ok) { status.textContent = message(grants.ok ? teams : grants); return; }
    const assigned = new Map(grants.payload.data.filter(g => !name || g.namespace === name).map(g => [g.namespace, g]));
    const live = new Map((cluster.ok ? cluster.payload.data : []).map(n => [n.name, n]));
    const names = [...new Set([...assigned.keys(), ...live.keys()])];
    names.sort((a,b) => Number(assigned.has(b)) - Number(assigned.has(a)) || a.localeCompare(b));
    for (const n of names) list.append(entry(n, live.get(n), assigned.get(n), teams.payload.data));
    status.textContent = [note, !cluster.ok ? message(cluster) : '', `已分配 ${assigned.size} / ${names.length}`].filter(Boolean).join(' · ');
  }
  form.onsubmit = event => { event.preventDefault(); load(); };
  form.onreset = () => { search.value = ''; load(); };
  for (const event of ['rock-navigation','rock-identity']) document.addEventListener(event, () => load());
  window.RockIdentityReady.then(() => load());
})();
