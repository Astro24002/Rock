'use strict';
(() => {
  const envPath='/team/environments', deployPath='/team/deployments';
  const dialog=$('#delivery-dialog'), form=$('#delivery-form');
  const policyDialog=$('#policy-dialog'),policyForm=$('#policy-form');
  const stage=$('#delivery-protection'),stageField=$('#delivery-protection-field');
  const access=document.createElement('select'),accessField=document.createElement('label');
  stageField.firstChild.textContent='环境阶段';
  accessField.className='field';accessField.id='delivery-access-level-field';
  access.id='delivery-access-level';access.name='access_level';access.required=true;
  for(const [key,label] of Object.entries(deliveryAccess.labels))access.add(new Option(label,key));
  accessField.append('访问级别',access);stageField.after(accessField);
  function syncAccess(){
    const production=stage.value==='production';
    if(production&&!access.disabled){access.dataset.previous=access.value;access.value='approval';}
    if(!production&&access.disabled)access.value=access.dataset.previous||'normal';
    access.disabled=production;
  }
  stage.addEventListener('change',syncAccess);
  let policySerial=0;
  function closePolicy(){policySerial++;policyDialog.close();policyForm.onsubmit=null;}
  $('#policy-cancel').onclick=closePolicy;
  policyDialog.oncancel=closePolicy;
  async function openPolicy(env){
    if(!admin()||deliveryAccess.level(env)!=='approval')return;
    const serial=++policySerial,tid=team().team_id,path='/environments/'+env.id+'/approval-policy';
    const feedback=$('#policy-feedback'),save=$('#policy-save'),disable=$('#policy-disable');
    const publisher=$('#policy-publisher'),reviewer=$('#policy-reviewer');
    $('#policy-title').textContent=env.name+' · 审批授权';
    publisher.replaceChildren();reviewer.replaceChildren();save.disabled=true;disable.hidden=true;
    feedback.textContent='正在读取授权…';policyDialog.showModal();
    const [config,members]=await Promise.all([api('GET',path),request('审批人员','GET','/v1/teams/'+tid+'/memberships',{teamID:tid,auth:true,background:true})]);
    if(serial!==policySerial||tid!==team()?.team_id)return;
    if(!config.ok||!members.ok){feedback.textContent='读取审批授权失败';return;}
    const p=config.payload.data;
    const managers=members.payload.data.filter(m=>deliveryAccess.manager(m)&&m.status==='active'&&(!m.expires_at||Date.parse(m.expires_at)>Date.now())&&(!m.effective_at||Date.parse(m.effective_at)<=Date.now()));
    for(const [field,key] of [[publisher,'publisher'],[reviewer,'reviewer']]){
      field.add(new Option('选择发布负责人',''));
      for(const m of managers)field.add(new Option(m.display_name+' · '+m.email,m.user_id));
      if(managers.some(m=>m.user_id===p[key]&&m.id===p[key+'_membership']))field.value=p[key];
    }
    const validate=()=>{
      for(const opt of reviewer.options)opt.disabled=!!publisher.value&&publisher.value===opt.value;
      if(publisher.value===reviewer.value)reviewer.value='';
      save.disabled=!publisher.value||!reviewer.value||publisher.value===p.publisher&&reviewer.value===p.reviewer&&managers.some(m=>m.id===p.publisher_membership&&m.version===p.publisher_version)&&managers.some(m=>m.id===p.reviewer_membership&&m.version===p.reviewer_version);
    };
    publisher.onchange=reviewer.onchange=validate;validate();
    disable.hidden=!p.version||p.publisher===p.reviewer;disable.disabled=false;
    const stale=p.version&&!disable.hidden&&(!publisher.value||!reviewer.value||!save.disabled);
    feedback.textContent=stale?'成员角色已变更，请重新保存审批授权。':managers.length<2?'需要两名有效的发布负责人。':!p.version||disable.hidden?'尚未启用授权。':'授权 v'+p.version+' · 变更授权将使已有审批失效。';
    async function update(body){
      if(!admin()||policyForm.inert||serial!==policySerial||tid!==team()?.team_id)return;
      policyForm.inert=true;
      const res=await api('PUT',path,{...body,version:p.version});
      if(serial!==policySerial)return;
      policyForm.inert=false;
      if(!res.ok){feedback.textContent=res.payload?.error?.message||'保存失败';return;}
      closePolicy();load(body.disable?'审批授权已停用。':'审批授权已保存。');
    }
    policyForm.onsubmit=e=>{e.preventDefault();validate();if(!save.disabled)update({publisher:publisher.value,reviewer:reviewer.value});};
    disable.onclick=()=>{if(confirm('停用授权并使此环境已有审批失效？'))update({disable:true});};
  }
  let environments=[], targets=[], kind='kubernetes', editing=null, generation=0, ready=false;
  const isEnv=()=>location.pathname===envPath;
  const team=()=>state.teams.find(t=>t.team_id===$('#team-select').value);
  const admin=()=>RockRoles.has(team(),'admin');
  const status=()=>$(isEnv()?'#delivery-env-status':'#delivery-target-status');
  const api=(method,path,body)=>request('团队部署管理',method,'/v1/teams/'+encodeURIComponent(team().team_id)+'/delivery'+path,
    {auth:true,teamID:team().team_id,background:method==='GET',command:method!=='GET',body});
  function action(text,handler){
    const button=document.createElement('button');
    button.className='button';button.type='button';button.textContent=text;button.onclick=handler;
    return button;
  }
  async function run(method,path,body,success){
    if(!admin()||!ready)return;
    const revision=generation;
    const result=await api(method,path,body);
    if(revision!==generation)return;
    if(!result.ok){(dialog.open?$('#delivery-error'):status()).textContent=result.payload?.error?.message||'操作失败';return;}
    dialog.close();
    await load(success);
  }
  function render(){
    const env=isEnv(),list=$(env?'#delivery-env-list':'#delivery-target-list');
    list.replaceChildren();
    for(const button of document.querySelectorAll('[data-deploy-kind]')){
      const active=button.dataset.deployKind===kind;
      button.classList.toggle('primary',active);button.setAttribute('aria-pressed',String(active));
    }
    const add=$(env?'#delivery-env-add':'#delivery-target-add');
    add.hidden=!admin();add.disabled=!admin()||!ready||(!env&&!environments.length);
    if(!ready)return;
    const items=env?environments:targets.filter(t=>t.kind===kind);
    if(!items.length){
      list.textContent=env?'暂无环境':!environments.length?'请先在环境管理中创建环境。':'暂无部署项';
      return;
    }
    for(const item of items){
      const row=document.createElement('article'),detail=document.createElement('div'),name=document.createElement('strong'),meta=document.createElement('p'),actions=document.createElement('div');
      row.className='project-row team-directory-entry';actions.className='team-directory-actions';name.textContent=item.name;
      if(env)meta.textContent=({development:'开发',test:'测试',staging:'预发',production:'生产'}[item.protection]||'未指定')+' · '+(deliveryAccess.labels[deliveryAccess.level(item)]||'权限未指定')+' · '+targets.filter(t=>t.environment_id===item.id).length+' 个部署项';
      else{
        const binding=environments.find(e=>e.id===item.environment_id)?.name||'';
        meta.textContent=[binding,...(kind==='compose'?['部署执行未开放']:admin()?[item.endpoint,item.namespace]:[])].filter(Boolean).join(' / ');
      }
      detail.append(name,meta);row.append(detail);list.append(row);
      if(!admin())continue;
      actions.append(action('编辑',()=>openForm(item)));
      if(env&&deliveryAccess.level(item)==='approval')actions.append(action(item.protection==='production'?'生产审批':'审批授权',()=>openPolicy(item)));
      if(!env&&kind==='kubernetes')actions.append(action('检查连接',()=>run('POST','/targets/'+item.id+'/check',{},item.name+'：连接正常，具备创建 Secret 权限。')));
      actions.append(action('删除',()=>{
        if(confirm('删除「'+item.name+'」？'))run('DELETE',(env?'/environments/':'/targets/')+item.id,undefined,'已删除。');
      }));
      row.append(actions);
    }
  }
  async function load(note=''){
    const revision=++generation;
    closePolicy();policyForm.inert=false;
    dialog.close();
    if(![envPath,deployPath].includes(location.pathname))return;
    ready=false;render();
    if(!admin()&&!deliveryAccess.manager(team())){status().textContent='请选择有管理或发布权限的团队。';return;}
    status().textContent='正在读取…';
    const result=await api('GET','');
    if(revision!==generation)return;
    if(!result.ok){status().textContent=result.payload?.error?.message||'读取失败';return;}
    ({environments,targets}=result.payload.data);
    ready=true;status().textContent=note;render();
  }
  function openForm(item=null){
    if(!ready||!admin())return;
    editing=item;form.reset();
    const env=isEnv(),kube=!env&&kind==='kubernetes';
    $('#delivery-title').textContent=(item?'编辑':'创建')+(env?'环境':kube?' Kubernetes 部署项':' Docker Compose 部署项');
    $('#delivery-error').textContent='';
    $('#delivery-name').value=item?.name||'';
    stageField.hidden=accessField.hidden=!env;
    stage.value=item?.protection||'unknown';
    stage.disabled=!env||item?.protection==='production';
    access.disabled=!env;access.value=item?.access_level||'normal';
    if(env)syncAccess();
    if(env)$('#delivery-name').setAttribute('list','delivery-env-examples');else $('#delivery-name').removeAttribute('list');
    $('#delivery-binding').hidden=env;
    const binding=$('#delivery-environment');
    binding.replaceChildren(...environments.map(e=>new Option(e.name,e.id)));
    binding.required=!env;binding.disabled=env;
    if(item&&!env)binding.value=item.environment_id;
    const fields=$('#delivery-kube-fields');fields.hidden=!kube;fields.disabled=!kube;
    $('#delivery-url').value=item?.endpoint||'';
    $('#delivery-namespace').value=item?.namespace||'default';
    $('#delivery-token').required=kube&&!item;
    $('#delivery-token').placeholder=item?'留空保留已保存的 Token':'';
    $('#delivery-ca').value=item?.ca_pem||'';
    dialog.showModal();
  }
  $('#delivery-env-add').onclick=()=>openForm();
  $('#delivery-target-add').onclick=()=>openForm();
  $('#delivery-close').onclick=()=>dialog.close();
  dialog.addEventListener('close',()=>{$('#delivery-token').value='';});
  for(const b of document.querySelectorAll('[data-deploy-kind]'))b.onclick=()=>{kind=b.dataset.deployKind;status().textContent=kind==='compose'?'Docker Compose 部署执行未开放。':'';render();};
  form.addEventListener('submit',async event=>{
    event.preventDefault();
    if(!ready||!admin()||!dialog.open)return;
    const env=isEnv(),body={name:$('#delivery-name').value.trim()};
    if(env){body.protection=stage.value;body.access_level=stage.value==='production'?'approval':access.value;}
    if(!env){
      Object.assign(body,{kind,environment_id:$('#delivery-environment').value,version:editing?.version||0});
      if(kind==='kubernetes')Object.assign(body,{endpoint:$('#delivery-url').value,namespace:$('#delivery-namespace').value,token:$('#delivery-token').value,ca_pem:$('#delivery-ca').value.trim()});
    }
    const submit=form.querySelector('[type=submit]');submit.disabled=true;
    try{await run(editing?'PUT':'POST',(env?'/environments':'/targets')+(editing?'/'+editing.id:''),body,'已保存。');}
    finally{submit.disabled=false;}
  });
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>load());
  $('#team-select').addEventListener('change',()=>load());
  window.RockIdentityReady.then(()=>load());
})();
