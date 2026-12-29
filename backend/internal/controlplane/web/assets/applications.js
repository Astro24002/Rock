'use strict';
// The primary role alone does not identify admins or developers who also manage releases.
const deliveryAccess={
  labels:{normal:'普通',protected:'受保护',approval:'审批'},
  level:env=>env.protection==='production'?'approval':env.access_level,
  manager:member=>RockRoles.has(member,'release_manager'),
  deliver:member=>RockRoles.canDevelop(member)||RockRoles.has(member,'release_manager'),
  bindable:env=>['development','test','staging'].includes(env?.protection)&&(['normal','protected'].includes(env.access_level)||env.protection==='staging'&&env.access_level==='approval'),
  direct(member,env){
    return this.bindable(env)&&(env.access_level==='normal'?this.deliver(member):env.access_level==='protected'&&this.manager(member));
  }
};
// The last write can belong to a different component from the failure.
function appendDeploymentIssue(container,deployment,events){
  if(!['failed','uncertain'].includes(deployment.status))return;
  const event=events?.at(-1);
  if(!event||event.status!==deployment.status)return;
  const reasons={
    RESOURCE_CHANGED:['资源已变化','核对当前资源与部署快照的差异，确认已生效的变更后重新预演。'],
    ROLLOUT_TIMEOUT:['副本就绪超时','检查未就绪实例的状态和日志，再决定是否恢复历史版本。'],
    IMAGE_UNAVAILABLE:['镜像复核未通过','核对制品摘要、仓库连接和读取权限。'],
    WRITE_NOT_CONFIRMED:['写入结果未确认','先核对集群中的资源和实际版本，避免重复提交。'],
    OWNERSHIP_CONFLICT:['资源归属冲突','核对目标命名空间及资源绑定，避免覆盖其他应用。'],
    REPLICA_MANAGED:['副本数由其他控制器管理','核对自动扩缩容策略和副本管理权限。'],
    TARGET_UNAVAILABLE:['目标不可用','核对集群连接、凭证和目标命名空间。'],
    PLAN_EXPIRED:['部署计划已过期','检查实际运行状态，重新预演变更。'],
    INVALID_SNAPSHOT:['部署快照不一致','暂停发布，联系管理员核对原始部署记录。'],
    REJECTED:['集群拒绝写入','核对目标写入权限、资源配额和集群策略。'],
    AUTHORITY_CHANGED:['部署授权复核未通过','核对成员权限、环境配置和验证结果。']
  };
  const [title,action]=reasons[event.code]||['部署结果需核对','查看部署事件与当前运行状态。'];
  const panel=document.createElement('aside'),heading=document.createElement('strong'),note=document.createElement('span');
  panel.className='deployment-issue';
  heading.textContent=[title,event.component,event.kind].filter(Boolean).join(' · ');
  note.textContent=action;
  panel.append(heading,note);container.append(panel);
}
(() => {
  if ($('[data-page="/applications"][data-preview]')) return;
  const dialog=$('#app-dialog'), form=$('#app-form'), list=$('#apps-list'), notice=$('#apps-notice');
  const version=$('#app-version'), editor=$('#app-components'), error=$('#app-error');
  let revision=0, team='', head=null, components=[], projects=[];
  let nextDraft=null;
  const importedPaths=new Map();
  document.addEventListener('rock-application-draft',({detail})=>{
    if(detail.team!==$('#team-select').value||!RockRoles.canDevelop(selectedMembership()))return;
    nextDraft=detail;
    RockNavigation.navigate('/applications',{search:'?'+new URLSearchParams({team:detail.team,project:detail.project})});
    nextDraft=null;
  });
  const member=()=>state.user&&state.teams.find(t=>t.team_id===team);
  const canWrite=()=>RockRoles.canDevelop(member());
  const isAdmin=()=>RockRoles.has(member(),'admin');
  const text=(tag,value,cls='')=>{const el=document.createElement(tag);el.textContent=value;el.className=cls;return el;};
  const button=(label,action)=>{const el=text('button',label,'button');el.type='button';el.onclick=action;return el;};
  const call=(method,path,body,key)=>request('应用管理',method,'/v1/teams/'+encodeURIComponent(team)+path,{teamID:team,auth:true,background:method==='GET',command:method!=='GET',body,key});
  const message=res=>res.payload?.error?.message||'请求失败，请刷新重试。';
  const projectFilter=()=>new URLSearchParams(location.search).get('project');
  const blank=()=>({id:idempotencyKey(),key:'',project_id:projects.find(p=>p.id===projectFilter())?.id||projects[0]?.id||'',template:{version:1,port:8080},depends_on:[]});
  const editable=()=>canWrite()&&(!head||(!head.archived&&Number(version.value)===head.version));

  const cursors=[''];
  const pager=tablePager(index=>load(index),[]);
  list.after(pager.bar);
  async function load(index=0) {
    const serial=++revision;
    const draft=nextDraft;
    const cursor=cursors[index];
    pager.bar.hidden=true;
    if(!index){
      cursors.length=1;
      if(bindingDialog.open)bindingDialog.close();
      if($('#release-dialog').open)$('#release-dialog').close();
      if(dialog.open)dialog.close();
      list.replaceChildren();notice.textContent='';editor.replaceChildren();form.reset();
      projects=[];components=[];head=null;
      $('#app-create').hidden=true;
    }
    if(location.pathname!=='/applications')return;
    team=$('#team-select').value;
    if(!member()){notice.textContent='请选择团队。';return;}
    notice.textContent='正在读取应用…';
    const filters=new URLSearchParams();
    $('#apps-clear').hidden=!projectFilter();
    if(projectFilter())filters.set('project_id',projectFilter());
    if(cursor)filters.set('cursor',cursor);
    const res=await call('GET','/applications'+(filters.size?'?'+filters:''));
    if(serial!==revision)return;
    if(!res.ok){notice.textContent=message(res);pager.bar.hidden=!list.childElementCount;return;}
    $('#app-create').hidden=!canWrite();
    const {items,next_cursor}=res.payload.data;
    list.replaceChildren();
    notice.textContent=items.length?'':'暂无应用。';
    for(const app of items){
      const row=text('div','','app-list-row'), title=text('strong',app.name);
      title.append(text('small',app.slug+' · v'+app.version));
      row.append(title,text('span',app.archived?'已归档':'正常','badge '+(app.archived?'neutral':'success')),text('time',new Date(app.created_at).toLocaleString('zh-CN',{hour12:false})),button(app.archived||!canWrite()?'查看':'查看 / 编辑',()=>open(app)));
      row.append(button('发布版本',()=>releases(app)));
      row.append(button('环境绑定',()=>bindings(app)));
      list.append(row);
    }
    cursors[index+1]=next_cursor;
    pager.show(index,items.length,!!next_cursor);
    if(draft&&draft.team===team&&draft.project===projectFilter()&&canWrite())return open(null,undefined,draft);
    const params=new URLSearchParams(location.search);
    if(!cursor&&params.has('releases')&&params.get('team')===team){
      const selected=items.find(app=>app.id===params.get('releases'));
      window.history.replaceState(null,'','/applications');
      if(selected)releases(selected);
      else notice.textContent='应用列表已更新，请重新选择应用。';
    }
  }

  function field(label,el){
    const group=text('label',label,'field');group.append(el);el.required=true;el.disabled=!editable();return group;
  }
  function render(){
    editor.replaceChildren();
    for(const [i,c] of components.entries()){
      const row=text('div','','app-component'),fields=text('div','','app-editor-fields');
      const key=document.createElement('input'),source=document.createElement('select'),port=document.createElement('input');
      key.value=c.key;key.maxLength=63;key.pattern='[a-z]([a-z0-9\\-]{0,61}[a-z0-9])?';
      key.oninput=()=>{c.key=key.value;for(const label of editor.querySelectorAll('[data-dependency]'))if(label.dataset.dependency===c.id)label.textContent=c.key||'组件 '+(i+1);};
      for(const p of projects)source.add(new Option(p.name,p.id));
      if(c.project_id&&!projects.some(p=>p.id===c.project_id))source.add(new Option(c.project_id,c.project_id));
      source.value=c.project_id;source.onchange=()=>{c.project_id=source.value;importedPaths.delete(c.id);render();};
      port.type='number';port.min='1';port.max='65535';port.value=c.template.port;port.oninput=()=>{c.template.port=Number(port.value);};
      const remove=button('移除',()=>{components.splice(i,1);for(const item of components)item.depends_on=item.depends_on.filter(d=>d!==c.id);render();});
      remove.disabled=components.length===1;remove.hidden=!editable();
      fields.append(field('组件标识',key),field('来源工程',source),field('端口',port),remove);
      const deps=text('div','模板 v'+c.template.version+(components.length>1?' · 依赖组件':''),'app-deps');
      for(const [j,d] of components.entries()){
        if(d.id===c.id)continue;
        const label=text('label',''),box=document.createElement('input'),name=text('span',d.key||'组件 '+(j+1));
        name.dataset.dependency=d.id;box.type='checkbox';box.disabled=!editable();box.checked=c.depends_on.includes(d.id);
        box.onchange=()=>{c.depends_on=box.checked?[...c.depends_on,d.id]:c.depends_on.filter(id=>id!==d.id);};
        label.append(box,name);deps.append(label);
      }
      if(importedPaths.has(c.id))row.append(text('code',importedPaths.get(c.id),'app-component-file'));
      row.append(fields,deps);editor.append(row);
    }
  }

  async function open(app,selected=app?.version,draft=null){
    if(!app&&!canWrite())return;
    const serial=++revision;
    notice.textContent='';error.textContent='';
    const [catalog,detail]=await Promise.all([call('GET','/projects'),app?call('GET','/applications/'+app.id+'?version='+selected):null]);
    if(serial!==revision)return;
    if(!catalog.ok||detail&&!detail.ok){if(dialog.open)dialog.close();notice.textContent=message(!catalog.ok?catalog:detail);return;}
    projects=catalog.payload.data;
    const source=draft&&projects.find(p=>p.id===draft.project);
    if(draft&&(!source||!canWrite())){notice.textContent='来源工程或团队权限已变化，请重新选择。';return;}
    if(!app&&!projects.length){notice.textContent='创建应用前请先登记工程项目。';return;}
    head=app;
    const data=detail?.payload.data;
    version.hidden=!app;
    version.replaceChildren();
    if(app)for(let i=app.version;i>=1;i--)version.add(new Option('定义 v'+i+(i===app.version?'（当前）':''),String(i)));
    version.value=String(selected);
    $('#app-title').textContent=!app?'创建应用':app.archived?'已归档应用':editable()?'编辑应用':'应用详情';
    const origin=$('#app-import-source');
    origin.hidden=!draft;
    origin.textContent=draft?`${source.name} · ${draft.branch} · ${draft.commit.slice(0,8)} · 仅创建应用定义，未绑定构建方案或环境`:'';
    $('#app-name').value=data?.name||source?.name||'';$('#app-name').disabled=!editable();
    const suggested=source?.name.toLowerCase()||'';
    $('#app-slug').value=data?.slug||(/^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$/.test(suggested)?suggested:'');$('#app-slug').disabled=Boolean(app);
    $('#app-save').hidden=$('#component-add').hidden=!editable();
    $('#app-archive').hidden=!app||!editable()||!isAdmin();
    importedPaths.clear();
    components=draft?draft.items.map(item=>{
      const c=blank();c.key=item.key;c.project_id=draft.project;c.template.port=item.port;
      importedPaths.set(c.id,item.context==='.'?'Dockerfile':item.context+'/Dockerfile');
      return c;
    }):data?.components||[blank()];
    for(const c of components)c.initialPort=c.template.port;
    render();if(!dialog.open)dialog.showModal();
  }

  async function save(archive){
    if(!editable()||!dialog.open||form.inert||(archive&&(!head||!isAdmin())))return;
    if(!archive&&new Set(components.map(c=>c.key)).size!==components.length){error.textContent='组件标识不能重复。';return;}
    if(archive&&!window.confirm('归档后将保留历史版本，应用无法继续编辑。确认归档？'))return;
    const serial=revision;
    const body=archive?{archived:true}:{name:$('#app-name').value.trim(),components:components.map(({initialPort,...c})=>({...c,template:{...c.template,version:c.template.version+Number(Boolean(head&&initialPort&&initialPort!==c.template.port))}}))};
    if(head)body.expected_version=head.version;else body.slug=$('#app-slug').value;
    form.inert=true;version.disabled=true;
    const res=await call(head?'PATCH':'POST',head?'/applications/'+head.id:'/applications',body);
    form.inert=false;version.disabled=false;
    if(serial!==revision)return;
    if(!res.ok){error.textContent=message(res);return;}
    dialog.close();load();
  }
  const releaseDialog=$('#release-dialog'), history=$('#release-version'), body=$('#release-body'), saveRelease=$('#release-submit'), status=$('#release-status');
  const deployRelease=$('#release-deploy');
  const projectLink=c=>{
    const link=text('a','项目验证');
    link.href='/projects/detail?'+new URLSearchParams({team,project:c.project_id,view:'verification'});
    return link;
  };
  async function releases(app,selectedRevision){
    const serial=++revision, path='/applications/'+app.id;
    body.replaceChildren();history.replaceChildren();saveRelease.hidden=deployRelease.hidden=true;
    $('#release-title').textContent=app.name+' · 发布版本';status.textContent='正在读取版本…';
    releaseDialog.showModal();
    const [definition,latest]=await Promise.all([call('GET',path),call('GET',path+'/releases/latest')]);
    if(revision!==serial)return;
    if(!definition.ok||!latest.ok&&latest.payload?.error?.code!=='RELEASE_NOT_FOUND'){
      status.textContent=message(!definition.ok?definition:latest);return;
    }
    const current=definition.payload.data, last=latest.payload?.data?.release;
    const baseline=last?.revision||0;
    for(let i=baseline;i>0;i--)history.add(new Option('R'+i+(i===baseline?'（最新）':''),String(i)));
    if(deliveryAccess.deliver(member())&&!current.archived)history.add(new Option('生成新版本','new'));
    history.hidden=!history.length;
    if(!history.length){status.textContent='暂无发布版本。';return;}
    if(selectedRevision)history.value=String(selectedRevision);
    history.onchange=async()=>{
      const token=++revision;
      saveRelease.hidden=deployRelease.hidden=true;body.replaceChildren();status.textContent='正在读取…';
      if(!history.value){status.textContent='未找到所选版本，请刷新后重试。';return;}
      if(history.value!=='new'){
        const result=await call('GET',path+'/releases/'+history.value);
        if(token!==revision)return;
        if(!result.ok){status.textContent=message(result);return;}
        const {release,changed_components}=result.payload.data;
        status.textContent='';
        const before=release.baseline?await call('GET',path+'/releases/'+release.baseline):null;
        if(token!==revision)return;
        if(before&&!before.ok){status.textContent=message(before);return;}
        const old=new Map((before?.payload.data.release.components||[]).map(c=>[c.id,c]));
        body.append(text('p','定义 v'+release.application_version+' · '+(release.baseline?'对比 R'+release.baseline:'首次发布')+' · '+new Date(release.created_at).toLocaleString('zh-CN',{hour12:false})),text('code',release.content_hash));
        for(const c of release.components){
          const prev=old.get(c.id),row=text('section','');old.delete(c.id);
          row.append(text('strong',c.key+' · '+(!prev?'新增':changed_components.includes(c.id)?'已变更':'未变更')));
          if(prev&&prev.image!==c.image)row.append(text('small','原镜像 '+prev.image));
          row.append(text('code',c.image),text('small','模板 v'+c.template.version+' · 端口 '+c.template.port+' · 验证 #'+c.verification_id.slice(0,8)),projectLink(c));
          body.append(row);
        }
        for(const c of old.values())body.append(text('section',c.key+' · 已移除'));
        if(deliveryAccess.deliver(member())&&!current.archived){
          deployRelease.hidden=false;
          deployRelease.onclick=()=>{
            if(token!==revision||!deliveryAccess.deliver(member()))return;
            releaseDialog.close();bindings(app,release.revision);
          };
        }
        return;
      }
      const rows=[];
      for(const c of current.components){
        const row=text('section',''),select=document.createElement('select'),label=text('strong',c.key+' · 模板 v'+c.template.version+' · 端口 '+c.template.port);
        select.setAttribute('aria-label',c.key+' 制品来源');
        const prior=last?.components.find(item=>item.id===c.id&&item.project_id===c.project_id);
        const options=[];let cursor='';
        do{
          const result=await call('GET','/projects/'+c.project_id+'/artifact-origins'+(cursor?'?cursor='+encodeURIComponent(cursor):''));
          if(token!==revision)return;
          if(!result.ok){status.textContent=message(result);return;}
          const {origins,next_cursor}=result.payload.data;
          for(const item of origins){
            if(item.availability==='available'&&item.verification_status==='passed'&&!item.release_blocker&&item.latest_verification?.image){
              options.push(new Option(item.branch+' · '+item.commit_sha.slice(0,8)+' · '+item.latest_verification.image,item.id));
            }
          }
          cursor=next_cursor;
        }while(cursor);
        select.add(new Option(options.length?'请选择制品':'暂无验证通过且有效的制品',''));
        for(const option of options)select.add(option);
        select.disabled=!options.length;
        if(prior&&options.some(o=>o.value===prior.origin_id))select.value=prior.origin_id;
        rows.push({select,c,prior});row.append(label,select,projectLink(c));body.append(row);
      }
      const update=()=>{saveRelease.disabled=rows.some(r=>!r.select.value)||current.version===last?.application_version&&rows.every(r=>r.select.value===r.prior?.origin_id);};
      for(const row of rows)row.select.onchange=update;
      status.textContent=baseline?'基于 R'+baseline+' · 应用定义 v'+current.version:'首次发布 · 应用定义 v'+current.version;
      saveRelease.hidden=false;update();
      saveRelease.onclick=async()=>{
        if(token!==revision||saveRelease.disabled||!deliveryAccess.deliver(member()))return;
        const changes=rows.filter(r=>r.select.value!==r.prior?.origin_id).map(r=>({component_id:r.c.id,origin_id:r.select.value}));
        saveRelease.disabled=true;history.disabled=true;
        const result=await call('POST',path+'/releases',{application_version:current.version,baseline,changes});
        history.disabled=false;
        if(token!==revision)return;
        if(!result.ok){status.textContent=message(result);update();return;}
        releaseDialog.close();releases(app,result.payload.data.revision);
      };
    };
    history.onchange();
  }
  const bindingDialog=$('#binding-dialog'),bindingForm=$('#binding-form'),bindingChoice=$('#binding-version');
  const bindingNotice=$('#binding-status'),bindingSave=$('#binding-save'),env=$('#binding-env'),target=$('#binding-target');
  $('#binding-close').onclick=()=>{revision++;bindingDialog.close();};
  bindingDialog.oncancel=()=>{revision++;};
  const planControls=$('#plan-controls'),planRelease=$('#plan-release'),planPreview=$('#plan-preview'),planResult=$('#plan-result');
  const deployHistory=$('#deploy-history'),deployList=$('#deploy-list');
  const phases={queued:'已受理',applying:'部署中',observing:'等待副本就绪',uncertain:'结果待核对',failed:'失败',succeeded:'部署完成'};
  const eventText={ACCEPTED:'已受理',WRITE_INTENT:'准备写入',SUBMITTED:'已提交',UNCONFIRMED:'响应丢失，等待核对',REJECTED:'资源写入被拒绝',WRITE_NOT_CONFIRMED:'无法确认写入结果',WAITING_FOR_REPLICAS:'等待副本就绪',ROLLOUT_READY:'副本已就绪',ROLLOUT_TIMEOUT:'等待副本超时',IMAGE_UNAVAILABLE:'镜像不可用',RESOURCE_CHANGED:'资源已变化',AUTHORITY_CHANGED:'权限或配置已变化',INVALID_SNAPSHOT:'部署快照不一致',TARGET_UNAVAILABLE:'目标不可用',PLAN_EXPIRED:'计划过期',OWNERSHIP_CONFLICT:'资源归属冲突'};
  let deploymentTimer,historySerial=0;
  function deploymentHistory(b){
    const serial=++historySerial,page=revision;
    clearTimeout(deploymentTimer);deployHistory.hidden=!b;deployList.replaceChildren();
    if(!b)return;
    $('#binding-runtime').href='/runtime?'+new URLSearchParams({team,binding:b.id});
    const valid=()=>serial===historySerial&&page===revision&&bindingDialog.open;
    const refresh=$('#deploy-refresh');
    const update=async()=>{
      clearTimeout(deploymentTimer);if(!valid())return;
      refresh.disabled=true;
      const res=await call('GET','/bindings/'+b.id+'/deployments');
      if(!valid())return;
      refresh.disabled=false;
      if(!res.ok){deployList.textContent=message(res);return;}
      const opened=deployList.querySelector('details[open]')?.dataset.id;
      deployList.replaceChildren();
      const records=res.payload.data;
      if(!records.length){deployList.textContent='暂无部署记录。';return;}
      for(const d of records){
        const row=text('details',''),events=text('div','');row.dataset.id=d.id;
        row.append(text('summary',`#${d.generation} · ${phases[d.status]} · C${d.config_version} · ${new Date(d.created_at).toLocaleString('zh-CN',{hour12:false})}`),events);
        row.ontoggle=async()=>{
          if(!row.open)return;
          events.textContent='正在读取…';
          const res=await call('GET','/deployments/'+d.id);
          if(!valid()||!row.isConnected)return;
          if(!res.ok){events.textContent=message(res);return;}
          const {deployment,events:items}=res.payload.data;
          events.replaceChildren(text('strong','R'+deployment.snapshot.revision+' · '+deployment.reason));
          appendDeploymentIssue(events,deployment,items);
          for(const e of items)events.append(text('p',[new Date(e.created_at).toLocaleTimeString('zh-CN',{hour12:false}),e.component,e.kind,eventText[e.code]||e.code].filter(Boolean).join(' · ')));
        };
        deployList.append(row);row.open=opened===d.id;
      }
      const latest=records[0];
      if(['queued','applying','observing'].includes(latest.status))deploymentTimer=setTimeout(update,5000);
      if(latest.generation>b.generation){b.generation=latest.generation;planResult.replaceChildren();}
    };
    refresh.onclick=update;update();
  }
  function confirmDeployment(b,plan,hash,valid){
    const form=text('form','','plan-confirm'),label=text('label','部署原因','field'),reason=document.createElement('input');
    const submit=text('button','确认部署','button primary');
    const safety=document.createElement('select'),exit=document.createElement('input');
    safety.append(new Option('未确认，禁止回滚','unknown'),new Option('无迁移或已确认可逆','reversible'),new Option('含不可逆变更','irreversible'));
    exit.maxLength=512;
    reason.required=true;reason.maxLength=256;label.append(reason);form.append(field('数据迁移',safety),label);
    if(!plan.binding.generation){exit.required=true;form.append(field('首发退出方案',exit));}
    safety.disabled=exit.disabled=false;
    form.append(submit);planResult.append(form);
    const key=idempotencyKey();
    form.onsubmit=async e=>{
      e.preventDefault();
      if(!valid()||!form.isConnected||!reason.value.trim()||(exit.required&&!exit.value.trim())||submit.disabled)return;
      if(Date.now()>=Date.parse(plan.expires_at)){planResult.textContent='计划已过期，请重新预演。';return;}
      if(!window.confirm(`确认将 R${plan.revision} 部署到 ${b.environment} / ${b.namespace}？`))return;
      safety.disabled=exit.disabled=submit.disabled=reason.disabled=bindingSave.disabled=planRelease.disabled=planPreview.disabled=bindingChoice.disabled=bindingForm.inert=true;
      const result=await call('POST','/bindings/'+b.id+'/deployments',{release_id:plan.release_id,config_version:b.version,expected_generation:plan.binding.generation,expires_at:plan.expires_at,plan_hash:hash,reason:reason.value.trim(),rollback_safety:safety.value,exit_plan:exit.value.trim()},key);
      if(!valid())return;
      bindingSave.disabled=planRelease.disabled=planPreview.disabled=bindingChoice.disabled=bindingForm.inert=false;
      if(result.ok){bindingNotice.textContent='部署已受理。';planResult.replaceChildren();deploymentHistory(b);return;}
      bindingNotice.textContent=message(result);
      if(!result.status||result.status>=500){submit.disabled=false;submit.textContent='重试提交';}else planResult.replaceChildren();
    };
  }
  let planSerial=0;
  async function loadPlanChoices(app,b,selectedRevision){
    const current=++planSerial,serial=revision;
    planControls.hidden=true;planResult.replaceChildren();planRelease.replaceChildren();
    if(app.archived||!deliveryAccess.direct(member(),b))return;
    const path='/applications/'+app.id+'/releases/';
    planControls.hidden=false;planRelease.disabled=planPreview.disabled=true;
    planResult.textContent='正在读取发布版本…';
    const valid=()=>current===planSerial&&serial===revision&&deliveryAccess.direct(member(),b);
    for(const input of bindingForm.querySelectorAll('input'))input.oninput=()=>{
      if(!valid())return;
      planSerial++;planRelease.disabled=planPreview.disabled=true;
      planResult.textContent='资源配置已修改，保存后可重新预演。';
    };
    const latest=await call('GET',path+'latest');
    if(!valid())return;
    if(!latest.ok){planResult.textContent=latest.payload?.error?.code==='RELEASE_NOT_FOUND'?'暂无发布版本。':message(latest);return;}
    const last=latest.payload.data.release;
    for(let n=last.revision;n>0;n--)planRelease.add(new Option('R'+n+(n===last.revision?'（最新）':''),String(n)));
    if(selectedRevision){
      planRelease.value=String(selectedRevision);
      if(!planRelease.value){planResult.textContent='未找到所选版本，请刷新后重试。';return;}
    }
    planResult.textContent='';planRelease.disabled=planPreview.disabled=false;
    planRelease.onchange=()=>planResult.replaceChildren();
    planPreview.onclick=async()=>{
      if(!valid())return;
      planPreview.disabled=planRelease.disabled=true;
      planResult.textContent='正在核验部署计划…';
      try{
        const selected=Number(planRelease.value);
        const res=selected===last.revision?latest:await call('GET',path+selected);
        if(!valid())return;
        if(!res.ok){planResult.textContent=message(res);return;}
        const release=res.payload.data.release;
        if(release.application_version!==b.config.application_version){planResult.textContent='该发布版本与环境配置的应用定义不一致。';return;}
        const preview=await call('POST','/bindings/'+b.id+'/plan',{release_id:release.id,config_version:b.version,expected_generation:b.generation});
        if(!valid())return;
        if(!preview.ok){planResult.textContent=message(preview);return;}
        const {plan,plan_hash}=preview.payload.data;
        const r=plan.resources;
        planResult.replaceChildren(text('p',`R${plan.revision} · C${plan.binding.version} · ${plan.binding.namespace} · ${r.replicas} 副本 · ${r.cpu_milli} m / ${r.memory_mi} MiB`));
        for(const c of plan.components){
          const row=text('section','');
          row.append(text('strong',c.name+' · 端口 '+c.port),text('code',c.image));
          const actions=text('div','','plan-actions');
          for(const change of c.changes){
            const [label,color]=({create:['新增','success'],update:['更新','warning'],unchanged:['无变化','neutral'],conflict:['归属或结构冲突','danger']})[change.action];
            const fields=(change.fields||[]).map(field=>({replicas:'副本数',image:'镜像',port:'端口',cpu:'CPU',memory:'内存'})[field]||field);
            actions.append(text('span',change.kind+' · '+label+(fields.length?'（'+fields.join('、')+'）':''),'badge '+color));
          }
          row.append(actions);planResult.append(row);
        }
        const enabled=preview.payload.data.execution_enabled&&deliveryAccess.direct(member(),{...b,...plan})&&
          !plan.components.some(c=>c.changes.some(change=>change.action==='conflict'));
        planResult.append(text('small','计划有效至 '+new Date(plan.expires_at).toLocaleString('zh-CN',{hour12:false})+(enabled?'':' · 仅预演')),text('p','计划摘要 '+plan_hash));
        if(enabled)confirmDeployment(b,plan,plan_hash,valid);
      }finally{if(valid())planPreview.disabled=planRelease.disabled=false;}
    };
  }
  async function bindings(app,selectedRevision){
    const serial=++revision,path='/applications/'+app.id+'/bindings';
    const admin=!app.archived&&isAdmin();
    $('#binding-title').textContent=app.name+' · 环境绑定';
    bindingForm.hidden=bindingChoice.hidden=bindingSave.hidden=planControls.hidden=deployHistory.hidden=true;
    bindingForm.inert=bindingChoice.disabled=false;
    bindingNotice.textContent='正在读取配置…';
    if(!bindingDialog.open)bindingDialog.showModal();
    const [res,catalog]=await Promise.all([call('GET',path),admin?call('GET','/delivery'):null]);
    if(serial!==revision)return;
    if(!res.ok||catalog&&!catalog.ok){bindingNotice.textContent=message(!res.ok?res:catalog);return;}
    const items=res.payload.data,{environments=[],targets=[]}=catalog?.payload.data||{};
    const available=targets.filter(t=>t.kind==='kubernetes');
    const choices=environments.filter(e=>deliveryAccess.bindable(e)&&!items.some(b=>b.environment_id===e.id)&&available.some(t=>t.environment_id===e.id));
    bindingChoice.replaceChildren(...items.map(b=>new Option(b.environment+' · C'+b.version,b.id)));
    if(admin&&choices.length)bindingChoice.add(new Option('新增环境绑定','new'));
    if(!bindingChoice.length){
      bindingNotice.textContent=admin?'暂无可绑定的开发、测试或预发环境。':'暂无环境绑定。';
      if(admin){const link=text('a','查看环境管理','text-link');link.href='/team/environments';bindingNotice.append(link);}
      return;
    }
    bindingChoice.hidden=bindingChoice.length===1;
    if(selectedRevision){
      const eligible=items.find(b=>deliveryAccess.direct(member(),b));
      if(eligible)bindingChoice.value=eligible.id;
    }
    bindingChoice.onchange=()=>{
      const b=items.find(v=>v.id===bindingChoice.value),config=b?.config;
      const canBind=admin&&(!b||deliveryAccess.bindable(b));
      bindingNotice.textContent='';bindingForm.hidden=false;
      env.disabled=target.disabled=Boolean(b);
      const label=e=>deliveryAccess.labels[deliveryAccess.level(e)]||'权限未指定';
      env.replaceChildren(...(b?[new Option(b.environment+' · '+label(b),b.environment_id)]:choices.map(e=>new Option(e.name+' · '+label(e),e.id))));
      env.onchange=()=>{
        target.replaceChildren(...(b?[new Option(b.target+' / '+b.namespace,b.target_id)]:available.filter(t=>t.environment_id===env.value).map(t=>new Option(t.name+' / '+t.namespace,t.id))));
      };
      env.onchange();
      for(const [id,value] of [['replicas',config?.replicas??1],['cpu',config?.cpu_milli??500],['memory',config?.memory_mi??512]]){
        const input=$('#binding-'+id);input.value=value;input.disabled=!canBind;
      }
      $('#binding-meta').textContent=b?`配置 C${b.version} · 应用定义 v${config.application_version} · 目标 v${config.target_version} · ${new Date(config.created_at).toLocaleString('zh-CN',{hour12:false})}`:'应用定义 v'+app.version;
      bindingSave.hidden=!canBind;bindingSave.disabled=false;
      bindingSave.textContent=b?'保存 C'+(b.version+1):'绑定环境';
      if(selectedRevision&&b&&!deliveryAccess.direct(member(),b))bindingNotice.textContent='当前环境不允许直接部署。';
      loadPlanChoices(app,b,selectedRevision);
      deploymentHistory(b);
      bindingForm.onsubmit=async e=>{
        e.preventDefault();
        if(!canBind||!isAdmin()||bindingForm.inert||serial!==revision)return;
        const selected=available.find(t=>t.id===target.value&&t.environment_id===env.value);
        if(!selected){bindingNotice.textContent='目标已变更，请重新打开。';return;}
        bindingForm.inert=bindingChoice.disabled=bindingSave.disabled=true;
        bindingNotice.textContent='正在核对集群与命名空间…';
        const saved=await call('POST',b?'/bindings/'+b.id+'/config-versions':path,{
          application_id:app.id,application_version:app.version,expected_version:b?.version||0,
          target_id:selected.id,target_version:selected.version,environment_id:env.value,
          replicas:$('#binding-replicas').valueAsNumber,cpu_milli:$('#binding-cpu').valueAsNumber,memory_mi:$('#binding-memory').valueAsNumber
        });
        if(serial!==revision)return;
        bindingForm.inert=bindingChoice.disabled=bindingSave.disabled=false;
        if(!saved.ok){bindingNotice.textContent=message(saved);return;}
        const id=saved.payload.data.binding_id;
        await bindings(app,selectedRevision);
        if(revision!==serial+1||!bindingDialog.open||bindingForm.hidden)return;
        bindingChoice.value=id;bindingChoice.onchange();bindingNotice.textContent='已保存配置 C'+saved.payload.data.version+'。';
      };
    };
    bindingChoice.onchange();
  }
  $('#release-close').onclick=()=>{revision++;releaseDialog.close();};
  releaseDialog.oncancel=()=>{revision++;};
  $('#app-close').onclick=()=>{revision++;dialog.close();};
  $('#component-add').onclick=()=>{components.push(blank());render();};
  $('#app-create').onclick=()=>open(null);
  $('#app-archive').onclick=()=>save(true);
  $('#apps-refresh').onclick=()=>load();
  dialog.oncancel=e=>{if(form.inert)e.preventDefault();};
  version.onchange=()=>open(head,Number(version.value));
  form.onsubmit=e=>{e.preventDefault();save(false);};
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>load());
  $('#team-select').addEventListener('change',()=>{
    if(location.pathname==='/applications'&&location.search)RockNavigation.navigate('/applications',{replace:true});else load();
  });
  load();
})();
