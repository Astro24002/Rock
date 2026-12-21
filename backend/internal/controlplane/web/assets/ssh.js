'use strict';

function sshKeyFeedback(message,error=false){const box=$('#ssh-key-feedback');box.textContent=message;box.className='inline-feedback '+(error?'error':'success');box.hidden=!message;if(error)box.focus();}
async function loadSSHKeys(){
  const token=state.authKey;$('#refresh-ssh-keys').disabled=!token;$('#register-ssh-key').disabled=!token;
  const list=$('#ssh-keys-list');list.replaceChildren();
  if(!token||!state.user){list.textContent='连接身份后查询公钥。';$('#ssh-connection-dialog').close();$('#ssh-connection-content').replaceChildren();$('#ssh-key-public').value='';return;}
  list.setAttribute('aria-busy','true');
  const result=await request('我的 SSH 公钥','GET','/v1/me/ssh-keys',{auth:true});
  if(state.authKey!==token)return;list.removeAttribute('aria-busy');
  if(!result.ok){list.textContent=authMessage(result);return;}
  if(!result.payload.data.length){list.textContent='尚未登记 SSH 公钥。';return;}
  for(const key of result.payload.data){
    const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),fingerprint=document.createElement('p');
    row.className='project-row';heading.className='project-row-heading';name.textContent=key.name;status.className='badge '+(key.status==='active'?'success':'neutral');status.textContent=key.status==='active'?'有效':'已撤销';heading.append(name,status);fingerprint.className='mono';fingerprint.textContent=key.fingerprint;row.append(heading,fingerprint);
    if(key.status==='active'){const revoke=document.createElement('button');revoke.type='button';revoke.className='button';revoke.textContent='撤销公钥';revoke.dataset.revokeSshKey=key.id;row.append(revoke);}list.append(row);
  }
}
$('#ssh-key-form').addEventListener('submit',async event=>{
  event.preventDefault();const form=event.currentTarget,button=$('#register-ssh-key'),token=state.authKey;
  if(!token)return;button.disabled=true;button.setAttribute('aria-busy','true');
  try{const data=new FormData(form),result=await request('登记 SSH 公钥','POST','/v1/me/ssh-keys',{auth:true,command:true,body:{name:data.get('name'),public_key:data.get('public_key')}});
    if(state.authKey!==token)return;if(!result.ok){sshKeyFeedback(result.payload?.error?.code==='SSH_KEY_ALREADY_EXISTS'?'此公钥已登记，请使用新的公钥。':result.payload?.error?.code==='INVALID_COMMAND'?'请输入单个有效的 SSH 公钥。':authMessage(result),true);return;}
    form.reset();sshKeyFeedback('公钥已登记。Operation ID: '+result.item.operationID);await loadSSHKeys();
  }finally{button.disabled=!state.authKey;button.removeAttribute('aria-busy');}
});
$('#ssh-keys-list').addEventListener('click',async event=>{
  const button=event.target.closest('[data-revoke-ssh-key]');if(!button||!confirm('撤销此公钥？使用它的 SSH 连接将断开。'))return;
  const token=state.authKey;button.disabled=true;
  const result=await request('撤销 SSH 公钥','POST','/v1/me/ssh-keys/'+button.dataset.revokeSshKey+'/revoke',{auth:true,command:true,body:{}});
  if(state.authKey!==token)return;if(!result.ok){sshKeyFeedback(authMessage(result),true);button.disabled=false;return;}sshKeyFeedback('公钥已撤销。Operation ID: '+result.item.operationID);await loadSSHKeys();
});
function sshDownload(label,name,text){const button=document.createElement('button');button.type='button';button.className='button';button.textContent=label;button.addEventListener('click',()=>{const url=URL.createObjectURL(new Blob([text],{type:'application/octet-stream'})),a=document.createElement('a');a.href=url;a.download=name;a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);});return button;}
$('#workspaces-list').addEventListener('click',async event=>{
  const button=event.target.closest('[data-workspace-ssh]');if(!button)return;const token=state.authKey,team=$('#team-select').value,project=$('#workspace-project-select').value;
  button.disabled=true;
  try{const result=await request('Workspace SSH 连接','GET','/v1/teams/'+team+'/projects/'+project+'/workspaces/'+button.dataset.workspaceSsh+'/ssh-connection',{auth:true,teamID:team});
    if(state.authKey!==token||$('#team-select').value!==team||$('#workspace-project-select').value!==project)return;
    if(!result.ok){showFeedback(result.payload?.error?.code==='SSH_CONNECTION_NOT_READY'?'SSH 环境或公钥尚未就绪，请登记公钥并稍后重新查询。':authMessage(result),'error');return;}
    const box=$('#ssh-connection-content'),value=result.payload.data;box.replaceChildren();
    for(const [label,text] of [['连接命令',value.command],['网关指纹',value.gateway_fingerprint],['开发空间指纹',value.workspace_fingerprint],['~/.ssh/rock_config',value.config],['~/.ssh/rock_known_hosts',value.known_hosts]]){const title=document.createElement('h3'),pre=document.createElement('pre');title.textContent=label;pre.textContent=text;box.append(title,pre);}
    const actions=document.createElement('div');actions.className='workspace-actions';actions.append(sshDownload('下载 SSH 配置','rock_config',value.config),sshDownload('下载主机公钥','rock_known_hosts',value.known_hosts));box.append(actions);$('#ssh-connection-dialog').showModal();
  }finally{button.disabled=false;}
});
$('#refresh-ssh-keys').addEventListener('click',loadSSHKeys);
document.addEventListener('rock-identity',loadSSHKeys);
