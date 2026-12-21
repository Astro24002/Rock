'use strict';

function renderRepositoryBranches(select, snapshot) {
  const branches = snapshot.branches || [];
  const defaultName = snapshot.main_branch;
  const options = branches.map(branch => {
    const updated = branch.updated_at ? new Date(branch.updated_at).toLocaleString('zh-CN', {hour12:false}) : '更新时间未知';
    const option = new Option('', branch.name);
    const name = document.createElement('strong');
    const time = document.createElement('span');
    name.className = 'repo-branch-name';
    time.className = 'repo-branch-time';
    name.textContent = branch.name;
    time.textContent = updated;
    option.title = branch.name + ' · ' + updated;
    const label = document.createElement('span');
    label.className = 'repo-branch-label';
    label.append(name);
    if (branch.name === defaultName) {
      const badge = document.createElement('span');
      badge.className = 'repo-branch-default';
      badge.textContent = 'default';
      label.append(' ', badge);
    }
    option.append(label, ' ', time);
    return option;
  });
  select.replaceChildren(...options);
  if (CSS.supports('appearance', 'base-select')) {
    const button = document.createElement('button');
    button.type = 'button';
    button.append(document.createElement('selectedcontent'));
    select.prepend(button);
  }
  select.value = snapshot.branch || '';
  select.disabled = !options.length;
}

function renderRepositoryCommits(list, values) {
  list.replaceChildren();
  for (const commit of (values || []).slice(0, 10)) {
    const row = document.createElement('div');
    const title = document.createElement('strong');
    const meta = document.createElement('span');
    const sha = document.createElement('code');
    row.className = 'repository-commit';
    title.textContent = commit.message || '无提交说明';
    meta.textContent = commit.author + ' · ' + new Date(commit.committed_at).toLocaleString('zh-CN', {hour12:false});
    sha.textContent = commit.sha.slice(0, 12);
    sha.title = commit.sha;
    row.append(title, meta, sha);
    list.append(row);
  }
}

(() => {
  const refresh = $('#repository-refresh'), select = $('#repository-branches'), list = $('#repository-commit-list');
  const data = $('#repository-data'), empty = $('#repository-content-empty');
  let project = null, key = '', revision = 0, busy = false, snapshot = null;
  function status(text, kind='neutral') {
    const badge = $('#repository-connection');
    badge.textContent = text;
    badge.className = 'badge ' + kind;
  }
  function feedback(text, error=false) {
    const box = $('#repository-feedback');
    box.textContent = text;
    box.hidden = !text;
    box.className = 'inline-feedback ' + (error ? 'error' : '');
  }
  function controls() {
    refresh.disabled = busy || !project;
    select.disabled = busy || !select.options.length;
    refresh.textContent = '刷新仓库';
  }
  async function load(branch='', force=false, quiet=false) {
    if (!project) return;
    const serial = ++revision;
    busy = true;
    controls();
    if (!quiet) {
      status(force ? '正在同步' : '正在读取');
      feedback(force ? '正在同步远程仓库…' : '');
    }
    if (!snapshot || snapshot.branch !== branch) {
      data.hidden = true;
      empty.hidden = false;
      empty.textContent = '正在读取提交记录…';
    }
    const query = new URLSearchParams();
    if (branch) query.set('branch', branch);
    if (force) query.set('refresh', 'true');
    const path = '/v1/teams/' + encodeURIComponent(project.team_id) + '/projects/' + encodeURIComponent(project.id) + '/repository';
    const result = await request('项目代码仓库','GET',path + (query.size ? '?' + query : ''),{auth:true,teamID:project.team_id,background:true});
    if (revision !== serial) return;
    busy = false;
    if (!result.ok) {
      status(force ? '同步失败' : '读取失败','error');
      feedback(authMessage(result),true);
      if (snapshot && ![401,403,404,409].includes(result.status)) {
        select.value = snapshot.branch;
        data.hidden = !snapshot.commits?.length;
      } else {
        snapshot = null;
        list.replaceChildren();
        select.replaceChildren();
        data.hidden = true;
      }
      empty.hidden = !data.hidden;
      empty.textContent = '暂时无法读取提交记录。';
    } else {
      snapshot = result.payload.data;
      renderRepositoryBranches(select,snapshot);
      renderRepositoryCommits(list,snapshot.commits);
      data.hidden = !list.childElementCount;
      empty.hidden = !data.hidden;
      empty.textContent = '仓库暂无提交记录。';
      $('#repository-fetched-at').textContent = '同步于 ' + new Date(snapshot.fetched_at).toLocaleString('zh-CN',{hour12:false});
      status('已连接','success');
      feedback(snapshot.last_sync_error ? '自动同步未成功，当前展示上次同步的本地记录。' : '',Boolean(snapshot.last_sync_error));
    }
    controls();
  }
  function setProject(value) {
    const next = value ? [state.authKey,value.team_id,value.id,value.config_version,value.repository_credential_id].join('|') : '';
    if (next === key) return;
    revision++;
    key = next;
    project = value;
    busy = false;
    snapshot = null;
    select.replaceChildren();
    list.replaceChildren();
    $('#repository-url').textContent = value?.repository_url || '';
    data.hidden = true;
    empty.hidden = false;
    feedback('');
    status('尚未读取');
    controls();
    if (project) load();
  }
  select.addEventListener('change',()=>load(select.value));
  refresh.addEventListener('click',()=>load(select.value,true));
  setInterval(()=>{if(project && !busy && !document.hidden && !$('#project-repository-view').hidden)load(select.value,false,true);},60000);
  document.addEventListener('rock-repository-context',event=>setProject(event.detail));
  document.addEventListener('rock-identity',()=>setProject(null));
  $('#team-select').addEventListener('change',()=>setProject(null));
  if (!$('#project-repository-view').hidden) setProject(detailProject());
  controls();
})();
