'use strict';
(() => {
  const el=(tag,value='',cls='')=>{
    const node=document.createElement(tag);
    node.textContent=value;
    if(cls)node.className=cls;
    return node;
  };
  function icon(name){
    const holder=el('span','','wb-icon');
    holder.setAttribute('aria-hidden','true');
    holder.innerHTML=ROCK_ICONS[name];
    return holder;
  }
  const link=(label,href,cls='')=>{const a=el('a',label,cls);a.href=href;return a;};
  const button=(label,action,cls='button')=>{const b=el('button',label,cls);b.type='button';b.onclick=action;return b;};
  const date=ts=>ts?new Date(ts).toLocaleString('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false}):'暂无';
  const stages={succeeded:['成功','success'],failed:['失败','error'],uncertain:['待核对','warning'],applying:['部署中','warning'],queued:['已受理','neutral'],observing:['等待就绪','warning']};
  const health={healthy:['健康','success'],progressing:['滚动中','warning'],drifted:['配置漂移','error'],unknown:['未知','neutral'],degraded:['异常','error'],not_deployed:['未部署','neutral']};
  const badge=([label,color]=health.unknown)=>el('span',label,'badge '+color);
  const dashboard=$('#wb-body'),releases=$('#wb-releases'),modal=$('#wb-detail'),record=$('#wb-record');
  const teamSelect=$('#team-select');
  let team='',revision=0,timer,dialogVersion=0,admin=false;
  const url=(path,params)=>path+'?'+new URLSearchParams({team,...params});
  const call=(path,body,key)=>request('交付工作台',body?'POST':'GET','/v1/teams/'+encodeURIComponent(team)+path,{teamID:team,auth:true,background:true,command:!!key,body,key});
  const message=res=>res.payload?.error?.message||'数据暂不可用';
  function closeDialog(){dialogVersion++;modal.close();record.replaceChildren();}
  const close=$('#wb-detail header button');
  close.append(icon('X'));close.onclick=modal.oncancel=closeDialog;
  function section(title,more,path){
    const block=el('section'),heading=el('header');
    heading.append(el('h2',title));
    if(path){const a=link(more,path);a.append(icon('ArrowUpRight'));heading.append(a);}
    block.append(heading);
    return block;
  }
  function empty(label){return el('p',label,'wb-empty');}
  function item(title,subtitle,href,symbol){
    const a=link('',href,'wb-item'),body=el('div');
    body.append(el('strong',title),el('small',subtitle));
    if(symbol)a.append(icon(symbol));
    a.append(body);
    return a;
  }
  function grid(labels){
    const table=el('table'),head=table.createTHead().insertRow();
    for(const name of labels)head.append(el('th',name));
    table.createTBody();return table;
  }
  function row(table,...values){
    const tr=table.tBodies[0].insertRow();
    for(const v of values)tr.insertCell().append(v);
  }
  function releaseTable(items,compact=false){
    if(!items.length)return empty('暂无发布记录');
    const table=grid(compact?['应用 / 环境','版本','部署结果','发起时间']:['应用','环境','版本 / 配置','动作','部署结果','发起人','发起时间','']);
    for(const d of items){
      const href=url('/releases',{deployment:d.id});
      const name=link(d.application,href,'wb-name');
      const version=el('code','R'+d.revision+' / C'+d.config_version);
      const time=el('time',date(d.created_at));
      const status=badge(stages[d.status]);
      if(compact){
        name.append(el('small',d.environment));
        row(table,name,version,status,time);
      }else{
        row(table,name,d.environment,version,d.restore_from?'回滚':'部署',status,d.actor||'未知',time,button('详情',()=>detail(d),'ci-run-select'));
      }
    }
    return table;
  }
  function renderDashboard(feed,overview,projects,pending,apps){
    const rows=overview.ok?overview.payload.data:[],bound=rows.filter(x=>x.binding_id);
    const tasks=bound.filter(x=>x.deployment_id&&(['failed','uncertain'].includes(x.status)||['degraded','unknown','drifted'].includes(x.runtime.health)));
    const body=el('div','','wb-layout'),left=el('div'),right=el('div');
    const matrix=section('环境部署','环境总览','/runtime');
    const byEnv=new Map();
    for(const r of rows){
      if(!byEnv.has(r.environment_id))byEnv.set(r.environment_id,{name:r.environment,items:[]});
      if(r.binding_id)byEnv.get(r.environment_id).items.push(r);
    }
    if(!overview.ok)matrix.append(empty(message(overview)));
    else if(!rows.length){
      const summary=el('div','','wb-setup');
      summary.append(icon('Server'),el('strong','暂无运行环境'));
      if(admin)summary.append(link('管理环境','/team/environments','button'));
      matrix.append(summary);
    }
    for(const env of byEnv.values()){
      const group=el('div','','wb-env'),bar=el('div','','wb-strip');
      const title=el('strong',env.name);
      const healthy=env.items.filter(x=>x.runtime.health==='healthy').length;
      title.append(el('small',healthy+' / '+env.items.length+' 健康'));
      group.append(title);
      for(const x of env.items){
        const a=link('',url('/runtime',{binding:x.binding_id}),'wb-service '+x.runtime.health);
        a.append(el('b',x.application),el('small',(x.revision?'R'+x.revision+' · ':'')+(health[x.runtime.health]||health.unknown)[0]));
        bar.append(a);
      }
      group.append(env.items.length?bar:link('暂无绑定应用','/applications','wb-empty'));
      matrix.append(group);
    }
    const activity=section('最近发布','发布管理','/releases');
    activity.append(feed.ok?releaseTable(feed.payload.data.slice(0,5),true):empty(message(feed)));
    const projectsBlock=section('工程动态','工程项目','/projects');
    if(!projects.ok)projectsBlock.append(empty(message(projects)));
    else{
      const list=projects.payload.data.map(p=>{
        const activity=p.activity||{};
        const event=[activity.code,activity.integration,activity.deployment].filter(Boolean).sort((a,b)=>Date.parse(b.at)-Date.parse(a.at))[0];
        return {p,event,at:Date.parse(event?.at)||0};
      }).sort((a,b)=>b.at-a.at);
      if(!list.length)projectsBlock.append(empty('暂无工程项目'));
      for(const {p,event} of list.slice(0,6)){
        const a=item(p.name,p.project_number||p.slug,url('/projects/detail',{project:p.id}),'FolderGit2');
        if(event){
          const value=el('code',event.value);
          value.title=(event===p.activity.code?'最新代码分支':event===p.activity.integration?'最新集成分支':'最新部署镜像')+' · '+event.value;
          a.append(value,el('time',date(event.at)));
        }
        else a.append(el('small',p.repository_url,'wb-url'));
        projectsBlock.append(a);
      }
    }
    if(feed.ok&&!feed.payload.data.length)left.append(projectsBlock,matrix,activity);
    else left.append(matrix,activity,projectsBlock);
    const todo=section('待处理');
    if(pending&&!pending.ok)todo.append(empty(message(pending)));
    if(!overview.ok)todo.append(empty('运行状态暂不可用'));
    const reviews=pending?.ok?pending.payload.data:[];
    for(const p of reviews){
      const x=bound.find(b=>b.binding_id===p.binding_id);
      const a=item(x?.application||p.environment,p.environment+' · 截止 '+date(p.expires_at),url('/runtime',{binding:p.binding_id,review:p.id}),'ShieldCheck');
      a.append(badge(['待审批','warning']));todo.append(a);
    }
    for(const x of tasks.slice(0,6)){
      const a=item(x.application,x.environment+' · '+x.namespace,url('/runtime',{binding:x.binding_id}),'CircleAlert');
      a.append(badge(['failed','uncertain'].includes(x.status)?stages[x.status]:health[x.runtime.health]));
      todo.append(a);
    }
    if(todo.childElementCount===1)todo.append(empty('暂无待处理事项'));
    const appList=section('应用','应用管理','/applications');
    if(!apps.ok)appList.append(empty(message(apps)));
    else{
      const items=apps.payload.data.items||[];
      if(!items.length)appList.append(empty('暂无应用'));
      for(const a of items.slice(0,6)){
        const entry=item(a.name,a.slug,url('/applications',{releases:a.id}),'Box');
        entry.append(a.archived?badge(['已归档','neutral']):el('code','v'+a.version));appList.append(entry);
      }
    }
    const shortcuts=section('常用入口');
    for(const path of ['/projects','/artifacts','/workspaces']){
      const source=$('.side-link[href="'+path+'"]');
      const a=link(source.textContent,path,'wb-shortcut');
      a.prepend(icon(source.dataset.icon));a.append(icon('ChevronRight'));shortcuts.append(a);
    }
    right.append(todo,appList,shortcuts);
    body.append(left,right);dashboard.replaceChildren(body);
  }

  async function detail(d){
    const stamp=++dialogVersion;
    $('#wb-title').textContent=d.application+' · '+d.environment+' #'+d.generation;
    record.textContent='读取部署快照…';modal.showModal();
    const path='/bindings/'+encodeURIComponent(d.binding_id);
    const result=await call('/deployments/'+encodeURIComponent(d.id));
    if(stamp!==dialogVersion)return;
    if(!result.ok){record.textContent=message(result);return;}
    const {deployment:entry,events}=result.payload.data;
    const p=entry.snapshot;
    const summary=el('div','','wb-row');
    summary.append(badge(stages[entry.status]),el('strong','R'+p.revision+' / C'+entry.config_version),el('span',d.actor+' · '+date(entry.created_at)),link('运行详情',url('/runtime',{binding:d.binding_id})));
    record.replaceChildren(summary,el('p','发布原因 · '+entry.reason));
    appendDeploymentIssue(record,entry,events);
    record.append(el('p','迁移状态 · '+({reversible:'可逆',irreversible:'不可逆'}[entry.rollback_safety]||'未确认')));
    if(entry.exit_plan)record.append(el('p','首发退出方案 · '+entry.exit_plan));
    if(entry.restore_from)record.append(el('p','恢复来源 · '+entry.restore_from));
    const latest=d.current_generation===entry.generation;
    let current;
    if(!latest){
      const head=await call(path+'/deployments');
      if(stamp!==dialogVersion)return;
      const recent=head.ok&&head.payload.data[0];
      if(recent&&recent.generation===d.current_generation){
        const response=await call('/deployments/'+encodeURIComponent(recent.id));
        if(stamp!==dialogVersion)return;
        if(response.ok)current=response.payload.data.deployment;
      }
    }
    const before=current?.snapshot;
    if(!latest&&!before)record.append(empty('当前代次已变化或暂不可用，请刷新发布记录。'));
    const diff=grid(before?['资源 / 组件','最新部署 R'+before.revision+' / C'+current.config_version,'历史部署 R'+p.revision+' / C'+entry.config_version]:['资源 / 组件','部署配置']);
    const compare=(name,value,old)=>{
      if(!before)return row(diff,name,old);
      row(diff,name,value,old);
      if(value!==old)diff.tBodies[0].lastChild.classList.add('wb-diff');
    };
    for(const [name,key] of [['副本数','replicas'],['CPU (m)','cpu_milli'],['内存 (Mi)','memory_mi']])compare(name,String(before?.resources[key]),String(p.resources[key]));
    const images=plan=>new Map((plan?.components||[]).map(c=>[c.name,c.image]));
    const from=images(before),to=images(p);
    for(const name of new Set([...from.keys(),...to.keys()]))compare(name,from.get(name)||'无',to.get(name)||'无');
    record.append(diff);
    for(const e of events||[])record.append(el('small',[date(e.created_at),e.component,e.kind,e.code].filter(Boolean).join(' · ')));
    const member=selectedMembership();
    if(!before||entry.status!=='succeeded'||!deliveryAccess.deliver(member))return;
    // The frozen deployment snapshot may predate a change to environment permissions.
    const runtime=await call('/runtime');
    if(stamp!==dialogVersion||!runtime.ok)return;
    const environment=runtime.payload.data.find(item=>item.binding_id===d.binding_id);
    if(!deliveryAccess.direct(member,environment))return;
    const area=el('div','','wb-recovery');
    const input={restore_from:d.id,release_id:d.release_id,config_version:d.current_version,expected_generation:d.current_generation};
    const preview=button('预演回滚',async()=>{
      preview.disabled=true;area.textContent='正在核对历史版本、目标资源和验证记录…';
      const result=await call(path+'/plan',input);
      if(stamp!==dialogVersion)return;
      preview.disabled=false;
      if(!result.ok){area.textContent=message(result);return;}
      const {plan,execution_enabled,plan_hash}=result.payload.data;
      if(!deliveryAccess.direct(selectedMembership(),{...environment,...plan})){
        area.textContent='当前环境不允许直接回滚。';return;
      }
      area.replaceChildren(el('strong','恢复至 R'+plan.revision+' · 新部署 #'+(d.current_generation+1)+' / C'+plan.binding.version));
      const conflict=plan.components.some(c=>c.changes.some(change=>change.action==='conflict'));
      for(const c of plan.components)area.append(el('p',c.name+' · '+c.changes.map(change=>change.kind+' '+change.action).join(' / ')));
      if(conflict||!execution_enabled){area.append(el('p',conflict?'集群资源冲突，无法恢复。':'仅预演，未开启直接部署。'));return;}
      const form=el('form','','wb-row'),reason=el('input'),submit=el('button','确认回滚','button primary'),note=el('p');
      Object.assign(reason,{placeholder:'回滚原因',required:true,maxLength:256});
      reason.setAttribute('aria-label','回滚原因');
      const key=idempotencyKey();
      form.append(reason,submit);area.append(form,note);
      form.onsubmit=async e=>{
        e.preventDefault();
        if(!form.isConnected||submit.disabled||!reason.value.trim())return;
        if(Date.now()>=Date.parse(plan.expires_at)){note.textContent='计划已过期，请重新预演。';return;}
        if(!confirm('确认将 '+d.application+' 在 '+d.environment+' 恢复到 R'+plan.revision+'？'))return;
        submit.disabled=preview.disabled=reason.disabled=true;
        const res=await call(path+'/rollbacks',{...input,plan_hash,expires_at:plan.expires_at,reason:reason.value.trim()},key);
        if(stamp!==dialogVersion)return;
        if(!res.ok){
          note.textContent=message(res);
          if(!res.status||res.status>=500){submit.disabled=false;submit.textContent='重试提交';}
          else preview.disabled=false;
          return;
        }
        closeDialog();RockNavigation.navigate('/runtime',{search:'?'+new URLSearchParams({team,binding:d.binding_id})});
      };
    });
    record.append(preview,area);
  }
  function renderReleases(feed,params){
    if(!feed.ok){releases.replaceChildren(empty(message(feed)));return;}
    const items=feed.payload.data;
    const filters=el('div','','wb-row'),search=el('input'),env=el('select'),phase=el('select'),list=el('div');
    search.type='search';search.placeholder='搜索应用或发起人';search.setAttribute('aria-label',search.placeholder);
    env.setAttribute('aria-label','环境');phase.setAttribute('aria-label','部署结果');
    env.add(new Option('全部环境',''));phase.add(new Option('全部结果',''));
    for(const name of new Set(items.map(x=>x.environment)))env.add(new Option(name,name));
    for(const [key,[label]] of Object.entries(stages))phase.add(new Option(label,key));
    filters.append(search,env,phase,link('应用管理','/applications','button'));
    releases.replaceChildren(filters,list);
    const update=()=>{
      const q=search.value.trim().toLowerCase();
      const rows=items.filter(d=>(!env.value||d.environment===env.value)&&(!phase.value||phase.value===d.status)&&(d.application+' '+d.actor).toLowerCase().includes(q));
      list.replaceChildren(rows.length?releaseTable(rows):empty(items.length?'没有匹配的发布记录':'暂无发布记录'));
      if(items.length===100)list.append(empty('仅显示团队最近 100 条发布。'));
    };
    search.oninput=env.onchange=phase.onchange=update;update();
    const selected=items.find(x=>x.id===params.get('deployment'));
    if(selected){
      history.replaceState(history.state,'',url('/releases',{}));
      detail(selected);
    }
  }
  async function load(reset=true){
    const stamp=++revision;
    clearTimeout(timer);
    if(reset){closeDialog();dashboard.replaceChildren();releases.replaceChildren();}
    const path=location.pathname;
    if(!['/workbench','/releases'].includes(path))return;
    const home=path==='/workbench',body=home?dashboard:releases;
    const clock=body.parentNode.querySelector('time'),refresh=body.parentNode.querySelector('button');
    team=teamSelect.value;
    const member=state.teams.find(m=>m.team_id===team);
    const params=new URLSearchParams(location.search);
    if(reset)clock.textContent='';
    refresh.disabled=false;
    if(!member||!state.user){
      if(!state.user)return;
      const welcome=el('div','','wb-chooser');
      welcome.append(el('h2',state.teams.length?'选择团队':'暂无可用团队'));
      for(const group of state.teams){
        const select=button(group.name,()=>{
          teamSelect.value=group.team_id;teamSelect.dispatchEvent(new Event('change',{bubbles:true}));
        },'wb-choice');
        select.prepend(icon('Users'));select.append(el('small',RockRoles.labels(group)),icon('ChevronRight'));welcome.append(select);
      }
      body.replaceChildren(welcome);return;
    }
    if(params.has('team')&&params.get('team')!==team){body.textContent='当前团队与链接不匹配。';return;}
    admin=RockRoles.has(member,'admin');
    refresh.disabled=true;
    if(reset)body.textContent='读取中…';
    const results=await Promise.all([call('/deployments'),...(home?[call('/runtime'),call('/projects'),RockRoles.has(member,'release_manager')?call('/approvals/pending'):null,call('/applications')]:[])]);
    if(stamp!==revision)return;
    refresh.disabled=false;clock.textContent='更新于 '+new Date().toLocaleTimeString('zh-CN',{hour12:false});
    if(home){renderDashboard(...results);timer=setTimeout(()=>load(false),30000);}
    else renderReleases(results[0],params);
  }
  for(const btn of document.querySelectorAll('.wb-heading button')){
    btn.append(icon('RefreshCw'));btn.onclick=()=>load(false);
  }
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>load());
  teamSelect.addEventListener('change',()=>{
    if(['/workbench','/releases'].includes(location.pathname)&&location.search)RockNavigation.navigate(location.pathname,{replace:true});
    else load();
  });
  load();
})();
