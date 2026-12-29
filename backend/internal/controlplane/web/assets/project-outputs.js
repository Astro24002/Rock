'use strict';
(() => {
  const panel = document.getElementById('project-outputs-view');
  const teamSelect = document.getElementById('team-select');
  let active = null;

  function node(tag, text = '', className = '') {
    const el = document.createElement(tag);
    el.className = className;
    el.textContent = text;
    return el;
  }

  function tool(label, icon) {
    const button = node('button', '', 'button output-tool');
    button.type = 'button';
    button.title = label;
    button.setAttribute('aria-label', label);
    button.innerHTML = icon;
    return button;
  }

  function matches(ctx) {
    const params = new URLSearchParams(location.search);
    return ctx && location.pathname === '/projects/detail' &&
      params.get('view') === 'outputs' && params.get('team') === ctx.team &&
      params.get('project') === ctx.project && teamSelect.value === ctx.team &&
      state.authKey === ctx.identity;
  }

  function output(origin, ctx) {
    const row = node('article', '', 'output-row');
    const image = node('div'), line = node('div', '', 'output-image');
    const reference = origin.image_reference;
    const copy = tool('复制镜像', ROCK_ICONS.Copy);
    const feedback = node('small');
    feedback.setAttribute('role', 'status');
    copy.onclick = async () => {
      if (ctx !== active || !matches(ctx)) return;
      copy.disabled = true;
      try {
        await navigator.clipboard.writeText(reference);
        copy.innerHTML = ROCK_ICONS.Check;
        feedback.textContent = '已复制镜像';
      } catch {
        feedback.textContent = '复制失败，请手动复制镜像地址。';
      }
      setTimeout(() => {
        copy.innerHTML = ROCK_ICONS.Copy;
        feedback.textContent = '';
        copy.disabled = false;
      }, 1800);
    };
    line.append(node('strong', reference), copy);
    image.append(line);
    if (origin.digest && !reference.endsWith('@' + origin.digest)) {
      const digest = node('code', origin.digest.slice(0, 19) + '…');
      digest.title = origin.digest;
      image.append(digest);
    }
    image.append(feedback);

    const source = node('div', '', 'output-source');
    const template = origin.workflow_template;
    const name = origin.plan_name || (template?.startsWith('team/') ? template.slice(5) : '临时运行');
    const revisionNumber = origin.plan_name ? origin.plan_version : origin.definition_version;
    const version = revisionNumber ? ' / v' + revisionNumber : '';
    const run = node('a');
    run.title = '追溯流水线运行 ' + origin.run_id;
    run.href = '/projects/detail?' + new URLSearchParams({
      team: ctx.team, project: ctx.project, view: 'integration', run: origin.run_id
    });
    run.append(node('span', name + version), '#' + origin.run_id.slice(0, 8));
    source.append(run);
    if (origin.created_at) {
      const date = new Date(origin.created_at);
      source.append(node('time', date.toLocaleString('zh-CN', {hour12:false})));
    }

    const revision = node('div', '', 'output-commit');
    const sha = node('code', origin.commit_sha.slice(0, 8));
    sha.title = origin.commit_sha;
    revision.append(sha, node('small', origin.branch));
    const checks = node('div', '', 'output-checks');
    RockArtifactCatalog.renderRunChecks(checks, origin, ctx.team);
    row.append(image, source, revision, checks);
    return row;
  }

  function reset() {
    active = null;
    panel.replaceChildren();
  }

  function show(project, force = false) {
    if (!project || !state.authKey) return reset();
    const ctx = {team:project.team_id, project:project.id, identity:state.authKey};
    if (!matches(ctx)) return reset();
    if (!force && matches(active)) return;
    active = ctx;

    const heading = node('div', '', 'section-heading');
    const refresh = tool('刷新构建产物', ROCK_ICONS.RefreshCw);
    refresh.onclick = () => show(detailProject(), true);
    heading.append(node('h2', '构建产物'), refresh);
    const labels = node('div', '', 'output-row output-labels');
    for (const label of ['制品名称 / 版本', '来源流水线', 'Commit / 分支', '核验与验证']) {
      labels.append(node('span', label));
    }
    const list = node('div');
    const status = node('div', '', 'output-status');
    status.setAttribute('role', 'status');
    const more = node('button', '加载更多', 'button output-more');
    more.type = 'button';
    const table = node('div', '', 'output-list');
    table.append(labels, list);
    panel.replaceChildren(heading, table, status, more);

    const base = '/v1/teams/' + encodeURIComponent(ctx.team) + '/projects/' +
      encodeURIComponent(ctx.project) + '/artifact-origins';
    let cursor = '';
    async function load() {
      if (active !== ctx || !matches(ctx)) return;
      more.hidden = true;
      refresh.disabled = true;
      status.textContent = '正在读取构建产物…';
      const url = cursor ? base + '?' + new URLSearchParams({cursor}) : base;
      const result = await request('构建产物', 'GET', url, {auth:true, teamID:ctx.team, background:true});
      if (active !== ctx || !matches(ctx)) return;
      refresh.disabled = false;
      const data = result.payload?.data;
      if (!result.ok || !Array.isArray(data?.origins)) {
        if (result.status === 401 || result.status === 403) list.replaceChildren();
        status.textContent = result.payload?.error?.message || '无法读取构建产物，请刷新重试。';
        more.hidden = !list.childElementCount;
        return;
      }
      for (const origin of data.origins) {
        if (origin.project_id !== ctx.project || (origin.team_id && origin.team_id !== ctx.team)) continue;
        list.append(output(origin, ctx));
      }
      cursor = data.next_cursor;
      more.hidden = !cursor;
      status.textContent = list.childElementCount || cursor ? '' : '当前项目暂无已登记的构建产物。';
    }
    more.onclick = load;
    load();
  }

  document.addEventListener('rock-outputs-context', event => show(event.detail));
  document.addEventListener('rock-identity', reset);
  document.addEventListener('rock-navigation', () => { if (!matches(active)) reset(); });
  teamSelect.addEventListener('change', reset);
  show(detailProject());
})();
