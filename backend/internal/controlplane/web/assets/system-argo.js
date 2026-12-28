'use strict';
(() => {
  let config=null,busy=false,generation=0,identity='';
  const allowed=()=>Boolean(state.user?.platform_admin);
  const active=()=>allowed()&&location.pathname==='/admin/settings/integrations';
  function feedback(text,error=false){const box=$('#system-argo-feedback');box.hidden=!text;box.textContent=text;box.className='inline-feedback '+(error?'error':'success');}
  function controls(){
    for(const id of ['#system-argo-server','#system-argo-namespace','#system-argo-token','#system-argo-enabled','#system-argo-save','#system-argo-refresh'])$(id).disabled=busy||!allowed();
    $('#system-argo-check').disabled=busy||!allowed()||!config?.has_token;
    $('#system-argo-token').required=!config?.has_token||$('#system-argo-server').value.replace(/\/$/,'')!==config.server_url;
  }
  function clear(){generation++;config=null;busy=false;$('#system-argo-form').reset();$('#system-argo-token').value='';$('#system-argo-status').textContent='未配置';$('#system-argo-token-state').textContent='尚未登记';feedback('');controls();}
  function render(){
    $('#system-argo-server').value=config?.server_url||'';$('#system-argo-namespace').value=config?.namespace||'argo';$('#system-argo-enabled').checked=config?config.enabled:true;$('#system-argo-token').value='';
    $('#system-argo-token-state').textContent=config?.has_token?'已保存，留空保留现有 Token':'尚未登记';$('#system-argo-status').textContent=config?(config.enabled?'已启用':'已停用')+' · 版本 '+config.version:'未配置';controls();
  }
  const message=result=>({CONCURRENT_MODIFICATION:'配置已变更，请刷新后重试。',CI_CREDENTIAL_UNAVAILABLE:'Token 不可用；更换服务地址时需要重新填写 Token。',INVALID_COMMAND:'请检查 HTTPS 地址、命名空间及 Token。'}[result.payload?.error?.code]||authMessage(result));
  async function load(){
    if(!active()||busy)return;const serial=++generation;busy=true;controls();
    try{const result=await request('Argo 系统配置','GET','/v1/admin/settings/argo',{auth:true,background:true});if(serial!==generation||!active())return;if(!result.ok){feedback(message(result),true);return;}config=result.payload.data.configuration;render();}
    finally{if(serial===generation){busy=false;controls();}}
  }
  async function mutate(check=false){
    if(!active()||busy)return;const serial=generation;
    const body=check?{}:{expected_version:config?.version||0,server_url:$('#system-argo-server').value,namespace:$('#system-argo-namespace').value,token:$('#system-argo-token').value,enabled:$('#system-argo-enabled').checked};
    $('#system-argo-token').value='';busy=true;controls();feedback(check?'正在检查连接…':'正在保存…');
    let saved=false;
    try{const result=await request(check?'检查 Argo 连接':'保存 Argo 系统配置',check?'POST':'PATCH','/v1/admin/settings/argo'+(check?'/check':''),{auth:true,command:true,sensitive:!check,body});if(serial!==generation||!active())return;if(!result.ok){feedback(message(result),true);return;}feedback(check?'Argo 服务连接正常。':'Argo 系统配置已保存。');saved=!check;}
    finally{if(!check)body.token='';if(serial===generation){busy=false;controls();}}
    if(saved)await load();
  }
  $('#system-argo-server').addEventListener('input',controls);
  $('#system-argo-form').addEventListener('submit',event=>{event.preventDefault();mutate();});
  $('#system-argo-refresh').addEventListener('click',load);$('#system-argo-check').addEventListener('click',()=>mutate(true));
  function identityChanged(){if(identity!==state.authKey||!allowed()){identity=state.authKey;clear();}controls();load();}
  document.addEventListener('rock-identity',identityChanged);document.addEventListener('rock-navigation',()=>{if(!active()){generation++;busy=false;$('#system-argo-token').value='';controls();}else load();});window.addEventListener('pagehide',()=>{$('#system-argo-token').value='';});controls();window.RockIdentityReady.then(identityChanged);
})();
