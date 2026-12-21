'use strict';
(() => {
  const deployPath='/team/deployments';
  const dialog=$('#delivery-dialog'), form=$('#delivery-form');
  let environments=[], targets=[], kind='kubernetes', editing=null, generation=0, ready=false;
  const team=()=>state.teams.find(t=>t.team_id===$('#team-select').value);
  const admin=()=>RockRoles.has(team(),'admin');
  const status=()=>$('#delivery-target-status');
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
    const list=$('#delivery-target-list');
    list.replaceChildren();
    for(const button of document.querySelectorAll('[data-deploy-kind]')){
      const active=button.dataset.deployKind===kind;
      button.classList.toggle('primary',active);button.setAttribute('aria-pressed',String(active));
    }
    const add=$('#delivery-target-add');
    add.hidden=!admin();add.disabled=!admin()||!ready||!environments.length;
    if(!ready)return;
    const items=targets.filter(t=>t.kind===kind);
    if(!items.length){
      list.textContent=!environments.length?'请先在环境管理中创建环境。':'暂无部署项';
      return;
    }
    for(const item of items){
      const row=document.createElement('article'),detail=document.createElement('div'),name=document.createElement('strong'),meta=document.createElement('p'),actions=document.createElement('div');
      row.className='project-row team-directory-entry';actions.className='team-directory-actions';name.textContent=item.name;
      const binding=environments.find(e=>e.id===item.environment_id)?.name||'';
      meta.textContent=[binding,...(kind==='compose'?['部署执行未开放']:admin()?[item.endpoint,item.namespace]:[])].filter(Boolean).join(' / ');
      detail.append(name,meta);row.append(detail);list.append(row);
      if(!admin())continue;
      actions.append(action('编辑',()=>openForm(item)));
      if(kind==='kubernetes')actions.append(action('检查连接',()=>run('POST','/targets/'+item.id+'/check',{},item.name+'：连接正常，具备创建 Secret 权限。')));
      actions.append(action('删除',()=>{
        if(confirm('删除「'+item.name+'」？'))run('DELETE','/targets/'+item.id,undefined,'已删除。');
      }));
      row.append(actions);
    }
  }
  async function load(note=''){
    const revision=++generation;
    dialog.close();
    if(location.pathname!==deployPath)return;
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
    const kube=kind==='kubernetes';
    $('#delivery-title').textContent=(item?'编辑':'创建')+(kube?' Kubernetes 部署项':' Docker Compose 部署项');
    $('#delivery-error').textContent='';
    $('#delivery-name').value=item?.name||'';
    const binding=$('#delivery-environment');
    binding.replaceChildren(...environments.map(e=>new Option(e.name,e.id)));
    binding.required=true;
    if(item)binding.value=item.environment_id;
    const fields=$('#delivery-kube-fields');fields.hidden=!kube;fields.disabled=!kube;
    $('#delivery-url').value=item?.endpoint||'';
    $('#delivery-namespace').value=item?.namespace||'default';
    $('#delivery-token').required=kube&&!item;
    $('#delivery-token').placeholder=item?'留空保留已保存的 Token':'';
    $('#delivery-ca').value=item?.ca_pem||'';
    dialog.showModal();
  }
  $('#delivery-target-add').onclick=()=>openForm();
  $('#delivery-close').onclick=()=>dialog.close();
  dialog.addEventListener('close',()=>{$('#delivery-token').value='';});
  for(const b of document.querySelectorAll('[data-deploy-kind]'))b.onclick=()=>{kind=b.dataset.deployKind;status().textContent=kind==='compose'?'Docker Compose 部署执行未开放。':'';render();};
  form.addEventListener('submit',async event=>{
    event.preventDefault();
    if(!ready||!admin()||!dialog.open)return;
    const body={name:$('#delivery-name').value.trim(),kind,environment_id:$('#delivery-environment').value,version:editing?.version||0};
    if(kind==='kubernetes')Object.assign(body,{endpoint:$('#delivery-url').value,namespace:$('#delivery-namespace').value,token:$('#delivery-token').value,ca_pem:$('#delivery-ca').value.trim()});
    const submit=form.querySelector('[type=submit]');submit.disabled=true;
    try{await run(editing?'PUT':'POST','/targets'+(editing?'/'+editing.id:''),body,'已保存。');}
    finally{submit.disabled=false;}
  });
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>load());
  $('#team-select').addEventListener('change',()=>load());
  window.RockIdentityReady.then(()=>load());
})();
