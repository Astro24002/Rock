'use strict';
(() => {
  let project=null,key='',generation=0,busy=false,config=null,runs=[],selected='',platformAvailable=false,readingBranch=0;
  const linkedRun=()=>new URLSearchParams(location.search).get('run')||'';
  const stamp=p=>p?[state.authKey,p.team_id,p.id,p.config_version,linkedRun()].join('|'):'';
  const base=()=>'/v1/teams/'+encodeURIComponent(project.team_id)+'/projects/'+encodeURIComponent(project.id);
  const member=()=>state.teams.find(item=>item.team_id===project?.team_id);
  const canConfigure=()=>RockRoles.canDevelop(member());
  const canRun=()=>canConfigure()||RockRoles.has(member(),'release_manager');
  const isAdmin=()=>RockRoles.has(member(),'admin');
  const current=()=>runs.find(run=>run.id===selected);
  const date=value=>value?new Date(value).toLocaleString('zh-CN',{hour12:false}):'—';
  const names={pending:'排队中',running:'执行中',succeeded:'通过',failed:'失败',canceled:'已取消',skipped:'已跳过'};
  const errors={CI_NOT_CONFIGURED:'项目 CI 尚未启用。',CI_TEMPLATE_NOT_FOUND:'Argo WorkflowTemplate 不存在，请检查配置。',CI_CREDENTIAL_UNAVAILABLE:'Argo 访问凭据不可用，请检查授权及撤销状态。',ARGO_UNAVAILABLE:'无法连接 Argo，执行状态待更新。',CI_EXECUTION_FAILED:'CI 执行失败，请查看步骤和日志。',CI_COMMIT_NOT_SYNCED:'所选 Commit 尚未同步，请先刷新代码仓库。',CONCURRENT_MODIFICATION:'配置或执行状态已变化，请刷新后重试。',CREDENTIAL_NOT_FOUND:'凭据不可用，请检查服务地址、归属及撤销状态。'};
  const message=result=>result.payload?.error?.code==='CI_TEMPLATE_INVALID'?result.payload.error.message:errors[result.payload?.error?.code]||authMessage(result);
  function feedback(id,text,error=false){const box=$(id);box.hidden=!text;box.textContent=text;box.className='inline-feedback '+(error?'error':'success');}
  function badge(status,cancel=false){const span=document.createElement('span');span.className='badge '+(status==='succeeded'?'success':status==='failed'?'error':'neutral');span.textContent=cancel&&!['succeeded','failed','canceled'].includes(status)?'取消中':names[status]||status;return span;}
  function duration(run){if(!run.started_at)return '—';const ms=Date.parse(run.finished_at||new Date().toISOString())-Date.parse(run.started_at);return Math.max(0,Math.round(ms/1000))+' 秒';}
  function renderCommits(select,commits){
    const options=commits.map(commit=>{
      const option=new Option('',commit.sha),sha=document.createElement('span'),time=document.createElement('span');
      sha.className='ci-commit-sha';sha.textContent=commit.sha.slice(0,8);
      time.className='ci-commit-time';time.textContent=date(commit.committed_at);
      option.title=commit.sha+' / '+(commit.message||'');
      option.setAttribute('aria-label',sha.textContent+' · '+time.textContent);
      option.append(sha,' ',time);
      return option;
    });
    select.replaceChildren(...options);
    if(CSS.supports('appearance','base-select')){
      const button=document.createElement('button');button.type='button';button.append(document.createElement('selectedcontent'));select.prepend(button);
    }
  }
  function controls(){
    const run=current(),terminal=run&&['succeeded','failed','canceled'].includes(run.status);
    $('#ci-refresh').disabled=busy||!project;$('#ci-config-open').hidden=!canConfigure();$('#ci-config-open').disabled=busy||!project;
    $('#ci-run-open').disabled=busy||!canRun()||!config?.enabled||!platformAvailable||!config?.platform_version;$('#ci-config-save').disabled=busy||!canConfigure()||!platformAvailable||$('#ci-template').disabled||!validSecrets();
    const missingBuildInputs=!config?.definition_version || !config?.environment_parameters?.['build-script-relative-path'] || !$('#ci-env-registry').value;
    $('#ci-run-open').disabled ||= missingBuildInputs;
    $('#ci-config-save').disabled ||= !$('#ci-template').value || !$('#ci-env-registry').value;
    const check=$('#ci-check');if(check)check.disabled=busy||!canRun()||!config?.definition_version;
    const branch=$('#ci-branch'),commit=$('#ci-commit');
    $('#ci-run-submit').disabled=busy||!canRun()||!branch.value||!commit.value;
    branch.disabled=busy||!branch.options.length;
    commit.disabled=busy||!commit.options.length;
    $('#ci-retry').disabled=busy||!canRun()||!terminal||!config?.enabled||!platformAvailable||!config?.platform_version;$('#ci-cancel').hidden=Boolean(!run||terminal);$('#ci-cancel').disabled=busy||!canRun()||Boolean(run?.cancel_requested);
    $('#ci-logs-open').disabled=busy||!canRun()||!run||!run.workflow_uid;$('#ci-logs-refresh').disabled=busy||!canRun()||!run;
    $('#ci-retry').disabled ||= missingBuildInputs;
    for(const button of document.querySelectorAll('[data-ci-close]'))button.disabled=busy;
  }
  function reset(){generation++;readingBranch++;key='';project=null;config=null;runs=[];selected='';busy=false;platformAvailable=false;for(const dialog of document.querySelectorAll('#project-integration-view dialog[open]'))dialog.close();$('#ci-runs').replaceChildren();$('#ci-config-summary').replaceChildren();$('#ci-run-table').hidden=true;$('#ci-detail').hidden=true;$('#ci-empty').hidden=false;$('#ci-empty').textContent='正在读取集成记录…';$('#ci-logs').textContent='';feedback('#ci-feedback','');controls();}
  const artifactErrors={
    MISSING_OUTPUT:'缺少镜像引用或摘要',DUPLICATE_OUTPUT:'工作流重复输出制品参数',
    INVALID_REFERENCE:'镜像引用格式无效',INVALID_DIGEST:'镜像摘要格式无效',
    DIGEST_MISMATCH:'镜像引用与输出摘要不一致',REGISTRY_MISMATCH:'镜像不属于本次构建的仓库或命名空间',
    MISSING_REGISTRY_SNAPSHOT:'缺少构建时的仓库配置快照'
  };
  function renderArtifact(run){
    const box=$('#ci-artifact');
    if(run.artifact_status==='invalid'){
      box.textContent=artifactErrors[run.artifact_error_code]||'制品输出无效';
      return;
    }
    if(run.status!=='succeeded'||run.artifact_status==='none'||!run.artifact_reference||!run.artifact_digest){
      box.textContent=run.status==='succeeded'?'工作流未输出制品。':'暂无构建制品。';
      return;
    }
    box.textContent=run.artifact_status==='candidate'?'已登记镜像':'历史输出，尚未核验';
    for(const value of [run.artifact_reference,run.artifact_digest]){
      const code=document.createElement('code');code.textContent=value;box.append(code);
    }
    if(run.artifact_status==='candidate'){
      const link=document.createElement('a');
      link.href='/artifacts?'+new URLSearchParams({view:'catalog',team:project.team_id,run_id:run.id});
      link.textContent='查看制品与核验结果';box.append(link);
    }
  }
  function renderDetail(){
    const run=current();$('#ci-detail').hidden=!run;if(!run){controls();return;}
    $('#ci-detail-title').textContent='集成 #'+run.id.slice(0,8);
    feedback('#ci-detail-error',run.error_code?(run.error_message||errors[run.error_code]||'执行状态待更新，请查看日志。'):'',true);
    const inputs=$('#ci-inputs');inputs.replaceChildren();
    for(const [name,value]of [['Commit',run.commit],['Branch',run.branch],['配置版本',String(run.configuration.version)],['WorkflowTemplate',run.configuration.workflow_template],['模板版本',run.template_version||'待提交'],['Workflow',run.workflow_name],['命名空间',run.configuration.namespace],['触发方式','手动']]){const group=document.createElement('div'),term=document.createElement('dt'),detail=document.createElement('dd');term.textContent=name;detail.textContent=value;group.append(term,detail);inputs.append(group);}
    for(const [name,value] of Object.entries(run.configuration.parameters||{})){
      const group=document.createElement('div'),label=document.createElement('dt'),field=document.createElement('dd');
      label.textContent=name;field.textContent=value;group.append(label,field);inputs.append(group);
    }
    const steps=$('#ci-steps');steps.replaceChildren();
    for(const step of run.steps||[]){const row=document.createElement('div'),name=document.createElement('strong');row.className='ci-step';name.textContent=step.name||step.id;row.append(name,badge(step.status));steps.append(row);}
    if(!steps.children.length){const empty=document.createElement('div');empty.className='empty-content';empty.textContent=run.status==='pending'?'等待 Argo 执行。':'暂无步骤记录。';steps.append(empty);}
    renderArtifact(run);controls();
  }
  function render(){
    const summary=$('#ci-config-summary');summary.replaceChildren();
    if(config?.enabled && !config.environment_parameters?.['build-script-relative-path']){
      const notice=document.createElement('span');
      notice.textContent='请在 CI 配置中补填 build-script-relative-path。';
      summary.append(notice);
    }
    if(config){for(const value of [config.enabled?(config.definition_version?'已启用':'请在 CI 配置中选择团队工作流。'):'已停用',config.workflow_template.replace(/^team\//,''),'配置版本 '+config.version]){const span=document.createElement('span');span.textContent=value;summary.append(span);}const check=document.createElement('button');check.id='ci-check';check.type='button';check.className='button';check.textContent='检查模板';check.disabled=busy;check.addEventListener('click',()=>mutate('POST','/ci/check',{},()=>feedback('#ci-feedback','团队工作流检查通过。')));summary.append(check);}
    if(!platformAvailable){const notice=document.createElement('span');notice.textContent='平台 Argo 尚未配置或已停用，请联系平台管理员。';summary.append(notice);if(state.user?.platform_admin){const link=document.createElement('a');link.href='/admin/settings/integrations';link.className='text-link';link.textContent='前往系统配置';summary.append(link);}}
    $('#ci-empty').hidden=Boolean(runs.length);$('#ci-empty').textContent=config?'暂无集成记录。':'尚未配置项目 CI。';$('#ci-run-table').hidden=!runs.length;
    if(!selected)selected=runs[0]?.id||'';
    const body=$('#ci-runs');body.replaceChildren();
    for(const run of runs){const row=document.createElement('tr'),identity=document.createElement('td'),button=document.createElement('button'),revision=document.createElement('td'),branch=document.createElement('span'),sha=document.createElement('small'),status=document.createElement('td'),created=document.createElement('td'),elapsed=document.createElement('td');row.dataset.ciRun=run.id;row.setAttribute('aria-selected',String(run.id===selected));button.type='button';button.className='ci-run-select';button.textContent='#'+run.id.slice(0,8);button.addEventListener('click',()=>{selected=run.id;for(const entry of body.children)entry.setAttribute('aria-selected',String(entry.dataset.ciRun===selected));renderDetail();});identity.append(button);branch.textContent=run.branch;sha.textContent=run.commit.slice(0,12);sha.title=run.commit;revision.append(branch,sha);status.append(badge(run.status,run.cancel_requested));created.textContent=date(run.created_at);elapsed.textContent=duration(run);row.append(identity,revision,status,created,elapsed);body.append(row);}
    renderDetail();
  }
  async function call(method,path,body){return request('项目集成',method,base()+path,{auth:true,teamID:project.team_id,background:method==='GET',command:method!=='GET',body});}
  async function load(quiet=false){
    if(!project||busy)return;const serial=generation;busy=true;controls();
    try{const configuration=await call('GET','/ci/configuration');if(serial!==generation)return;if(!configuration.ok){if(!quiet)feedback('#ci-feedback',message(configuration),true);return;}const records=await call('GET','/ci/runs');if(serial!==generation)return;if(!records.ok){if(!quiet)feedback('#ci-feedback',message(records),true);return;}config=configuration.payload.data.configuration;runFields=configuration.payload.data.run_parameters||[];
      const registry=configuration.payload.data.team_registry,registries=configuration.payload.data.registries||[];
      const picker=$('#ci-env-registry');
      picker.replaceChildren(...registries.map(r=>new Option(r.registry_key,r.registry_key)));
      if(!registries.length)picker.add(new Option('团队尚未配置',''));
      if(config && !registry && registries.length) picker.add(new Option('请选择镜像仓库',''),0);
      picker.value=registry?.registry_key||picker.options[0].value;
      picker.disabled=!registries.length;

      $('#ci-env-registry-namespace').textContent=configuration.payload.data.registry_namespace;
      platformAvailable=configuration.payload.data.platform_available;
      const items=records.payload.data;
      if(!selected)selected=linkedRun();
      if(selected&&!items.some(item=>item.id===selected)){
        const id=selected;
        const historical=await call('GET','/ci/runs/'+encodeURIComponent(id));
        if(serial!==generation)return;
        if(historical.ok&&historical.payload.data?.id===id)items.push(historical.payload.data);
        else if(selected===id)feedback('#ci-feedback','指定的集成记录不存在或无权查看。',true);
      }
      runs=items;render();}
    finally{if(serial===generation){busy=false;controls();}}
  }
  async function mutate(method,path,body,success){
    if(path==='/ci/configuration'){
      if(!canConfigure()||!validSecrets()||$('#ci-config-save').disabled)return;
    }else if(!canRun())return;
    if(!project||busy)return;const serial=generation;busy=true;controls();
    try{const result=await call(method,path,body);if(serial!==generation)return;if(!result.ok){const open=document.querySelector('#ci-config-dialog[open],#ci-run-dialog[open]');feedback(open?.id==='ci-config-dialog'?'#ci-config-feedback':open?'#ci-run-feedback':'#ci-feedback',message(result),true);return;}if(success)success(result);}
    finally{if(serial===generation){busy=false;controls();}}
  }
  let previewRevision=0,previewTimer;
  function clearPreview(){
    clearTimeout(previewTimer);previewRevision++;
    $('#ci-preview-status').textContent='';$('#ci-preview-status').className='';
  }
  function preview(delay=0){
    clearPreview();
    const revision=previewRevision,serial=generation,name=$('#ci-template').value.trim(),status=$('#ci-preview-status');
    if(!platformAvailable){status.textContent='平台 Argo 不可用。';return;}
    if(!name)return;
    if(!validSecrets()){status.textContent='请重新选择未登记的凭证或选择“不指定”。';return;}
    status.textContent='正在读取模板…';
    previewTimer=setTimeout(async()=>{
      if(!project||serial!==generation||revision!==previewRevision||!$('#ci-config-dialog').open||!canConfigure()||!validSecrets())return;
      const result=await request('预览 Workflow','POST',base()+'/ci/preview?view=summary',{auth:true,teamID:project.team_id,background:true,command:true,body:{workflow_template:name,registry_key:$('#ci-env-registry').value,secret_mode:secretMode(),environment_parameters:environmentValues()}});
      if(serial!==generation||revision!==previewRevision||!$('#ci-config-dialog').open)return;
      if(!result.ok){status.className='error';status.textContent=message(result);return;}
      const data=result.payload.data;
      status.className=data.validation_error?'error':'';
      status.textContent=data.validation_error?'不可提交：'+data.validation_error:'';
    },delay);
  }
  $('#ci-config-dialog').addEventListener('close',clearPreview);
  $('#ci-env-registry').addEventListener('change',()=>{controls();preview();});
  $('#ci-template').addEventListener('change',()=>{controls();preview();});
  const environmentFields = Array.from(document.querySelectorAll('[data-ci-env]'));
  const secretKinds=['git','registry'];
  const secretSwitch=kind=>$('#ci-'+kind+'-custom');
  function validSecrets(){
    return isAdmin()||secretKinds.every(kind=>{
      const selected=$('#ci-'+kind+'-secret-options').selectedOptions[0];
      return selected&&!selected.disabled;
    });
  }
  function secretMode(){
    if(!isAdmin())return 'team';
    const selected=secretKinds.filter(kind=>secretSwitch(kind).checked);
    if(selected.length===2)return 'kubernetes';
    return selected[0]||'team';
  }
  function usesCustomSecret(kind){
    return config?.secret_mode==='kubernetes'||config?.secret_mode===kind;
  }
  function showSecretMode(){
    for(const kind of secretKinds){
      const customSecrets=secretSwitch(kind);
      const input=$('#ci-'+kind+'-secret'),select=$('#ci-'+kind+'-secret-options');
      if(!isAdmin()){customSecrets.checked=false;customSecrets.disabled=true;input.value='';}
      input.disabled=input.hidden=!customSecrets.checked;
      select.disabled=select.hidden=customSecrets.checked;
      const label=input.parentElement.querySelector('label');
      label.htmlFor=customSecrets.checked?input.id:select.id;
      if(kind==='git')label.textContent=customSecrets.checked?'GitCredentialsSecret':'Git-Credentials';
      else label.textContent=customSecrets.checked?'Registry Credentials Secret':'Registry Credentials';
    }
  }
  for(const kind of secretKinds){
    secretSwitch(kind).addEventListener('change',()=>{showSecretMode();preview();});
    $('#ci-'+kind+'-secret-options').addEventListener('change',controls);
  }
  function environmentValues(){
    const values={};
    for(const field of environmentFields){
      if(field.disabled)continue;
      const value=field.value.trim();
      if(value)values[field.dataset.ciEnv]=value;
    }
    return values;
  }
  $('#ci-environment').addEventListener('input',()=>preview(400));
  let templateRequest=0;
  let runFields=[];
  function renderRunFields(){
    const container=$('#ci-run-fields');
    container.replaceChildren(...runFields.map(field=>{
      const label=document.createElement('label'), input=document.createElement('input');
      label.className='field';
      label.textContent=field.name;
      input.name=field.name;
      input.value=field.default??'';
      input.required=field.default==null;
      label.append(input);
      return label;
    }));
  }
  async function loadTemplates(){
    const serial=++templateRequest,context=generation,select=$('#ci-template');
    clearPreview();
    select.disabled=true;
    $('#ci-git-secret-options').replaceChildren();
    $('#ci-registry-secret-options').replaceChildren();
    select.replaceChildren(new Option(platformAvailable?'正在读取模板…':'Argo 未启用',''));
    controls();
    if(!platformAvailable)return;
    const [result,references]=await Promise.all([
      call('GET','/ci/templates'),
      request('CI Secret 引用','GET','/v1/teams/'+encodeURIComponent(project.team_id)+'/ci-secret-refs',{auth:true,teamID:project.team_id,background:true})
    ]);
    if(serial!==templateRequest||generation!==context||!$('#ci-config-dialog').open)return;
    if(!result.ok){
      select.replaceChildren(new Option('模板列表不可用',''));
      feedback('#ci-config-feedback',message(result),true);
      return;
    }
    if(!references.ok&&!isAdmin()){
      feedback('#ci-config-feedback','团队凭证读取失败。',true);
      return;
    }
    for(const kind of secretKinds){
      let legacyCustom=false;
      const picker=$('#ci-'+kind+'-secret-options');
      const refs=references.ok?(references.payload.data||[]).filter(ref=>ref.kind===kind):[];
      const saved=config?.environment_parameters?.[picker.dataset.ciEnv];
      picker.replaceChildren(new Option('不指定',''),...refs.map(ref=>new Option(ref.name,ref.name)));
      if(saved && refs.some(ref=>ref.name===saved))picker.value=saved;
      else if(saved&&!isAdmin()){
        const unresolved=new Option('原凭证未登记，请重新选择','');
        unresolved.disabled=true;picker.prepend(unresolved);picker.selectedIndex=0;
      }else if(saved){
        legacyCustom=true;
        if(config?.secret_mode && !usesCustomSecret(kind)){
          picker.add(new Option(saved+'（请重新核对凭证）',saved));
          picker.value=saved;
        }
      }
      secretSwitch(kind).checked=usesCustomSecret(kind)||(!config?.secret_mode&&legacyCustom);
      secretSwitch(kind).disabled=!isAdmin();
    }
    showSecretMode();
    if(!references.ok)feedback('#ci-config-feedback','团队凭证读取失败。',true);
    const names=result.payload.data;
    select.replaceChildren(new Option(names.length?'请选择团队工作流':'团队尚未创建工作流',''));
    for(const ref of names)select.add(new Option(ref.slice('team/'.length),ref));
    const saved=config?.workflow_template;
    if(saved&&names.includes(saved))select.value=saved;
    else if(saved)feedback('#ci-config-feedback','原工作流不可用，请重新选择团队工作流。',true);
    select.disabled=!names.length;
    controls();
    preview();
  }
  function openConfig(){
    if(!project||busy||!canConfigure())return;
    feedback('#ci-config-feedback',platformAvailable?'':'平台 Argo 尚未配置或已停用，请联系平台管理员。',!platformAvailable);
    for(const field of environmentFields)field.value=config?.environment_parameters?.[field.dataset.ciEnv]||'';
    for(const kind of secretKinds){
      secretSwitch(kind).checked=usesCustomSecret(kind);
      secretSwitch(kind).disabled=true;
    }
    showSecretMode();
    $('#ci-env-git-url').textContent=project.repository_url;
    $('#ci-env-git-revision').textContent=project.default_branch;
    $('#ci-config-dialog').showModal();loadTemplates();
  }
  async function readBranch(branch=''){
    if(!project)return;const serial=generation,read=++readingBranch;busy=true;controls();feedback('#ci-run-feedback','正在读取本地提交…');
    try{
      const result=await call('GET','/repository'+(branch?'?'+new URLSearchParams({branch}):''));
      if(serial!==generation||read!==readingBranch)return;
      const commit=$('#ci-commit');
      commit.replaceChildren();
      if(!result.ok){
        feedback('#ci-run-feedback',result.payload?.error?.message||message(result),true);
        return;
      }
      const value=result.payload.data, picker=$('#ci-branch');
      picker.replaceChildren(...(value.branches||[]).map(item=>new Option(item.name,item.name)));
      picker.value=value.branch||'';
      const commits=value.commits||[];
      if(!picker.value||!commits.length||value.empty){
        feedback('#ci-run-feedback','仓库暂无已同步提交，请在代码仓库页刷新仓库。',true);
        return;
      }
      renderCommits(commit,commits);
      feedback('#ci-run-feedback','');
    }
    finally{if(serial===generation&&read===readingBranch){busy=false;controls();}}
  }
  async function showLogs(){
    const run=current();if(!project||busy||!canRun()||!run)return;const serial=generation;busy=true;controls();$('#ci-logs-dialog').showModal();$('#ci-logs').textContent='正在读取日志…';
    try{const result=await call('GET','/ci/runs/'+encodeURIComponent(run.id)+'/logs');if(serial!==generation||current()?.id!==run.id)return;$('#ci-logs').textContent=result.ok?(result.payload.data.content||'暂无日志。'):message(result);}
    finally{if(serial===generation){busy=false;controls();}}
  }
  $('#ci-refresh').addEventListener('click',()=>load());$('#ci-config-open').addEventListener('click',openConfig);
  $('#ci-config-form').addEventListener('submit',async event=>{event.preventDefault();await mutate('PATCH','/ci/configuration',{expected_version:config?.version||0,workflow_template:$('#ci-template').value,enabled:Boolean($('#ci-template').value),registry_key:$('#ci-env-registry').value,secret_mode:secretMode(),environment_parameters:environmentValues()},()=>{$('#ci-config-dialog').close();feedback('#ci-feedback','CI 配置已保存。');});await load();});
  $('#ci-run-open').addEventListener('click',()=>{if(!canRun()||!config?.enabled||!platformAvailable||!config?.platform_version||busy)return;renderRunFields();$('#ci-run-dialog').showModal();$('#ci-branch').replaceChildren();$('#ci-commit').replaceChildren();readBranch();});
  $('#ci-branch').addEventListener('change',()=>readBranch($('#ci-branch').value));
  $('#ci-run-form').addEventListener('submit',async event=>{event.preventDefault();await mutate('POST','/ci/runs',{branch:$('#ci-branch').value,commit:$('#ci-commit').value,definition_version:config.definition_version||0,parameters:Object.fromEntries([...$('#ci-run-fields').querySelectorAll('input')].map(input=>[input.name,input.value]))},result=>{selected=result.payload.data.operation_id;$('#ci-run-dialog').close();feedback('#ci-feedback','集成请求已提交。');});await load();});
  $('#ci-retry').addEventListener('click',async()=>{const run=current();if(!run)return;await mutate('POST','/ci/runs',{branch:run.branch,commit:run.commit,definition_version:run.configuration.definition_version||0,parameters:run.configuration.parameters||{}},result=>{selected=result.payload.data.operation_id;feedback('#ci-feedback','新的集成请求已提交。');});await load();});
  $('#ci-cancel').addEventListener('click',async()=>{const run=current();if(!run)return;await mutate('POST','/ci/runs/'+encodeURIComponent(run.id)+'/cancel',{},()=>feedback('#ci-feedback','取消请求已提交。'));await load();});
  $('#ci-logs-open').addEventListener('click',showLogs);$('#ci-logs-refresh').addEventListener('click',showLogs);
  for(const dialog of document.querySelectorAll('#project-integration-view dialog')){dialog.querySelectorAll('[data-ci-close]').forEach(button=>button.addEventListener('click',()=>{if(!busy)dialog.close();}));dialog.addEventListener('cancel',event=>{if(busy)event.preventDefault();});}
  document.addEventListener('rock-ci-context',event=>{const next=stamp(event.detail);if(next===key)return;reset();if(!next)return;project=event.detail;key=next;load();});
  document.addEventListener('rock-identity',reset);$('#team-select').addEventListener('change',reset);
  setInterval(()=>{if(project&&!busy&&!document.hidden&&!$('#project-integration-view').hidden&&!document.querySelector('#project-integration-view dialog[open]'))load(true);},5000);
  if(typeof detailProject==='function'){const p=detailProject();if(p&&!$('#project-integration-view').hidden){project=p;key=stamp(p);load();}}
  controls();
})();
