'use strict';

function canMaintainEnvironment(environment,teamID){
  if(!environment||!state.user)return false;
  if(environment.scope==='platform')return Boolean(state.user.platform_admin);
  const member=state.teams.find(t=>t.team_id===teamID);
  return RockRoles.has(member,'admin')||(RockRoles.has(member,'developer')&&environment.owner_user_id===state.user.id);
}

(() => {
  let generation=0,timer;
  const phases={queued:'等待 Worker',starting:'Worker 已领取',pulling_image:'准备固定镜像',checking_tools:'检查 Git 与基础工具',starting_environment:'启动临时环境',checking_services:'检查 IDE 与 SSH',checking_contract:'检查目录、用户与工具',cleaning_up:'回收临时资源',complete:'检查完成'};
  const errors={ENVIRONMENT_IMAGE_UNAVAILABLE:'无法取得固定镜像，请检查地址和镜像仓库。',ENVIRONMENT_TOOLS_INVALID:'镜像缺少 Git、Shell、证书或代码目录初始化能力。',ENVIRONMENT_START_FAILED:'镜像未能按启动配置运行。',ENVIRONMENT_SERVICES_UNHEALTHY:'IDE 或 SSH 未通过检查，请核对端口、路径及启动参数。',ENVIRONMENT_WORKSPACE_NOT_WRITABLE:'运行用户不能在 /workspace 中使用 Git 或写入文件。',ENVIRONMENT_SSH_USER_INVALID:'镜像中不存在声明的 SSH 用户。',ENVIRONMENT_AI_TOOL_MISSING:'声明的 AI 工具不在运行用户的 PATH 中。',ENVIRONMENT_CHECK_CLEANUP_FAILED:'临时资源未能完全回收，请管理员检查后重新检查。',ENVIRONMENT_CHECK_TIMEOUT:'检查超时，请核对镜像与运行节点。',ENVIRONMENT_CHECK_NOT_AUTHORIZED:'发起者当前已不具备检查权限。'};
  function display(box,values,version,environment,teamID){
    errors.REGISTRY_CREDENTIAL_UNAVAILABLE='镜像仓库凭据已不可用，请检查撤销状态、创建者权限和 Worker 密钥配置。';
    box.replaceChildren();const latest=values[0],running=latest&&['pending','running'].includes(latest.status);
    const heading=document.createElement('div');heading.className='project-row-heading';
    const status=document.createElement('p');status.setAttribute('role','status');status.dataset.environmentCheckStatus=latest?.status||'unchecked';status.textContent=latest?({pending:'待检查',running:'检查中',passed:'检查通过',failed:'检查失败'}[latest.status]+' · '+(phases[latest.phase]||latest.phase)):'镜像尚未检查';status.className=latest?.status==='failed'?'runtime-error':'';heading.append(status);
    if(canMaintainEnvironment(environment,teamID)){
      const button=document.createElement('button');button.type='button';button.className='button';button.dataset.checkEnvironmentVersion=version.id;button.disabled=Boolean(running);button.textContent=running?'检查中':latest?'重新检查':'检查镜像';
      button.addEventListener('click',async()=>{
        if(teamID!==$('#team-select').value||!canMaintainEnvironment(environment,teamID))return;
        button.disabled=true;const platform=environment.scope==='platform';
        const route=(platform?'/v1':'/v1/teams/'+encodeURIComponent(teamID))+'/development-environment-versions/'+encodeURIComponent(version.id)+'/checks';
        const result=await request('检查环境镜像','POST',route,{auth:true,teamID:platform?'':teamID,body:{},command:true});
        if(!result.ok){button.disabled=false;environmentFeedback(authMessage(result),'error');return;}
        environmentFeedback('镜像检查已受理。Operation ID: '+result.item.operationID,'success');await refresh();
      });heading.append(button);
    }
    box.append(heading);
    if(!latest)return;
    const when=document.createElement('p');when.className='environment-config';when.textContent='最近执行 '+new Date(latest.created_at).toLocaleString();box.append(when);
    if(latest.error_code){const p=document.createElement('p');p.className='runtime-error';p.textContent=latest.error_code+' · '+(errors[latest.error_code]||'请管理员检查环境配置和运行节点。');box.append(p);}
    const checks=document.createElement('div');checks.className='runtime-checks';
    for(const [field,label,skip] of [['image_ready','固定镜像'],['tools_ready','Git / 基础工具'],['ide_ready','IDE'],['ssh_ready','SSH'],['ssh_user_ready','SSH 用户',!version.ssh_user],['ai_tools_ready','AI 工具',!version.ai_tools.length],['cleanup_ready','资源回收']]){
      const item=document.createElement('span'),ready=latest.result[field];item.className=ready&&!skip?'success':'';item.textContent=label+' / '+(skip?'未声明':ready?'通过':running?'待检查':'未通过');checks.append(item);
    }box.append(checks);
    const details=document.createElement('details'),summary=document.createElement('summary');summary.textContent='检查记录 ('+values.length+')';details.append(summary);
    for(const value of values){const p=document.createElement('p');p.className='environment-config mono';p.textContent=new Date(value.created_at).toLocaleString()+' / '+value.status+' / '+value.id+(value.error_code?' / '+value.error_code:'');details.append(p);}box.append(details);
  }
  async function refresh(){
    clearTimeout(timer);const current=++generation,teamID=$('#team-select').value,environmentID=$('#version-environment-select').value,token=state.authKey,environment=state.environments.find(value=>value.id===environmentID);
    if(!token||!teamID||!environment)return;
    let active=false;
    for(const version of state.environmentVersions){
      const row=document.querySelector('[data-environment-version="'+version.id+'"]');if(!row)continue;
      let box=row.querySelector('[data-environment-check]');if(!box){box=document.createElement('div');box.dataset.environmentCheck=version.id;box.className='environment-check';row.append(box);}
      const result=await request('环境镜像检查记录','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environment-versions/'+version.id+'/checks',{auth:true,teamID,background:true});
      if(current!==generation||state.authKey!==token||$('#team-select').value!==teamID||$('#version-environment-select').value!==environmentID)return;
      if(!result.ok){box.textContent=authMessage(result);continue;}
      const values=result.payload.data;display(box,values,version,environment,teamID);if(values[0]&&['pending','running'].includes(values[0].status))active=true;
    }
    if(active)timer=setTimeout(()=>{if(!document.hidden)refresh();else timer=setTimeout(refresh,3000);},3000);
  }
  document.addEventListener('rock-environment-versions',refresh);
  document.addEventListener('rock-identity',()=>{generation++;clearTimeout(timer);});
})();
