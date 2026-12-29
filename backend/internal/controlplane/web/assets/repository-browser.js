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
  const scan=$('#repository-scan'), dialog=$('#source-candidates'), commits=$('#source-commit');
  const table=$('#source-table'), rows=$('#source-items'), summary=$('#source-feedback'), create=$('#source-create');
  const applicationPreview = !!$('[data-page="/applications"][data-preview]');
  if (applicationPreview) create.textContent='应用管理开发中';
  let scanSerial=0;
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
    scan.hidden=!project || !RockRoles.canDevelop(selectedMembership());
    scan.disabled=busy || !snapshot?.commits?.length;
    refresh.disabled = busy || !project;
    select.disabled = busy || !select.options.length;
    refresh.textContent = '刷新仓库';
  }
  function cancelScan(){
    scanSerial++;
    if(dialog.open)dialog.close();
    rows.replaceChildren();commits.replaceChildren();create.onclick=null;
  }
  $('#source-cancel').onclick=cancelScan;
  dialog.oncancel=cancelScan;
  document.addEventListener('rock-navigation',cancelScan);
  scan.onclick=()=>{
    if(scan.disabled||scan.hidden)return;
    const p=project, branch=snapshot.branch;
    $('#source-branch').textContent=branch;
    commits.replaceChildren(...snapshot.commits.slice(0,10).map(c=>new Option(c.sha.slice(0,8)+' · '+c.message,c.sha)));
    commits.onchange=async()=>{
      const token=++scanSerial, commit=commits.value;
      create.disabled=table.hidden=true;
      rows.replaceChildren();summary.textContent='正在检查源码…';
      const path='/v1/teams/'+encodeURIComponent(p.team_id)+'/projects/'+encodeURIComponent(p.id)+'/repository/build-candidates?'+new URLSearchParams({branch,commit});
      const result=await request('识别应用组件','GET',path,{auth:true,teamID:p.team_id,background:true});
      if(token!==scanSerial||!dialog.open)return;
      if(!result.ok){summary.textContent=result.payload?.error?.message||'无法读取源码。';return;}
      const {items}=result.payload.data;
      if(!items.length){summary.textContent='本次提交中没有找到 Dockerfile。';return;}
      const chosen=new Set();
      function update(){
        create.disabled=applicationPreview||!chosen.size;
        summary.textContent=`已选 ${chosen.size} / ${items.length} 个组件`;
      }
      const choices=items.map(item=>{
        const tr=rows.insertRow(),label=document.createElement('label'),check=document.createElement('input');
        const name=item.context==='.'?p.name:item.context.split('/').at(-1);
        const key=name.toLowerCase().replace(/[^a-z0-9-]+/g,'-').replace(/^[^a-z]+/,'').slice(0,63).replace(/-+$/,'');
        const candidate={key,port:item.port||'',context:item.context};
        check.type='checkbox';check.checked=true;chosen.add(candidate);
        check.onchange=()=>{if(check.checked)chosen.add(candidate);else chosen.delete(candidate);update();};
        label.append(check,name);tr.insertCell().append(label);
        for(const value of [item.context,item.dockerfile,item.port||'待填写'])tr.insertCell().textContent=value;
        return candidate;
      });
      table.hidden=false;update();
      create.onclick=()=>{
        if(token!==scanSerial||!chosen.size||!RockRoles.canDevelop(selectedMembership()))return;
        const detail={team:p.team_id,project:p.id,branch,commit,items:choices.filter(c=>chosen.has(c))};
        cancelScan();
        document.dispatchEvent(new CustomEvent('rock-application-draft',{detail}));
      };
    };
    dialog.showModal();commits.onchange();
  };
  async function load(branch='', force=false, quiet=false) {
    if (!project) return;
    const serial = ++revision;
    busy = true;
    controls();
    if (!quiet) {
      status(force ? '正在同步' : '正在读取');
      feedback(force ? '正在同步远程仓库…' : '');
    }
    if (!snapshot || (branch && snapshot.branch !== branch)) {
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
      if (snapshot.main_branch) project.default_branch = snapshot.main_branch;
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
    cancelScan();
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
  const selectedOverride=()=>select.value===snapshot?.main_branch?'':select.value;
  refresh.addEventListener('click',()=>load(selectedOverride(),true));
  setInterval(()=>{if(project && !busy && !dialog.open && !document.hidden && !$('#project-repository-view').hidden)load(selectedOverride(),false,true);},60000);
  document.addEventListener('rock-repository-context',event=>setProject(event.detail));
  document.addEventListener('rock-identity',()=>setProject(null));
  $('#team-select').addEventListener('change',()=>setProject(null));
  if (!$('#project-repository-view').hidden) setProject(detailProject());
  controls();
})();
