'use strict';
(() => {
  let generation=0,context='',credentials=[];
  const select=$('#environment-registry-credential'),grant=$('#environment-registry-grant'),feedback=$('#environment-registry-feedback');
  const key=()=>state.authKey+'|'+$('#team-select').value+'|'+$('#version-environment-select').value;
  function origin(){
    const name=$('#environment-image-reference').value.trim().split('@')[0],first=name.split('/')[0];
    const host=name.includes('/')&&(first.includes('.')||first.includes(':')||first==='localhost')?first:'docker.io';
    try{return new URL('https://'+host).origin;}catch{return '';}
  }
  function render(){
    const selected=select.value,env=state.environments.find(value=>value.id===$('#version-environment-select').value),host=origin();
    select.replaceChildren(new Option('不绑定凭据',''));
    if(env?.scope==='user')for(const m of credentials){const endpoint=['https://index.docker.io','https://registry-1.docker.io'].includes(m.endpoint)?'https://docker.io':m.endpoint;if(endpoint===host)select.append(new Option(m.name+' / '+m.username+' / '+m.endpoint,m.id));}
    if([...select.options].some(option=>option.value===selected))select.value=selected;
    select.disabled=env?.scope!=='user'||!state.user;
    $('#environment-registry-grant-field').hidden=!select.value;grant.required=Boolean(select.value);
    if(!select.value)grant.checked=false;
  }
  function reset(){generation++;context='';credentials=[];select.replaceChildren(new Option('不绑定凭据',''));select.disabled=true;grant.checked=false;grant.required=false;$('#environment-registry-grant-field').hidden=true;feedback.textContent='';}
  async function load(force=false){
    const current=key();if(!force&&current===context){render();return;}
    reset();context=current;const env=state.environments.find(value=>value.id===$('#version-environment-select').value),teamID=$('#team-select').value;
    if(!state.user||!teamID||env?.scope!=='user'){render();return;}
    const serial=generation;feedback.textContent='正在查询我的镜像仓库凭据…';
    const result=await request('可用镜像仓库凭据','GET','/v1/teams/'+encodeURIComponent(teamID)+'/credentials',{auth:true,teamID});
    if(serial!==generation||current!==key())return;
    if(!result.ok){feedback.textContent=authMessage(result);render();return;}
    credentials=result.payload.data.filter(m=>m.owner_user_id===state.user.id&&m.kind==='registry'&&m.status==='active');feedback.textContent='';render();
  }
  select.addEventListener('change',()=>{grant.checked=false;render();});
  $('#environment-image-reference').addEventListener('input',()=>{grant.checked=false;render();});
  $('#version-environment-select').addEventListener('change',()=>load());
  $('#environment-version-form').addEventListener('reset',()=>{grant.checked=false;queueMicrotask(render);});
  document.addEventListener('rock-environment-versions',()=>load());
  document.addEventListener('rock-credentials-changed',()=>load(true));
  document.addEventListener('rock-identity',reset);$('#team-select').addEventListener('change',reset);
})();
