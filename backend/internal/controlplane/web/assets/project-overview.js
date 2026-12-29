'use strict';
(() => {
  const root = document.getElementById('project-overview-view');
  if (!root) return;
  let current = null;
  const statuses = {pending:'排队中', running:'执行中', succeeded:'通过', failed:'失败', canceled:'已取消', skipped:'已跳过'};
  const clock = new Intl.DateTimeFormat('zh-CN', {month:'2-digit', day:'2-digit', hour:'2-digit', minute:'2-digit', hour12:false});
  function node(tag, text = '', cls = '') {
    const el = document.createElement(tag);
    el.className = cls;
    el.textContent = text;
    return el;
  }
  function link(text, href) {
    const el = node('a', text);
    el.href = href;
    return el;
  }
  function time(value) {
    const date = new Date(value);
    if (!value || !Number.isFinite(date.getTime())) return node('span');
    const el = node('time', clock.format(date));
    el.dateTime = value;
    el.title = date.toLocaleString('zh-CN', {hour12:false});
    return el;
  }
  function tool(label, icon, action) {
    const el = node('button', '', 'button quiet');
    el.type = 'button';
    el.title = label;
    el.setAttribute('aria-label', label);
    el.innerHTML = ROCK_ICONS[icon];
    el.onclick = action;
    return el;
  }
  function message(text, retry) {
    const el = node('p', text, 'po-message');
    if (retry) {
      el.classList.add('po-error');
      el.append(tool('重试', 'RefreshCw', retry));
    }
    return el;
  }
  function section(parent, title, more) {
    const box = node('section'), heading = node('div', '', 'po-heading');
    const list = node('div', '', 'po-list');
    heading.append(node('h3', title), more);
    list.append(message('正在读取…'));
    box.append(heading, list);
    parent.append(box);
    return list;
  }
  function gitAddress(url) {
    const row = node('div', '', 'po-git');
    row.append(node('h3', 'Git 地址'));
    if (!url) {
      row.append(node('span', '未配置'));
      return row;
    }
    const address = /^https:\/\//i.test(url) ? link(url, url) : node('code', url);
    if (address.tagName === 'A') {
      address.target = '_blank';
      address.rel = 'noopener noreferrer';
    }
    const feedback = node('span');
    feedback.setAttribute('role', 'status');
    let timer;
    const copy = tool('复制 Git 地址', 'Copy', async () => {
      clearTimeout(timer);
      try {
        await navigator.clipboard.writeText(url);
        feedback.textContent = '已复制';
      } catch {
        window.getSelection()?.selectAllChildren(address);
        feedback.textContent = '请手动复制';
      }
      timer = setTimeout(() => { feedback.textContent = ''; }, 2400);
    });
    row.append(address, copy, feedback);
    return row;
  }

  function repository(grid, get, project) {
    const picker = node('label', '', 'po-branches'), select = node('select');
    picker.innerHTML = ROCK_ICONS.GitBranch;
    select.setAttribute('aria-label', '分支');
    select.add(new Option(project.default_branch || '分支', ''));
    select.disabled = true;
    picker.append(select);
    const list = section(grid, '最近提交', picker);
    let revision = 0;
    async function load(branch = '') {
      const serial = ++revision;
      list.replaceChildren(message('正在读取提交…'));
      const snapshot = await get('/repository' + (branch ? '?' + new URLSearchParams({branch}) : ''));
      if (serial !== revision || !list.isConnected) return;
      if (!snapshot) {
        list.replaceChildren(message('无法读取提交记录', () => load(branch)));
        return;
      }
      const branches = snapshot.branches || [];
      const main = snapshot.main_branch || snapshot.default_branch;
      if (main) project.default_branch = main;
      select.replaceChildren(...branches.map(({name}) => new Option(name + (name === main ? '（默认）' : ''), name)));
      if (!branches.length) select.add(new Option('暂无分支', ''));
      select.value = snapshot.branch || '';
      select.title = snapshot.branch || '';
      select.disabled = !branches.length;
      list.replaceChildren();
      if (snapshot.last_sync_error) list.append(message('同步失败，显示上次同步的提交。'));
      const commits = snapshot.commits || [];
      if (!commits.length) list.append(message('暂无提交记录'));
      for (const commit of commits.slice(0, 5)) {
        const row = node('div', '', 'po-row');
        const subject = node('strong', commit.message?.split('\n', 1)[0] || '无提交说明');
        subject.title = commit.message || '';
        const sha = node('code', commit.sha.slice(0, 8));
        sha.title = commit.sha;
        row.append(subject, sha, node('span', commit.author), time(commit.committed_at));
        list.append(row);
      }
    }
    select.onchange = () => load(select.value);
    load();
  }

  async function pipelines(list, get, integration) {
    list.replaceChildren(message('正在读取流水线…'));
    const [plans, runs] = await Promise.all([get('/build-plans'), get('/ci/runs')]);
    if (!list.isConnected) return;
    const retry = () => pipelines(list, get, integration);
    if (!plans) return list.replaceChildren(message('无法读取流水线', retry));
    if (!plans.items?.length) return list.replaceChildren(message('暂无流水线'));
    // The API returns the latest 50 project runs, newest first. Names can change.
    const latest = new Map();
    for (const run of runs || []) {
      const id = run.configuration?.dockerfile?.plan_id;
      if (id && !latest.has(id)) latest.set(id, run);
    }
    list.replaceChildren();
    if (!runs) list.append(message('无法读取运行记录', retry));
    for (const plan of plans.items) {
      const row = node('div', '', 'po-row');
      const name = link(plan.name, integration({pipeline:plan.id}));
      const run = latest.get(plan.id);
      const info = node('div', '', 'po-run');
      name.title = plan.name;
      row.append(name, node('span', plan.enabled ? '已启用' : '已停用', 'po-state'));
      if (run) {
        const cancel = run.cancel_requested && ['pending','running'].includes(run.status);
        const tone = {succeeded:'success', failed:'error', running:'po-running', pending:'warning'}[run.status] || 'neutral';
        const status = node('span', cancel ? '取消中' : statuses[run.status] || '未知', 'badge ' + tone);
        const detail = link('#' + run.id.slice(0, 8), integration({run:run.id}));
        detail.title = run.id;
        info.append(status, detail, node('span', run.branch));
      } else {
        info.textContent = runs ? '近期无记录' : '状态未知';
      }
      row.append(info, time(run?.created_at));
      list.append(row);
    }
  }

  async function applications(list, get, filter) {
    list.replaceChildren(message('正在读取应用…'));
    const page = await get('/applications?' + filter, true);
    if (!list.isConnected) return;
    if (!page) return list.replaceChildren(message('无法读取关联应用', () => applications(list, get, filter)));
    if (!page.items?.length) return list.replaceChildren(message('暂无关联应用'));
    list.replaceChildren();
    for (const app of page.items.slice(0, 6)) {
      const row = node('div', '', 'po-app');
      row.append(node('strong', app.name), node('span', app.slug + ' · v' + app.version));
      if (app.archived) row.append(node('span', '已归档', 'badge neutral'));
      list.append(row);
    }
  }

  function setProject(project) {
    if (current === project) return;
    current = project;
    root.replaceChildren();
    if (!project) return;
    const team = '/v1/teams/' + encodeURIComponent(project.team_id);
    const base = team + '/projects/' + encodeURIComponent(project.id);
    const params = {team:project.team_id, project:project.id};
    const integration = extra => '/projects/detail?' + new URLSearchParams({...params, view:'integration', ...extra});
    async function get(path, teamScoped = false) {
      const result = await request('项目概览', 'GET', (teamScoped ? team : base) + path, {auth:true, teamID:project.team_id, background:true});
      return result.ok ? result.payload?.data : null;
    }
    const grid = node('div', '', 'po-grid');
    if (project.repository_url) {
      root.append(gitAddress(project.repository_url));
      repository(grid, get, project);
      const plans = section(grid, '流水线', link('全部运行', integration()));
      pipelines(plans, get, integration);
    }
    root.append(grid);
    const apps = section(grid, '关联应用', link('查看全部', '/applications?' + new URLSearchParams(params)));
    apps.classList.add('po-apps');
    applications(apps, get, new URLSearchParams({project_id:project.id}));
  }
  document.addEventListener('rock-overview-context', event => setProject(event.detail));
  document.addEventListener('rock-identity', () => setProject(null));
  document.getElementById('team-select')?.addEventListener('change', () => setProject(null));
  if (!root.hidden && typeof detailProject === 'function') setProject(detailProject());
})();
