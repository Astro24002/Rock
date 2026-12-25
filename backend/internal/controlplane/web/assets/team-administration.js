'use strict';
(() => {
  let serial=0,busy=false,invitee=null;
  let editingCredential=null;
  const current=selectedMembership;
  const allowed=()=>Boolean(state.user&&!current()?.platform&&RockRoles.has(current(),'admin'));
  const context=()=>state.authKey+'|'+($('#team-select').value||'');
  const grantRoles=membershipUI.picker({id:'team-member-role'});
  grantRoles.group.addEventListener('change',controls);
  let activeUsers=null;
  function feedback(selector,message,error=false){const box=$(selector);box.hidden=!message;box.className='inline-feedback '+(error?'error':'success');box.textContent=message;}
  function errorMessage(result){return {USER_NOT_FOUND:'未找到该邮箱对应的有效用户。',CREDENTIAL_NAME_EXISTS:'凭据名称已被使用。',CREDENTIALS_UNAVAILABLE:'凭据加密服务不可用。',INVALID_COMMAND:'请检查输入内容。'}[result.payload?.error?.code]||authMessage(result);}
  function controls(){
    const permitted=allowed();$('#team-admin-navigation').hidden=!permitted;
    $('#team-section-navigation').hidden=!permitted;
    for(const name of ['overview','members','credentials','workflows']){$('#team-'+name+'-access').hidden=permitted;$('#team-'+name+'-content').hidden=!permitted;}
    $('#team-workflows-refresh').disabled=!permitted;
    $('#workflow-add').hidden=!permitted;
    for(const id of ['#team-overview-refresh','#team-members-refresh','#team-credentials-refresh','#team-credential-open','#team-member-lookup','#team-credential-submit'])$(id).disabled=!permitted||busy;
    $('#team-members-list').inert=busy;
    $('#team-member-open').disabled=!permitted||busy||!activeUsers;
    grantRoles.group.disabled=!permitted||busy;
    $('#team-member-add').disabled=!permitted||busy||!invitee||!grantRoles.read().length;
    for(const button of document.querySelectorAll('[data-team-dialog-close]'))button.disabled=busy;
    const selected=current();$('#team-members-subtitle').textContent=selected?.name||'';$('#team-credentials-subtitle').textContent=selected?.name||'';
    $('#team-overview-name').textContent=selected?.name||'';$('#team-overview-slug').textContent=selected?.slug||'';$('#team-overview-avatar').textContent=selected?Array.from(selected.name)[0]?.toUpperCase()||'T':'';
  }
  function clearInvitee(){invitee=null;$('#team-member-grant-form').hidden=true;$('#team-member-cancel-row').hidden=false;$('#team-member-found').textContent='';}
  function closeDialogs(){for(const dialog of document.querySelectorAll('#team-member-dialog[open],#team-credential-dialog[open],#workflow-dialog[open]'))dialog.close();}
  function reset(){serial++;activeUsers=null;closeDialogs();clearInvitee();$('#team-member-lookup-form').reset();$('#team-member-grant-form').reset();$('#team-credential-form').reset();$('#team-credential-secret').value='';$('#team-members-list').replaceChildren();$('#team-credentials-list').replaceChildren();for(const type of ['project','member','environment']){$('#team-overview-'+type+'-count').textContent='--';const list=$('#team-overview-'+({project:'projects',member:'members',environment:'environments'}[type]));list.replaceChildren();list.removeAttribute('aria-busy');}for(const selector of ['#team-members-feedback','#team-credentials-feedback','#team-member-dialog-feedback','#team-credential-dialog-feedback'])feedback(selector,'');controls();}
  function overviewMessage(list,text,error=false){const node=document.createElement('div');node.className='team-overview-empty'+(error?' team-overview-error':'');node.textContent=text;list.replaceChildren(node);}
  function overviewItem(name,detail,badge,href){
    const row=document.createElement(href?'a':'div'),copy=document.createElement('div'),title=document.createElement('strong'),description=document.createElement('p');
    row.className='team-overview-item';
    if(href)row.href=href;
    title.textContent=name;
    description.textContent=detail;
    copy.append(title,description);
    row.append(copy);
    if(badge instanceof Element){
      row.classList.add('workspace-actions');
      row.append(badge);
    }else{
      const label=document.createElement('span');
      label.className='badge neutral';
      label.textContent=badge;
      row.append(label);
    }
    return row;
  }
  function loadOverview(){
    if(!allowed()||location.pathname!=='/team/overview')return;const key=context(),id=current().team_id,requestSerial=++serial,prefix='/v1/teams/'+encodeURIComponent(id);
    const sections=[
      {name:'project',list:'projects',path:'/projects',empty:'当前团队暂无工程项目。',map:values=>values,render:value=>overviewItem(value.name,(value.project_number||value.slug)+' / 默认分支 '+value.default_branch,value.status==='active'?'已登记':value.status,'/projects/detail?'+new URLSearchParams({team:id,project:value.id}))},
      {name:'member',list:'members',path:'/memberships',empty:'当前团队暂无有效用户。',map:values=>values.filter(value=>value.status==='active'&&(!value.effective_at||Date.parse(value.effective_at)<=Date.now())&&(!value.expires_at||Date.parse(value.expires_at)>Date.now())),render:value=>overviewItem(value.display_name,value.email,membershipUI.roleBadges(teamRoles(value)))},
      {name:'environment',list:'environments',path:'/development-environments',empty:'当前团队暂无开发环境。',map:values=>values,render:value=>overviewItem(value.name,value.slug+(value.description?' / '+value.description:''),value.scope==='platform'?'平台预置':'团队自定义')}
    ];
    for(const section of sections){
      const list=$('#team-overview-'+section.list),count=$('#team-overview-'+section.name+'-count');count.textContent='--';overviewMessage(list,'正在查询...');list.setAttribute('aria-busy','true');
      request('团队概览','GET',prefix+section.path,{auth:true,teamID:id,background:true}).then(result=>{
        if(requestSerial!==serial||context()!==key||!allowed()||location.pathname!=='/team/overview')return;list.removeAttribute('aria-busy');
        if(!result.ok){overviewMessage(list,'查询失败：'+errorMessage(result),true);return;}
        if(!Array.isArray(result.payload?.data)){overviewMessage(list,'查询失败：服务返回的数据格式无效。',true);return;}
        const values=section.map(result.payload.data);count.textContent=String(values.length);if(!values.length){overviewMessage(list,section.empty);return;}list.replaceChildren(...values.slice(0,5).map(section.render));
      });
    }
  }
  function saveMember(id,body){
    if(!allowed()||current().team_id!==id||location.pathname!=='/team/members')return;
    const edit=Boolean(body.membership_id);
    mutate(()=>request(edit?'编辑团队角色':'添加团队用户','POST','/v1/teams/'+encodeURIComponent(id)+'/memberships',{auth:true,teamID:id,command:true,body}),
      '#team-members-feedback',edit?'成员角色已更新。':'用户已添加。',loadMembers);
  }
  async function loadMembers(){
    if(!allowed()||location.pathname!=='/team/members')return;
    const key=context(),id=current().team_id,requestSerial=++serial,list=$('#team-members-list');
    activeUsers=null;
    controls();
    list.textContent='正在查询用户...';
    const path='/v1/teams/'+encodeURIComponent(id)+'/memberships';
    const result=await request('团队用户','GET',path,{auth:true,teamID:id});
    if(requestSerial!==serial||context()!==key||!allowed()||location.pathname!=='/team/members')return;
    list.replaceChildren();
    if(!result.ok){list.textContent=errorMessage(result);return;}
    const members=result.payload.data;
    activeUsers=new Set(members.filter(value=>value.status==='active').map(value=>value.user_id));
    controls();
    if(!members.length){list.textContent='暂无团队用户。';return;}
    for(const value of members){
      list.append(membershipUI.memberRow(value,{
        save:(_,body)=>saveMember(id,body),
        revoke:()=>{
          if(busy||key!==context()||!confirm('从当前团队移除 '+value.display_name+'？'))return;
          mutate(()=>request('移除团队用户','POST',path+'/'+encodeURIComponent(value.id)+'/revoke',{auth:true,teamID:id,command:true,body:{expected_version:value.version}}),
            '#team-members-feedback','用户已移除。',loadMembers);
        }
      }));
    }
  }
  async function loadCredentials(){
    if(!allowed()||location.pathname!=='/team/credentials')return;const key=context(),id=current().team_id,requestSerial=++serial,list=$('#team-credentials-list');list.textContent='正在查询凭据...';
    const teamPath='/v1/teams/'+encodeURIComponent(id);
    const [result,references,delivery]=await Promise.all([
      request('团队服务凭据','GET',teamPath+'/credentials',{auth:true,teamID:id}),
      request('CI Secret 引用','GET',teamPath+'/ci-secret-refs',{auth:true,teamID:id}),
      request('部署项','GET',teamPath+'/delivery',{auth:true,teamID:id,background:true})
    ]);
    if(requestSerial!==serial||context()!==key||!allowed()||location.pathname!=='/team/credentials')return;
    list.replaceChildren();
    if(!references.ok||!result.ok){list.textContent=errorMessage(!references.ok?references:result);return;}
    const values=result.payload.data.filter(v=>v.ownership==='team'&&v.status==='active');
    const refs=references.payload.data;
    const entries=[...values,...refs.filter(r=>!values.some(v=>'rock-cred-'+v.id===r.name)).map(r=>({...r,kind:r.kind+'_secret'}))];
    for(const [title,kinds] of [['GIT 凭证',['git_https','git_secret']],['REGISTRY 凭证',['registry','registry_secret']],['其他',['model_api_key','argo_token']]]){
      const heading=document.createElement('h3');
      heading.textContent=title;list.append(heading);
      const group=entries.filter(v=>kinds.includes(v.kind));
      if(!group.length){const empty=document.createElement('p');empty.className='team-overview-empty';empty.textContent='暂无凭证';list.append(empty);}
      for(const value of group){
        const row=document.createElement('article'),detail=document.createElement('div'),name=document.createElement('strong'),info=document.createElement('p'),actions=document.createElement('div');
        row.className='project-row team-directory-entry';row.dataset.teamCredential=value.id||value.name;
        actions.className='team-directory-actions';name.textContent=value.name;
        info.textContent=value.id?[value.endpoint,value.username].filter(Boolean).join(' / '):'Kubernetes Secret 引用';
        if(value.id&&refs.some(ref=>ref.name==='rock-cred-'+value.id))info.textContent+=' / rock-cred-'+value.id;
        function action(label,fn){const b=document.createElement('button');b.type='button';b.className='button';b.textContent=label;b.onclick=()=>{if(!busy&&allowed())fn();};actions.append(b);}
        action('编辑',()=>openCredential(value));
        const target=document.createElement('select'),kubeTargets=(delivery.payload?.data?.targets||[]).filter(t=>t.kind==='kubernetes');
        if(value.id&&kubeTargets.length){
          target.setAttribute('aria-label','目标 Kubernetes 部署项');
          if(kubeTargets.length>1)target.add(new Option('选择部署项',''));
          for(const t of kubeTargets){
            const env=delivery.payload.data.environments.find(e=>e.id===t.environment_id);
            target.add(new Option((env?.name||'')+' / '+t.name,t.id));
          }
          actions.append(target);
        }
        if(value.id)action('映射到 K8s',async()=>{
          if(!delivery.ok||!target.value){feedback('#team-credentials-feedback',!delivery.ok?'环境读取失败，请刷新重试。':kubeTargets.length?'请选择目标环境。':'暂无可用目标，请先在环境管理中创建环境。',true);return;}
          const key=context();busy=true;controls();
          try{const res=await request('映射到 K8s','POST',teamPath+'/credentials/'+value.id+'/map',{auth:true,teamID:id,command:true,body:{target_id:target.value}});
            if(key!==context())return;
            feedback('#team-credentials-feedback',res.ok?'已映射到 '+res.payload.data.target:res.payload?.error?.message||errorMessage(res),!res.ok);
            if(res.ok)await loadCredentials();
          }finally{busy=false;controls();}
        });
        action('删除',()=>{
          if(!confirm(value.id?'删除此平台凭证？已映射到集群的 Secret 将保留。':'删除此 Secret 引用？'))return;
          const path=value.id?teamPath+'/credentials/'+value.id:teamPath+'/ci-secret-refs/remove';
          const body=value.id?undefined:{kind:value.kind.split('_')[0],name:value.name};
          mutate(()=>request('删除凭证',value.id?'DELETE':'POST',path,{auth:true,teamID:id,command:true,body}),'#team-credentials-feedback','已删除。',loadCredentials);
        });
        detail.append(name,info);row.append(detail,actions);list.append(row);
      }
    }
  }
  async function mutate(action,target,success,refresh){
    if(busy||!allowed())return;
    const key=context();
    busy=true;
    controls();
    try{
      const result=await action();
      if(context()!==key||!allowed())return;
      if(!result.ok){
        const dialog=document.querySelector('#team-member-dialog[open],#team-credential-dialog[open]');
        const memberError=target==='#team-members-feedback'&&membershipUI.errors[result.payload?.error?.code];
        feedback(dialog?'#'+dialog.id+'-feedback':target,memberError||errorMessage(result),true);
        return;
      }
      closeDialogs();
      feedback(target,success);
      await refresh();
    }finally{busy=false;controls();}
  }
  $('#team-member-open').addEventListener('click',()=>{if(allowed()&&!busy)$('#team-member-dialog').showModal();});
  function credentialKindChanged(){
    const kind=$('#team-credential-kind').value,ref=kind.endsWith('_secret'),name=$('#team-credential-name');
    name.labels[0].textContent=ref?'Kubernetes Secret 名称':'凭据名称';
    name.maxLength=ref?253:64;
    for(const input of [$('#team-credential-endpoint'),$('#team-credential-username'),$('#team-credential-secret')]){
      const hide=ref||(['argo_token','model_api_key'].includes(kind)&&input.id==='team-credential-username');
      input.closest('.field').hidden=hide;input.disabled=hide;input.required=!hide&&!(editingCredential&&input.id==='team-credential-secret');
      if(hide)input.value='';
    }
  }
  $('#team-credential-kind').addEventListener('change',credentialKindChanged);
  function openCredential(value=null){
    if(!allowed()||busy)return;
    editingCredential=value;
    $('#team-credential-kind').value=value?.kind||'git_https';
    $('#team-credential-kind').disabled=Boolean(value);
    $('#team-credential-name').value=value?.name||'';
    $('#team-credential-endpoint').value=value?.endpoint||'';
    $('#team-credential-username').value=value?.username||'';
    $('#team-credential-secret').value='';
    $('#team-credential-secret').placeholder=value?'留空保留当前密钥':'';
    $('#team-credential-title').textContent=value?'编辑团队凭证':'添加团队凭证';
    credentialKindChanged();
    $('#team-credential-dialog').showModal();
  }
  $('#team-credential-open').addEventListener('click',()=>openCredential());
  for(const dialog of [$('#team-member-dialog'),$('#team-credential-dialog')]){dialog.querySelectorAll('[data-team-dialog-close]').forEach(button=>button.addEventListener('click',()=>{if(!busy)dialog.close();}));dialog.addEventListener('cancel',event=>{if(busy)event.preventDefault();});dialog.addEventListener('close',()=>{if(dialog.id==='team-member-dialog'){$('#team-member-lookup-form').reset();$('#team-member-grant-form').reset();clearInvitee();feedback('#team-member-dialog-feedback','');}else{$('#team-credential-form').reset();$('#team-credential-secret').value='';feedback('#team-credential-dialog-feedback','');}});}
  $('#team-member-email').addEventListener('input',()=>{clearInvitee();feedback('#team-member-dialog-feedback','');});
  $('#team-member-lookup-form').addEventListener('submit',async event=>{
    event.preventDefault();
    if(busy||!allowed()||!activeUsers)return;
    const key=context(),id=current().team_id,email=$('#team-member-email').value.trim();
    busy=true;
    controls();
    try{
      const result=await request('查找团队用户','GET','/v1/teams/'+encodeURIComponent(id)+'/invitee?email='+encodeURIComponent(email),{auth:true,teamID:id});
      if(context()!==key||!allowed()||location.pathname!=='/team/members'||!$('#team-member-dialog').open||$('#team-member-email').value.trim()!==email)return;
      clearInvitee();
      if(!result.ok){feedback('#team-member-dialog-feedback',errorMessage(result),true);return;}
      const user=result.payload.data;
      if(user.id===state.user.id||activeUsers.has(user.id)){
        feedback('#team-member-dialog-feedback',membershipUI.errors.MEMBERSHIP_ALREADY_ACTIVE,true);
        return;
      }
      invitee=user;
      $('#team-member-found').textContent=invitee.display_name+' / '+invitee.email;
      $('#team-member-grant-form').hidden=false;
      $('#team-member-cancel-row').hidden=true;
      feedback('#team-member-dialog-feedback','');
    }finally{busy=false;controls();}
  });
  $('#team-member-grant-form').addEventListener('submit',event=>{
    event.preventDefault();
    const roles=grantRoles.read();
    if(!invitee||!allowed()||!activeUsers||activeUsers.has(invitee.id)||!roles.length)return;
    saveMember(current().team_id,{user_id:invitee.id,roles});
  });
  $('#team-credential-form').addEventListener('submit',async event=>{event.preventDefault();if(!allowed())return;const id=current().team_id,kind=$('#team-credential-kind').value;
    if(kind.endsWith('_secret')){
      const body={kind:kind==='git_secret'?'git':'registry',name:$('#team-credential-name').value.trim()};
      const original=editingCredential?.name;
      await mutate(()=>request('保存 Secret 引用',original?'PUT':'POST','/v1/teams/'+encodeURIComponent(id)+'/ci-secret-refs'+(original?'/'+encodeURIComponent(original):''),{auth:true,teamID:id,command:true,body}),'#team-credentials-feedback','Secret 引用已保存。',loadCredentials);
      return;
    }
    const body={name:$('#team-credential-name').value,endpoint:$('#team-credential-endpoint').value,username:$('#team-credential-username').value,secret:$('#team-credential-secret').value};
    $('#team-credential-secret').value='';
    const credentialID=editingCredential?.id;
    if(!credentialID)Object.assign(body,{kind,ownership:'team'});
    try{
      await mutate(()=>request('保存团队凭据',credentialID?'PUT':'POST','/v1/teams/'+encodeURIComponent(id)+'/credentials'+(credentialID?'/'+credentialID:''),{auth:true,teamID:id,command:true,body}),'#team-credentials-feedback','凭据已保存。',loadCredentials);
      document.dispatchEvent(new Event('rock-credentials-changed'));
    }finally{body.secret='';}
  });
  $('#team-overview-refresh').addEventListener('click',loadOverview);$('#team-members-refresh').addEventListener('click',loadMembers);$('#team-credentials-refresh').addEventListener('click',loadCredentials);
  async function loadWorkflows(){
    if(!allowed() || location.pathname !== '/team/workflows') return;
    const requestSerial = ++serial;
    const teamID = current().team_id;
    loadDefinitions(teamID, requestSerial);
    const list = $('#team-workflows-list');
    overviewMessage(list, '正在读取工作流…');
    const result = await request('团队工作流','GET','/v1/teams/'+encodeURIComponent(teamID)+'/workflows',{auth:true,teamID,background:true});
    if(requestSerial !== serial || !allowed() || current().team_id !== teamID || location.pathname !== '/team/workflows') return;
    if(!result.ok) {
      overviewMessage(list, errorMessage(result), true);
      return;
    }
    const rows = result.payload.data;
    if(!rows.length) {
      overviewMessage(list, '当前团队暂无工程项目。');
      return;
    }
    list.replaceChildren(...rows.map(row => {
      const href = '/projects/detail?' + new URLSearchParams({team:teamID,project:row.project_id,view:'integration'});
      const status = row.enabled ? '已启用' : row.workflow_template ? '已停用' : '待配置';
      return overviewItem(row.project_name, row.workflow_template || '尚未选择工作流', status, href);
    }));
  }
  function definitionsPath(teamID) {
    return '/v1/teams/' + encodeURIComponent(teamID) + '/workflow-definitions';
  }
  async function loadDefinitions(teamID, requestSerial) {
    const list = $('#workflow-definitions');
    overviewMessage(list,'正在读取工作流…');
    const options = {auth:true,teamID,background:true};
    const result = await request('团队工作流','GET',definitionsPath(teamID),options);
    if (requestSerial !== serial) return;
    if (!result.ok || !result.payload.data.length) {
      overviewMessage(list,result.ok ? '当前团队暂无工作流。' : errorMessage(result),!result.ok);
      return;
    }
    list.replaceChildren(...result.payload.data.map(record => {
      const details = document.createElement('details');
      const title = document.createElement('summary');
      const entry = document.createElement('small');
      title.textContent = record.name;
      entry.textContent = record.entrypoint;
      title.append(entry);
      const panel = document.createElement('div');
      details.append(title,panel);
      let loaded = false;
      details.addEventListener('toggle',async () => {
        if (!details.open || loaded) return;
        loaded = true;
        panel.textContent = '正在读取 YAML…';
        const path = definitionsPath(teamID)+'/'+encodeURIComponent(record.name);
        const response = await request('工作流 YAML','GET',path,options);
        if (requestSerial !== serial) return;
        if (!response.ok) {panel.textContent=errorMessage(response);loaded=false;return;}
        let draft = response.payload.data.yaml;
        const save = document.createElement('button');
        save.type='button';
        save.className='button primary';
        save.textContent='保存配置';
        save.hidden=true;
        const status=document.createElement('p');
        status.setAttribute('role','status');
        window.renderWorkflowManifest(panel,{
          read:()=>draft,
          write:value=>{draft=value;save.hidden=false;status.textContent='';}
        });
        save.addEventListener('click',async()=>{
          if (!allowed() || requestSerial!==serial) return;
          if (panel.querySelector(':invalid')) {panel.querySelector(':invalid').reportValidity();return;}
          panel.inert=true;
          try {
            const result=await request('保存工作流','PUT',path,{...options,body:{yaml:draft,expected_version:response.payload.data.version}});
            if (requestSerial!==serial) return;
            if (result.ok) loadWorkflows();
            else status.textContent=errorMessage(result);
          } finally {panel.inert=false;}
        });
        panel.append(save,status);
      });
      const edit = document.createElement('button');
      edit.type = 'button';
      edit.className = 'button';
      edit.textContent = '编辑';
      edit.setAttribute('aria-label','编辑工作流 ' + record.name);
      edit.addEventListener('click',() => openWorkflowEditor(record));
      const row = document.createElement('div');
      row.className = 'workflow-definition-row';
      row.append(details,edit);
      return row;
    }));
  }
  const workflowDialog = $('#workflow-dialog');
  const workflowForm = $('#workflow-form');
  const workflowSave = workflowForm.querySelector('[type="submit"]');
  let editorGeneration = 0;
  let editing = null;
  function setWorkflowMode() {
    const manual = $('#workflow-mode').value === 'manual';
    $('#workflow-import').hidden = $('#workflow-import').disabled = manual;
    $('#workflow-manual').hidden = $('#workflow-manual').disabled = !manual;
    feedback('#workflow-error','');
  }
  $('#workflow-mode').addEventListener('change',setWorkflowMode);
  async function openWorkflowEditor(record) {
    if (!allowed()) return;
    const generation = ++editorGeneration;
    const teamID = current().team_id;
    editing = record;
    workflowForm.reset();
    $('#workflow-name').value = record?.name || '';
    const manifestPanel = $('#workflow-editor-manifest');
    manifestPanel.replaceChildren();
    manifestPanel.hidden = !record;
    $('#workflow-title').textContent = record ? '编辑工作流' : '新增工作流';
    $('#workflow-mode').closest('.field').hidden = Boolean(record);
    workflowSave.disabled = Boolean(record);
    setWorkflowMode();
    workflowDialog.showModal();
    if (!record) return;
    const inputs = $('#workflow-import');
    inputs.disabled = true;
    const response = await request('读取工作流','GET',definitionsPath(teamID)+'/'+encodeURIComponent(record.name),{auth:true,teamID,background:true});
    if (generation !== editorGeneration || !workflowDialog.open || current()?.team_id !== teamID) return;
    if (!response.ok) {feedback('#workflow-error',errorMessage(response),true);return;}
    editing = response.payload.data;
    $('#workflow-yaml').value = editing.yaml;
    inputs.disabled = workflowSave.disabled = false;
    window.renderWorkflowManifest(manifestPanel,{
      read:()=>$('#workflow-yaml').value,
      write:value=>{$('#workflow-yaml').value=value;},
      sourceVisible:visible=>{inputs.hidden=!visible;}
    });
    $('#workflow-yaml').focus();
  }
  $('#workflow-add').addEventListener('click',()=>openWorkflowEditor(null));
  workflowDialog.addEventListener('close',() => {editorGeneration++;workflowForm.reset();});
  $('#workflow-cancel').addEventListener('click',()=>workflowDialog.close());
  $('#workflow-file').addEventListener('change',async event => {
    const file = event.target.files[0];
    if (!file) return;
    const generation = editorGeneration;
    $('#workflow-yaml').value = '';
    if (file.size > 256*1024) {feedback('#workflow-error','YAML 文件最大为 256 KiB',true);return;}
    try {
      const yaml = await file.text();
      if (generation === editorGeneration && event.target.files[0] === file) {
        $('#workflow-yaml').value = yaml;
        feedback('#workflow-error','');
      }
    } catch { feedback('#workflow-error','读取文件失败',true); }
  });
  workflowForm.addEventListener('submit', async event => {
    event.preventDefault();
    if (!allowed() || workflowSave.disabled) return;
    const teamID = current().team_id;
    const generation = editorGeneration;
    const lines = selector => $(selector).value.split(/\r?\n/).filter(line=>line.length);
    const body = $('#workflow-mode').value === 'manual'
      ? {manual:{entrypoint:$('#workflow-entry').value.trim(),image:$('#workflow-image').value.trim(),command:lines('#workflow-command'),args:lines('#workflow-args')}}
      : {yaml:$('#workflow-yaml').value};
    body.name = $('#workflow-name').value.trim();
    workflowSave.disabled = true;
    let url = definitionsPath(teamID);
    if (editing) {
      url += '/' + encodeURIComponent(editing.name);
      body.expected_version = editing.version;
    }
    const result = await request(editing?'编辑工作流':'新增工作流',editing?'PUT':'POST',url,{auth:true,teamID,body,background:true});
    if (generation !== editorGeneration || !workflowDialog.open || current()?.team_id !== teamID) return;
    workflowSave.disabled = false;
    if (!result.ok) { feedback('#workflow-error',errorMessage(result),true); return; }
    workflowDialog.close();
    loadWorkflows();
  });
  $('#team-workflows-refresh').addEventListener('click',loadWorkflows);
  function load(){controls();if(location.pathname==='/team/overview')loadOverview();else if(location.pathname==='/team/members')loadMembers();else if(location.pathname==='/team/credentials')loadCredentials();else if(location.pathname==='/team/workflows')loadWorkflows();}
  $('#team-select').addEventListener('change',()=>{reset();load();});document.addEventListener('rock-identity',()=>{reset();load();});document.addEventListener('rock-navigation',()=>{serial++;closeDialogs();load();});window.addEventListener('pagehide',()=>{$('#team-credential-secret').value='';});controls();window.RockIdentityReady.then(load);
})();
