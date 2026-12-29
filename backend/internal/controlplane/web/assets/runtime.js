'use strict';
(() => {
  const env=$('#rt-environment'), health=$('#rt-health'), search=$('#rt-search');
  const controls=$('#rt-controls'), content=$('#rt-content'), notice=$('#rt-message');
  const refresh=$('#rt-refresh'), updated=$('#rt-updated'), log=$('#rt-log'), lines=$('#rt-lines');
  const phases={queued:'已受理',applying:'部署中',observing:'等待就绪',failed:'失败',succeeded:'已完成',uncertain:'待核对'};
  const phaseColors={succeeded:'success',failed:'error',uncertain:'warning'};
  const levels={development:'开发',test:'测试',staging:'预发',production:'生产',unknown:'未指定'};
  const states={healthy:['健康','success'],progressing:['滚动中','warning'],degraded:['异常','error'],drifted:['配置漂移','error'],unknown:['未知','neutral'],not_deployed:['未部署','neutral']};
  const errors={STALE:'观测已过期',UNREACHABLE:'集群不可达或读取失败',TARGET_CHANGED:'目标或凭证已变更',IDENTITY_CHANGED:'集群身份已变更',INVALID_SNAPSHOT:'部署快照校验失败'};
  const text=(tag,value,cls='')=>{const node=document.createElement(tag);node.textContent=value;node.className=cls;return node;};
  const link=(label,path)=>{const a=text('a',label);a.href=path;return a;};
  const date=v=>v?new Date(v).toLocaleString('zh-CN',{hour12:false}):'暂无';
  const badge=value=>{const [label,color]=states[value]||states.unknown;return text('span',label,'badge '+color);};
  const error=res=>res.payload?.error?.message||'读取运行状态失败。';
  const releaseDialog=$('#rt-release'),releaseBody=$('#rt-release-body');
  const maintenanceNames={restart:'受控滚动重启',scale:'扩缩容'};
  let releaseVersion=0,attentionVersion=0,attentionTimer,releaseTimer,draft;
  const closeRelease=()=>{
    releaseVersion++;clearTimeout(releaseTimer);draft=null;
    releaseDialog.close();releaseBody.replaceChildren();
  };
  $('#rt-release-close').onclick=closeRelease;
  releaseDialog.oncancel=closeRelease;
  function maintenanceChanges(plan,fromVersion){
    const grid=table(['受影响组件','原副本数','目标副本数']);
    for(const c of plan.components)row(grid,c.name,String(plan.maintenance.before_replicas),String(plan.resources.replicas));
    const version=plan.binding.version;
    return [text('p','配置 C'+fromVersion+' → C'+version+' · 全部 '+plan.components.length+' 个组件 · 发布版本不变'),grid];
  }
  function showRelease(id,accepted=''){
    const stamp=++releaseVersion;
    $('#rt-release-title').textContent='部署详情';
    releaseBody.textContent=accepted+'正在读取…';
    releaseDialog.showModal();
    async function read(previous){
      const result=await get(team,'/deployments/'+encodeURIComponent(id));
      if(stamp!==releaseVersion)return;
      if(!result.ok){releaseBody.textContent=accepted+error(result);return;}
      const {deployment:d,events}=result.payload.data;
      const plan=d.snapshot,action=plan.maintenance?.action;
      const summary=text('strong','部署 #'+d.generation+' · R'+plan.revision+' / C'+d.config_version+' · ');
      summary.append(text('span',phases[d.status],'badge '+(phaseColors[d.status]||'neutral')));
      releaseBody.replaceChildren(summary,text('p',date(d.created_at)+' · '+d.reason));
      appendDeploymentIssue(releaseBody,d,events);
      if(action){
        $('#rt-release-title').textContent=maintenanceNames[action]+' · 部署详情';
        releaseBody.append(...maintenanceChanges(plan,d.config_version-(action==='scale'?1:0)));
      }
      if(plan.approval)releaseBody.append(text('p','预发审批 '+plan.approval.id));
      if(action||plan.approval){
        if(previous&&previous!==d.status)load(false);
        if(['queued','applying','observing'].includes(d.status))releaseTimer=setTimeout(()=>read(d.status),5000);
      }
      for(const c of plan.components){
        const section=document.createElement('section');
        section.append(text('strong',c.name+' · 端口 '+c.port),text('code',c.image));releaseBody.append(section);
      }
      for(const e of events||[])releaseBody.append(text('p',[date(e.created_at),e.component,e.kind,phases[e.status],e.code].filter(Boolean).join(' · ')));
    }
    read();
  }
  async function showSnapshot(binding,event){
    const stamp=++releaseVersion;
    $('#rt-release-title').textContent='历史观测 · 部署 #'+event.generation;
    releaseBody.textContent='正在读取…';
    releaseDialog.showModal();
    const result=await get(team,'/bindings/'+encodeURIComponent(binding)+'/events/'+encodeURIComponent(event.id));
    if(stamp!==releaseVersion)return;
    if(!result.ok){releaseBody.textContent=error(result);return;}
    const s=result.payload.data.snapshot;
    if(!s){releaseBody.textContent='本次观测无快照。';return;}
    releaseBody.replaceChildren(badge(s.health),text('p','事件时间 '+date(event.sampled_at)+' · 最后成功观测 '+date(s.last_success_at)));
    if(s.error)releaseBody.append(text('p',(errors[s.error]||'观测不可用')+(s.last_success_at?'，以下为此前最后一次成功观测。':''),'rt-warn'));
    for(const c of s.components||[]){
      const section=document.createElement('section');
      section.append(text('strong',c.name+' · 就绪 '+c.ready+' / '+c.desired),text('code',c.image));
      for(const pod of c.instances||[]){
        section.append(text('p',[pod.name,pod.node,pod.phase,pod.ready?'已就绪':'未就绪','重启 '+pod.restarts+' 次'].filter(Boolean).join(' · ')),
          text('code','UID: '+pod.uid),text('code',pod.digest||'未知摘要'));
      }
      releaseBody.append(section);
    }
  }
  const get=(team,path)=>request('运行环境','GET','/v1/teams/'+encodeURIComponent(team)+path,{teamID:team,auth:true,background:true});
  const member=()=>state.teams.find(t=>t.team_id===team);
  const admin=()=>RockRoles.has(member(),'admin');
  const manager=()=>deliveryAccess.manager(member());
  const canReview=a=>manager()&&a.effective_status==='pending'&&a.snapshot.policy.reviewer===state.user.id&&a.requested_by!==state.user.id;
  const blockers={
    PROJECT_EVIDENCE_INVALID:'项目验证证据已失效',SOURCE_NOT_SUCCEEDED:'测试部署未成功',
    SOURCE_DRIFTED:'测试环境配置漂移',SOURCE_NOT_HEALTHY:'测试环境异常或观测不可用',
    WAIT_FOR_OBSERVATION:'等待部署完成后的观测',JOINT_VERIFICATION_REQUIRED:'缺少有效的部署后联合验证',
    PRODUCTION_DISABLED:'生产执行未开放',APPROVAL_EXECUTION_DISABLED:'该目标仅支持离线审批',STAGING_CONFIG_MISMATCH:'目标版本或资源与预发绑定不一致'
  };
  const approvalStates={pending:'待审批',approved:'已批准',consumed:'已用于部署',rejected:'已拒绝',superseded:'已被替代',invalid:'已失效',expired:'已过期'};
  function approvalField(form,label,name,max){
    const field=text('label',label,'field'),input=document.createElement('textarea');
    Object.assign(input,{name,maxLength:max,rows:2,required:true});
    field.append(input);form.append(field);return input;
  }
  async function submitApproval(form,path,body,stamp){
    if(!manager()||form.inert||stamp!==releaseVersion)return;
    form.inert=true;
    const res=await request('晋级审批','POST','/v1/teams/'+encodeURIComponent(team)+path,{auth:true,teamID:team,command:true,body});
    if(stamp!==releaseVersion)return;
    form.inert=false;
    if(!res.ok){form.querySelector('[role=status]').textContent=error(res);return;}
    closeRelease();load(false);
  }
  function approvalRequest(item,data,output,stamp){
    if(!data.policy||!data.plan_hash){
      if(!data.blockers.length||data.blockers.length===1&&['PRODUCTION_DISABLED','APPROVAL_EXECUTION_DISABLED'].includes(data.blockers[0])){
        output.append(admin()?link('配置审批授权','/team/environments'):text('p','请联系团队管理员配置审批授权。'));
      }
      return;
    }
    if(!manager()||state.user.id!==data.policy.publisher||data.policy.publisher===data.policy.reviewer){output.append(text('p','仅该环境指定的发布人可提交申请。'));return;}
    const form=text('form','','rt-approval-form'),note=text('p','');
    note.setAttribute('role','status');
    const reason=approvalField(form,'申请理由','reason',256),recovery=approvalField(form,'恢复或首发退出方案','recovery',512);
    form.append(note,text('button','提交审批','button primary'));
    form.onsubmit=e=>{
      e.preventDefault();
      if(!form.isConnected)return;
      submitApproval(form,'/deployments/'+encodeURIComponent(item.deployment_id)+'/approvals',{target:data.target,plan_hash:data.plan_hash,reason:reason.value,recovery:recovery.value},stamp);
    };
    output.append(form);
  }
  function stagingControls(a,stamp){
    const p=a.snapshot,b=p.destination,selected=team;
    const active=()=>stamp===releaseVersion&&selected===team&&manager()&&state.user.id===a.requested_by;
    const preview=text('button','预演预发部署','button'),output=text('div','','rt-approval-form'),note=text('p','');
    note.setAttribute('role','status');
    const path='/v1/teams/'+encodeURIComponent(selected)+'/bindings/'+encodeURIComponent(b.id);
    const input={approval_id:a.id,release_id:p.release_id,config_version:b.version,expected_generation:b.generation};
    const options={teamID:selected,auth:true};
    preview.onclick=async()=>{
      if(!active()||preview.disabled)return;
      clearTimeout(releaseTimer);preview.disabled=true;output.replaceChildren();note.textContent='正在核对预发资源…';
      const res=await request('预发预演','POST',path+'/plan',{...options,body:input});
      if(!active())return;
      preview.disabled=false;
      if(!res.ok){note.textContent=error(res);return;}
      const {plan,plan_hash,execution_enabled}=res.payload.data;
      if(!plan_hash||plan?.approval?.id!==a.id||plan.approval.review_hash!==a.review_hash||plan.protection!=='staging'||plan.access_level!=='approval'||
        plan.binding?.id!==b.id||plan.binding.generation!==b.generation||plan.binding.version!==b.version||plan.release_id!==p.release_id||plan.config_hash!==p.config_hash){
        note.textContent='预演与审批不一致，请刷新申请。';return;
      }
      const grid=table(['组件','资源','变更']),actions={create:'创建',update:'更新',unchanged:'无变更'};
      let blocked=false;
      for(const c of plan.components){
        for(const change of c.changes){
          if(!actions[change.action])blocked=true;
          row(grid,c.name,change.kind,[actions[change.action]||'冲突',...(change.fields||[])].join(' '));
        }
      }
      output.append(grid);
      if(blocked||execution_enabled!==true){note.textContent=blocked?'集群资源冲突，无法执行。':'仅预演，未开启直接部署。';return;}
      const submit=text('button','确认发布到预发','button primary'),expires=Date.parse(plan.expires_at),key=idempotencyKey();
      const expired=()=>{submit.disabled=true;note.textContent='计划已过期，请重新预演。';};
      if(!(expires>Date.now())){expired();return;}
      note.textContent='计划有效至 '+date(plan.expires_at);
      releaseTimer=setTimeout(expired,expires-Date.now());
      output.append(submit);
      submit.onclick=async()=>{
        if(!active()||!submit.isConnected||submit.disabled)return;
        if(Date.now()>=expires){expired();return;}
        clearTimeout(releaseTimer);submit.disabled=preview.disabled=true;note.textContent='正在提交…';
        const body={...input,plan_hash,expires_at:plan.expires_at,reason:a.reason,exit_plan:a.recovery};
        const result=await request('预发部署','POST',path+'/deployments',{...options,command:true,body,key});
        if(!active())return;
        if(!result.ok){
          note.textContent=error(result);preview.disabled=false;
          if(!result.status||result.status>=500){submit.textContent='重试提交';submit.disabled=false;releaseTimer=setTimeout(expired,expires-Date.now());}
          return;
        }
        showRelease(result.payload.data.deployment_id,'预发部署已受理。');load(false);
      };
    };
    releaseBody.append(preview,output,note);
  }
  function reviewApproval(a,names){
    const stamp=++releaseVersion,p=a.snapshot;
    const person=id=>names.get(id)||id;
    $('#rt-release-title').textContent='晋级审批 · '+p.environment+' · R'+p.revision;
    releaseBody.replaceChildren(text('strong',approvalStates[a.effective_status]+' · '+[p.target_name,p.namespace].filter(Boolean).join(' / ')+' · 目标 v'+p.target.target_version),
      text('p','发布人 '+person(a.requested_by)+' · '+date(a.created_at)+' · 截止 '+date(a.expires_at)),
      text('p','审批人 '+person(p.policy.reviewer)+' · 授权 v'+a.policy_version));
    const grid=table(['资源','测试环境','拟议目标配置']);
    for(const [key,name] of [['replicas','副本数'],['cpu_milli','CPU (m)'],['memory_mi','内存 (Mi)']])row(grid,name,String(p.source[key]),String(p.target[key]));
    releaseBody.append(grid);
    for(const c of p.components)releaseBody.append(text('p',c.name),text('code',c.image));
    releaseBody.append(text('p','联合验证 '+p.verification_id),text('code',a.plan_hash),
      text('p','申请理由：'+a.reason),text('p','恢复方案：'+a.recovery));
    if(a.decided_at)releaseBody.append(text('p',person(a.decided_by)+' · '+date(a.decided_at)+' · '+a.comment));
    if(p.protection==='staging'&&p.destination){
      releaseBody.append(text('p','预发配置 C'+p.destination.version+' · 目标部署 #'+(p.destination.generation+1)));
      if(a.consumed_by){
        const detail=text('button','查看预发部署','button');detail.onclick=()=>showRelease(a.consumed_by);releaseBody.append(detail);
      }else if(a.effective_status==='approved'&&manager()&&state.user.id===a.requested_by){stagingControls(a,stamp);}
    }else releaseBody.append(text('p',p.protection==='production'?'生产执行未开放。':'该目标仅支持离线审批。','rt-warn'));
    if(canReview(a)){
      const form=text('form','','rt-approval-form'),note=text('p',''),buttons=text('div','','dialog-actions');
      note.setAttribute('role','status');
      const comment=approvalField(form,'审批意见','comment',256);
      for(const [value,label,cls] of [['reject','拒绝','danger'],['approve','批准','primary']]){
        const btn=text('button',label,'button '+cls);btn.value=value;buttons.append(btn);
      }
      form.append(note,buttons);
      form.onsubmit=e=>{
        e.preventDefault();
        if(!e.submitter||!canReview(a))return;
        submitApproval(form,'/approvals/'+encodeURIComponent(a.id)+'/decision',{decision:e.submitter.value,review_hash:a.review_hash,comment:comment.value},stamp);
      };
      releaseBody.append(form);
    }
    releaseDialog.showModal();
  }
  async function approvalHistory(panel,item){
    const selected=team;
    const res=await get(selected,'/deployments/'+encodeURIComponent(item.deployment_id)+'/approvals');
    if(!panel.isConnected||selected!==team)return;
    if(!res.ok){panel.textContent=error(res);return;}
    if(!res.payload.data.length){panel.remove();return;}
    const members=admin()?await get(selected,'/memberships'):null;
    if(!panel.isConnected||selected!==team)return;
    const names=new Map((members?.ok?members.payload.data:[]).map(m=>[m.user_id,m.display_name+' ('+m.email+')']));
    const rows=text('ol','','rt-timeline');
    for(const a of res.payload.data){
      const entry=text('li',''),open=text('button',canReview(a)?'去审批':'查看申请','ci-run-select');
      open.type='button';open.onclick=()=>reviewApproval(a,names);
      entry.append(text('time',date(a.created_at)),text('strong',a.snapshot.environment+' / '+a.snapshot.target_name),
        text('span',approvalStates[a.effective_status],'badge '+(a.effective_status==='pending'?'warning':a.effective_status==='approved'?'success':'neutral')),open);
      rows.append(entry);
    }
    panel.replaceChildren(text('h3','晋级审批'),rows);
    const params=new URLSearchParams(location.search),review=params.get('review');
    if(review&&!releaseDialog.open){
      const match=res.payload.data.find(a=>a.id===review);
      if(match){
        params.delete('review');history.replaceState(history.state,'',url(selected,Object.fromEntries(params)));
        reviewApproval(match,names);
      }
    }
  }
  async function previewPromotion(item){
    if(!manager())return;
    const stamp=++releaseVersion;
    $('#rt-release-title').textContent='晋级预演 · '+item.application+' R'+item.revision;
    releaseBody.textContent='正在读取审批目标…';
    releaseDialog.showModal();
    const [catalog,source]=await Promise.all([get(team,'/delivery'),get(team,'/deployments/'+encodeURIComponent(item.deployment_id))]);
    if(stamp!==releaseVersion)return;
    if(!catalog.ok||!source.ok){releaseBody.textContent=error(!catalog.ok?catalog:source);return;}
    const {targets,environments}=catalog.payload.data;
    const destinations=new Map(environments.filter(e=>deliveryAccess.level(e)==='approval'&&e.id!==item.environment_id).map(e=>[e.id,e.name]));
    const available=targets.filter(t=>t.kind==='kubernetes'&&destinations.has(t.environment_id));
    if(!available.length){
      releaseBody.replaceChildren(text('p','暂无审批环境 Kubernetes 目标。'));
      if(admin())releaseBody.append(link('环境管理','/team/environments'));
      return;
    }
    const app=item.application_id||source.payload.data.deployment.snapshot.binding?.application_id;
    const bindings=app&&environments.some(e=>e.protection==='staging'&&destinations.has(e.id))?await get(team,'/applications/'+encodeURIComponent(app)+'/bindings'):null;
    if(stamp!==releaseVersion)return;
    if(bindings&&!bindings.ok){releaseBody.textContent=error(bindings);return;}
    const staging=new Map((bindings?.payload.data||[]).filter(b=>b.protection==='staging'&&b.access_level==='approval').map(b=>[b.target_id,b.config]));
    const form=text('form','','rt-preview'),output=text('div',''),submit=text('button','预演','button primary');
    const select=document.createElement('select'),label=text('label','拟议审批目标');
    for(const t of available)select.add(new Option([destinations.get(t.environment_id),t.name,t.namespace].filter(Boolean).join(' / '),t.id));
    label.append(select);form.append(label);
    const fields=[['replicas','副本数',1,100],['cpu_milli','CPU (m)',10,64000],['memory_mi','内存 (Mi)',16,262144]];
    const resources=source.payload.data.deployment.snapshot.resources;
    for(const [key,title,min,max] of fields){
      const field=text('label',title),input=document.createElement('input');
      Object.assign(input,{type:'number',name:key,min,max,required:true,value:resources[key]});
      field.append(input);form.append(field);
    }
    form.append(submit);releaseBody.replaceChildren(form,output);
    select.onchange=()=>{
      const config=staging.get(select.value);
      for(const [key] of fields){
        const field=form.elements.namedItem(key);
        field.value=(config||resources)[key];field.readOnly=!!config;
      }
      output.replaceChildren();
    };
    select.onchange();
    form.oninput=()=>output.replaceChildren();
    form.onsubmit=async e=>{
      e.preventDefault();
      if(!manager()||form.inert||stamp!==releaseVersion)return;
      const target=available[select.selectedIndex];
      const body={target_id:target.id,target_version:target.version};
      for(const [key] of fields)body[key]=form.elements.namedItem(key).valueAsNumber;
      output.textContent='正在核对发布与验证记录…';form.inert=true;
      const res=await request('晋级预演','POST','/v1/teams/'+encodeURIComponent(team)+'/deployments/'+encodeURIComponent(item.deployment_id)+'/promotion-preview',{teamID:team,auth:true,command:true,body});
      if(stamp!==releaseVersion)return;
      form.inert=false;
      if(!res.ok){output.textContent=error(res);return;}
      const data=res.payload.data;
      const grid=table(['资源',item.environment+' · 当前',data.environment+' · 拟议']);
      for(const [key,title] of fields)row(grid,title,String(data.source[key]),String(data.target[key]));
      output.replaceChildren(grid,text('p','R'+data.revision+' · 镜像不变'));
      for(const c of data.components)output.append(text('code',c.image));
      if(data.blockers.length)output.append(text('p','暂不可晋级：'+data.blockers.map(k=>blockers[k]||k).join('；'),'rt-warn'));
      if(data.destination)output.append(text('p','预发配置 C'+data.destination.version+' · 目标部署 #'+(data.destination.generation+1)));
      approvalRequest(item,data,output,stamp);
    };
  }
  const url=(team,params)=>'/runtime?'+new URLSearchParams({team,...params});
  const table=labels=>{
    const grid=document.createElement('table'),header=grid.createTHead().insertRow();
    for(const label of labels)header.append(text('th',label));
    grid.createTBody();return grid;
  };
  const row=(grid,...values)=>{
    const tr=grid.tBodies[0].insertRow();
    for(const value of values)tr.insertCell().append(value);
  };
  const caption=(name,detail)=>{
    const title=text('div',name);if(detail)title.append(text('small',detail));return title;
  };
  const canMaintain=item=>item.mode==='direct'&&item.status==='succeeded'&&item.deployment_id&&item.release_id&&
    item.generation>0&&item.config_version>0&&deliveryAccess.direct(member(),item);
  function maintenanceError(res){
    const err=res.payload?.error;
    if(err?.code==='REPLICAS_MANAGED')return '副本数由 HPA 或其他控制器管理，无法执行此操作。';
    if(err?.code==='DIRECT_DISABLED')return '仅预演，未开启直接部署。';
    const message=err?.message||'维护请求失败。';
    return res.status===409?message+' 请刷新运行状态后重新预演。':message;
  }
  function matchesPlan(item,input,plan){
    const {action,replicas}=input.maintenance,b=plan?.binding,m=plan?.maintenance;
    return b?.id===item.binding_id&&b.generation===item.generation&&b.version===item.config_version+(action==='scale'?1:0)&&
      plan.release_id===item.release_id&&m?.action===action&&Number.isInteger(m.before_replicas)&&m.before_replicas>=1&&m.before_replicas<=100&&
      plan.resources?.replicas===(replicas??m.before_replicas)&&Array.isArray(plan.components)&&plan.components.length&&
      deliveryAccess.direct(member(),{...item,...plan})&&(!b.mode||b.mode==='direct')&&(!b.team_id||b.team_id===team);
  }
  function openMaintenance(item,action){
    if(!canMaintain(item))return;
    const stamp=++releaseVersion,selected=team,name=maintenanceNames[action];
    const path='/v1/teams/'+encodeURIComponent(selected)+'/bindings/'+encodeURIComponent(item.binding_id)+'/maintenance';
    const active=()=>stamp===releaseVersion&&selected===team&&selected===$('#team-select').value;
    const form=text('form','','rt-maintenance'),preview=text('button','预演','button primary');
    const output=text('div',''),note=text('p','','rt-warn');
    note.setAttribute('role','status');
    const scale=action==='scale',count=document.createElement('input');
    if(scale){
      const label=text('label','每个组件的目标副本数（1–100）','field');
      Object.assign(count,{name:'replicas',type:'number',min:1,max:100,step:1,required:true});
      label.append(count);form.append(label);
    }else form.append(text('span','滚动重启此绑定的全部组件，副本数和配置不变。'));
    form.append(preview);
    $('#rt-release-title').textContent=name+' · '+item.application;
    releaseBody.replaceChildren(text('p',item.environment+' / '+item.target+' / '+item.namespace+' · 部署 #'+item.generation+' · R'+item.revision+' / C'+item.config_version),form,output,note);
    releaseDialog.showModal();
    (scale?count:preview).focus();
    draft={item,sending:false};
    function clear(message=''){
      clearTimeout(releaseTimer);output.replaceChildren();note.textContent=message;
      count.disabled=preview.disabled=false;
      preview.classList.add('primary');
    }
    form.oninput=()=>clear();
    form.onsubmit=async e=>{
      e.preventDefault();
      if(!active()||preview.disabled||!canMaintain(item)||!form.checkValidity())return;
      const maintenance=scale?{action,replicas:count.valueAsNumber}:{action};
      const input={release_id:item.release_id,config_version:item.config_version,expected_generation:item.generation,maintenance};
      clear();count.disabled=preview.disabled=true;preview.textContent='预演中…';
      const res=await request(name+'预演','POST',path+'-plan',{teamID:selected,auth:true,body:input});
      if(!active())return;
      count.disabled=preview.disabled=false;preview.textContent='重新预演';
      if(!res.ok){clear(maintenanceError(res));return;}
      const {plan,plan_hash,execution_enabled}=res.payload?.data||{};
      if(!plan_hash||!matchesPlan(item,input,plan)){clear('计划与当前绑定不匹配，请刷新后重新预演。');return;}
      const expires=Date.parse(plan.expires_at),expired='计划已过期，请重新预演。';
      if(!(expires>Date.now())){clear(expired);return;}
      const watchExpiry=()=>setTimeout(()=>clear(expired),expires-Date.now());
      releaseTimer=watchExpiry();
      output.append(...maintenanceChanges(plan,item.config_version),text('p','新部署 #'+(item.generation+1)+' · 计划有效至 '+date(plan.expires_at)));
      if(execution_enabled!==true){note.textContent='仅预演，未开启直接部署。';return;}
      if(plan.components.some(c=>c.changes?.some(change=>change.action==='conflict'))){note.textContent='集群资源冲突，无法执行。';return;}
      preview.classList.remove('primary');
      const confirm=text('div','','rt-approval-form'),reason=approvalField(confirm,'操作原因','reason',256);
      const submit=text('button','确认'+name,'button primary');
      submit.type='button';submit.disabled=true;
      reason.oninput=()=>{submit.disabled=!reason.value.trim();};
      confirm.append(submit);output.append(confirm);reason.focus();
      const key=idempotencyKey();
      submit.onclick=async()=>{
        if(!active()||!submit.isConnected||submit.disabled||!canMaintain(item)||!reason.value.trim())return;
        if(Date.now()>=expires){clear(expired);return;}
        if(scale&&count.valueAsNumber!==maintenance.replicas){clear('副本数已变更，请重新预演。');return;}
        clearTimeout(releaseTimer);draft.sending=true;
        count.disabled=preview.disabled=reason.disabled=submit.disabled=true;
        submit.textContent='提交中…';note.textContent='';
        const body={...input,plan_hash,expires_at:plan.expires_at,reason:reason.value.trim()};
        const result=await request(name,'POST',path,{teamID:selected,auth:true,command:true,key,body});
        if(!active())return;
        draft.sending=false;
        if(!result.ok){
          note.textContent=maintenanceError(result);
          if(!result.status||result.status>=500){
            submit.textContent='重试提交';submit.disabled=false;releaseTimer=watchExpiry();
          }else{
            clear(note.textContent);
            if(result.status===409)load(false);
          }
          return;
        }
        const id=result.payload?.data?.deployment_id;
        if(!id){note.textContent='未返回部署编号，请关闭并核对部署历史。';load(false);return;}
        closeRelease();load(false);showRelease(id,name+'已受理。');
      };
    };
  }
  let version=0,logVersion=0,team='',rows=[],timer;
  for(const [key,[label]] of Object.entries(states))health.add(new Option(label,key));

  function renderList(){
    content.replaceChildren();
    const query=search.value.trim().toLowerCase(), groups=new Map();
    for(const item of rows){
      if(env.value&&item.environment_id!==env.value)continue;
      if(health.value&&item.runtime.health!==health.value)continue;
      if(query&&![item.application,item.target,item.namespace].some(s=>s?.toLowerCase().includes(query)))continue;
      if(!groups.has(item.environment_id))groups.set(item.environment_id,[]);
      groups.get(item.environment_id).push(item);
    }
    if(!groups.size){
      content.append(text('p',rows.length?'没有匹配的应用或环境。':'当前团队暂无运行环境。'));
      if(!rows.length&&admin())content.append(link('管理环境','/team/environments'));
    }
    for(const group of groups.values()){
      const section=document.createElement('section'),first=group[0],title=text('h3',first.environment);
      const bound=group.filter(x=>x.binding_id);
      title.append(text('span',levels[first.protection]||'未指定','badge'),text('span',deliveryAccess.labels[deliveryAccess.level(first)]||'权限未指定','badge'),text('small',bound.length+' 个应用'));
      section.append(title);
      if(!bound.length)section.append(text('p','暂无绑定应用。'));
      else{
        const grid=table(['应用','部署目标','发布版本','部署状态','运行健康','最后观测']);
        for(const item of bound){
          const s=item.runtime;
          row(grid,link(item.application,url(team,{binding:item.binding_id})),caption(item.target,item.namespace),
              item.revision?'R'+item.revision+' / C'+item.config_version:'暂无',phases[item.status]||'未部署',badge(s.health),
              caption(date(s.last_success_at),errors[s.error]));
        }
        section.append(grid);
      }
      content.append(section);
    }
  }

  function filters(){
    const options=new Map(rows.map(x=>[x.environment_id,x.environment]));
    const selected=env.value;
    env.replaceChildren(new Option('全部环境',''));
    for(const [id,name] of options)env.add(new Option(name,id));
    if(options.has(selected))env.value=selected;
    controls.hidden=!rows.length;renderList();
  }
  let logUID='';
  function closeLog(){logVersion++;logUID='';log.close();lines.replaceChildren();}
  $('#rt-log-close').onclick=closeLog;
  log.oncancel=closeLog;
  async function showLog(binding,pod){
    const stamp=++logVersion;
    logUID=pod.uid;
    $('#rt-log-title').textContent=pod.name+' · 最近 15 分钟 · 最多 200 行 / 64 KiB';
    lines.textContent='正在读取日志…';log.showModal();
    // Do not put log bodies in the global API debug history.
    try{
      const res=await fetch('/v1/teams/'+encodeURIComponent(team)+'/bindings/'+encodeURIComponent(binding)+'/instances/'+encodeURIComponent(pod.uid)+'/logs',{
        headers:{'X-Active-Team-Id':team,'X-Rock-CSRF':'1'},cache:'no-store'
      });
      const payload=await res.json();
      if(stamp===logVersion)lines.textContent=res.ok?(payload.data.content||'暂无日志。'):(payload.error?.message||'日志不可用。');
    }catch{if(stamp===logVersion)lines.textContent='日志读取失败。';}
  }

  const jointStates={pending:['等待执行','neutral'],running:['验证中','warning'],passed:['已通过','success'],failed:['未通过','error'],inconclusive:['未得出结论','warning'],canceled:['已取消','neutral']};
  let jointTimer;
  async function renderJoint(panel,item){
    clearTimeout(jointTimer);
    const path='/deployments/'+encodeURIComponent(item.deployment_id)+'/verifications';
    const selected=team;
    const result=await get(selected,path);
    if(!panel.isConnected||team!==selected)return;
    if(!result.ok){panel.textContent=error(result);return;}
    const {latest,valid,policy_version,blockers:reasons}=result.payload.data;
    const busy=['running','pending'].includes(latest?.status);
    const title=text('strong','部署后联合验证');
    const [label,color]=!latest?['尚未执行','neutral']:latest.status==='passed'&&!valid?['证据失效','warning']:jointStates[latest.status]||['未知','neutral'];
    const info=text('div','');
    info.append(title,text('span',label,'badge '+color));
    if(policy_version)info.append(text('small','策略 v'+policy_version));
    if(latest){
      info.append(text('small',latest.workflow_name+' · '+date(latest.finished_at||latest.created_at)));
      if(latest.expires_at)info.append(text('small','有效至 '+date(latest.expires_at)));
      if(latest.reason)info.append(text('small',latest.reason));
    }
    const note=text('small',!policy_version?'未配置此绑定的联合验证策略':reasons.map(k=>blockers[k]||k).join('；'));
    if(note.textContent)info.append(note);
    panel.replaceChildren(info);
    if(busy){
      jointTimer=setTimeout(()=>{if(panel.isConnected&&team===selected)renderJoint(panel,item);},5000);
    }else if(policy_version&&!reasons.length&&deliveryAccess.deliver(member())){
      const run=text('button',latest?'重新验证':'运行联合验证','button');
      run.type='button';
      const key=idempotencyKey();
      run.onclick=async()=>{
        run.disabled=true;
        const res=await request('部署后联合验证','POST','/v1/teams/'+encodeURIComponent(selected)+path,{teamID:selected,auth:true,command:true,key,body:{policy_version}});
        if(!panel.isConnected||team!==selected)return;
        if(res.ok){renderJoint(panel,item);return;}
        note.textContent=error(res);info.append(note);run.disabled=false;
      };
      panel.append(run);
    }
  }
  function renderDetail(item,logs,events,deployments){
    content.replaceChildren();
    const s=item.runtime;
    const heading=text('div','','rt-heading');
    heading.append(text('h2',item.environment+' / '+item.application));
    if(canMaintain(item))for(const [action,name] of Object.entries(maintenanceNames)){
      const button=text('button',name,'button');button.type='button';
      button.onclick=()=>openMaintenance(item,action);heading.append(button);
    }
    content.append(link('返回环境总览',url(team,{})),heading);
    const summary=text('div','','rt-summary');
    summary.append(badge(s.health));
    for(const [label,value] of [['目标',item.target+' / '+item.namespace],['期望版本',item.revision?'R'+item.revision+' / C'+item.config_version:'暂无'],['部署',phases[item.status]||'未部署'],['最后观测',date(s.last_success_at)]]){
      const pair=text('span',label);pair.append(text('strong',value));summary.append(pair);
    }
    summary.append(link('应用观测','/observability?'+new URLSearchParams({team,binding:item.binding_id})));
    if(item.protection==='test'&&item.deployment_id&&manager()){
      const preview=text('button','晋级预演','button');preview.type='button';
      preview.onclick=()=>previewPromotion(item);summary.append(preview);
    }
    content.append(summary);
    if(item.protection==='test'&&item.deployment_id){
      const panel=text('div','正在读取联合验证…','rt-joint');
      content.append(panel);renderJoint(panel,item);
      if(manager()){
        const approvals=document.createElement('section');
        content.append(approvals);approvalHistory(approvals,item);
      }
    }
    if(s.error)content.append(text('p',(errors[s.error]||'观测不可用')+'。上次尝试 '+date(s.last_attempt_at)+(s.last_success_at?'，以下为历史快照。':''),'rt-warn'));
    if(!s.components?.length)content.append(text('h3',item.deployment_id?'暂无实例观测':'该应用尚未部署'));
    for(const c of s.components||[]){
      const section=document.createElement('section'),title=text('h3',c.name);
      title.append(badge(s.error?'unknown':c.health),text('small','就绪 '+c.ready+' / '+c.desired));
      const image=text('div','','rt-image');image.append(text('span','期望镜像'),text('code',c.image));
      section.append(title,image);
      const grid=table(['实例 / 节点','运行摘要','实例状态','就绪','重启次数','日志']);
      for(const pod of c.instances||[]){
        const digest=text('code',pod.digest?pod.digest.slice(7,19):'未知');digest.title=pod.digest||'无镜像摘要';
        let action='未开放';
        if(logs&&deliveryAccess.deliver(member())&&!s.error&&pod.phase!=='Terminating'){
          action=text('button','查看日志','ci-run-select');action.type='button';action.onclick=()=>showLog(item.binding_id,pod);
        }
        const instance=caption(pod.name,pod.node);
        if(state.user.native_resources&&pod.uid&&item.namespace&&!s.error){
          instance.firstChild.replaceWith(link(pod.name,'/runtime/resources?'+new URLSearchParams({team,namespace:item.namespace,pod_uid:pod.uid})));
        }
        row(grid,instance,digest,pod.phase||'未知',pod.ready?'是':'否',String(pod.restarts),action);
      }
      section.append(c.instances?.length?grid:text('p','未发现归属该组件的实例。'));content.append(section);
    }
    content.append(text('h3','发布与运行时间线'));
    const history=text('ol','','rt-timeline');
    if(!events.ok)history.append(text('li',error(events)));
    if(!deployments.ok)history.append(text('li',error(deployments)));
    const entries=events.ok?[...events.payload.data]:[];
    const records=new Map();
    if(deployments.ok)for(const d of deployments.payload.data){
      records.set(d.generation,d);
      entries.push({generation:d.generation,sampled_at:d.created_at,status:'queued',reason:d.reason});
      if(d.status!=='queued')entries.push({generation:d.generation,sampled_at:d.updated_at,status:d.status});
    }
    if(s.error==='STALE'&&s.last_success_at)entries.push({generation:item.generation,health:'unknown',sampled_at:new Date(Date.parse(s.last_success_at)+90000).toISOString(),reason:'STALE'});
    entries.sort((a,b)=>Date.parse(b.sampled_at)-Date.parse(a.sampled_at));
    for(const event of entries){
      const entry=text('li','');
      const record=records.get(event.generation),id=record?.id;
      const action=maintenanceNames[record?.maintenance?.action];
      const label=text(id?'button':'span','部署 #'+event.generation+(action?' · '+action:''),id?'ci-run-select':'');
      if(id){label.type='button';label.onclick=()=>showRelease(id);}
      const status=event.status?text('span',phases[event.status],'badge '+(phaseColors[event.status]||'neutral')):badge(event.health);
      entry.append(text('time',date(event.sampled_at)),label,status,text('span',event.status?(event.reason||''):(errors[event.reason]||'')));
      if(event.has_snapshot){
        const snapshot=text('button','查看快照','ci-run-select');
        snapshot.type='button';snapshot.onclick=()=>showSnapshot(item.binding_id,event);
        entry.append(snapshot);
      }
      history.append(entry);
    }
    if(!history.children.length)history.append(text('li','暂无变化记录。'));
    content.append(history);
  }

  async function load(reset=true){
    const stamp=++version;clearTimeout(timer);clearTimeout(jointTimer);
    if(reset){
      closeRelease();closeLog();team=$('#team-select').value;rows=[];
      controls.hidden=true;env.replaceChildren();health.value=search.value='';
      content.replaceChildren();notice.textContent=updated.textContent='';
    }
    refresh.disabled=false;
    if(location.pathname!=='/runtime'||$('#runtime-page').hasAttribute('data-preview'))return;
    if(!team||!state.user||!state.teams.some(t=>t.team_id===team)){notice.textContent='请选择团队。';return;}
    const params=new URLSearchParams(location.search);
    if(params.get('team')&&params.get('team')!==team){notice.textContent='当前团队与链接不匹配。';return;}
    const binding=params.get('binding');
    const path=binding?'/bindings/'+encodeURIComponent(binding):'';
    refresh.disabled=true;
    if(reset)notice.textContent='正在读取运行状态…';
    const [result,events,deployments]=await Promise.all([get(team,path+'/runtime'),binding?get(team,path+'/events'):null,binding?get(team,path+'/deployments'):null]);
    if(stamp!==version)return;
    refresh.disabled=false;
    notice.textContent='';
    if(!result.ok){
      closeRelease();closeLog();rows=[];controls.hidden=true;content.replaceChildren();updated.textContent='';
      notice.textContent=error(result);
      if(binding)content.append(link('返回环境总览',url(team,{})));
    }else{
      updated.textContent='最近刷新 '+new Date().toLocaleTimeString('zh-CN',{hour12:false});
      if(binding){
        const {item,logs_enabled}=result.payload.data;
        if(draft&&!draft.sending&&(!canMaintain(item)||['binding_id','release_id','deployment_id','config_version','generation','access_level','protection'].some(k=>draft.item[k]!==item[k]))){
          releaseVersion++;clearTimeout(releaseTimer);draft=null;
          releaseBody.replaceChildren(text('p','绑定、部署或权限已变更，请关闭后重新预演。','rt-warn'));
        }
        if(logUID&&(!logs_enabled||item.runtime.error||!item.runtime.components?.some(c=>c.instances?.some(p=>p.uid===logUID&&p.phase!=='Terminating'))))closeLog();
        renderDetail(item,logs_enabled,events,deployments);
      }
      else{rows=result.payload.data;filters();}
    }
    timer=setTimeout(()=>load(false),30000);
  }
  env.onchange=health.onchange=search.oninput=renderList;
  refresh.onclick=()=>load(false);
  async function attention(){
    const stamp=++attentionVersion,selected=$('#team-select').value;
    const list=$('#team-runtime-list'),count=$('#team-overview-runtime-count');
    clearTimeout(attentionTimer);list.replaceChildren();count.textContent='--';
    const inbox=$('#team-review-list'),section=$('#team-review-section');
    section.hidden=true;inbox.replaceChildren();
    const current=state.teams.find(t=>t.team_id===selected);
    const reviewer=deliveryAccess.manager(current);
    if(location.pathname!=='/team/overview'||!state.user||(!reviewer&&!RockRoles.has(current,'admin')))return;
    const [res,reviews]=await Promise.all([get(selected,'/runtime'),reviewer?get(selected,'/approvals/pending'):null]);
    if(stamp!==attentionVersion||selected!==$('#team-select').value)return;
    attentionTimer=setTimeout(attention,30000);
    if(!res.ok){list.textContent=error(res);return;}
    if(reviews&&!reviews.ok){section.hidden=false;inbox.textContent=error(reviews);}
    else for(const review of reviews?.payload.data||[]){
      const source=res.payload.data.find(x=>x.binding_id===review.binding_id&&x.deployment_id===review.deployment_id);
      if(!source)continue;
      const entry=link('',url(selected,{binding:review.binding_id,review:review.id}));
      entry.className='team-overview-item';
      entry.append(caption(source.application+' · R'+source.revision+' → '+review.environment,'截止 '+date(review.expires_at)),text('span','去审批','badge warning'));
      section.hidden=false;inbox.append(entry);
    }
    const risk=x=>['failed','uncertain'].includes(x.status)?0:['drifted','degraded'].includes(x.runtime.health)?1:2;
    const issues=res.payload.data.filter(x=>x.deployment_id&&(risk(x)<2||x.runtime.health==='unknown')).sort((a,b)=>risk(a)-risk(b));
    count.textContent=String(issues.length);
    if(!issues.length)list.append(text('div',res.payload.data.some(x=>x.deployment_id)?'暂无需关注的部署。':'暂无部署记录。','team-overview-empty'));
    for(const item of issues.slice(0,5)){
      const entry=link('',url(selected,{binding:item.binding_id}));entry.className='team-overview-item';
      const info=text('div','');info.append(text('strong',item.application+' / '+item.environment),text('p',item.target+' · '+item.namespace+' · '+date(item.runtime.last_success_at)));
      entry.append(info,risk(item)===0?text('span',phases[item.status],'badge error'):badge(item.runtime.health));list.append(entry);
    }
  }
  $('#team-overview-refresh').addEventListener('click',attention);
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>{load();attention();});
  $('#team-select').addEventListener('change',()=>{
    attention();
    if(location.pathname==='/runtime'&&location.search)RockNavigation.navigate('/runtime',{replace:true});
    else load();
  });
  load();attention();
})();
