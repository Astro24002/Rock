'use strict';
(() => {
  let generation=0,busy=false,identityKey='';
  const allowed=()=>Boolean(state.user?.platform_admin), dialog=$('#deployment-key-dialog');
  function feedback(selector,message,error=false){const box=$(selector);box.hidden=!message;box.className='inline-feedback '+(error?'error':'success');box.textContent=message;}
  function message(result){return {CREDENTIALS_UNAVAILABLE:'密钥加密服务未配置。',DEPLOYMENT_KEY_NOT_FOUND:'密钥不存在或已撤销。',INVALID_COMMAND:'请检查密钥名称。'}[result.payload?.error?.code]||authMessage(result);}
  function controls(){for(const selector of ['#refresh-deployment-keys','#open-deployment-key','#create-deployment-key','#close-deployment-key'])$(selector).disabled=!allowed()||busy;for(const button of document.querySelectorAll('[data-revoke-deployment-key]'))button.disabled=!allowed()||busy;}
  function render(values){
    const list=$('#deployment-key-list');list.replaceChildren();
    if(!values.length){list.textContent='暂无 Deployment Key。';return;}
    for(const value of values){
      const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),meta=document.createElement('div'),fingerprint=document.createElement('span'),date=document.createElement('span'),publicRow=document.createElement('div'),publicKey=document.createElement('textarea'),actions=document.createElement('div'),copy=document.createElement('button');
      row.className='project-row deployment-key-row';row.dataset.deploymentKey=value.id;heading.className='project-row-heading';name.textContent=value.name;status.className='badge '+(value.status==='active'?'success':'neutral');status.textContent=value.status==='active'?'有效':'已撤销';heading.append(name,status);
      meta.className='deployment-key-meta';fingerprint.textContent=value.fingerprint;date.textContent='创建于 '+new Date(value.created_at).toLocaleString('zh-CN');meta.append(fingerprint,date);
      publicRow.className='deployment-key-public';publicKey.readOnly=true;publicKey.rows=2;publicKey.value=value.public_key;publicKey.setAttribute('aria-label',value.name+' 的公钥');actions.className='deployment-key-actions';copy.className='button';copy.type='button';copy.textContent='复制公钥';copy.addEventListener('click',async()=>{try{await navigator.clipboard.writeText(value.public_key);feedback('#deployment-key-feedback','公钥已复制。');}catch{publicKey.focus();publicKey.select();feedback('#deployment-key-feedback','无法访问剪贴板，请手动复制选中的公钥。',true);}});actions.append(copy);
      if(value.status==='active'){const revoke=document.createElement('button');revoke.className='button danger';revoke.type='button';revoke.dataset.revokeDeploymentKey=value.id;revoke.textContent='撤销';revoke.disabled=busy;revoke.addEventListener('click',async()=>{if(busy||!confirm('撤销后平台将删除该私钥密文。请同时从各仓库移除此公钥。此操作不可恢复，确认撤销？'))return;await mutate(()=>request('撤销 Deployment Key','POST','/v1/admin/deployment-keys/'+encodeURIComponent(value.id)+'/revoke',{auth:true,command:true,body:{}}),'密钥已撤销，请从各仓库移除公钥。');});actions.append(revoke);}
      publicRow.append(publicKey,actions);row.append(heading,meta,publicRow);list.append(row);
    }
  }
  async function load(){if(!allowed()||location.pathname!=='/admin/settings/integrations')return;const key=state.authKey,serial=++generation;const result=await request('Deployment Key 列表','GET','/v1/admin/deployment-keys',{auth:true});if(serial!==generation||key!==state.authKey||!allowed()||location.pathname!=='/admin/settings/integrations')return;if(!result.ok){feedback('#deployment-key-feedback',message(result),true);return;}render(result.payload.data);}
  async function mutate(action,success){if(busy||!allowed())return;const key=state.authKey;busy=true;controls();try{const result=await action();if(key!==state.authKey||!allowed())return;if(!result.ok){feedback(dialog.open?'#deployment-key-dialog-feedback':'#deployment-key-feedback',message(result),true);return;}if(dialog.open)dialog.close();feedback('#deployment-key-feedback',success);await load();}finally{busy=false;controls();}}
  $('#refresh-deployment-keys').addEventListener('click',load);
  $('#open-deployment-key').addEventListener('click',()=>{if(allowed()&&!busy){feedback('#deployment-key-dialog-feedback','');dialog.showModal();}});
  $('#close-deployment-key').addEventListener('click',()=>{if(!busy)dialog.close();});dialog.addEventListener('cancel',event=>{if(busy)event.preventDefault();});dialog.addEventListener('close',()=>{$('#deployment-key-form').reset();feedback('#deployment-key-dialog-feedback','');});
  $('#deployment-key-form').addEventListener('submit',event=>{event.preventDefault();const name=$('#deployment-key-name').value.trim();if(name)mutate(()=>request('生成 Deployment Key','POST','/v1/admin/deployment-keys',{auth:true,command:true,body:{name}}),'密钥已生成。');});
  function identityChanged(){if(identityKey!==state.authKey||!allowed()){identityKey=state.authKey;generation++;$('#deployment-key-list').replaceChildren();feedback('#deployment-key-feedback','');if(dialog.open)dialog.close();}controls();load();}
  document.addEventListener('rock-identity',identityChanged);document.addEventListener('rock-navigation',()=>{if(location.pathname!=='/admin/settings/integrations'){generation++;if(dialog.open)dialog.close();}else load();});controls();window.RockIdentityReady.then(identityChanged);
})();
