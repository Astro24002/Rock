'use strict';
(() => {
  let generation=0,timer=0,context='',active=false,loadingPublished=false,sourceGeneration=0,sourcesSignature='',rendered='';
  let publishGeneration=0,publishingReady=false;
  const publishSelect=$('#build-publish-credential'),publishGrant=$('#build-publish-grant');
  const phases={queued:'等待执行',starting:'准备构建',pulling_image:'准备基础镜像',building:'执行构建脚本',saving_image:'保存镜像',publishing:'发布镜像',cleaning_up:'回收临时资源',complete:'已完成'};
  const statuses={pending:'等待执行',running:'构建中',succeeded:'构建成功',failed:'构建失败'};
  const errors={ENVIRONMENT_BUILD_SCRIPT_FAILED:'构建脚本执行失败，请检查安装命令。',ENVIRONMENT_BUILD_REGISTRY_NOT_CONFIGURED:'请管理员配置环境镜像仓库。',ENVIRONMENT_BUILD_PUBLISH_FAILED:'镜像发布失败，请管理员检查仓库连接。',ENVIRONMENT_BUILD_NOT_AUTHORIZED:'执行者已无权维护该环境。',ENVIRONMENT_BUILD_TIMEOUT:'构建超时。',ENVIRONMENT_BUILD_CLEANUP_FAILED:'临时资源回收失败，请联系管理员。',DEVELOPMENT_ENVIRONMENT_VERSION_EXISTS:'版本名称已被使用，请使用新名称。'};
  const currentKey=()=>state.authKey+'|'+$('#team-select').value+'|'+$('#version-environment-select').value;
  function feedback(message,tone=''){const box=$('#build-feedback');box.hidden=!message;box.className='inline-feedback '+tone;box.textContent=message;}
  const allowed=env=>canMaintainEnvironment(env,$('#team-select').value);
  const canBind=env=>env.scope==='user'&&RockRoles.has(selectedMembership(),'admin');
  function controls(){const env=state.environments.find(value=>value.id===$('#version-environment-select').value);$('#submit-environment-build').disabled=active||!state.authKey||!allowed(env)||!$('#build-source-version').value||!publishingReady;}
  function resetPublish(){publishGeneration++;publishingReady=false;publishSelect.replaceChildren(new Option('匿名发布',''));publishSelect.disabled=true;publishGrant.checked=false;publishGrant.required=false;$('#build-publish-grant-field').hidden=true;$('#build-registry-target').textContent='';controls();}
  async function loadPublish(key){
    resetPublish();const serial=publishGeneration,teamID=$('#team-select').value,env=state.environments.find(value=>value.id===$('#version-environment-select').value);
    if(!state.authKey||!teamID||!allowed(env))return;
    const settings=await request('镜像发布目标','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environment-build-settings',{auth:true,teamID,background:true});
    if(serial!==publishGeneration||key!==currentKey())return;
    const prefix=settings.ok?settings.payload.data.registry_prefix:'';
    $('#build-registry-target').textContent=settings.ok?(prefix?'发布目标：'+prefix:'管理员尚未配置镜像发布仓库。'):authMessage(settings);
    if(!prefix)return;
    publishingReady=true;controls();
    if(!canBind(env))return;
    const result=await request('我的镜像发布凭据','GET','/v1/teams/'+encodeURIComponent(teamID)+'/credentials',{auth:true,teamID,background:true});
    if(serial!==publishGeneration||key!==currentKey())return;
    if(!result.ok){$('#build-registry-target').textContent=authMessage(result);return;}
    const origin=new URL('https://'+prefix.split('/')[0]).origin;
    for(const m of result.payload.data){const endpoint=['https://index.docker.io','https://registry-1.docker.io'].includes(m.endpoint)?'https://docker.io':m.endpoint;if(m.owner_user_id===state.user?.id&&m.kind==='registry'&&m.status==='active'&&endpoint===origin)publishSelect.append(new Option(m.name+' / '+m.username,m.id));}
    publishSelect.disabled=false;
  }
  async function loadSources(key){
    const serial=++sourceGeneration;
    const select=$('#build-source-version'),teamID=$('#team-select').value,selected=select.value;
    select.replaceChildren(new Option('正在查询基础版本…',''));select.disabled=true;controls();
    const groups=[];
    for(const env of state.environments){
      const result=await request('构建基础版本','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environments/'+env.id+'/versions',{auth:true,teamID,background:true});
      if(key!==currentKey()||serial!==sourceGeneration)return;
      if(!result.ok){select.replaceChildren(new Option('基础版本查询失败',''));feedback(authMessage(result),'error');return;}
      if(result.payload.data.length){const group=document.createElement('optgroup');group.label=env.name;for(const version of result.payload.data)group.append(new Option(version.name+' / '+version.image_reference,version.id));groups.push(group);}
    }
    select.replaceChildren(new Option(groups.length?'选择基础环境版本':'尚无基础版本',''),...groups);select.disabled=!groups.length;
    if([...select.options].some(option=>option.value===selected))select.value=selected;controls();
  }
  function render(values){
    errors.REGISTRY_CREDENTIAL_UNAVAILABLE='基础镜像或发布镜像的仓库凭据已不可用，请检查授权后重新构建。';
    errors.ENVIRONMENT_BUILD_REGISTRY_CHANGED='发布仓库配置已变更，请重新提交构建。';
    errors.ENVIRONMENT_BUILD_PUBLISH_FAILED='镜像发布失败，请检查发布凭据、推送权限和仓库连接。';
    const list=$('#environment-builds-list');active=values.some(value=>['pending','running'].includes(value.status));controls();
    const signature=JSON.stringify(values);if(signature===rendered)return;rendered=signature;
    const expanded=new Set([...list.querySelectorAll('details[open]')].map(details=>details.closest('[data-environment-build]').dataset.environmentBuild));list.replaceChildren();
    for(const value of values){
      const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),badge=document.createElement('span'),phase=document.createElement('p');
      row.className='project-row';row.dataset.environmentBuild=value.id;heading.className='project-row-heading';name.textContent=value.name;badge.className='badge '+(value.status==='succeeded'?'success':value.status==='failed'?'error':'neutral');badge.dataset.buildStatus=value.status;badge.textContent=statuses[value.status]||value.status;heading.append(name,badge);phase.textContent=(phases[value.phase]||value.phase)+' / '+new Date(value.created_at).toLocaleString();row.append(heading,phase);
      if(value.image_reference){const p=document.createElement('p');p.className='mono';p.textContent=value.image_reference;row.append(p);}
      if(value.error_code){const p=document.createElement('p');p.className='runtime-error';p.textContent=value.error_code+' · '+(errors[value.error_code]||'请检查基础镜像和运行节点。');row.append(p);}
      const details=document.createElement('details'),summary=document.createElement('summary'),script=document.createElement('pre');details.open=expanded.has(value.id);summary.textContent='构建输入';script.className='build-recipe';script.textContent='基础版本 '+value.source_version_id+'\n发布目标 '+(value.registry_prefix||'管理员配置')+'\n发布凭据 '+(value.publish_credential_id||'匿名')+'\n\n'+value.script;details.append(summary,script);row.append(details);list.append(row);
    }
  }
  async function refresh(){
    clearTimeout(timer);const serial=++generation,key=currentKey(),teamID=$('#team-select').value,env=state.environments.find(value=>value.id===$('#version-environment-select').value);
    if(!state.authKey||!teamID||!env){context='';sourcesSignature='';rendered='';active=false;resetPublish();$('#environment-builds-list').replaceChildren();$('#build-source-version').replaceChildren(new Option('先选择开发环境',''));controls();return;}
    if(key!==context){context=key;rendered='';active=false;feedback('');$('#environment-builds-list').replaceChildren();loadPublish(key);}
    const sourceState=key+'|'+state.environmentVersions.map(version=>version.id).join(',');if(sourceState!==sourcesSignature){sourcesSignature=sourceState;loadSources(key);}
    const result=await request('环境构建记录','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environments/'+env.id+'/builds',{auth:true,teamID,background:true});
    if(serial!==generation||key!==currentKey())return;
    if(!result.ok){feedback(authMessage(result),'error');$('#submit-environment-build').disabled=true;return;}
    const values=result.payload.data;render(values);
    if(!loadingPublished&&values.some(value=>value.status==='succeeded'&&!state.environmentVersions.some(version=>version.id===value.version_id))){loadingPublished=true;try{await loadEnvironmentVersions();}finally{loadingPublished=false;}return;}
    timer=setTimeout(()=>{if(!document.hidden)refresh();else timer=setTimeout(refresh,10000);},active?3000:10000);
  }
  $('#environment-build-form').addEventListener('submit',async event=>{
    event.preventDefault();const key=currentKey(),teamID=$('#team-select').value,env=state.environments.find(value=>value.id===$('#version-environment-select').value);
    if(!allowed(env)||active||!publishingReady||(publishSelect.value&&(!canBind(env)||!publishGrant.checked)))return;
    $('#submit-environment-build').disabled=true;feedback('正在提交构建…');
    const route='/v1/'+(env.scope==='platform'?'':'teams/'+encodeURIComponent(teamID)+'/')+'development-environments/'+env.id+'/builds';
    const result=await request('构建环境镜像','POST',route,{auth:true,teamID:env.scope==='platform'?'':teamID,command:true,body:{source_version_id:$('#build-source-version').value,name:$('#build-version-name').value,script:$('#build-script').value,publish_credential_id:publishSelect.value||null}});
    if(key!==currentKey())return;
    if(!result.ok){feedback(authMessage(result),'error');controls();return;}
    feedback('构建已受理。Operation ID: '+result.item.operationID,'success');await refresh();
  });
  $('#build-source-version').addEventListener('change',controls);
  publishSelect.addEventListener('change',()=>{publishGrant.checked=false;publishGrant.required=Boolean(publishSelect.value);$('#build-publish-grant-field').hidden=!publishSelect.value;});
  document.addEventListener('rock-credentials-changed',()=>loadPublish(currentKey()));
  $('#team-select').addEventListener('change',()=>{context='';resetPublish();});
  $('#version-environment-select').addEventListener('change',()=>{context='';resetPublish();});
  document.addEventListener('rock-environment-versions',refresh);
  document.addEventListener('rock-identity',()=>{generation++;sourceGeneration++;clearTimeout(timer);context='';sourcesSignature='';rendered='';active=false;$('#environment-build-form').reset();resetPublish();$('#environment-builds-list').replaceChildren();controls();});
})();
