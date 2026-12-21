'use strict';
(() => {
  let generation=0,providers=[],bindings=[],credentials=[],checks=new Map(),timer=0,busy=false;
  const current=()=>state.authKey+'|'+$('#team-select').value;
  const base=()=>'/v1/teams/'+encodeURIComponent($('#team-select').value);
  const writable=()=>['admin','developer'].includes(state.teams.find(t=>t.team_id===$('#team-select').value)?.role);
  function message(text,error=false){const box=$('#model-feedback');box.textContent=text;box.hidden=!text;box.className='inline-feedback '+(error?'error':'success');}
  function error(result){return {MODEL_CONFIGURATION_NOT_FOUND:'配置或有效凭据不存在，请重新查询。',MODEL_NAME_EXISTS:'名称已被使用，请换一个名称。',MODEL_CHECK_IN_PROGRESS:'此配置已有检查正在执行。',INVALID_COMMAND:'请检查协议、认证方式、CLI 版本和模型标识。'}[result.payload?.error?.code]||authMessage(result);}
  function options(select,items,empty){const selected=select.value;select.replaceChildren(new Option(empty,''));for(const item of items)select.append(new Option(item.label,item.id));if(items.some(item=>item.id===selected))select.value=selected;else if(items.length===1)select.value=items[0].id;}
  function controls(){const can=Boolean(state.user&&$('#team-select').value);$('#refresh-models').disabled=!can;$('#save-model-provider').disabled=busy||!can||!writable()||!$('#model-credential').value;$('#save-model-binding').disabled=busy||!can||!writable()||!$('#model-provider').value||!$('#model-environment-version').value;for(const b of document.querySelectorAll('[data-model-check]'))b.disabled=busy||!writable()||!$('#model-check-grant').checked||['pending','running'].includes(checks.get(b.dataset.modelCheck)?.[0]?.status);}
  function versions(){options($('#model-environment-version'),state.environmentVersions.map(v=>({id:v.id,label:v.name+' / '+v.image_reference})),'选择固定环境版本');controls();}
  function credentialEndpoint(){$('#model-endpoint').textContent=credentials.find(c=>c.id===$('#model-credential').value)?.endpoint||'';controls();}
  function workspaceOptions(){
    const select=$('#workspace-model-binding'),old=select.value,version=$('#workspace-environment-version').value,own=$('#workspace-owner-select').value===state.user?.id,catalogue=$('#workspace-create-form input[name="image_source"]:checked')?.value==='catalogue';
    const eligible=own&&catalogue?bindings.filter(b=>b.environment_version_id===version&&checks.get(b.id)?.[0]?.status==='passed'&&credentials.some(c=>c.id===providers.find(p=>p.id===b.provider_id)?.credential_id)):[];
    select.replaceChildren(new Option('不绑定模型',''));for(const b of eligible)select.append(new Option(b.name+' / '+b.model,b.id));if(eligible.some(b=>b.id===old))select.value=old;
    select.disabled=!eligible.length;workspaceGrant();
  }
  function workspaceGrant(){const selected=Boolean($('#workspace-model-binding').value);$('#workspace-model-grant-field').hidden=!selected;$('#workspace-model-grant').required=selected;$('#workspace-model-grant').disabled=!selected;if(!selected)$('#workspace-model-grant').checked=false;}
  function render(){
    const list=$('#model-providers-list');list.replaceChildren();for(const p of providers){const row=document.createElement('p');row.className='environment-config';row.textContent=p.name+' / '+p.protocol+' / '+p.endpoint+(credentials.some(c=>c.id===p.credential_id)?'':' / 凭据已不可用');list.append(row);}
    options($('#model-provider'),providers.map(p=>({id:p.id,label:p.name+' / '+(p.protocol==='openai_responses'?'Codex':'Claude Code')})),'选择我的供应商');
    options($('#model-credential'),credentials.map(c=>({id:c.id,label:c.name+' / '+c.endpoint})),'选择我的模型 API Key');credentialEndpoint();versions();
    const results=$('#model-bindings-list');results.replaceChildren();if(!bindings.length)results.textContent=state.user?'尚无模型配置。':'连接身份并选择团队后查询。';
    const phases={queued:'排队中',starting:'Worker 已领取',pulling_image:'准备固定镜像',starting_check:'启动检查',checking_protocol:'检查流式与工具调用',complete:'检查完成'};
    for(const b of bindings){
      const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),badge=document.createElement('span'),details=document.createElement('p'),history=document.createElement('div'),run=document.createElement('button');row.className='project-row';row.dataset.modelBinding=b.id;heading.className='project-row-heading';name.textContent=b.name;const latest=checks.get(b.id)?.[0];badge.className='badge '+(latest?.status==='passed'?'success':'neutral');badge.textContent=({passed:'检查通过',failed:'检查失败',pending:'待检查',running:'检查中'})[latest?.status]||'未检查';heading.append(name,badge);details.className='environment-config mono';details.textContent=b.tool+' '+b.tool_version+' / '+b.model+' / '+b.environment_version_id;row.append(heading,details);
      for(const c of checks.get(b.id)||[]){const line=document.createElement('p');line.className='field-help';line.textContent=new Date(c.created_at).toLocaleString()+' / '+(phases[c.phase]||c.phase)+' / '+c.status+(c.error_code?' / '+c.error_code:'');history.append(line);if(c.status==='passed'){const flags=document.createElement('p');flags.className='field-help';flags.textContent='鉴权、流式、工具调用往返、错误响应、CLI 版本、容器清理：通过';history.append(flags);}}
      run.type='button';run.className='button';run.dataset.modelCheck=b.id;run.textContent='执行兼容性检查';row.append(history,run);results.append(row);
    };workspaceOptions();controls();
  }
  async function load({reset=false,background=false}={}){
    clearTimeout(timer);const key=current(),serial=++generation,teamID=$('#team-select').value;
    if(reset){providers=[];bindings=[];credentials=[];checks=new Map();$('#model-check-grant').checked=false;$('#workspace-model-grant').checked=false;message('');render();}
    if(!state.user||!state.authKey||!teamID){render();return;}
    const opts={auth:true,teamID,background};const values=await Promise.all([request('模型供应商','GET',base()+'/model-providers',opts),request('模型配置','GET',base()+'/model-bindings',opts),request('模型凭据','GET',base()+'/credentials',opts)]);
    if(key!==current()||serial!==generation)return;if(values.some(r=>!r.ok)){message(error(values.find(r=>!r.ok)),true);return;}
    providers=values[0].payload.data;bindings=values[1].payload.data;credentials=values[2].payload.data.filter(c=>c.kind==='model_api_key'&&c.status==='active'&&c.owner_user_id===state.user.id);
    const history=await Promise.all(bindings.map(b=>request('模型检查','GET',base()+'/model-bindings/'+b.id+'/checks',{...opts,background:true})));
    if(key!==current()||serial!==generation)return;checks=new Map(bindings.map((b,i)=>[b.id,history[i].ok?history[i].payload.data:[]]));render();
    if([...checks.values()].some(list=>['pending','running'].includes(list[0]?.status)))timer=setTimeout(()=>load({background:true}),2000);
  }
  async function submit(label,route,body){const key=current(),teamID=$('#team-select').value;busy=true;controls();message('正在提交…');try{const result=await request(label,'POST',base()+route,{auth:true,teamID,command:true,body});if(key!==current())return false;if(!result.ok){message(error(result),true);return false;}message('请求已接受。Operation ID: '+result.item.operationID);await load();return true;}finally{busy=false;controls();}}
  $('#model-provider-form').addEventListener('submit',async e=>{e.preventDefault();if(busy)return;await submit('登记模型供应商','/model-providers',{name:$('#model-provider-name').value,protocol:$('#model-protocol').value,auth_mode:$('#model-auth-mode').value,credential_id:$('#model-credential').value});});
  $('#model-binding-form').addEventListener('submit',async e=>{e.preventDefault();if(busy)return;const provider=providers.find(p=>p.id===$('#model-provider').value);if(!provider)return;await submit('固定模型配置','/model-bindings',{name:$('#model-binding-name').value,provider_id:provider.id,environment_version_id:$('#model-environment-version').value,tool:provider.protocol==='openai_responses'?'codex':'claude_code',tool_version:$('#model-tool-version').value,model:$('#model-id').value});});
  $('#model-bindings-list').addEventListener('click',async e=>{const button=e.target.closest('[data-model-check]');if(!button||busy||!$('#model-check-grant').checked)return;await submit('模型兼容性检查','/model-bindings/'+button.dataset.modelCheck+'/checks',{authorize_credential:true});});
  $('#model-protocol').addEventListener('change',()=>{const option=$('#model-auth-mode').querySelector('[value="api_key"]');option.disabled=$('#model-protocol').value==='openai_responses';$('#model-auth-mode').value=option.disabled?'bearer':'api_key';});$('#model-auth-mode').querySelector('[value="api_key"]').disabled=true;
  $('#model-credential').addEventListener('change',credentialEndpoint);$('#model-provider').addEventListener('change',controls);$('#model-environment-version').addEventListener('change',controls);$('#model-check-grant').addEventListener('change',controls);
  $('#refresh-models').addEventListener('click',()=>load());$('#team-select').addEventListener('change',()=>load({reset:true}));document.addEventListener('rock-identity',()=>load({reset:true}));document.addEventListener('rock-credentials-changed',()=>load());document.addEventListener('rock-environment-versions',versions);document.addEventListener('rock-workspace-version',workspaceOptions);
  $('#workspace-owner-select').addEventListener('change',()=>{$('#workspace-model-grant').checked=false;workspaceOptions();});$('#workspace-model-binding').addEventListener('change',()=>{$('#workspace-model-grant').checked=false;workspaceGrant();});for(const radio of document.querySelectorAll('[name="image_source"]'))radio.addEventListener('change',workspaceOptions);
  $('#workspace-create-form').addEventListener('reset',()=>{setTimeout(workspaceOptions,0);});window.addEventListener('pagehide',()=>clearTimeout(timer));render();
})();
