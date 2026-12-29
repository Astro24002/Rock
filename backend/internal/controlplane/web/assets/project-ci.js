'use strict';
(() => {
  let project=null,key='',generation=0,busy=false,config=null,runs=[],selected='',platformAvailable=false,readingBranch=0;
  const linkedRun=()=>new URLSearchParams(location.search).get('run')||'';
  const linkedPlan=()=>linkedRun()?'':new URLSearchParams(location.search).get('pipeline')||'';
  const collapsed=new Set();
  const stamp=p=>p?[state.authKey,p.team_id,p.id,p.config_version,linkedRun(),linkedPlan()].join('|'):'';
  const base=()=>'/v1/teams/'+encodeURIComponent(project.team_id)+'/projects/'+encodeURIComponent(project.id);
  const member=()=>state.teams.find(item=>item.team_id===project?.team_id);
  const canConfigure=()=>RockRoles.canDevelop(member());
  const canRun=()=>canConfigure()||RockRoles.has(member(),'release_manager');
  const isAdmin=()=>RockRoles.has(member(),'admin');
  const current=()=>runs.find(run=>run.id===selected);
  let nativeCI=false,tree='',scanID=0;
  let plans=[],pipelineTemplates=[],editingPlan=null,runPlan=null,planRead=0;
  let snapshotsEnabled=false,sourceMode='git',snapshots=[],preparedSnapshot=null;
  const snapshotSelect=$('#ci-snapshot'),sourceButtons=document.querySelectorAll('#ci-source-mode button');
  const selectedSnapshot=()=>snapshots.find(item=>item.id===snapshotSelect.value);
  const planPicker=$('#ci-plan-destination'),templatePicker=$('#ci-plan-template');
  const context=$('#ci-context'),destination=$('#ci-destination'),image=$('#ci-image');
  const date=value=>value?new Date(value).toLocaleString('zh-CN',{hour12:false}):'—';
  const names={pending:'排队中',running:'执行中',succeeded:'通过',failed:'失败',canceled:'已取消',skipped:'已跳过'};
  const errors={CI_NOT_CONFIGURED:'项目 CI 尚未启用。',CI_TEMPLATE_NOT_FOUND:'Argo WorkflowTemplate 不存在，请检查配置。',CI_CREDENTIAL_UNAVAILABLE:'Argo 访问凭据不可用，请检查授权及撤销状态。',ARGO_UNAVAILABLE:'无法连接 Argo，执行状态待更新。',CI_EXECUTION_FAILED:'CI 执行失败，请查看步骤和日志。',CI_COMMIT_NOT_SYNCED:'所选 Commit 尚未同步，请先刷新代码仓库。',CONCURRENT_MODIFICATION:'配置或执行状态已变化，请刷新后重试。',CREDENTIAL_NOT_FOUND:'凭据不可用，请检查服务地址、归属及撤销状态。'};
  const message=result=>result.payload?.error?.code==='CI_TEMPLATE_INVALID'?result.payload.error.message:errors[result.payload?.error?.code]||authMessage(result);
  function developerMessage(text){
    return nativeCI&&/argo|workflow|namespace|\bpods?\b|工作流|命名空间/i.test(text)?'流水线服务异常，请刷新重试或联系管理员。':text;
  }
  function feedback(id,text,error=false){const box=$(id);box.hidden=!text;box.textContent=developerMessage(text);box.className='inline-feedback '+(error?'error':'success');}
  function badge(status,cancel=false){const span=document.createElement('span');span.className='badge '+(status==='succeeded'?'success':status==='failed'?'error':'neutral');span.textContent=cancel&&!['succeeded','failed','canceled'].includes(status)?'取消中':names[status]||status;return span;}
  const finished=status=>['succeeded','failed','canceled','skipped'].includes(status);
  function duration(run){
    if(!run.started_at||(!run.finished_at&&finished(run.status)))return '—';
    const seconds=Math.max(0,Math.round(((run.finished_at?Date.parse(run.finished_at):Date.now())-Date.parse(run.started_at))/1000));
    return seconds>=60?Math.floor(seconds/60)+'m '+seconds%60+'s':seconds+'s';
  }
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
    branch.disabled=busy||sourceMode!=='git'||!branch.options.length;
    commit.disabled=busy||sourceMode!=='git'||!commit.options.length;
    snapshotSelect.disabled=busy||sourceMode!=='snapshot'||!snapshots.length;
    for(const button of sourceButtons)button.disabled=busy;
    $('#ci-retry').disabled=busy||!canRun()||!terminal||!config?.enabled||!platformAvailable||!config?.platform_version;$('#ci-cancel').hidden=Boolean(!run||terminal);$('#ci-cancel').disabled=busy||!canRun()||Boolean(run?.cancel_requested);
    $('#ci-logs-open').disabled=busy||!canRun()||!run||!run.workflow_uid;$('#ci-logs-refresh').disabled=busy||!canRun()||!run;
    $('#ci-retry').disabled ||= missingBuildInputs;
    $('#ci-config-open').hidden ||= nativeCI||$('#ci-engine').hidden;
    $('#ci-plans').hidden=$('#ci-records-title').hidden=!nativeCI;
    $('#ci-run-table th').textContent=nativeCI?'编号 / 流水线':'执行记录';
    $('#ci-run-table th:nth-child(2)').textContent=nativeCI?'分支 / 提交':'Branch / Commit';
    $('#ci-plan-new').hidden=!nativeCI||!canConfigure();
    $('#ci-plan-new').disabled=busy;
    $('#ci-batch-open').hidden=!snapshotsEnabled||!canConfigure();
    $('#ci-batch-open').disabled=busy||!plans.some(p=>p.enabled);
    $('#ci-plan-save').disabled=busy||!canConfigure()||!planPicker.value||(!templatePicker.disabled&&!templatePicker.value);
    for(const button of $('#ci-plan-actions').querySelectorAll('button'))button.disabled=busy||button.dataset.blocked==='true';
    $('#ci-run-open').hidden=nativeCI&&!canConfigure();
    $('#ci-run-open').textContent=nativeCI||$('#ci-engine').hidden?'临时运行':'运行CI工作流';
    $('#ci-run-open').classList.toggle('primary',!nativeCI);
    if(nativeCI){
      $('#ci-run-open').disabled=busy||!canConfigure();
      const sourceReady=sourceMode==='snapshot'?selectedSnapshot()?.tree_digest===tree:sourceMode==='git'&&branch.value&&commit.value;
      $('#ci-run-submit').disabled=busy||!canConfigure()||!tree||!sourceReady||(!runPlan&&(!context.value||!destination.value||!image.value));
    }
    if(run?.configuration.dockerfile)$('#ci-retry').disabled=!nativeCI||busy||!terminal||!canConfigure();
    for(const button of document.querySelectorAll('[data-ci-close]'))button.disabled=busy;
  }
  function reset(){
    clearLogs();
    collapsed.clear();
    $('#ci-browser').hidden=$('#ci-toolbar').hidden=$('#ci-plan-summary').hidden=true;
    $('#ci-plan-actions').replaceChildren();
    artifactView=null;$('#ci-artifact').replaceChildren();
    generation++;readingBranch++;key='';project=null;config=null;runs=[];selected='';busy=false;platformAvailable=false;
    nativeCI=false;plans=[];pipelineTemplates=[];editingPlan=runPlan=null;tree='';scanID++;planRead++;
    $('#ci-engine').hidden=true;
    snapshotsEnabled=false;sourceMode='git';snapshots=[];preparedSnapshot=null;
    for(const dialog of document.querySelectorAll('#project-integration-view dialog[open]'))dialog.close();
    $('#ci-plan-list').replaceChildren();$('#ci-runs').replaceChildren();$('#ci-config-summary').replaceChildren();$('#ci-run-table').hidden=true;$('#ci-detail').hidden=true;$('#ci-empty').hidden=false;$('#ci-empty').textContent='正在读取运行记录…';$('#ci-logs').textContent='';feedback('#ci-feedback','');controls();
  }
  const artifactErrors={
    MISSING_OUTPUT:'缺少镜像引用或摘要',DUPLICATE_OUTPUT:'重复输出制品参数',
    INVALID_REFERENCE:'镜像引用格式无效',INVALID_DIGEST:'镜像摘要格式无效',
    DIGEST_MISMATCH:'镜像引用与输出摘要不一致',REGISTRY_MISMATCH:'镜像不属于本次构建的仓库路径',
    MISSING_REGISTRY_SNAPSHOT:'缺少构建时的仓库配置快照'
  };
  let artifactView=null;
  async function refreshOrigin(run,view){
    if(view.loading)return;
    view.loading=true;
    const result=await call('GET','/artifact-origins?'+new URLSearchParams({run_id:run.id}));
    if(artifactView!==view||selected!==run.id)return;
    view.loading=false;
    view.refreshAt=0;
    const box=view.checks;
    function setCheck(availability,reason){
      view.availability=availability;
      renderVerification(current());
      if(reason)box.textContent=reason;
    }
    if(!result.ok)return setCheck(null,'无法读取制品核验记录。');
    const origins=result.payload.data.origins||[];
    if(!origins.length)return setCheck(null,'尚未登记制品来源。');
    const origin=origins.find(o=>o.project_id===project.id&&o.run_id===run.id&&o.commit_sha===run.commit&&
      o.image_reference===run.artifact_reference&&o.digest===run.artifact_digest);
    if(!origin)return setCheck(null,'登记的制品来源与本次构建不一致，无法确认核验结果。');
    setCheck(origin.availability);
    window.RockArtifactCatalog.renderRunChecks(box,origin,project.team_id);
    if(origin.availability!=='pending'&&!['pending','running'].includes(origin.verification_status))view.refreshAt=Date.now()+30000;
  }
  function renderArtifact(run,quiet){
    const box=$('#ci-artifact');
    const signature=JSON.stringify([run.id,run.commit,run.status,run.artifact_status,run.artifact_reference,run.artifact_digest]);
    if(artifactView?.signature===signature){
      if(!quiet||Date.now()>=artifactView.refreshAt)refreshOrigin(run,artifactView);
      return;
    }
    artifactView=null;
    if(run.artifact_status==='invalid'){
      box.textContent=artifactErrors[run.artifact_error_code]||'制品输出无效';
      return;
    }
    if(run.status!=='succeeded'||run.artifact_status==='none'||!run.artifact_reference||!run.artifact_digest){
      box.textContent=run.status==='succeeded'?'本次运行未输出制品。':'暂无构建制品。';
      return;
    }
    box.textContent=run.artifact_status==='candidate'?'':'历史输出，尚未核验';
    for(const value of [run.artifact_reference,run.artifact_digest]){
      const code=document.createElement('code');code.textContent=value;box.append(code);
    }
    if(run.artifact_status==='candidate'){
      const link=document.createElement('a');
      link.href='/artifacts?'+new URLSearchParams({view:'catalog',team:project.team_id,run_id:run.id});
      link.textContent='查看制品来源';
      const checks=document.createElement('div');checks.textContent='正在读取核验记录…';
      box.append(link,checks);
      artifactView={signature,checks};
      refreshOrigin(run,artifactView);
    }
  }
  const stepNames={prepare:'获取源码',check:'构建检查',build:'构建镜像',publish:'推送镜像',verify:'制品核验',record:'更新集成记录'};
  const executable=new Set(['prepare','check','build','publish']);
  const findTemplate=id=>pipelineTemplates.find(t=>t.id===id);
  const templateLabel=t=>t.name+' · v'+t.version;
  function pipelineLabel(id){
    const template=findTemplate(id);
    if(template)return templateLabel(template);
    return id==='container-build@1'?'标准容器镜像构建 · v1':id||'旧版构建';
  }
  function stages(build){
    const id=build.pipeline_template,template=findTemplate(id);
    if(template)return template.steps;
    // A saved run may outlive the version offered in the template picker.
    const ids=id==='container-build@1'?Object.keys(stepNames):['build','publish'];
    return ids.map(id=>({id,name:stepNames[id]}));
  }
  function previewStages(list,steps){
    list.hidden=!steps.length;
    list.replaceChildren(...steps.map(step=>{
      const item=document.createElement('li');item.textContent=step.name;return item;
    }));
  }
  function verificationStatus(run){
    const available=artifactView?.availability;
    const labels={available:'已核验',pending:'待核验',rejected:'已拒绝',unavailable:'不可用'};
    return labels[available]||(artifactView?.loading?'读取中':run.artifact_status==='invalid'?'制品无效':finished(run.status)?'暂无记录':'等待中');
  }
  function renderVerification(run){
    const slot=$('#ci-steps [data-stage="verify"] .badge');
    if(!slot)return;
    const available=artifactView?.availability;
    slot.textContent=verificationStatus(run);
    slot.className='badge '+(available==='available'?'success':['rejected','unavailable'].includes(available)||run.artifact_status==='invalid'?'error':'neutral');
    if(logDialog.open&&!stepIO.hidden)renderStepIO(run);
  }
  function selectRun(id){
    if(nativeCI){
      navigateProjectView('integration',{run:id},true);
      return;
    }
    selected=id;
    for(const entry of $('#ci-runs').rows)entry.setAttribute('aria-selected',String(entry.dataset.ciRun===selected));
    renderDetail();
    $('#ci-detail').scrollIntoView({block:'nearest'});
  }
  function runTrail(run){
    const parts=[];
    const build=run?.configuration.dockerfile;
    if(build?.plan_id && build.plan_name)parts.push({name:build.plan_name,href:projectViewURL(project,'integration',{pipeline:build.plan_id})});
    if(run)parts.push({name:'运行 #'+run.id.slice(0,8)});
    projectTrail(project,'integration',parts);
  }
  function renderRows(items){
    const body=$('#ci-runs');body.replaceChildren();
    const batches=new Map();
    function appendRun(run,batch){
      const row=body.insertRow(),button=document.createElement(nativeCI?'a':'button'),sha=document.createElement('small');
      row.dataset.ciRun=run.id;
      if(batch)row.dataset.batch=batch;
      button.className='ci-run-select';button.textContent='#'+run.id.slice(0,8);
      if(nativeCI)button.href=projectViewURL(project,'integration',{run:run.id});
      else{button.type='button';button.onclick=()=>selectRun(run.id);row.setAttribute('aria-selected',String(run.id===selected));}
      row.insertCell().append(button);
      const build=run.configuration.dockerfile;
      if(build){
        const tag=document.createElement('small');
        tag.textContent=build.plan_id?planLabel(build):build.image;tag.title=tag.textContent;
        row.cells[0].append(tag);
      }
      sha.textContent=run.commit.slice(0,12);sha.title=run.commit;row.insertCell().append(run.branch,sha);
      row.insertCell().append(badge(run.status,run.cancel_requested));
      row.insertCell().textContent=date(run.created_at);row.insertCell().textContent=duration(run);
    }
    for(const run of items){
      const batch=nativeCI&&!linkedPlan()&&run.configuration.dockerfile?.batch_id;
      const group=batch||run.id;
      if(!batches.has(group))batches.set(group,[]);
      batches.get(group).push(run);
    }
    for(const list of batches.values()){
      const batch=nativeCI&&!linkedPlan()&&list[0].configuration.dockerfile?.batch_id;
      if(batch){
        const head=body.insertRow(),cell=head.insertCell(),toggle=document.createElement('button');
        head.className='ci-batch-header';cell.colSpan=5;
        toggle.type='button';toggle.textContent='批次 #'+batch.slice(0,8)+' · '+list.length+' 条记录';
        toggle.setAttribute('aria-expanded',String(!collapsed.has(batch)));
        toggle.onclick=()=>{
          if(collapsed.has(batch))collapsed.delete(batch);else collapsed.add(batch);
          toggle.setAttribute('aria-expanded',String(!collapsed.has(batch)));
          for(const row of body.rows)if(row.dataset.batch===batch)row.hidden=collapsed.has(batch);
        };
        cell.append(toggle);
      }
      for(const run of list){
        appendRun(run,batch);
        if(batch&&collapsed.has(batch))body.lastElementChild.hidden=true;
      }
    }
  }
  function renderSteps(run){
    const box=$('#ci-steps'),native=!!run.configuration.dockerfile;
    box.replaceChildren();
    const build=run.configuration.dockerfile;
    box.classList.toggle('ci-pipeline',Boolean(build?.pipeline_template));
    $('#ci-steps-title').textContent=build?.pipeline_template?pipelineLabel(build.pipeline_template):'执行步骤';
    const steps=native?stages(build):run.steps||[];
    for(const stage of steps){
      const step=native?run.steps?.find(s=>s.type==='Pod'&&s.name===stage.id):stage;
      const inspectable=build?.pipeline_template==='container-build@1';
      const row=document.createElement(inspectable?'button':'div'),name=document.createElement('strong'),elapsed=document.createElement('time');
      row.className='ci-step';
      name.textContent=native?stage.name:nativeCI?'步骤 '+(box.childElementCount+1):step.name||step.id;
      if(inspectable){
        row.type='button';row.setAttribute('aria-haspopup','dialog');
        row.onclick=()=>showStep(stage.id);
      }
      row.append(name);
      if(native)row.dataset.stage=stage.id;
      if(native&&!executable.has(stage.id)){
        const label=document.createElement('small');label.textContent='Rock';
        row.append(badge(stage.id==='record'?(finished(run.status)?'已记录':'等待中'):'暂无记录'),label);
        box.append(row);continue;
      }
      if(!step){row.append(badge(finished(run.status)?'暂无记录':'等待中'));box.append(row);continue;}
      elapsed.textContent=duration(step);
      elapsed.title=step.started_at?date(step.started_at)+' → '+date(step.finished_at):'';
      if(build?.pipeline_template)row.append(badge(step.status));
      if(step.started_at){
        const start=document.createElement('small');
        start.textContent=new Date(step.started_at).toLocaleTimeString('zh-CN',{hour12:false})+' 开始';
        start.title=date(step.started_at);row.append(start);
      }
      row.append(elapsed);
      if(!build?.pipeline_template)row.append(badge(step.status));
      if(native&&!inspectable&&canRun()){
        const button=document.createElement('button');
        button.className='ci-run-select';button.type='button';button.textContent='日志';
        button.setAttribute('aria-label',name.textContent+'日志');
        button.disabled=!step.id||!run.workflow_uid||step.status==='skipped';
        button.onclick=()=>showLogs(step.name);row.append(button);
      }
      box.append(row);
    }
    if(!steps.length)box.textContent=run.status==='pending'?'等待执行。':'暂无步骤记录。';
  }
  function renderDetail(quiet=false){
    const run=current();$('#ci-detail').hidden=!run;if(!run){if(logDialog.open)logDialog.close();artifactView=null;controls();return;}
    $('#ci-detail-title').textContent=(nativeCI?'运行记录 #':'集成 #')+run.id.slice(0,8);
    const build=run.configuration.dockerfile;
    $('#ci-retry').textContent=build?.batch_id?'仅重跑此流水线':'重新执行';
    const siblings=$('#ci-siblings');
    siblings.hidden=!build?.batch_id;siblings.replaceChildren();
    if(build?.batch_id){
      siblings.append('批次 #'+build.batch_id.slice(0,8));
      for(const item of runs.filter(r=>r.configuration.dockerfile?.batch_id===build.batch_id)){
        const button=document.createElement('button');
        button.type='button';button.textContent=planLabel(item.configuration.dockerfile)+' · '+(names[item.status]||item.status);
        if(item.id===run.id)button.setAttribute('aria-current','true');
        button.onclick=()=>selectRun(item.id);siblings.append(button);
      }
    }
    feedback('#ci-detail-error',run.error_code?(run.error_message||errors[run.error_code]||'执行状态待更新，请查看日志。'):'',true);
    const inputs=$('#ci-inputs');inputs.replaceChildren();
    const fields=nativeCI||build?[['分支',run.branch],['提交',run.commit]]:
      [['Commit',run.commit],['Branch',run.branch],['配置版本',String(run.configuration.version)],['WorkflowTemplate',run.configuration.workflow_template],['模板版本',run.template_version||'待提交'],['Workflow',run.workflow_name],['命名空间',run.configuration.namespace],['触发方式','手动'],...Object.entries(run.configuration.parameters||{})];
    if(build)fields.push(['流水线',build.plan_id?planLabel(build):'临时运行'],['流水线模板',build.pipeline_template&&pipelineLabel(build.pipeline_template)],['构建批次',build.batch_id],['源码快照',build.snapshot_id],['构建目录',build.context],['目标镜像',build.target||build.image],['源码摘要',build.tree_digest]);
    for(const [key,value] of fields){
      if(value==null||value==='')continue;
      const group=document.createElement('div'),dt=document.createElement('dt'),dd=document.createElement('dd');
      dt.textContent=key;dd.textContent=value;group.append(dt,dd);inputs.append(group);
    }
    renderSteps(run);
    renderArtifact(run,quiet);renderVerification(run);controls();
  }
  function render(quiet){
    const summary=$('#ci-config-summary');summary.replaceChildren();
    $('#ci-engine').hidden=nativeCI;
    $('#ci-engine').textContent=nativeCI?'Rock':'Argo Workflows';
    if(!nativeCI&&config?.enabled && !config.environment_parameters?.['build-script-relative-path']){
      const notice=document.createElement('span');
      notice.textContent='请在 CI 配置中补填 build-script-relative-path。';
      summary.append(notice);
    }
    if(!nativeCI&&config){for(const value of [config.enabled?(config.definition_version?'已启用':'请在 CI 配置中选择团队工作流。'):'已停用',config.workflow_template.replace(/^team\//,''),'配置版本 '+config.version]){const span=document.createElement('span');span.textContent=value;summary.append(span);}const check=document.createElement('button');check.id='ci-check';check.type='button';check.className='button';check.textContent='检查模板';check.disabled=busy;check.addEventListener('click',()=>mutate('POST','/ci/check',{},()=>feedback('#ci-feedback','团队工作流检查通过。')));summary.append(check);}
    if(!nativeCI&&!platformAvailable){const notice=document.createElement('span');notice.textContent='平台 Argo 尚未配置或已停用，请联系平台管理员。';summary.append(notice);if(state.user?.platform_admin){const link=document.createElement('a');link.href='/admin/settings/integrations';link.className='text-link';link.textContent='前往系统配置';summary.append(link);}}
    const detail=nativeCI&&Boolean(linkedRun());
    const refresh=$('#ci-refresh');
    const actions=$(detail?'#ci-detail .admin-actions':'#ci-toolbar .admin-actions');
    if(refresh.parentElement!==actions)actions.prepend(refresh);
    $('#ci-browser').hidden=$('#ci-toolbar').hidden=detail;
    if(detail)runTrail(current());
    if(!nativeCI&&!selected)selected=runs[0]?.id||'';
    const items=nativeCI&&linkedPlan()?runs.filter(r=>r.configuration.dockerfile?.plan_id===linkedPlan()):runs;
    $('#ci-empty').hidden=Boolean(items.length);
    $('#ci-empty').textContent=nativeCI?'暂无运行记录。':config?'暂无集成记录。':'尚未配置项目 CI。';
    $('#ci-run-table').hidden=!items.length;
    renderRows(items);
    if(!nativeCI||detail)renderDetail(quiet);
    else $('#ci-detail').hidden=true;
  }
  async function call(method,path,body,key){return request('项目集成',method,base()+path,{auth:true,teamID:project.team_id,background:method==='GET',command:method!=='GET',body,key});}
  async function load(quiet=false){
    if(!project||busy)return;const serial=generation;busy=true;controls();
    try{
      const configuration=await call('GET','/ci/configuration');
      if(serial!==generation)return;
      if(!configuration.ok){if(!quiet)feedback('#ci-feedback',message(configuration),true);return;}
      const filter=configuration.payload.data.dockerfile_enabled&&linkedPlan()?'?'+new URLSearchParams({plan_id:linkedPlan()}):'';
      const records=await call('GET','/ci/runs'+filter);
      if(serial!==generation)return;
      if(!records.ok){if(!quiet)feedback('#ci-feedback',message(records),true);return;}
      config=configuration.payload.data.configuration;runFields=configuration.payload.data.run_parameters||[];
      const registry=configuration.payload.data.team_registry,registries=configuration.payload.data.registries||[];
      const picker=$('#ci-env-registry');
      picker.replaceChildren(...registries.map(r=>new Option(r.registry_key,r.registry_key)));
      if(!registries.length)picker.add(new Option('团队尚未配置',''));
      if(config && !registry && registries.length) picker.add(new Option('请选择镜像仓库',''),0);
      picker.value=registry?.registry_key||picker.options[0].value;
      picker.disabled=!registries.length;

      $('#ci-env-registry-namespace').textContent=configuration.payload.data.registry_namespace;
      platformAvailable=configuration.payload.data.platform_available;
      nativeCI=Boolean(configuration.payload.data.dockerfile_enabled);
      snapshotsEnabled=configuration.payload.data.snapshots_enabled===true;
      if(nativeCI&&!linkedRun()){
        await loadPlans();
        if(serial!==generation)return;
      }
      const items=records.payload.data;
      if(!selected)selected=linkedRun();
      if(selected&&!items.some(item=>item.id===selected)){
        const id=selected;
        const historical=await call('GET','/ci/runs/'+encodeURIComponent(id));
        if(serial!==generation)return;
        if(historical.ok&&historical.payload.data?.id===id)items.push(historical.payload.data);
        else if(selected===id)feedback('#ci-feedback','指定的运行记录不存在或无权查看。',true);
      }
      const batch=items.find(r=>r.id===selected)?.configuration.dockerfile?.batch_id;
      if(nativeCI&&batch){
        const siblings=await call('GET','/ci/runs?'+new URLSearchParams({batch_id:batch}));
        if(serial!==generation)return;
        if(siblings.ok)for(const r of siblings.payload.data){
          if(r.configuration.dockerfile?.batch_id===batch&&!items.some(existing=>existing.id===r.id))items.push(r);
        }
      }
      runs=items;render(quiet);
    }
    finally{if(serial===generation){busy=false;controls();}}
  }
  async function mutate(method,path,body,success){
    if(path==='/ci/configuration'){
      if(!canConfigure()||!validSecrets()||$('#ci-config-save').disabled)return;
    }else if(!canRun())return;
    if(!project||busy)return;const serial=generation;busy=true;controls();
    try{
      const result=await call(method,path,body);
      if(serial!==generation)return;
      if(!result.ok){
        const target=$('#ci-plan-dialog').open?'#ci-plan-feedback':$('#ci-config-dialog').open?'#ci-config-feedback':$('#ci-run-dialog').open?'#ci-run-feedback':'#ci-feedback';
        const code=result.payload?.error?.code;
        const stale=body.build_plan&&(result.status===409||code==='CONCURRENT_MODIFICATION'||code==='BUILD_PLAN_CHANGED');
        if(stale)tree='';
        const detail=path.startsWith('/build-plans')||body.build_plan?result.payload?.error?.message:'';
        feedback(target,stale?'流水线已变化，请重新选择流水线。':detail||message(result),true);
        return;
      }
      if(success)success(result);
    }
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
    if(!project)return;
    const serial=generation,read=++readingBranch,lock=$('#ci-source-mode').hidden;
    if(lock)busy=true;
    $('#ci-commit').replaceChildren();
    controls();feedback('#ci-run-feedback','正在读取本地提交…');
    try{
      const result=await call('GET','/repository'+(branch?'?'+new URLSearchParams({branch}):''));
      if(serial!==generation||read!==readingBranch||!$('#ci-run-dialog').open)return;
      const commit=$('#ci-commit');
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
      if(nativeCI)await scanBuild();
    }
    finally{if(serial===generation&&read===readingBranch){if(lock)busy=false;controls();}}
  }
  const logDialog=$('#ci-logs-dialog'),logOutput=$('#ci-logs'),logFilter=$('#ci-log-filter');
  const logTail=$('#ci-log-tail'),logLatest=$('#ci-log-latest'),logStatus=$('#ci-log-status');
  const logRefresh=$('#ci-logs-refresh'),logSteps=$('#ci-log-steps');
  const stepIO=$('#ci-step-io'),stepTabs=$('#ci-step-tabs'),ioTab=$('#ci-io-tab'),logsTab=$('#ci-logs-tab');
  let logStep='',logText='',logTimer,logRevision=0;
  let inspectedStep='';
  function stepData(run,id){
    // Use the run's pinned inputs, not today's editable plan or the current Git branch.
    const build=run.configuration.dockerfile;
    const node=name=>run.steps?.find(s=>s.type==='Pod'&&s.name===name);
    const step=node(id),archive=node('build')?.status==='succeeded'?'image.tar（临时文件）':null;
    const verification=verificationStatus(run);
    const imageOutputs=[['镜像地址',run.artifact_reference],['镜像摘要',run.artifact_digest]];
    const inputs=[],outputs=[];
    switch(id){
      case 'prepare':
        inputs.push(['分支',run.branch,'运行参数'],['提交',run.commit,'运行参数'],
          ['源码快照',build.snapshot_id,'运行参数'],['源码摘要',build.tree_digest,'源码快照'],['构建目录',build.context,'流水线配置']);
        outputs.push(['构建包摘要',step?.output_context_digest,'check']);
        break;
      case 'check':
        inputs.push(['构建包摘要',step?.input_context_digest,'prepare'],['检查文件','Dockerfile','构建目录']);
        outputs.push(['已检查的包摘要',step?.output_context_digest,'build']);
        break;
      case 'build':
        inputs.push(['构建包摘要',step?.input_context_digest,'check'],['构建目录',build.context,'流水线配置'],['构建文件','Dockerfile','构建目录']);
        outputs.push(['镜像归档',archive,'publish']);
        break;
      case 'publish':
        inputs.push(['镜像归档',archive,'build'],['目标镜像',build.target,'运行参数']);
        outputs.push(...imageOutputs.map(row=>[...row,'verify']));
        break;
      case 'verify':
        inputs.push(...imageOutputs.map(row=>[...row,'publish']));
        outputs.push(['仓库核验',verification,'record']);
        break;
      case 'record':
        inputs.push(['提交',run.commit,'运行参数'],['运行状态',names[run.status],'流水线'],['仓库核验',verification,'verify']);
        outputs.push(['集成记录','#'+run.id.slice(0,8),'项目集成']);
        if(run.artifact_reference)outputs.push(['制品',run.artifact_reference,'制品仓库']);
        break;
    }
    return {inputs,outputs,step};
  }
  function renderStepIO(run){
    const id=inspectedStep;
    const {inputs,outputs,step}=stepData(run,id);
    const phase=$('#ci-steps [data-stage="'+id+'"] .badge');
    const title=stepNames[id]+' · #'+run.id.slice(0,8);
    $('#ci-logs-title').textContent=title;
    $('#ci-log-phase').replaceChildren(phase.cloneNode(true));
    if(step?.started_at)$('#ci-log-phase').append(' · '+duration(step));
    logsTab.hidden=!canRun()||!run.workflow_uid||!step?.id||step.status==='skipped';
    function rows(items,output){
      return items.map(([label,value,link])=>{
        const row=document.createElement('div'),key=document.createElement('dt'),val=document.createElement('dd'),from=document.createElement('dd');
        key.textContent=label;
        if(!value){
          val.className='ci-value-missing';
          const waiting=!finished(run.status)&&!finished(step?.status);
          const failed=step&&['failed','skipped','canceled'].includes(step.status);
          value=waiting?(output?'等待生成':'等待接收'):output&&failed?'未生成':'未记录';
        }
        val.textContent=value;
        if(stepNames[link]){
          const button=document.createElement('button');
          button.type='button';button.className='ci-run-select';
          button.textContent=output?stepNames[link]+' →':'← '+stepNames[link];
          button.title=(output?'下游步骤：':'上游步骤：')+stepNames[link];
          button.onclick=()=>showStep(link);from.append(button);
        }else from.textContent=link;
        row.append(key,val,from);return row;
      });
    }
    $('#ci-step-inputs').replaceChildren(...rows(inputs,false));
    $('#ci-step-outputs').replaceChildren(...rows(outputs,true));
  }
  function switchPanel(io){
    stepTabs.hidden=!inspectedStep;
    ioTab.setAttribute('aria-pressed',String(io));
    logsTab.setAttribute('aria-pressed',String(!io));
    stepIO.hidden=!io;
    $('#ci-log-panel').hidden=logRefresh.hidden=io;
  }
  function showStep(id){
    const run=current();
    if(!run||!stepNames[id])return;
    clearLogs();inspectedStep=id;
    switchPanel(true);
    for(const section of stepIO.querySelectorAll('details'))section.open=true;
    renderStepIO(run);
    if(!logDialog.open)logDialog.showModal();
    ioTab.focus();
  }
  ioTab.onclick=()=>showStep(inspectedStep);
  logsTab.onclick=()=>{
    if(logsTab.hidden||!inspectedStep)return;
    switchPanel(false);logSteps.hidden=true;logTail.hidden=false;
    logTail.value='200';logFilter.value='';
    changeLogStep(inspectedStep);
  };
  function clearLogs(){
    clearTimeout(logTimer);logRevision++;logText='';logOutput.textContent='';
    logLatest.hidden=true;logStatus.textContent='';logStatus.dataset.error='false';
  }
  function paintLogs(){
    const query=logFilter.value.trim().toLowerCase();
    const lines=query?logText.split('\n').filter(line=>line.toLowerCase().includes(query)).join('\n'):logText;
    logOutput.textContent=lines||(query?'没有匹配的日志。':'暂无日志输出。');
    logOutput.scrollTop=logOutput.scrollHeight;
    logLatest.hidden=true;
  }
  async function readLogs(){
    const run=current();
    if(!logDialog.open||!stepIO.hidden||!run||!canRun())return;
    clearTimeout(logTimer);
    const revision=++logRevision;
    logRefresh.disabled=true;
    const query=run.configuration.dockerfile?'?'+new URLSearchParams({step:logStep,tail:logTail.value}):'';
    const result=await call('GET','/ci/runs/'+encodeURIComponent(run.id)+'/logs'+query);
    if(revision!==logRevision||!logDialog.open||current()?.id!==run.id)return;
    logRefresh.disabled=false;
    if(!result.ok){
      if([401,403,404].includes(result.status))clearLogs();
      logStatus.dataset.error='true';logStatus.textContent=developerMessage(result.payload?.error?.message||message(result));
      return;
    }
    const {content='',status=run.status,steps=[]}=result.payload.data;
    const step=steps?.find(s=>s.type==='Pod'&&s.name===logStep);
    $('#ci-log-phase').replaceChildren(badge(logStep?step?.status||'暂无记录':status));
    logStatus.dataset.error='false';
    logStatus.textContent=(finished(status)?'已结束':'每 5 秒更新')+' · '+new Date().toLocaleTimeString('zh-CN',{hour12:false});
    const nearEnd=logOutput.scrollHeight-logOutput.scrollTop-logOutput.clientHeight<32;
    if(!logOutput.textContent||logText!==content){
      logText=content;
      if(nearEnd)paintLogs();
      else logLatest.hidden=false;
    }
    if(!finished(status))logTimer=setTimeout(()=>{if(!document.hidden)readLogs();},5000);
  }
  function changeLogStep(step){
    clearLogs();logStep=step;
    for(const button of logSteps.children)button.setAttribute('aria-pressed',String(button.dataset.step===step));
    logStatus.textContent='正在读取日志…';
    readLogs();
  }
  function showLogs(step=''){
    const run=current();if(!project||busy||!canRun()||!run?.workflow_uid)return;
    inspectedStep='';switchPanel(false);
    const build=run.configuration.dockerfile;
    $('#ci-logs-title').textContent='运行日志 · #'+run.id.slice(0,8)+(build?.plan_id?' · '+planLabel(build):'');
    $('#ci-log-phase').replaceChildren(badge(run.status));
    logSteps.replaceChildren();
    if(build){
      const choices=stages(build).filter(stage=>executable.has(stage.id));
      for(const {id,name} of [{id:'',name:'全部步骤'},...choices]){
        const button=document.createElement('button');
        button.type='button';button.dataset.step=id;button.textContent=name;
        button.onclick=()=>changeLogStep(id);logSteps.append(button);
      }
    }
    logSteps.hidden=logTail.hidden=!build;
    logTail.value='200';logFilter.value='';
    logDialog.showModal();changeLogStep(step);
  }
  logTail.onchange=()=>changeLogStep(logStep);
  logFilter.oninput=paintLogs;
  $('#ci-log-wrap').onchange=event=>logOutput.classList.toggle('no-wrap',!event.target.checked);
  logLatest.onclick=paintLogs;
  logDialog.addEventListener('close',()=>{
    clearLogs();logFilter.value='';inspectedStep='';
    $('#ci-step-inputs').replaceChildren();$('#ci-step-outputs').replaceChildren();
    if(current()&&!finished(current().status))load(true);
  });
  document.addEventListener('visibilitychange',()=>{
    if(document.hidden)clearTimeout(logTimer);
    else if(logDialog.open&&!logRefresh.disabled)readLogs();
  });
  $('#ci-refresh').addEventListener('click',()=>load());$('#ci-config-open').addEventListener('click',openConfig);
  $('#ci-config-form').addEventListener('submit',async event=>{event.preventDefault();await mutate('PATCH','/ci/configuration',{expected_version:config?.version||0,workflow_template:$('#ci-template').value,enabled:Boolean($('#ci-template').value),registry_key:$('#ci-env-registry').value,secret_mode:secretMode(),environment_parameters:environmentValues()},()=>{$('#ci-config-dialog').close();feedback('#ci-feedback','CI 配置已保存。');});await load();});
  const planLabel=build=>build.plan_name+' · v'+build.plan_version;
  const planPath=plan=>'/build-plans/'+encodeURIComponent(plan.id);
  function versionRow(plan){
    const row=document.createElement('tr'),version=document.createElement('small');
    row.insertCell().textContent=plan.name;
    version.textContent='v'+plan.version+' · '+pipelineLabel(plan.pipeline_template);
    row.cells[0].append(version);
    row.insertCell().textContent=plan.context;
    row.insertCell().textContent=plan.target;
    const status=badge(plan.enabled?'succeeded':'disabled');
    status.textContent=plan.enabled?'已启用':'已停用';
    row.insertCell().append(status);
    row.insertCell().textContent=date(plan.updated_at);
    return row;
  }
  function renderPlans(error=''){
    const id=linkedPlan(),active=plans.find(p=>p.id===id);
    if(!linkedRun())projectTrail(project,'integration',active?[{name:active.name}]:[]);
    const list=$('#ci-plan-list');
    function entry(plan){
      const link=document.createElement('a'),label=document.createElement('span'),info=document.createElement('small');
      link.href=projectViewURL(project,'integration',plan?{pipeline:plan.id}:{});
      link.dataset.plan=plan?.id||'';
      if(link.dataset.plan===id)link.setAttribute('aria-current','page');
      label.textContent=plan?plan.name:'全部流水线';
      info.textContent=plan?(plan.enabled?'v'+plan.version:'已停用'):String(plans.length);
      link.append(label,info);return link;
    }
    list.replaceChildren(entry(null),...plans.map(entry));
    $('#ci-plans-empty').hidden=Boolean(plans.length);
    $('#ci-plans-empty').textContent=developerMessage(error)||'暂无流水线。';
    $('#ci-plan-summary').hidden=!active;
    if(id&&!active)feedback('#ci-feedback',error||'当前流水线不可用，仅展示历史记录。',true);
    if(!active)return;
    $('#ci-plan-current').textContent=active.name;
    $('#ci-plan-version').textContent='v'+active.version+(active.enabled?'':' · 已停用');
    $('#ci-plan-values').replaceChildren(...[
      ['流水线模板',pipelineLabel(active.pipeline_template)],['构建目录',active.context],['目标镜像',active.target]
    ].map(([title,value])=>{
      const cell=document.createElement('div'),dt=document.createElement('dt'),dd=document.createElement('dd');
      dt.textContent=title;dd.textContent=value||'未配置';cell.append(dt,dd);return cell;
    }));
    previewStages($('#ci-selected-preview'),stages(active));
    const actions=$('#ci-plan-actions');
    actions.replaceChildren();
    function action(label,fn,blocked=false){
      const button=document.createElement('button');
      button.type='button';button.className=label==='运行'?'button primary':'ci-run-select';button.textContent=label;
      button.disabled=blocked||busy;button.dataset.blocked=String(blocked);
      button.onclick=fn;actions.append(button);
    }
    action('历史版本',()=>showVersions(active));
    if(canConfigure()){
      action('复制',()=>openPlan(active,true));
      action(active.enabled?'停用':'启用',()=>savePlan(active,{...active,enabled:!active.enabled}));
      action('编辑',()=>openPlan(active));
      action('运行',()=>openRun(active),!active.enabled);
    }
  }
  function choosePipeline(){
    if(!nativeCI){
      if(!$('#ci-run-open').disabled)openRun();
      else feedback('#ci-feedback','项目尚未配置可运行的流水线。',true);
      return;
    }
    if(!canConfigure())return;
    const dialog=$('#ci-choose');
    const choices=plans.filter(plan=>plan.enabled);
    if(!choices.length){
      feedback('#ci-feedback','没有已启用的流水线，请先新建或启用流水线。',true);return;
    }
    $('#ci-choose-list').replaceChildren(...choices.map(plan=>{
      const button=document.createElement('button'),label=document.createElement('strong'),target=document.createElement('code');
      label.textContent=plan.name+' · v'+plan.version;target.textContent=plan.target;
      button.type='button';button.append(label,target);
      button.onclick=()=>{dialog.close();openRun(plan);};
      return button;
    }));
    dialog.showModal();
  }
  async function loadPlans(){
    const serial=generation,result=await call('GET','/build-plans');
    if(serial!==generation)return false;
    plans=result.ok?result.payload.data.items||[]:[];
    pipelineTemplates=result.ok?result.payload.data.pipeline_templates||[]:[];
    renderPlans(result.ok?'':message(result));
    return result.ok;
  }
  async function showVersions(plan){
    const seq=++planRead,dialog=$('#ci-versions-dialog'),status=$('#ci-versions-status');
    $('#ci-versions-table').hidden=true;
    status.hidden=false;status.textContent='正在读取历史版本…';dialog.showModal();
    const result=await call('GET',planPath(plan)+'/versions');
    if(seq!==planRead||!dialog.open)return;
    const items=result.ok?result.payload.data.items||[]:[];
    status.textContent=result.ok?'暂无历史版本。':developerMessage(message(result));
    status.hidden=Boolean(items.length);
    $('#ci-versions-table').hidden=!items.length;
    $('#ci-versions').replaceChildren(...items.map(versionRow));
  }
  function registryAccess(){
    return request('平台镜像仓库','GET','/v1/teams/'+encodeURIComponent(project.team_id)+'/platform-registries',{teamID:project.team_id,auth:true,background:true});
  }
  function fillDestinations(select,{registries,grants}){
    select.replaceChildren(new Option('选择已授权的目标',''));
    for(const g of grants||[]){
      const r=(registries||[]).find(r=>r.category==='image'&&r.key===g.registry_key&&r.endpoint.startsWith('https://'));
      if(r&&g.team_id===project.team_id)select.add(new Option(r.identifier+'/'+g.namespace,g.id));
    }
  }
  templatePicker.onchange=()=>{
    previewStages($('#ci-plan-preview'),findTemplate(templatePicker.value)?.steps||[]);
    controls();
  };
  function previewInputs(){
    $('#ci-preview-project').textContent=project?.name||'';
    $('#ci-preview-directory').textContent=$('#ci-plan-context').value.trim()||'未填写';
    $('#ci-preview-image').textContent=$('#ci-plan-image').value.trim()||'未填写';
  }
  $('#ci-plan-form').addEventListener('input',previewInputs);
  async function openPlan(plan=null,copy=false){
    if(!nativeCI||busy||!canConfigure())return;
    const seq=++planRead,dialog=$('#ci-plan-dialog');
    editingPlan=copy?null:plan;
    $('#ci-plan-title').textContent=copy?'复制流水线':plan?'编辑流水线 · v'+plan.version:'新建流水线';
    $('#ci-plan-pipeline').hidden=templatePicker.disabled=!pipelineTemplates.length;
    templatePicker.replaceChildren(...pipelineTemplates.map(t=>new Option(templateLabel(t),t.id)));
    if(plan?.pipeline_template&&pipelineTemplates.length){
      if(!findTemplate(plan.pipeline_template))templatePicker.add(new Option('原模板不可用，请重新选择',''),0);
      templatePicker.value=findTemplate(plan.pipeline_template)?plan.pipeline_template:'';
    }
    templatePicker.onchange();
    $('#ci-plan-name').value=copy?[...plan.name].slice(0,61).join('')+' 副本':plan?.name||'';
    $('#ci-plan-context').value=plan?.context||'.';
    $('#ci-plan-image').value=plan?.image||'';
    previewInputs();
    $('#ci-plan-enabled').checked=plan?.enabled??true;
    const paths=new Set(['.',...plans.map(p=>p.context),...runs.map(r=>r.configuration.dockerfile?.context)]);
    $('#ci-plan-contexts').replaceChildren(...[...paths].filter(Boolean).map(path=>new Option(path,path)));
    planPicker.replaceChildren(new Option('正在读取仓库授权…',''));
    feedback('#ci-plan-feedback','');controls();dialog.showModal();
    const access=await registryAccess();
    if(seq!==planRead||!dialog.open)return;
    fillDestinations(planPicker,access.ok?access.payload.data:{});
    if(plan)planPicker.value=plan.grant_id;
    else if(planPicker.length===2)planPicker.selectedIndex=1;
    if(!access.ok||planPicker.length===1)feedback('#ci-plan-feedback',access.ok?'未配置已授权的 HTTPS 镜像仓库。':message(access),true);
    else if(plan&&!planPicker.value)feedback('#ci-plan-feedback','原仓库授权不可用，请重新选择。',true);
    controls();
  }
  function savePlan(plan,{name,context,image,grant_id,enabled,pipeline_template}){
    if(!nativeCI||!canConfigure())return;
    const body={name,context,image,grant_id,enabled};
    if(pipeline_template)body.pipeline_template=pipeline_template;
    if(plan)body.expected_version=plan.version;
    return mutate(plan?'PATCH':'POST',plan?planPath(plan):'/build-plans',body,result=>{
      const saved=result.payload.data;
      plans=plan?plans.map(p=>p.id===saved.id?saved:p):[saved,...plans];
      renderPlans();$('#ci-plan-dialog').close();
      if(!plan)navigateProjectView('integration',{pipeline:saved.id});
      feedback('#ci-feedback','流水线已保存。');
    });
  }
  $('#ci-plan-new').onclick=()=>openPlan();
  const batchDialog=$('#ci-batch-dialog'),batchSource=$('#ci-batch-source');
  const batchCheck=$('#ci-batch-check'),batchSubmit=$('#ci-batch-submit');
  let batchRows=[],previewBatch=null;
  function batchControls(){
    const count=batchRows.filter(row=>row.box.checked).length;
    $('#ci-batch-count').textContent=`已选 ${count} / 4`;
    batchSource.disabled=busy||!batchSource.value;
    for(const {box} of batchRows)box.disabled=busy||(!box.checked&&count>=4);
    batchCheck.hidden=!!previewBatch?.receipt;
    batchCheck.disabled=busy||!count||!batchSource.value;
    batchSubmit.hidden=!batchCheck.hidden;
    batchSubmit.disabled=busy||batchSubmit.hidden;
  }
  function resetPreview(){
    previewBatch=null;
    feedback('#ci-batch-feedback',!batchSource.value?'暂无 Git 快照，请先运行一条流水线以保存快照。':'',true);
    for(const {plan,target,status} of batchRows){
      target.textContent=plan.target;status.textContent='待预检';delete status.dataset.result;
    }
    batchControls();
  }
  batchSource.onchange=resetPreview;
  batchDialog.onclose=()=>{previewBatch=null;batchRows=[];batchSource.replaceChildren();$('#ci-batch-items').replaceChildren();};
  async function batchAction(action){
    if(!project||busy||!canConfigure()||!snapshotsEnabled)return;
    const serial=generation;
    busy=true;controls();batchControls();
    try{
      const result=await action();
      if(serial!==generation||!batchDialog.open)return;
      if(!result.ok){
        if(result.status===409)resetPreview();
        feedback('#ci-batch-feedback',result.payload?.error?.message||message(result),true);
        return;
      }
      return result.payload.data;
    }finally{if(serial===generation){busy=false;controls();batchControls();}}
  }
  $('#ci-batch-open').onclick=async()=>{
    const body=$('#ci-batch-items');
    body.replaceChildren();
    batchRows=plans.filter(p=>p.enabled).map(plan=>{
      const row=body.insertRow(),box=document.createElement('input'),label=document.createElement('label');
      box.type='checkbox';box.onchange=resetPreview;
      label.append(box,`${plan.name} · v${plan.version}`);row.insertCell().append(label);
      row.insertCell().textContent=plan.context;
      return {plan,box,target:row.insertCell(),status:row.insertCell()};
    });
    batchDialog.showModal();
    feedback('#ci-batch-feedback','正在读取 Git 快照…');
    const data=await batchAction(()=>call('GET','/source-snapshots'));
    if(!data)return;
    batchSource.replaceChildren(...data.items.map(s=>new Option(`${s.branch} · ${s.commit} · ${date(s.created_at)}`,s.id)));
    resetPreview();
  };
  batchCheck.onclick=async()=>{
    const chosen=batchRows.filter(r=>r.box.checked).map(({plan})=>({id:plan.id,version:plan.version}));
    resetPreview();
    feedback('#ci-batch-feedback','正在检查快照、构建上下文和仓库授权…');
    const data=await batchAction(()=>call('POST','/ci/preflight',{snapshot_id:batchSource.value,plans:chosen}));
    if(!data)return;
    previewBatch=data;
    for(const item of data.batch.items){
      const row=batchRows.find(r=>r.plan.id===item.id);
      row.target.textContent=item.build.target||row.plan.target;
      row.status.textContent=developerMessage(item.issue)||'通过';row.status.dataset.result=item.issue?'failed':'passed';
    }
    feedback('#ci-batch-feedback',data.receipt?`预检通过，确认有效期至 ${date(data.batch.expires_at)}`:'部分流水线预检失败，本批次未提交。',!data.receipt);
    batchControls();
  };
  batchSubmit.onclick=async()=>{
    if(!previewBatch?.receipt)return;
    const data=await batchAction(()=>call('POST','/ci/batches',previewBatch,previewBatch.batch.batch_id));
    if(!data)return;
    batchDialog.close();
    if(nativeCI)return selectRun(data.run_ids[0]);
    selected=data.run_ids[0];
    feedback('#ci-feedback',`批次 #${data.batch_id.slice(0,8)} 已提交，共 ${data.run_ids.length} 次构建。`);
    await load();
  };
  planPicker.onchange=()=>{feedback('#ci-plan-feedback','');controls();};
  $('#ci-plan-form').onsubmit=event=>{
    event.preventDefault();
    const name=$('#ci-plan-name').value.trim(),context=$('#ci-plan-context').value.trim(),image=$('#ci-plan-image').value.trim();
    if(!name||[...name].length>64||/\p{Cc}/u.test(name))return feedback('#ci-plan-feedback','流水线名称需为 1–64 个字符，不能含控制字符。',true);
    if(new TextEncoder().encode(context).length>512)return feedback('#ci-plan-feedback','构建目录不能超过 512 字节。',true);
    if(context!=='.'&&(/^[a-z]:|\\|\p{Cc}/iu.test(context)||context.split('/').some(p=>!p||p==='.'||p==='..')))return feedback('#ci-plan-feedback','请输入相对目录，根目录请填写 .。',true);
    if(!/^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$/.test(image))return feedback('#ci-plan-feedback','请输入小写镜像名称，不含路径和标签。',true);
    savePlan(editingPlan,{name,context,image,grant_id:planPicker.value,enabled:$('#ci-plan-enabled').checked,pipeline_template:templatePicker.value||editingPlan?.pipeline_template});
  };
  function previewTarget(){
    $('#ci-target').textContent=destination.value&&image.value?`${destination.selectedOptions[0].text}/${image.value}:rock-${$('#ci-commit').value.slice(0,8)}-<运行编号>`:'';
    controls();
  }
  function suggestImage(){
    const previous=runs.find(r=>r.configuration.dockerfile?.context===context.value)?.configuration.dockerfile;
    image.value=previous?.image||(context.value==='.'?project.name:context.value.split('/').at(-1)).toLowerCase();
    if(previous&&[...destination.options].some(o=>o.value===previous.grant_id))destination.value=previous.grant_id;
    previewTarget();
  }
  function clearBuild(){scanID++;tree='';preparedSnapshot=null;context.replaceChildren();destination.replaceChildren();image.value='';$('#ci-target').textContent='';controls();}
  function scanSource({branch,commit},snapshotID){
    if(snapshotID)return call('GET','/source-snapshots/'+encodeURIComponent(snapshotID)+'/candidates');
    return call('GET','/repository/build-candidates?'+new URLSearchParams({branch,commit}));
  }
  function planScanError(scan,plan,expectedDigest){
    if(!scan.ok)return scan.payload?.error?.message||message(scan);
    const data=scan.payload.data;
    if(!data.tree_digest||!data.items?.some(item=>item.context===plan.context))return '该提交未在构建目录「'+plan.context+'」中找到 Dockerfile。';
    if(expectedDigest&&data.tree_digest!==expectedDigest)return '源码摘要已变化，请重新选择。';
    return '';
  }
  async function scanBuild(){
    clearBuild();const seq=scanID,serial=generation;
    const branch=$('#ci-branch').value,commit=$('#ci-commit').value;
    const snapshot=selectedSnapshot();
    if(sourceMode==='snapshot'&&!snapshot?.id)return;
    feedback('#ci-run-feedback','正在识别 Dockerfile…');
    const [scan,access]=await Promise.all([scanSource({branch,commit},snapshot?.id),runPlan?null:registryAccess()]);
    if(seq!==scanID||serial!==generation||!$('#ci-run-dialog').open)return;
    if(runPlan){
      const error=planScanError(scan,runPlan,snapshot?.tree_digest);
      if(!error)tree=scan.payload.data.tree_digest;
      feedback('#ci-run-feedback',error,true);controls();return;
    }
    if(!scan.ok||!access.ok){feedback('#ci-run-feedback',message(!scan.ok?scan:access),true);return;}
    const data=scan.payload.data;
    for(const item of data.items)context.add(new Option(item.context==='.'?'Dockerfile':item.context+'/Dockerfile',item.context));
    fillDestinations(destination,access.payload.data);
    if(!context.value||destination.length===1){feedback('#ci-run-feedback',!context.value?'该提交中没有 Dockerfile。':'未配置已授权的 HTTPS 镜像仓库。',true);return;}
    tree=data.tree_digest;feedback('#ci-run-feedback','');suggestImage();
  }
  context.onchange=suggestImage;destination.onchange=image.oninput=previewTarget;
  $('#ci-commit').addEventListener('change',()=>{if(nativeCI)scanBuild();});
  async function loadSnapshots(){
    const seq=scanID;
    feedback('#ci-run-feedback','正在读取 Git 快照…');
    const result=await call('GET','/source-snapshots');
    if(seq!==scanID||!$('#ci-run-dialog').open)return;
    if(!result.ok)return feedback('#ci-run-feedback',result.payload?.error?.message||message(result),true);
    snapshots=result.payload.data.items||[];
    snapshotSelect.replaceChildren(new Option('请选择 Git 快照',''),...snapshots.map(s=>
      new Option(s.branch+' · '+s.commit.slice(0,12)+' · '+date(s.created_at),s.id)));
    feedback('#ci-run-feedback',snapshots.length?'':'暂无 Git 快照。');
    controls();
  }
  function selectSource(mode){
    readingBranch++;
    sourceMode=mode;snapshots=[];
    for(const button of sourceButtons)button.setAttribute('aria-pressed',String(mode===button.dataset.source));
    $('#ci-git-source').hidden=mode!=='git';
    $('#ci-snapshot-source').hidden=mode!=='snapshot';
    $('#ci-branch').replaceChildren();$('#ci-commit').replaceChildren();snapshotSelect.replaceChildren();
    $('#ci-snapshot-meta').textContent=$('#ci-snapshot-meta').title='';
    clearBuild();feedback('#ci-run-feedback','');
    if(mode==='git'){
      const recent=runPlan&&snapshotsEnabled?runs.find(run=>!run.configuration.dockerfile?.snapshot_id):runs[0];
      readBranch(nativeCI?recent?.branch:'');
    }
    if(mode==='snapshot')loadSnapshots();
  }
  for(const button of sourceButtons)button.onclick=()=>{
    if(!busy&&button.dataset.source!==sourceMode)selectSource(button.dataset.source);
  };
  snapshotSelect.onchange=()=>{
    const item=selectedSnapshot(),meta=$('#ci-snapshot-meta');
    meta.title=item?.tree_digest||'';
    meta.textContent=item?item.file_count+' 个文件 · '+item.size.toLocaleString()+' 字节 · '+item.tree_digest.slice(0,19)+'…':'';
    if(item)scanBuild();
    else{clearBuild();feedback('#ci-run-feedback','');}
  };
  function openRun(plan=null){
    if(busy||$('#ci-run-open').disabled||(plan&&(!nativeCI||!plan.enabled)))return;
    runPlan=plan;
    $('#ci-dockerfile').hidden=!nativeCI||Boolean(plan);
    $('#ci-run-title').textContent=plan?'运行流水线':nativeCI?'临时运行':'运行CI工作流';
    $('#ci-run-submit').textContent=nativeCI?'开始运行':'运行CI工作流';
    $('#ci-run-plan').hidden=!plan;
    if(plan){
      $('#ci-run-plan strong').textContent=plan.name+' · v'+plan.version+(plan.pipeline_template?' / '+pipelineLabel(plan.pipeline_template):'');
      previewStages($('#ci-run-preview'),plan.pipeline_template?stages(plan):[]);
      $('#ci-run-plan code').textContent=plan.context+' → '+plan.target;
    }
    if(nativeCI)$('#ci-run-fields').replaceChildren();else renderRunFields();
    $('#ci-source-mode').hidden=!plan||!snapshotsEnabled;
    $('#ci-run-dialog').showModal();
    selectSource($('#ci-source-mode').hidden?'git':'');
  }
  $('#ci-run-open').onclick=()=>openRun();
  $('#ci-branch').addEventListener('change',()=>{clearBuild();readBranch($('#ci-branch').value);});
  async function submitRun(input){
    const serial=generation;
    await mutate('POST','/ci/runs',input,result=>{
      selected=result.payload.data.operation_id;$('#ci-run-dialog').close();
      if(nativeCI&&selected!==linkedRun())return selectRun(selected);
      feedback('#ci-feedback','运行请求已提交。');
    });
    if(serial===generation)await load();
  }
  async function submitPlan(){
    if(!nativeCI||!tree||busy||!canConfigure())return;
    const plan={id:runPlan.id,version:runPlan.version,tree_digest:tree};
    if(sourceMode==='snapshot'){
      const snapshot=selectedSnapshot();
      if(!snapshot?.id||snapshot.tree_digest!==tree)return;
      return submitRun({branch:snapshot.branch,commit:snapshot.commit,build_plan:{...plan,snapshot_id:snapshot.id}});
    }
    if(sourceMode!=='git')return;
    const source={branch:$('#ci-branch').value,commit:$('#ci-commit').value};
    if(!$('#ci-source-mode').hidden){
      // Keep the created snapshot for a retry until the source is changed.
      if(!preparedSnapshot){
        const serial=generation,seq=scanID;
        busy=true;controls();feedback('#ci-run-feedback','正在创建 Git 快照…');
        try{
          const result=await call('POST','/source-snapshots',{...source,tree_digest:tree});
          if(serial!==generation||seq!==scanID||!$('#ci-run-dialog').open)return;
          if(!result.ok)return feedback('#ci-run-feedback',result.payload?.error?.message||message(result),true);
          const snapshot=result.payload.data;
          if(!snapshot?.id||snapshot.tree_digest!==tree||snapshot.branch!==source.branch||snapshot.commit!==source.commit){
            return feedback('#ci-run-feedback','快照与所选提交不一致，请重新选择。',true);
          }
          preparedSnapshot=snapshot;
        }finally{if(serial===generation){busy=false;controls();}}
      }
      plan.snapshot_id=preparedSnapshot.id;
      feedback('#ci-run-feedback','正在提交流水线…');
    }
    return submitRun({...source,build_plan:plan});
  }
  $('#ci-run-form').addEventListener('submit',event=>{
    event.preventDefault();if($('#ci-run-submit').disabled)return;
    if(runPlan)return submitPlan();
    const source={branch:$('#ci-branch').value,commit:$('#ci-commit').value};
    if(nativeCI)return submitRun({...source,dockerfile:{context:context.value,tree_digest:tree,grant_id:destination.value,image:image.value}});
    return submitRun({...source,definition_version:config.definition_version||0,parameters:Object.fromEntries([...$('#ci-run-fields').querySelectorAll('input')].map(input=>[input.name,input.value]))});
  });
  async function retryPlan(source,build){
    if(!nativeCI||busy||!canConfigure())return;
    const serial=generation;
    busy=true;controls();feedback('#ci-feedback','正在核对流水线和源码…');
    try{
      const ok=await loadPlans();
      if(serial!==generation)return;
      if(!ok)return feedback('#ci-feedback','无法核对流水线，请刷新后重试。',true);
      const plan=plans.find(p=>p.id===build.plan_id);
      if(!plan?.enabled||plan.version!==build.plan_version)return feedback('#ci-feedback','原流水线已变更或停用，请重新选择流水线。',true);
      if(!build.tree_digest)return feedback('#ci-feedback','原运行记录缺少源码摘要，请重新选择流水线。',true);
      const scan=await scanSource(source,build.snapshot_id);
      if(serial!==generation)return;
      const error=planScanError(scan,plan,build.tree_digest);
      if(error)return feedback('#ci-feedback',error,true);
    }finally{if(serial===generation){busy=false;controls();}}
    const plan={id:build.plan_id,version:build.plan_version,tree_digest:build.tree_digest};
    if(build.snapshot_id)plan.snapshot_id=build.snapshot_id;
    return submitRun({...source,build_plan:plan});
  }
  $('#ci-retry').addEventListener('click',()=>{
    const run=current();if(!run)return;
    const source={branch:run.branch,commit:run.commit};
    if(run.configuration.dockerfile){
      if(run.configuration.dockerfile.plan_id)return retryPlan(source,run.configuration.dockerfile);
      const {context,tree_digest,grant_id,image}=run.configuration.dockerfile;
      return submitRun({...source,dockerfile:{context,tree_digest,grant_id,image}});
    }
    return submitRun({...source,definition_version:run.configuration.definition_version||0,parameters:run.configuration.parameters||{}});
  });
  $('#ci-cancel').addEventListener('click',async()=>{const run=current();if(!run)return;await mutate('POST','/ci/runs/'+encodeURIComponent(run.id)+'/cancel',{},()=>feedback('#ci-feedback','取消请求已提交。'));await load();});
  $('#ci-logs-open').addEventListener('click',()=>showLogs());logRefresh.onclick=readLogs;
  for(const dialog of document.querySelectorAll('#project-integration-view dialog')){dialog.querySelectorAll('[data-ci-close]').forEach(button=>button.addEventListener('click',()=>{if(!busy)dialog.close();}));dialog.addEventListener('cancel',event=>{if(busy)event.preventDefault();});}
  async function setProject(value){
    const next=stamp(value);
    if(next===key){
      if(nativeCI&&linkedRun())runTrail(current());
      else if(nativeCI&&linkedPlan()){
        const plan=plans.find(p=>p.id===linkedPlan());
        if(plan)projectTrail(value,'integration',[{name:plan.name}]);
      }
      return;
    }
    reset();if(!next)return;
    project=value;key=next;
    const url=new URL(location.href),choose=url.searchParams.get('choose')==='1';
    if(choose){url.searchParams.delete('choose');history.replaceState(history.state,'',url);}
    const serial=generation;
    await load();
    if(choose&&serial===generation&&!$('#ci-browser').hidden)choosePipeline();
  }
  document.addEventListener('rock-ci-context',event=>setProject(event.detail));
  document.addEventListener('rock-identity',reset);$('#team-select').addEventListener('change',reset);
  setInterval(()=>{
    if(!project||busy||document.hidden||$('#project-integration-view').hidden)return;
    const dialog=document.querySelector('#project-integration-view dialog[open]');
    if(!dialog||(dialog===logDialog&&!stepIO.hidden&&(!finished(current()?.status)||inspectedStep==='verify'||inspectedStep==='record')))load(true);
  },5000);
  if(typeof detailProject==='function'&&!$('#project-integration-view').hidden)setProject(detailProject());
  controls();
})();
