'use strict';
(() => {
  let generation=0,submitting=false;
  const kinds={git_https:'Git HTTPS',registry:'镜像仓库',model_api_key:'模型 API Key',argo_token:'Argo Workflows'};
  const current=()=>state.authKey+'|'+$('#team-select').value;
  function clearSecret(){$('#credential-secret').value='';$('#credential-secret').type='password';$('#credential-show-secret').checked=false;}
  function controls(){const role=state.teams.find(value=>value.team_id===$('#team-select').value)?.role;$('#register-credential').disabled=submitting||!state.user||!['admin','developer'].includes(role);$('#refresh-credentials').disabled=!state.user||!$('#team-select').value;const teamAvailable=role==='admin'&&['git_https','argo_token'].includes($('#credential-kind').value);$('#credential-ownership-field').hidden=!teamAvailable;if(!teamAvailable)$('#credential-ownership').value='personal';}
  function feedback(message,error=false){const box=$('#credential-feedback');box.hidden=!message;box.className='inline-feedback '+(error?'error':'success');box.textContent=message;if(error)box.focus();}
  function errorMessage(result){const code=result.payload?.error?.code;return {CREDENTIALS_UNAVAILABLE:'凭据加密尚未配置，请联系管理员。',CREDENTIAL_NAME_EXISTS:'此名称已被你使用，请换一个名称。',CREDENTIAL_NOT_FOUND:'凭据不存在、已撤销或无权操作，请重新查询。',INVALID_COMMAND:'请检查名称、HTTPS 服务地址、用户名及秘密值。'}[code]||authMessage(result);}
  function kindChanged(){const kind=$('#credential-kind').value,token=['model_api_key','argo_token'].includes(kind);$('#credential-username-field').hidden=token;$('#credential-username').disabled=token;$('#credential-username').required=!token;if(token)$('#credential-username').value='';$('#credential-secret-label').textContent=kind==='model_api_key'?'API Key':kind==='argo_token'?'Argo Bearer Token':'访问令牌或密码';$('#credential-endpoint').placeholder=kind==='argo_token'?'https://argo.example.com':kind==='model_api_key'?'https://api.example.com/v1':kind==='registry'?'https://registry.example.com':'https://github.com';controls();}
  function render(values){
    const list=$('#credentials-list');list.replaceChildren();$('#credentials-count').textContent=String(values.length);
    if(!values.length){list.textContent='尚无可见凭据。';return;}
    const role=state.teams.find(value=>value.team_id===$('#team-select').value)?.role;
    for(const value of values){
      const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),target=document.createElement('p'),meta=document.createElement('p');row.className='project-row';row.dataset.credential=value.id;heading.className='project-row-heading';name.textContent=value.name;status.className='badge '+(value.status==='active'?'success':'neutral');status.dataset.credentialStatus=value.status;status.textContent=value.status==='active'?'已保存':'已撤销';heading.append(name,status);target.className='mono';target.textContent=value.endpoint;meta.textContent=[kinds[value.kind]||value.kind,value.username||'',value.ownership==='team'?'团队凭据':value.owner_user_id===state.user?.id?'我的凭据':'创建者 '+value.owner_user_id,new Date(value.created_at).toLocaleString()].filter(Boolean).join(' / ');row.append(heading,target,meta);
      if(value.status==='active'&&['admin','developer'].includes(role)&&(role==='admin'||value.owner_user_id===state.user?.id)){const revoke=document.createElement('button');revoke.type='button';revoke.className='button';revoke.dataset.revokeCredential=value.id;revoke.textContent='撤销凭据';row.append(revoke);}list.append(row);
    }
  }
  async function load({reset=false}={}){
    const key=current(),serial=++generation,teamID=$('#team-select').value,list=$('#credentials-list');controls();
    if(reset){clearSecret();feedback('');list.replaceChildren();list.removeAttribute('aria-busy');$('#credentials-count').textContent='0';}
    if(!state.user||!state.authKey||!teamID){list.textContent='连接身份并选择团队后查询。';return;}
    list.setAttribute('aria-busy','true');
    const result=await request('服务凭据','GET','/v1/teams/'+encodeURIComponent(teamID)+'/credentials',{auth:true,teamID});
    if(serial!==generation||key!==current())return;list.removeAttribute('aria-busy');
    if(!result.ok){list.textContent=errorMessage(result);return;}render(result.payload.data);
  }
  $('#credential-form').addEventListener('submit',async event=>{
    event.preventDefault();if(submitting)return;const key=current(),teamID=$('#team-select').value;if(!state.user||!teamID)return;
    const body={name:$('#credential-name').value,kind:$('#credential-kind').value,endpoint:$('#credential-endpoint').value,username:$('#credential-username').value,ownership:$('#credential-ownership').value,secret:$('#credential-secret').value};
    clearSecret();submitting=true;controls();$('#register-credential').setAttribute('aria-busy','true');feedback('正在保存凭据…');
    try{const result=await request('保存服务凭据','POST','/v1/teams/'+encodeURIComponent(teamID)+'/credentials',{auth:true,teamID,command:true,body});body.secret='';if(key!==current())return;
      if(!result.ok){feedback(errorMessage(result),true);return;}
      $('#credential-form').reset();kindChanged();feedback('凭据已保存，尚未绑定服务。Operation ID: '+result.item.operationID);document.dispatchEvent(new Event('rock-credentials-changed'));await load();
    }finally{body.secret='';submitting=false;$('#register-credential').removeAttribute('aria-busy');controls();}
  });
  $('#credentials-list').addEventListener('click',async event=>{
    const button=event.target.closest('[data-revoke-credential]');if(!button||!confirm('撤销此凭据并删除平台保存的秘密值？此操作无法恢复。'))return;
    const key=current(),teamID=$('#team-select').value;button.disabled=true;
    const result=await request('撤销服务凭据','POST','/v1/teams/'+encodeURIComponent(teamID)+'/credentials/'+button.dataset.revokeCredential+'/revoke',{auth:true,teamID,command:true,body:{}});
    if(key!==current())return;if(!result.ok){feedback(errorMessage(result),true);button.disabled=false;return;}feedback('凭据已撤销。Operation ID: '+result.item.operationID);document.dispatchEvent(new Event('rock-credentials-changed'));await load();
  });
  $('#credential-kind').addEventListener('change',kindChanged);
  $('#credential-show-secret').addEventListener('change',()=>{$('#credential-secret').type=$('#credential-show-secret').checked?'text':'password';});
  $('#refresh-credentials').addEventListener('click',()=>load());
  $('#team-select').addEventListener('change',()=>load({reset:true}));
  document.addEventListener('rock-identity',()=>load({reset:true}));
  window.addEventListener('pagehide',clearSecret);
  kindChanged();controls();
})();
