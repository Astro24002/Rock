'use strict';
(() => {
  let generation=0,project=null,busy=false;
  const select=$('#project-repository-credential'),save=$('#project-repository-save'),refresh=$('#project-repository-refresh'),grant=$('#project-repository-grant');
  const key=()=>state.authKey+'|'+$('#team-select').value+'|'+$('#project-settings-select').value;
  const admin=()=>RockRoles.has(selectedMembership(),'admin');
  $('#project-default-form').addEventListener('submit',event=>{
    if(RockRoles.canDevelop(selectedMembership()))return;
    event.preventDefault();event.stopImmediatePropagation();
  },true);
  function feedback(message,error=false){const box=$('#project-repository-feedback');box.hidden=!message;box.textContent=message;box.className='inline-feedback '+(error?'error':'success');if(error)box.focus();}
  function controls(){const changed=Boolean(project)&&select.value!==(project.repository_credential_id||'');const needsGrant=changed&&Boolean(select.value);$('#project-repository-grant-field').hidden=!needsGrant;grant.required=needsGrant;save.disabled=busy||!admin()||!changed||(needsGrant&&!grant.checked);refresh.disabled=busy||!project||!state.user;}
  function reset(){generation++;project=null;busy=false;$('#project-repository-form').hidden=!admin();select.replaceChildren(new Option('不绑定凭据',''));select.disabled=true;grant.checked=false;$('#project-repository-current').textContent='尚未选择项目';feedback('');controls();}
  async function load(value){
    reset();if(!value?.repository_url){$('#project-repository-form').hidden=true;return;}
    if(!state.user||!admin()||value.team_id!==$('#team-select').value)return;project=value;const serial=generation,context=key();refresh.disabled=false;
    $('#project-repository-current').textContent=value.repository_credential_id?'当前凭据：'+value.repository_credential_id+' / 配置版本 '+value.config_version:'未绑定凭据 / 配置版本 '+value.config_version;
    const result=await request('项目可用 Git 凭据','GET','/v1/teams/'+encodeURIComponent(value.team_id)+'/credentials',{auth:true,teamID:value.team_id});
    if(serial!==generation||context!==key())return;
    if(!result.ok){feedback(authMessage(result),true);controls();return;}
    let origin;try{origin=new URL(value.repository_url).origin;}catch{return;}
    for(const m of result.payload.data){if((m.ownership==='team'||m.owner_user_id===state.user.id)&&m.kind==='git_https'&&m.status==='active'&&m.endpoint===origin)select.append(new Option(m.name+' / '+m.username+(m.ownership==='team'?' / 团队':''),m.id));}
    if(value.repository_credential_id&&!Array.from(select.options).some(option=>option.value===value.repository_credential_id)){const option=new Option('当前绑定（未在我的可用凭据中）',value.repository_credential_id);option.disabled=true;select.append(option);}
    select.value=value.repository_credential_id||'';select.disabled=!admin();controls();
  }
  document.addEventListener('rock-project-settings',event=>load(event.detail));
  document.addEventListener('rock-identity',reset);
  $('#team-select').addEventListener('change',reset);
  document.addEventListener('rock-credentials-changed',()=>{if(project)load(project);});
  refresh.addEventListener('click',()=>load(state.projects.find(value=>value.id===$('#project-settings-select').value)));
  select.addEventListener('change',()=>{grant.checked=false;feedback('');controls();});grant.addEventListener('change',controls);
  $('#project-repository-form').addEventListener('submit',async event=>{
    event.preventDefault();if(save.disabled||!project||!admin())return;const context=key(),p=project,id=select.value;
    if(!id&&!confirm('解除仓库授权？已准备的代码会保留，尚未准备的开发空间需要重新创建。'))return;
    busy=true;select.disabled=true;controls();save.setAttribute('aria-busy','true');feedback('正在保存仓库授权…');
    try{const result=await request('保存仓库授权','PATCH','/v1/teams/'+encodeURIComponent(p.team_id)+'/projects/'+encodeURIComponent(p.id)+'/repository-credential',{auth:true,teamID:p.team_id,command:true,body:{expected_version:p.config_version,credential_id:id||null}});
      if(context!==key())return;
      if(!result.ok){const code=result.payload?.error?.code;feedback(code==='CONCURRENT_MODIFICATION'?'项目配置已变化，请重新查询项目后保存。':code==='CREDENTIAL_NOT_FOUND'?'凭据不可用，请检查归属、服务地址及撤销状态。':authMessage(result),true);return;}
      await loadProjects();if(context===key())feedback(id?'仓库授权已保存。创建空间时会使用此凭据拉取固定 Commit。':'仓库授权已解除。');
    }finally{busy=false;save.removeAttribute('aria-busy');select.disabled=!project||!admin();controls();}
  });
  reset();
})();
