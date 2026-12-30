'use strict';

const state = {sessionID:'',get authKey(){return this.sessionID;},user:null,teams:[],noTeams:false,projects:[],workspaceOwners:[],workspaces:[],workspacePollTimer:0,workspaceRequest:0,environments:[],environmentVersions:[],workspaceVersions:[],settingsVersions:[],settingsConfigVersion:0,settingsRequest:0,workspaceDefaultRequest:0,projectRequest:0,catalogueRequest:0,versionRequest:0,workspaceVersionRequest:0,history:[],activeCommand:'create',toastTimer:0};
const $ = selector => document.querySelector(selector);

function setHealth(kind,status,label,detail){
  const dot=$('#'+kind+'-dot'),value=$('#'+kind+'-status'),description=$('#'+kind+'-detail');
  dot.className='state-dot '+status;value.textContent=label;description.textContent=detail;
  if(kind==='health'||kind==='ready'){$('#admin-'+kind+'-dot').className='state-dot '+status;$('#admin-'+kind+'-status').textContent=label;$('#admin-'+kind+'-detail').textContent=detail;}
  const summaryStatus=kind==='health'||kind==='ready';
  if (summaryStatus) {
    const indicator = $('#overview-' + kind);
    indicator.className = 'badge ' + status;
    indicator.textContent = label;
  }
  if(summaryStatus){
    const health=$('#health-status').textContent,ready=$('#ready-status').textContent;
    const ok=health==='在线'&&ready==='就绪',bad=health==='离线'||ready==='未就绪';
    $('#api-summary').textContent=ok?'服务正常':bad?'服务异常':'正在检查服务';
    $('#api-summary-dot').className='state-dot '+(ok?'success':bad?'error':'pending');
  }
}

function showResponse(record){
  const payload=record.payload;
  $('#response-body').textContent=payload===undefined?'请求未收到 API 响应。':JSON.stringify(payload,null,2);
  $('#response-meta').textContent=[record.method,record.path,record.status??'网络错误',record.requestID?'Request '+record.requestID:''].filter(Boolean).join(' / ');
}

function renderHistory(){
  const body=$('#history-body');body.replaceChildren();
  if(!state.history.length){const row=document.createElement('tr'),cell=document.createElement('td');cell.colSpan=5;cell.className='history-empty';cell.textContent='尚无请求';row.append(cell);body.append(row);$('#clear-history').disabled=true;return;}
  $('#clear-history').disabled=false;
  for(const item of state.history){
    const row=document.createElement('tr'),time=document.createElement('td'),request=document.createElement('td'),status=document.createElement('td'),requestID=document.createElement('td'),operationID=document.createElement('td');
    time.dataset.label='时间';time.textContent=item.time;
    request.className='request-cell';request.dataset.label='请求';const method=document.createElement('strong'),path=document.createElement('small');method.textContent=item.method;path.textContent=item.path;request.append(method,path);
    status.dataset.label='HTTP';status.className='http-code '+(item.status>=200&&item.status<300?'success':item.status?'error':'');status.textContent=item.status||'网络错误';
    requestID.className='mono';requestID.dataset.label='Request ID';requestID.textContent=item.requestID||'—';operationID.className='mono';operationID.dataset.label='Operation ID';operationID.textContent=item.operationID||'—';
    row.append(time,request,status,requestID,operationID);body.append(row);
  }
}

function recordRequest(item){
  state.history.unshift(item);state.history=state.history.slice(0,20);renderHistory();showResponse(item);
}

async function request(label,method,path,{auth=false,teamID='',body,command=false,key='',sensitive=false,background=false}={}){
  const headers=new Headers({'Accept':'application/json','X-Rock-CSRF':'1'});
  if(body!==undefined)headers.set('Content-Type','application/json');
  if(teamID)headers.set('X-Active-Team-Id',teamID);
  if(command)headers.set('Idempotency-Key',key||idempotencyKey());
  const item={label,method,path,time:new Intl.DateTimeFormat('zh-CN',{hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}).format(new Date()),status:0,requestID:'',operationID:'',payload:undefined};
  try{
    const response=await fetch(path,{method,headers,body:body===undefined?undefined:JSON.stringify(body),cache:'no-store'});
    const text=await response.text();
    let payload;
    try{payload=text?JSON.parse(text):null;}catch{payload={message:'响应不是有效 JSON'};}
    item.status=response.status;item.requestID=payload?.request_id||response.headers.get('X-Request-ID')||'';item.operationID=payload?.data?.operation_id||'';item.payload=sensitive&&payload?.data?.ticket?{...payload,data:{...payload.data,ticket:'[已隐藏]'}}:payload;
    if(auth&&state.sessionID&&response.status===401&&payload?.error?.code==='AUTHENTICATION_REQUIRED')document.dispatchEvent(new Event('rock-session-expired'));
    if(!background||!response.ok)recordRequest(item);
    return {ok:response.ok,status:response.status,payload,item};
  }catch{
    item.payload={error:{code:'API_UNREACHABLE',message:'无法连接控制面 API'}};recordRequest(item);
    return {ok:false,status:0,payload:item.payload,item};
  }
}

function idempotencyKey(){
  if(crypto.randomUUID)return crypto.randomUUID();
  const bytes=crypto.getRandomValues(new Uint8Array(16));
  bytes[6]=(bytes[6]&15)|64;bytes[8]=(bytes[8]&63)|128;
  const hex=Array.from(bytes,value=>value.toString(16).padStart(2,'0')).join('');
  return hex.slice(0,8)+'-'+hex.slice(8,12)+'-'+hex.slice(12,16)+'-'+hex.slice(16,20)+'-'+hex.slice(20);
}

function setAuthStatus(status,label,detail){
  $('#auth-dot').className='state-dot '+status;$('#auth-status').textContent=label;$('#auth-detail').textContent=detail;
}

function authMessage(result){
  const code=result.payload?.error?.code||'API_UNREACHABLE';
  const guidance={
    ACCOUNT_PROTECTED:'账号处于安全保护期，当前仅可读取。',
    AUTHENTICATION_REQUIRED:'请使用邮箱和密码登录后重试。',
    IDENTITY_INACTIVE:'当前用户已停用。',
    TEAM_CONTEXT_REQUIRED:'此操作需要有效团队上下文，请先选择团队。',
    INVALID_TEAM_CONTEXT:'团队 ID 无效或与请求路径不匹配。',
    TEAM_ACCESS_DENIED:'当前用户没有该团队的有效成员关系。',
    TEAM_ADMIN_REQUIRED:'此操作要求目标团队中的 admin 成员角色。',
    TEAM_DEVELOPER_REQUIRED:'此操作需要目标团队中的 developer 或 admin 成员角色。',
    PLATFORM_ROLE_REQUIRED:'此操作要求有效的 platform_admin 平台角色。',
    PROJECT_SLUG_ALREADY_EXISTS:'该团队已存在相同项目标识。',
    PROJECT_REPOSITORY_ALREADY_EXISTS:'该仓库已在此团队登记。',
    WORKSPACE_BRANCH_ALREADY_ACTIVE:'此工作分支已被该项目的其他开发空间占用。',
    WORKSPACE_OWNER_NOT_ELIGIBLE:'Workspace Owner 必须是团队中有效的 developer 或 admin。',
    WORKSPACE_OWNER_REQUIRED:'只有 Workspace Owner 或管理员可以操作此开发空间。',
    WORKSPACE_STATE_CONFLICT:'当前状态不允许此操作，请重新查询开发空间。',
    WORKSPACE_NOT_FOUND:'项目或开发空间不存在，或不属于当前团队。',
    WORKSPACE_ACCESS_DENIED:'只有此开发空间的 Owner 或当前团队管理员可以连接。',
    WORKSPACE_CONNECTION_NOT_READY:'开发空间或 IDE 网关尚未就绪，请刷新状态后重试。',
    PROJECT_NOT_FOUND:'此项目不存在或不属于当前团队。',
    PROJECT_DEFAULT_ENVIRONMENT_REQUIRED:'项目未设置默认开发环境，请指定环境版本或先保存项目配置。',
    DEVELOPMENT_ENVIRONMENT_SLUG_EXISTS:'此范围内已存在相同的环境标识。',
    DEVELOPMENT_ENVIRONMENT_VERSION_EXISTS:'该版本名称已登记，请使用新的版本名称。',
    DEVELOPMENT_ENVIRONMENT_NOT_FOUND:'开发环境不存在或不属于当前团队。',
    DEVELOPMENT_ENVIRONMENT_VERSION_NOT_FOUND:'环境版本不存在或不属于当前团队。',
    DEVELOPMENT_ENVIRONMENT_OWNER_REQUIRED:'只有环境创建者或管理员可以追加版本。',
    ENVIRONMENT_CHECK_IN_PROGRESS:'该版本已有检查正在执行，请等待结果后再检查。',
    CONCURRENT_MODIFICATION:'开发空间备注已被其他请求更新，请刷新后重试。',
    API_UNREACHABLE:'无法连接控制面 API，请检查服务进程与网络。'
  };
  return guidance[code]||result.payload?.error?.message||'请求失败。';
}

function showFeedback(message,tone=''){const target=$('#auth-error');target.hidden=false;target.className='inline-feedback '+tone;target.textContent=message;}
function hideFeedback(){$('#auth-error').hidden=true;$('#auth-error').textContent='';}

const teamRoleNames={admin:'团队管理员',developer:'开发人员',release_manager:'发布负责人',viewer:'只读成员'};
function teamRoles(member){
  const assigned=Array.isArray(member?.roles)&&member.roles.length?member.roles:[member?.role];
  const roles=Object.keys(teamRoleNames).filter(role=>assigned.includes(role));
  return roles.length>1?roles.filter(role=>role!=='viewer'):roles;
}
window.RockRoles={
  has:(member,role)=>teamRoles(member).includes(role),
  labels:member=>teamRoles(member).map(role=>teamRoleNames[role]).join('、'),
  canDevelop:member=>teamRoles(member).some(role=>role==='admin'||role==='developer')
};
function selectedMembership(){
  return state.teams.find(member=>member.team_id===$('#team-select').value);
}
function closeTeamList(focus=false){
  $('#team-switch-list').hidden=true;$('#team-switch-trigger').setAttribute('aria-expanded','false');
  if(focus&&!$('#team-switch-trigger').disabled)$('#team-switch-trigger').focus();
}
function openTeamList(){
  const trigger=$('#team-switch-trigger'),list=$('#team-switch-list'),select=$('#team-select');
  if(trigger.disabled)return;
  list.replaceChildren();
  for(const team of state.teams){
    const option=document.createElement('button'),copy=document.createElement('span'),name=document.createElement('strong'),role=document.createElement('small');
    option.type='button';option.className='team-switch-option';option.setAttribute('role','option');option.setAttribute('aria-selected',String(team.team_id===select.value));option.tabIndex=-1;option.dataset.teamOption=team.team_id;option.title=team.name;
    copy.className='team-option-copy';name.textContent=team.name;role.textContent=team.platform?'平台管理员':RockRoles.labels(team);copy.append(name);
    if(team.is_default){const tag=document.createElement('span');tag.className='team-default-tag';tag.textContent='默认';copy.append(tag);}
    copy.append(role);option.append(copy);
    option.addEventListener('click',()=>{const changed=select.value!==team.team_id;closeTeamList(true);if(changed){select.value=team.team_id;select.dispatchEvent(new Event('change',{bubbles:true}));}});
    list.append(option);
  }
  list.hidden=false;trigger.setAttribute('aria-expanded','true');
  const options=[...list.querySelectorAll('[role="option"]')];(options.find(option=>select.value&&option.dataset.teamOption===select.value)||options[0])?.focus();
}
function updateTeamSelects(){
  if(!$('#team-switch-list').hidden)closeTeamList();
  const selects=[$('#team-select'),$('#grant-team'),$('#revoke-team')];
  for(const select of selects){
    const selected=select.value||$('#team-select').value;select.replaceChildren();
    const placeholder=document.createElement('option');placeholder.value='';placeholder.textContent=state.teams.length?'选择一个团队':'没有可用团队';select.append(placeholder);
    for(const team of state.teams){const option=document.createElement('option');option.value=team.team_id;option.textContent=team.name+' / '+RockRoles.labels(team);select.append(option);}
    if(state.teams.some(team=>team.team_id===selected))select.value=selected;
    select.disabled=!state.authKey||!state.teams.length;
  }
  const current=selectedMembership();
  $('#load-context').hidden=!current;
  if(!current)$('#context-result').hidden=true;
  const name=current?.name||(state.teams.length?'选择团队':'暂无可用团队'),role=current?.platform?'平台管理员':RockRoles.labels(current)||'尚未选择';
  $('#team-switch-name').textContent=name;
  $('#team-switch-role').textContent=role;
  $('#team-select').title=current?current.name+' / '+role:name;$('#team-switch-trigger').title=$('#team-select').title;$('#team-switch-trigger').disabled=$('#team-select').disabled;
  const canDevelop=Boolean(state.user&&RockRoles.canDevelop(current));
  $('#open-project-create').disabled=!canDevelop;
  $('#workspace-create-form').closest('article').hidden=!canDevelop;
  for(const button of [$('#load-context'),$('#refresh-identity'),$('#refresh-projects'),$('#refresh-workspaces'),$('#refresh-environments')])button.disabled=!state.authKey;
}

$('#team-switch-trigger').addEventListener('click',()=>{$('#team-switch-list').hidden?openTeamList():closeTeamList(true);});
$('#team-switch-trigger').addEventListener('keydown',event=>{if(['ArrowDown','ArrowUp'].includes(event.key)){event.preventDefault();openTeamList();}});
$('#team-switch-list').addEventListener('keydown',event=>{
  const options=[...event.currentTarget.querySelectorAll('[role="option"]')],index=options.indexOf(document.activeElement);
  if(event.key==='Escape'){event.preventDefault();closeTeamList(true);return;}
  if(!['ArrowDown','ArrowUp','Home','End'].includes(event.key))return;
  event.preventDefault();const next=event.key==='Home'?0:event.key==='End'?options.length-1:event.key==='ArrowDown'?Math.min(index+1,options.length-1):Math.max(index-1,0);options[next]?.focus();
});
$('.team-switcher').addEventListener('focusout',event=>{if(!event.currentTarget.contains(event.relatedTarget))closeTeamList();});
document.addEventListener('pointerdown',event=>{if(!$('.team-switcher').contains(event.target))closeTeamList();});

let protectionTimer;
function renderProtection(){
  clearTimeout(protectionTimer);
  const user=state.user, until=user?.protected_until;
  const notice=$('#account-protection'), label=$('#account-protection-label');
  notice.hidden=label.hidden=!until;
  if(!until)return;
  const minutes=Math.max(1,Math.ceil((Date.parse(until)-Date.now())/60000));
  label.textContent='只读保护 · 剩余 '+Math.floor(minutes/60)+' 小时 '+minutes%60+' 分钟';
  notice.textContent='账号处于只读保护期，将于 '+new Date(until).toLocaleString('zh-CN',{hour12:false})+' 恢复原有权限。';
  protectionTimer=setTimeout(async()=>{
    const me=await request('账号保护状态','GET','/v1/me',{auth:true,background:true});
    if(user!==state.user)return;
    if(me.ok&&me.payload.data.protected_until!==until)return loadIdentity();
    renderProtection();
  },60000);
}

function renderIdentity(){
  renderProtection();
  const name=state.user?.display_name||state.user?.email||(state.authKey?'身份与团队':'登录');
  $('#account-display-name').textContent=name;$('#account-menu-name').textContent=name;$('#account-avatar').textContent=Array.from(name)[0]?.toUpperCase()||'R';
  $('#identity-link').href=state.authKey?'/settings/identity':'/login';
  $('#account-email-label').textContent=state.user?.email||'';
  $('#logout-button').hidden=!state.authKey;
  for(const item of document.querySelectorAll('[data-platform-admin]'))item.hidden=!state.user?.platform_admin;
  $('#password-change-form').hidden=!state.sessionID;
  const userBox=$('#user-content');userBox.replaceChildren();
  if(!state.user){userBox.className='empty-content';userBox.textContent=state.authKey?'尚未读取用户身份。':'登录后查询用户身份。';$('#user-state').className='badge neutral';$('#user-state').textContent=state.authKey?'查询失败':'未查询';}
  else{
    userBox.className='definition-list';$('#user-state').className='badge success';$('#user-state').textContent=state.user.status==='active'?'有效':'已停用';
    for(const [label,value,mono]of [['用户名',state.user.display_name,false],['Email',state.user.email,false],['User UUID',state.user.id,true]]){
      const row=document.createElement('div'),term=document.createElement('dt'),description=document.createElement('dd');row.className='definition-row';term.textContent=label;description.textContent=value; if(mono)description.className='mono';row.append(term,description);userBox.append(row);
    }
  }
  $('#teams-count').textContent=String(state.teams.length);
  const list=$('#teams-list');list.replaceChildren();
  if(!state.teams.length){const empty=document.createElement('div');empty.className='empty-content';empty.textContent=state.noTeams?'尚未分配团队，请联系管理员。':state.authKey?'暂时无法读取团队。':'登录后查询团队。';list.append(empty);}
  else for(const team of state.teams){
    const row=document.createElement('div'),summary=document.createElement('div'),name=document.createElement('strong'),id=document.createElement('small'),role=document.createElement('span');
    row.className='team-row';summary.append(name,id);name.textContent=team.name;id.textContent=team.slug;role.className='badge neutral';role.textContent=team.platform?'平台管理员':RockRoles.labels(team);row.append(summary,role);list.append(row);
    const action=document.createElement(team.is_default?'span':'button');
    action.className=team.is_default?'team-default-tag':'button';action.textContent=team.is_default?'默认团队':'设为默认';row.append(action);
    if(!team.is_default){action.type='button';action.disabled=!!state.user?.protected_until;action.addEventListener('click',()=>setDefaultTeam(team));}
  }
  updateTeamSelects();
}

async function setDefaultTeam(team){
  const key=state.authKey,list=$('#teams-list'),feedback=$('#default-team-feedback');
  if(list.inert)return;
  list.inert=true;
  try{
    const result=await request('设置默认团队','PUT','/v1/me/default-team',{auth:true,body:{team_id:team.team_id}});
    if(key!==state.authKey)return;
    if(result.ok){for(const item of state.teams)item.is_default=item.team_id===team.team_id;renderIdentity();}
    feedback.hidden=false;feedback.className='inline-feedback '+(result.ok?'success':'error');
    feedback.textContent=result.ok?'下次登录将进入「'+team.name+'」。':authMessage(result);
  }finally{list.inert=false;}
}

function rememberTeam(){
  if (!state.user?.id) return;
  const key = 'rock.current-team.' + state.user.id;
  const teamID = $('#team-select').value;
  try {
    if (teamID) sessionStorage.setItem(key, teamID);
    else sessionStorage.removeItem(key);
  } catch {}
}

async function loadIdentity(){
  if(!state.authKey)return;
  const identityKey=state.authKey;
  hideFeedback();setAuthStatus('pending','查询中','GET /v1/me · GET /v1/me/teams');
  const [me,teams]=await Promise.all([
    request('当前用户','GET','/v1/me',{auth:true}),
    request('有效团队','GET','/v1/me/teams',{auth:true})
  ]);
  if(identityKey!==state.authKey)return;
  state.user=me.ok?me.payload?.data:null;
  const loaded=teams.ok&&Array.isArray(teams.payload?.data);
  state.teams=loaded?teams.payload.data:[];
  state.noTeams=Boolean(state.user&&loaded&&!state.teams.length);
  if(state.noTeams)try{
    sessionStorage.removeItem('rock.current-team.'+state.user.id);
    sessionStorage.removeItem('rock.business-return.'+state.user.id);
  }catch{ /* Storage is optional. */ }
  renderIdentity();
  if (state.user?.id && state.teams.length && !RockNavigation.platform) {
    const select = $('#team-select');
    if (!select.value) {
      const linked = RockNavigation.linkedTeam();
      let teamID = linked;
      if (linked === undefined) {
        try { teamID = sessionStorage.getItem('rock.current-team.' + state.user.id); } catch {}
        if (!state.teams.some(team => team.team_id === teamID)) teamID = state.teams.find(team=>team.is_default)?.team_id;
      } else if (!state.teams.some(team => team.team_id === linked)) {
        teamID = null;
        showFeedback('链接中的团队不可用，请重新选择。','error');
      }
      if (teamID) {
        select.value = teamID;
        updateTeamSelects();
      }
    }
    rememberTeam();
  }
  document.dispatchEvent(new Event('rock-identity'));
  if(me.ok&&loaded){
    const selected=$('#team-select').value;
    setAuthStatus('success','已连接',state.user?.display_name||state.user?.id||'身份查询成功');
    if (!new URLSearchParams(location.search).has('team') || selected) hideFeedback();
    if(selected){await Promise.all([loadTeamContext(),loadDevelopmentEnvironments()]);await loadProjects();}
    else{resetEnvironmentCatalogue();state.projects=[];state.workspaceOwners=[];state.workspaces=[];renderProjects([],'请选择一个有效团队。');updateWorkspaceProjectSelect();updateWorkspaceOwnerSelect();renderWorkspaces([],'请选择一个有效项目。');renderProjectDetail();}
  }else{
    resetEnvironmentCatalogue();
    state.projects=[];state.workspaceOwners=[];state.workspaces=[];renderProjects([],authMessage(!me.ok?me:teams));updateWorkspaceProjectSelect();updateWorkspaceOwnerSelect();renderWorkspaces([],authMessage(!me.ok?me:teams));renderProjectDetail(authMessage(!me.ok?me:teams));
    const failed=!me.ok?me:teams;setAuthStatus('error','认证失败',failed.payload?.error?.code||'身份查询失败');showFeedback(authMessage(failed),'error');
  }
}

let healthRequest=0;
async function checkHealth(){
  const serial=++healthRequest;
  setHealth('health','pending','检查中','GET /healthz');setHealth('ready','pending','检查中','GET /readyz');
  const results=await Promise.all([
    request('API 健康','GET','/healthz'),
    request('数据库就绪','GET','/readyz')
  ]);
  const [health,ready]=results;
  if(serial!==healthRequest)return;
  setHealth('health',health.ok?'success':'error',health.ok?'在线':'离线',health.ok?'/healthz · HTTP '+health.status:'/healthz · '+(health.payload?.error?.code||'不可达'));
  setHealth('ready',ready.ok?'success':'error',ready.ok?'就绪':'未就绪',ready.ok?'/readyz · HTTP '+ready.status:'/readyz · '+(ready.payload?.error?.code||'不可达'));
}

async function loadTeamContext(){
  const teamID=$('#team-select').value;if(!state.authKey||!teamID)return;
  const context=$('#context-result');context.hidden=false;context.replaceChildren();const pending=document.createElement('p');pending.textContent='正在解析团队上下文…';context.append(pending);
  const result=await request('团队上下文','GET','/v1/teams/'+encodeURIComponent(teamID)+'/context',{auth:true,teamID});
  if($('#team-select').value!==teamID)return;
  context.replaceChildren();
  if(!result.ok){context.className='context-result error';const message=document.createElement('p');message.textContent=authMessage(result);context.append(message);return;}
  context.className='context-result';const title=document.createElement('h4'),detail=document.createElement('p');title.textContent='团队上下文已解析';detail.textContent=[result.payload?.data?.name,RockRoles.labels(selectedMembership()),result.payload?.data?.membership_id].filter(Boolean).join(' / ');context.append(title,detail);
}

function directoryElement(tag,text,className=''){
  const element=document.createElement(tag);
  element.className=className;
  element.textContent=text;
  return element;
}

function directoryEmpty(body,message){
  const cell=body.insertRow().insertCell();
  cell.colSpan=body.closest('table').tHead.rows[0].cells.length;
  cell.className='empty-content';
  cell.textContent=message;
}

// Local lists know their total. Cursor-based endpoints can only report the current batch.
function tablePager(change, sizes=[10,20,50,100]){
  const bar=directoryElement('footer','','table-pager');
  const summary=directoryElement('span',''), size=document.createElement('select');
  const current=directoryElement('b','');
  let page=0,scope;
  bar.hidden=true;
  summary.setAttribute('aria-live','polite');
  bar.append(summary);
  if(sizes.length){
    const label=directoryElement('label','每页');
    size.setAttribute('aria-label','每页条数');
    for(const n of sizes)size.add(new Option(n,n));
    size.value='20';
    size.onchange=()=>go(0);
    label.append(size);
    bar.append(label);
  }
  function go(index){
    page=index;
    const surface=bar.closest('.work-surface,.oci-view');
    change(index);
    if(surface?.getBoundingClientRect().top<0)window.scrollTo({top:0,behavior:'instant'});
  }
  function arrow(direction,name){
    const button=directoryElement('button','');
    button.type='button';
    button.title=name;
    button.setAttribute('aria-label',name);
    button.innerHTML=ROCK_ICONS.ChevronRight;
    button.onclick=()=>go(page+direction);
    return button;
  }
  const prev=arrow(-1,'上一页'),next=arrow(1,'下一页');
  bar.append(prev,current,next);
  function show(index,count,more,total){
    page=index;
    bar.hidden=false;
    prev.disabled=!page;
    next.disabled=!more;
    const offset=page*Number(size.value);
    summary.textContent=total==null?'本页 '+count+' 项':total?`第 ${offset+1}–${offset+count} 项，共 ${total} 项`:'共 0 项';
    current.textContent=total==null?String(page+1):`${page+1} / ${Math.max(1,Math.ceil(total/Number(size.value)))}`;
  }
  function slice(items,key){
    if(scope!==key){scope=key;page=0;}
    const limit=Number(size.value);
    page=Math.min(page,Math.max(0,Math.ceil(items.length/limit)-1));
    const rows=items.slice(page*limit,(page+1)*limit);
    show(page,rows.length,(page+1)*limit<items.length,items.length);
    return rows;
  }
  return {bar,slice,show,get size(){return Number(size.value);}};
}

const projectPager=tablePager(()=>renderProjects(state.projects));
$('#projects-section .work-surface').append(projectPager.bar);
const projectSearch=$('#project-search');
const projectTime=new Intl.DateTimeFormat('zh-CN',{
  year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23'
});
const integrationStates=new Map([
  ['succeeded',['通过','success']],['running',['执行中','running']],['pending',['排队中','warning']],
  ['failed',['失败','error']],['canceled',['已取消','neutral']],['none',['未运行','neutral']]
]);
function resetProjectSearch(){
  projectSearch.value='';
}
$('#team-select').addEventListener('change',resetProjectSearch);
projectSearch.addEventListener('input',()=>{
  if(state.projects.length)renderProjects(state.projects);
});

function integrationState(project){
  const run=project.activity?.integration;
  return run ? run.status : 'none';
}

function hasProjectGit(project){
  return project.source_kind ? project.source_kind==='git' : Boolean(project.repository_url);
}

function projectActivityValue(key,text=''){
  const value=directoryElement('code',text);
  value.title=text;
  if(key==='deployment'){
    const [image,digest]=text.split('@',2);
    value.className='project-image';
    const path=directoryElement('span','');
    path.append(directoryElement('bdi',image));
    value.replaceChildren(path);
    if(digest)value.append(directoryElement('span','@'+digest,'project-digest'));
  }
  return value;
}

function renderProjects(values,message=''){
  const list=$('#projects-list');
  list.replaceChildren();
  const term=projectSearch.value.trim().toLowerCase();
  const items=values.filter(project=>{
    return !term||[project.name,project.project_number,project.slug,project.repository_url,project.description]
      .some(value=>value?.toLowerCase().includes(term));
  });
  $('#projects-count').textContent=String(items.length);
  const rows=projectPager.slice(items,$('#team-select').value+'|'+term);
  projectPager.bar.hidden=!!message;
  if(message||!items.length){
    directoryEmpty(list,message||(values.length?'没有匹配的工程项目。':'当前团队还没有登记项目。'));
    return;
  }
  for(const project of rows){
    const row=list.insertRow(),info=row.insertCell();
    row.className='project-entry';
    row.dataset.projectId=project.id;
    const name=directoryElement('a',project.name,'directory-name');
    name.href='/projects/detail?'+new URLSearchParams({team:project.team_id,project:project.id});
    name.title=[project.name,project.description?.trim()].filter(Boolean).join('\n');
    const number=directoryElement('code',project.project_number||project.slug,'directory-code');
    number.title=number.textContent;
    info.append(name,number);
    for(const key of ['code','integration','deployment']){
      const entry=project.activity?.[key],cell=row.insertCell();
      if(!entry && (key!=='integration'||!hasProjectGit(project))){
        const empty={code:hasProjectGit(project)?'暂无分支记录':'未关联仓库',integration:'-',deployment:'暂无部署记录'};
        cell.append(directoryElement('small',empty[key]));
        continue;
      }
      const line=directoryElement('div','','directory-value');
      cell.append(line);
      if(entry){
        line.append(projectActivityValue(key,entry.value));
        const date=new Date(entry.at);
        if(entry.at && Number.isFinite(date.getTime())){
          const time=directoryElement('time',projectTime.format(date));
          time.dateTime=entry.at;
          cell.append(time);
        }
      }
      if(key==='integration'){
        const [label,tone]=integrationStates.get(integrationState(project))||['未知','neutral'];
        line.append(directoryElement('span',label,'badge '+tone));
      }
    }
    const enter=directoryElement('a','进入','text-link');
    enter.href=name.href;
    enter.insertAdjacentHTML('beforeend',ROCK_ICONS.ChevronRight);
    enter.setAttribute('aria-label','进入 '+project.name);
    row.insertCell().append(enter);
  }
}

function detailProject(){
  if(location.pathname!=='/projects/detail')return null;
  const params=new URLSearchParams(location.search),teamID=params.get('team'),id=params.get('project');
  return teamID&&id&&teamID===$('#team-select').value?state.projects.find(project=>project.id===id&&project.team_id===teamID)||null:null;
}
const workspacePreview=$('#workspaces-section .workspace-preview');
workspacePreview.querySelector('.workspace-branch').innerHTML=ROCK_ICONS.GitBranch;
workspacePreview.querySelector('.workspace-terminal').innerHTML=ROCK_ICONS.Terminal;
$('#project-workspaces-view').append(workspacePreview.cloneNode(true));
for(const section of document.querySelectorAll('[data-page][data-preview]')){
  const preview=workspacePreview.cloneNode(true);
  preview.querySelector('p').remove();
  preview.querySelector('.workspace-terminal').innerHTML=ROCK_ICONS[section.dataset.preview];
  const surface=section.querySelector('.work-surface');
  surface.hidden=true;
  surface.before(preview);
}
function projectViewURL(project,view,extra={}){
  return '/projects/detail?'+new URLSearchParams({team:project.team_id,project:project.id,view,...extra});
}
function projectTrail(project,view,children=[]){
  const parts=[];
  if(project){
    parts.push({name:project.name,href:projectViewURL(project,'overview')});
    if(view!=='overview'){
      const name=$('#project-tab-'+(view==='verification'?'outputs':view)).textContent;
      parts.push({name,href:projectViewURL(project,view)},...children);
    }
  }
  const current=parts.pop();
  RockNavigation.detailTitle('/projects/detail',current?.name,undefined,parts);
}
function renderProjectDetail(message=''){
  const current=detailProject();
  const requested=new URLSearchParams(location.search).get('view');
  const git=current && hasProjectGit(current);
  const views=git?['repository','workspaces','integration','verification','settings','outputs']:['workspaces','settings','outputs'];
  const view=views.includes(requested)?requested:'overview';
  for(const name of ['overview','outputs'])document.dispatchEvent(new CustomEvent('rock-'+name+'-context',{detail:view===name?current:null}));
  if(location.pathname!=='/projects/detail'){document.dispatchEvent(new CustomEvent('rock-repository-context',{detail:null}));document.dispatchEvent(new CustomEvent('rock-ci-context',{detail:null}));return;}
  const params=new URLSearchParams(location.search),teamID=params.get('team'),id=params.get('project'),project=current,empty=$('#project-detail-empty');
  projectTrail(project,view);
  $('.project-detail-heading').hidden=!project;
  $('#project-detail-content').hidden=!project;empty.hidden=Boolean(project);
  if(!project){document.dispatchEvent(new CustomEvent('rock-repository-context',{detail:null}));document.dispatchEvent(new CustomEvent('rock-ci-context',{detail:null}));empty.textContent=!teamID||!id?'项目链接无效。':!state.user?'正在读取用户身份…':!$('#team-select').value?'请选择对应团队。':teamID!==$('#team-select').value?'项目不属于当前团队，请切换团队。':message||'项目不存在或无权访问。';return;}
  $('#project-detail-name').textContent=project.name;$('#project-detail-status').textContent=project.status==='active'?'正常':project.status;
  $('#project-detail-number').textContent=project.project_number||project.slug;
  if(view==='settings'){
    const facts=[['项目名称',project.name],['项目编号',project.project_number||project.slug],['默认分支',project.default_branch],
      ['仓库地址',project.repository_url],['备注',project.description]];
    $('#project-facts').replaceChildren(...facts.filter(([,value])=>value).map(([label,value])=>{
      const group=document.createElement('div'),key=document.createElement('dt'),field=document.createElement('dd');
      key.textContent=label;field.textContent=value;group.append(key,field);return group;
    }));
  }
  for(const id of ['project-tab-repository','project-tab-integration'])$('#'+id).hidden=!git;
  $('#project-return-outputs').href=projectViewURL(project,'outputs');
  const tab=view==='verification'?'outputs':view;
  for(const button of document.querySelectorAll('[data-project-view]')){const active=button.dataset.projectView===tab;button.setAttribute('aria-selected',String(active));button.tabIndex=active?0:-1;}
  for(const panel of document.querySelectorAll('[data-project-panel]'))panel.hidden=panel.dataset.projectPanel!==view;
  document.dispatchEvent(new CustomEvent('rock-repository-context',{detail:view==='repository'?project:null}));
  document.dispatchEvent(new CustomEvent('rock-ci-context',{detail:view==='integration'?project:null}));
  document.dispatchEvent(new Event('rock-verification-context'));
}
function syncProjectDetail(){
  if(location.pathname!=='/projects/detail')return;
  const project=detailProject();renderProjectDetail();if(!project)return;
  if($('#project-settings-select').value!==project.id){$('#project-settings-select').value=project.id;loadProjectConfiguration();}
}

async function loadProjects(){
  const teamID=$('#team-select').value,token=state.authKey,generation=++state.projectRequest;
  if(!state.authKey||!teamID){state.projects=[];state.workspaces=[];renderProjects([],state.authKey?'请选择一个有效团队。':'登录并选择团队后查询项目。');updateWorkspaceProjectSelect();renderWorkspaces([],state.authKey?'请选择一个有效团队。':'登录并选择团队后查询开发空间。');renderProjectDetail();return;}
  renderProjectDetail('正在查询项目…');
  const result=await request('团队项目','GET','/v1/teams/'+encodeURIComponent(teamID)+'/projects',{auth:true,teamID});
  if(state.projectRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID)return;
  if(!result.ok){state.projects=[];state.workspaces=[];renderProjects([],authMessage(result));updateWorkspaceProjectSelect();renderWorkspaces([],authMessage(result));renderProjectDetail(authMessage(result));return;}
  state.projects=Array.isArray(result.payload?.data)?result.payload.data:[];renderProjects(state.projects);updateWorkspaceProjectSelect();renderProjectDetail();await loadProjectConfiguration();
}

function updateWorkspaceProjectSelect(){
  const select=$('#workspace-project-select'),selected=select.value;select.replaceChildren();
  const gitProjects=state.projects.filter(hasProjectGit);
  select.append(new Option(gitProjects.length?'选择工程项目':'暂无关联 Git 仓库的项目',''));
  for(const project of gitProjects)select.append(new Option(project.name+' / '+(project.project_number||project.slug),project.id));
  const detail=detailProject();
  if(detail && hasProjectGit(detail))select.value=detail.id;
  else if(gitProjects.some(project=>project.id===selected))select.value=selected;
  else if(gitProjects.length)select.value=gitProjects[0].id;
  select.disabled=!state.authKey||!gitProjects.length;
  const project=state.projects.find(value=>value.id===select.value);
  if(project)$('#workspace-source-branch').value=project.default_branch;
  const settings=$('#project-settings-select'),settingsSelected=settings.value;
  settings.replaceChildren(new Option(state.projects.length?'选择工程项目':'先查询项目',''));
  for(const value of state.projects)settings.append(new Option(value.name+' / '+value.slug,value.id));
  settings.value=detail?.id||(state.projects.some(value=>value.id===settingsSelected)?settingsSelected:state.projects[0]?.id||'');
  settings.disabled=!state.authKey||!state.projects.length;
  if(!state.projects.length)resetProjectConfiguration();
}

function projectDefaultFeedback(message,tone=''){
  const target=$('#project-default-feedback');target.hidden=false;target.className='inline-feedback '+tone;target.textContent=message;
}

function resetProjectConfiguration(){
  document.dispatchEvent(new CustomEvent('rock-project-settings',{detail:null}));
  state.settingsRequest++;state.settingsConfigVersion=0;state.settingsVersions=[];
  $('#project-default-environment').replaceChildren(new Option('不设默认环境',''));
  $('#project-default-environment').disabled=true;
  $('#project-default-version').replaceChildren(new Option('先选择开发环境',''));
  $('#project-default-version').disabled=true;$('#project-default-save').disabled=true;
  $('#project-default-detail').textContent='';$('#project-config-version').textContent='尚未选择项目';$('#project-default-feedback').hidden=true;
}

async function loadProjectConfiguration(){
  resetProjectConfiguration();
  const project=state.projects.find(value=>value.id===$('#project-settings-select').value);
  if(!project||!state.authKey)return;
  const generation=state.settingsRequest,teamID=$('#team-select').value,token=state.authKey;
  state.settingsConfigVersion=project.config_version;
  document.dispatchEvent(new CustomEvent('rock-project-settings',{detail:project}));
  $('#project-config-version').textContent='配置版本 / '+project.config_version;
  const environmentSelect=$('#project-default-environment');
  for(const environment of state.environments)environmentSelect.append(new Option(environment.name+' / '+(environment.scope==='platform'?'平台预置':'团队自定义'),environment.id));
  let version=null;
  if(project.default_environment_version_id){
    $('#project-default-detail').textContent='正在读取默认版本…';
    const result=await request('项目默认版本','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environment-versions/'+encodeURIComponent(project.default_environment_version_id),{auth:true,teamID});
    if(state.settingsRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID||$('#project-settings-select').value!==project.id)return;
    if(!result.ok){$('#project-default-detail').textContent='';projectDefaultFeedback(authMessage(result),'error');return;}
    version=result.payload.data;
    if(!state.environments.some(value=>value.id===version.environment_id)){
      $('#project-default-detail').textContent='';projectDefaultFeedback('环境目录尚未就绪，请重新查询开发环境。','error');return;
    }
    environmentSelect.value=version.environment_id;
  }
  environmentSelect.disabled=!RockRoles.canDevelop(selectedMembership());
  await loadProjectDefaultVersions(version?.id||'');
}

async function loadProjectDefaultVersions(preferred=''){
  const generation=++state.settingsRequest,teamID=$('#team-select').value,token=state.authKey,projectID=$('#project-settings-select').value,environmentID=$('#project-default-environment').value;
  state.settingsVersions=[];$('#project-default-save').disabled=true;$('#project-default-version').disabled=true;
  $('#project-default-version').replaceChildren(new Option(environmentID?'正在查询版本…':'不设默认版本',''));
  $('#project-default-detail').textContent='';$('#project-default-feedback').hidden=true;
  if(!projectID||!token||!state.settingsConfigVersion)return;
  if(!environmentID){$('#project-default-save').disabled=!RockRoles.canDevelop(selectedMembership());return;}
  const result=await request('项目可用版本','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environments/'+encodeURIComponent(environmentID)+'/versions',{auth:true,teamID});
  if(state.settingsRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID||$('#project-settings-select').value!==projectID||$('#project-default-environment').value!==environmentID)return;
  if(!result.ok){projectDefaultFeedback(authMessage(result),'error');return;}
  state.settingsVersions=result.payload.data;
  const select=$('#project-default-version');select.replaceChildren(new Option(state.settingsVersions.length?'选择固定版本':'此环境还没有镜像版本',''));
  for(const version of state.settingsVersions)select.append(new Option(version.name,version.id));
  select.value=state.settingsVersions.some(value=>value.id===preferred)?preferred:state.settingsVersions[0]?.id||'';
  select.disabled=!state.settingsVersions.length||!RockRoles.canDevelop(selectedMembership());
  updateProjectDefaultDetail();
}

function updateProjectDefaultDetail(){
  const version=state.settingsVersions.find(value=>value.id===$('#project-default-version').value);
  $('#project-default-detail').textContent=version?.image_reference||'';
  $('#project-default-save').disabled=!RockRoles.canDevelop(selectedMembership())||!state.settingsConfigVersion||Boolean($('#project-default-environment').value&&!version);
}

async function saveProjectDefault(event){
  event.preventDefault();
  const teamID=$('#team-select').value,projectID=$('#project-settings-select').value,versionID=$('#project-default-version').value;
  if(!state.authKey||!teamID||!projectID||!state.settingsConfigVersion||($('#project-default-environment').value&&!versionID))return;
  $('#project-default-save').disabled=true;
  const token=state.authKey;
  const result=await request('保存项目默认环境','PATCH','/v1/teams/'+encodeURIComponent(teamID)+'/projects/'+encodeURIComponent(projectID)+'/default-environment',{auth:true,teamID,command:true,body:{expected_version:state.settingsConfigVersion,environment_version_id:versionID||null}});
  if(state.authKey!==token||$('#team-select').value!==teamID||$('#project-settings-select').value!==projectID)return;
  if(!result.ok){projectDefaultFeedback(authMessage(result)+(result.payload?.error?.code==='CONCURRENT_MODIFICATION'?' 请重新查询项目后再保存。':''),'error');updateProjectDefaultDetail();return;}
  await loadProjects();projectDefaultFeedback('项目默认环境已保存。Operation ID: '+result.item.operationID,'success');
}

async function applyWorkspaceProjectDefault(){
  const generation=++state.workspaceDefaultRequest,teamID=$('#team-select').value,token=state.authKey;
  const project=state.projects.find(value=>value.id===$('#workspace-project-select').value);
  if(!project||!token)return;
  if(!project.default_environment_version_id){await loadEnvironmentVersions(true);return;}
  state.workspaceVersionRequest++;
  $('#workspace-create-form input[value="catalogue"]').checked=true;
  state.workspaceVersions=[];updateWorkspaceVersionSelect('正在读取项目默认版本…');
  const result=await request('Workspace 默认版本','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environment-versions/'+encodeURIComponent(project.default_environment_version_id),{auth:true,teamID});
  if(state.workspaceDefaultRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID||$('#workspace-project-select').value!==project.id)return;
  if(!result.ok){$('#workspace-version-detail').textContent=authMessage(result);return;}
  const version=result.payload.data;
  if(!state.environments.some(value=>value.id===version.environment_id)){$('#workspace-version-detail').textContent='请重新查询开发环境。';return;}
  $('#workspace-environment-select').value=version.environment_id;
  await loadEnvironmentVersions(true,version.id);
}

function updateWorkspaceOwnerSelect(){
  const select=$('#workspace-owner-select'),selected=select.value;select.replaceChildren();
  const placeholder=document.createElement('option');placeholder.value='';placeholder.textContent=state.workspaceOwners.length?'选择 Workspace Owner':'当前团队没有可分配成员';select.append(placeholder);
  for(const owner of state.workspaceOwners){const option=document.createElement('option');option.value=owner.user_id;option.textContent=[owner.display_name||owner.user_id,RockRoles.labels(owner)].filter(Boolean).join(' / ');select.append(option);}
  if(state.workspaceOwners.some(owner=>owner.user_id===selected))select.value=selected;
  else if(state.user&&state.workspaceOwners.some(owner=>owner.user_id===state.user.id))select.value=state.user.id;
  select.disabled=!state.authKey||!state.workspaceOwners.length;
}

function environmentFeedback(message,tone=''){
  const target=$('#environment-feedback');target.hidden=false;target.className='inline-feedback '+tone;target.textContent=message;
}

function fillEnvironmentSelect(select,selected){
  select.replaceChildren(new Option(state.environments.length?'选择开发环境':'当前团队没有可用环境',''));
  for(const environment of state.environments)select.append(new Option(environment.name+' / '+(environment.scope==='platform'?'平台预置':'团队自定义'),environment.id));
  select.value=state.environments.some(value=>value.id===selected)?selected:state.environments[0]?.id||'';
  select.disabled=!state.authKey||!state.environments.length;
}

function renderEnvironmentCatalogue(message=''){
  const list=$('#environments-list');list.replaceChildren();$('#environments-count').textContent=String(state.environments.length);
  if(message||!state.environments.length){const empty=document.createElement('div');empty.className='empty-content';empty.textContent=message||'暂无开发环境。';list.append(empty);return;}
  for(const environment of state.environments){
    const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),scope=document.createElement('span'),detail=document.createElement('p');
    row.className='project-row';heading.className='project-row-heading';name.textContent=environment.name;scope.className='badge neutral';scope.textContent=environment.scope==='platform'?'平台预置':'团队自定义';heading.append(name,scope);
    detail.textContent=environment.slug+(environment.description?' / '+environment.description:'');row.append(heading,detail);list.append(row);
  }
}

function renderEnvironmentVersions(message=''){
  const list=$('#environment-versions-list');list.replaceChildren();$('#environment-versions-count').textContent=String(state.environmentVersions.length);
  if(message||!state.environmentVersions.length){const empty=document.createElement('div');empty.className='empty-content';empty.textContent=message||'尚无版本，请登记一个镜像版本。';list.append(empty);document.dispatchEvent(new Event('rock-environment-versions'));return;}
  for(const version of state.environmentVersions){
    const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),image=document.createElement('p'),config=document.createElement('p');
    row.className='project-row';row.dataset.environmentVersion=version.id;heading.className='project-row-heading';name.textContent=version.name;status.className='badge neutral';status.textContent='已登记';heading.append(name,status);
    image.className='mono';image.textContent=version.image_reference;config.className='environment-config';config.textContent='IDE '+version.ide_port+version.ide_path+' · SSH '+version.ssh_port+' · '+version.run_user+' · '+(version.ai_tools.join(', ')||'无内置 AI 工具')+(version.registry_credential_id?' · 已授权镜像拉取':'');row.append(heading,image,config);list.append(row);
  }
  document.dispatchEvent(new Event('rock-environment-versions'));
}

function resetEnvironmentCatalogue(message='登录并选择团队后查询环境。'){
  state.workspaceDefaultRequest++;
  resetProjectConfiguration();
  state.environments=[];state.environmentVersions=[];state.workspaceVersions=[];
  state.catalogueRequest++;state.versionRequest++;state.workspaceVersionRequest++;
  for(const selector of ['#environments-list','#environment-versions-list','#workspace-catalogue-fields'])$(selector).setAttribute('aria-busy','false');
  $('#environment-feedback').hidden=true;
  fillEnvironmentSelect($('#version-environment-select'),'');fillEnvironmentSelect($('#workspace-environment-select'),'');
  renderEnvironmentCatalogue(message);renderEnvironmentVersions('选择环境后查询版本。');
  updateWorkspaceVersionSelect();updateWorkspaceImageSource();
}

function updateWorkspaceImageSource(){
  const catalogue=$('#workspace-create-form input[name="image_source"]:checked').value==='catalogue';
  $('#workspace-catalogue-fields').hidden=!catalogue;$('#workspace-direct-fields').hidden=catalogue;
  $('#workspace-image-reference').disabled=catalogue;$('#workspace-image-reference').required=!catalogue;
  $('#workspace-environment-select').disabled=!catalogue||!state.environments.length;
  $('#workspace-environment-version').disabled=!catalogue||!state.workspaceVersions.length;
}

function updateWorkspaceVersionDetail(){
  const version=state.workspaceVersions.find(value=>value.id===$('#workspace-environment-version').value);
  $('#workspace-version-detail').textContent=version?version.image_reference:'';
  document.dispatchEvent(new Event('rock-workspace-version'));
}

function updateWorkspaceVersionSelect(message=''){
  const select=$('#workspace-environment-version'),selected=select.value;
  select.replaceChildren(new Option(message||(state.workspaceVersions.length?'选择固定版本':'此环境还没有镜像版本'),''));
  for(const version of state.workspaceVersions)select.append(new Option(version.name,version.id));
  select.value=state.workspaceVersions.some(value=>value.id===selected)?selected:state.workspaceVersions[0]?.id||'';
  updateWorkspaceImageSource();updateWorkspaceVersionDetail();
}

async function loadEnvironmentVersions(workspace=false,preferred=''){
  const selectedVersion=preferred||$('#workspace-environment-version').value;
  const select=$(workspace?'#workspace-environment-select':'#version-environment-select'),environmentID=select.value,teamID=$('#team-select').value,token=state.authKey;
  const requestKey=workspace?'workspaceVersionRequest':'versionRequest',generation=++state[requestKey];
  const list=$(workspace?'#workspace-catalogue-fields':'#environment-versions-list');
  if(workspace){state.workspaceVersions=[];updateWorkspaceVersionSelect(environmentID?'正在查询版本…':'先选择开发环境');}
  else{state.environmentVersions=[];renderEnvironmentVersions(environmentID?'正在查询版本…':'选择环境后查询版本。');}
  list.setAttribute('aria-busy',String(Boolean(token&&teamID&&environmentID)));
  if(!token||!teamID||!environmentID)return;
  const result=await request('开发环境版本','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environments/'+encodeURIComponent(environmentID)+'/versions',{auth:true,teamID});
  if(state[requestKey]!==generation||state.authKey!==token||$('#team-select').value!==teamID||select.value!==environmentID)return;
  list.setAttribute('aria-busy','false');
  const versions=result.ok&&Array.isArray(result.payload?.data)?result.payload.data:[];
  if(workspace){state.workspaceVersions=versions;updateWorkspaceVersionSelect(result.ok?'':authMessage(result));if(versions.some(value=>value.id===selectedVersion)){$('#workspace-environment-version').value=selectedVersion;updateWorkspaceVersionDetail();}}
  else{state.environmentVersions=versions;renderEnvironmentVersions(result.ok?'':authMessage(result));}
}

async function loadDevelopmentEnvironments(){
  const teamID=$('#team-select').value,token=state.authKey;
  const selected=$('#version-environment-select').value,workspaceSelected=$('#workspace-environment-select').value;
  resetEnvironmentCatalogue(token&&teamID?'正在查询开发环境…':'请选择有效团队。');
  const generation=state.catalogueRequest;
  const list=$('#environments-list');list.setAttribute('aria-busy',String(Boolean(token&&teamID)));
  if(!token||!teamID)return;
  const result=await request('开发环境目录','GET','/v1/teams/'+encodeURIComponent(teamID)+'/development-environments',{auth:true,teamID});
  if(state.catalogueRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID)return;
  list.setAttribute('aria-busy','false');
  state.environments=result.ok&&Array.isArray(result.payload?.data)?result.payload.data:[];
  renderEnvironmentCatalogue(result.ok?'':authMessage(result));
  fillEnvironmentSelect($('#version-environment-select'),selected);fillEnvironmentSelect($('#workspace-environment-select'),workspaceSelected);
  await Promise.all([loadEnvironmentVersions(),loadEnvironmentVersions(true)]);
  await loadProjectConfiguration();
}

async function createDevelopmentEnvironment(event){
  event.preventDefault();const form=event.currentTarget,data=new FormData(form),teamID=$('#team-select').value,platform=data.get('scope')==='platform',submit=form.querySelector('button[type="submit"]');
  if(!state.authKey||(!platform&&!teamID)){environmentFeedback('请先登录并选择有效团队。','error');return;}
  submit.disabled=true;form.setAttribute('aria-busy','true');
  try{
    const path=platform?'/v1/development-environments':'/v1/teams/'+encodeURIComponent(teamID)+'/development-environments';
    const result=await request('登记开发环境','POST',path,{auth:true,teamID:platform?'':teamID,body:{slug:data.get('slug'),name:data.get('name'),description:data.get('description')},command:true});
    if(!result.ok){environmentFeedback(authMessage(result),'error');return;}
    form.reset();await loadDevelopmentEnvironments();environmentFeedback('开发环境已登记。Operation ID: '+result.item.operationID,'success');
  }finally{submit.disabled=false;form.setAttribute('aria-busy','false');}
}

async function createDevelopmentEnvironmentVersion(event){
  event.preventDefault();const form=event.currentTarget,data=new FormData(form),teamID=$('#team-select').value,environmentID=$('#version-environment-select').value,environment=state.environments.find(value=>value.id===environmentID),submit=form.querySelector('button[type="submit"]');
  if(!state.authKey||!teamID||!environment){environmentFeedback('请先选择有效团队和开发环境。','error');return;}
  const startup=String(data.get('startup_command')).replace(/\r\n/g,'\n');
  const body={name:data.get('name'),image_reference:data.get('image_reference'),ide_port:Number(data.get('ide_port')),ide_path:data.get('ide_path'),healthcheck_path:data.get('healthcheck_path'),ssh_port:Number(data.get('ssh_port')),ssh_user:data.get('ssh_user'),run_user:data.get('run_user'),startup_command:startup?startup.split('\n'):[],ai_tools:data.getAll('ai_tools')};
  const credentialID=$('#environment-registry-credential').value;
  if(credentialID){if(!$('#environment-registry-grant').checked){environmentFeedback('请确认镜像拉取和衍生构建授权。','error');return;}body.registry_credential_id=credentialID;}
  const platform=environment.scope==='platform',path=(platform?'/v1':'/v1/teams/'+encodeURIComponent(teamID))+'/development-environments/'+encodeURIComponent(environmentID)+'/versions';
  submit.disabled=true;form.setAttribute('aria-busy','true');
  try{
    const result=await request('登记环境版本','POST',path,{auth:true,teamID:platform?'':teamID,body,command:true});
    if(!result.ok){environmentFeedback(authMessage(result),'error');return;}
    form.reset();$('#version-environment-select').value=environmentID;
    await Promise.all([loadEnvironmentVersions(),loadEnvironmentVersions(true)]);environmentFeedback('新版本已登记，已有 Workspace 保持原版本。Operation ID: '+result.item.operationID,'success');
  }finally{submit.disabled=false;form.setAttribute('aria-busy','false');}
}


function renderWorkspaces(values,message=''){
  clearTimeout(state.workspacePollTimer);
  const list=$('#workspaces-list');list.replaceChildren();$('#workspaces-count').textContent=String(values.length);
  if(message||!values.length){const empty=document.createElement('div');empty.className='empty-content';empty.textContent=message||'当前项目还没有开发空间。';list.append(empty);return;}
  for(const workspace of values){
    const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),details=document.createElement('p'),owner=document.createElement('p'),image=document.createElement('p'),noteForm=document.createElement('form'),noteInput=document.createElement('input'),save=document.createElement('button');
    const health=workspace.health?.status||'unknown',healthy=workspace.status==='ready'&&health==='healthy';
    row.className='workspace-row';row.dataset.workspaceId=workspace.id;heading.className='project-row-heading';name.textContent=workspace.name;status.className='badge '+(workspace.status==='failed'||workspace.status==='ready'&&!healthy?'error':healthy?'success':'neutral');status.textContent=workspace.status==='ready'?({healthy:'运行正常',degraded:'服务异常',unknown:'健康状态未知',stale:'检查已过期'}[health]||'健康状态未知'):workspace.status;heading.append(name,status);
    details.className='mono';details.textContent=workspace.source_branch+'@'+workspace.source_commit+' → '+workspace.work_branch;
    const ownerRecord=state.workspaceOwners.find(value=>value.user_id===workspace.owner_user_id);
    owner.className='workspace-owner';owner.textContent='Owner '+(ownerRecord?ownerRecord.display_name||ownerRecord.user_id:workspace.owner_user_id)+' / Version '+workspace.version;
    image.className='mono workspace-image';image.textContent=workspace.image_reference;
    noteForm.className='workspace-note-form';noteForm.dataset.workspace=workspace.id;noteForm.dataset.version=String(workspace.version);
    noteInput.name='note';noteInput.maxLength=500;noteInput.value=workspace.note;noteInput.setAttribute('aria-label','开发空间备注');noteInput.placeholder='平台备注';
    noteInput.readOnly=!RockRoles.canDevelop(selectedMembership());save.hidden=noteInput.readOnly;
    save.className='button';save.type='submit';save.textContent='保存备注';noteForm.append(noteInput,save);
    row.append(heading,details,owner,image);
    if(workspace.environment_version_id){const version=document.createElement('p');version.className='environment-config mono';version.textContent='固定环境版本 / '+workspace.environment_version_id;row.append(version);}
    if(workspace.model_binding_id){const model=document.createElement('p');model.className='environment-config mono';model.textContent='AI / '+workspace.model_binding_id+' / '+(workspace.runtime.model_ready?'已配置，启动命令 rock-ai':workspace.runtime.model_error_code||'尚未就绪');row.append(model);}
    row.append(workspaceRuntimeView(workspace),noteForm);list.append(row);
  }
  scheduleWorkspaceRefresh();
}

function workspaceRuntimeView(workspace){
  const runtime=workspace.runtime||{},box=document.createElement('div'),phase=document.createElement('p');box.className='workspace-runtime';
  const phases={starting:'Worker 已领取请求',pulling_image:'拉取固定镜像',allocating_storage:'分配持久卷',preparing_code:'准备持久卷与代码',starting_environment:'启动开发环境',checking_services:'检查 IDE 与 SSH 服务',ready:workspace.ide_available?'环境检查通过，可连接 Web IDE':'环境检查通过，IDE 网关未就绪',failed:'运行操作失败',queued:'等待 Worker 重试',create_queued:'等待 Worker 重试创建',pause_queued:'等待暂停',pause_running:'正在停止开发环境',resume_queued:'等待恢复',resume_running:'正在恢复原开发环境',recycle_queued:'等待回收计算实例',recycle_running:'正在释放计算实例',paused:'已暂停，代码与持久数据已保留',recycled:'计算实例已回收，持久卷与备注已保留'};
  phase.textContent=workspace.status==='ready'?'开发环境已创建':phases[runtime.phase]||(workspace.status==='requested'?'等待运行时 Worker':'尚无运行时检查');
  if(runtime.backend==='kubernetes'||runtime.backend==='docker')phase.textContent+=' · '+(runtime.backend==='kubernetes'?'Kubernetes':'Docker');
  box.append(phase);
  const health=workspace.health||{status:'unknown'};
  if(workspace.status==='ready'){
    const observation=document.createElement('p');observation.className=health.status==='healthy'?'runtime-health':'runtime-health runtime-error';observation.dataset.workspaceHealth=health.status;observation.setAttribute('role','status');
    const descriptions={healthy:'运行检查通过',degraded:'运行检查发现异常',unknown:'无法确认运行状态，连接已关闭',stale:'健康检查已过期，连接已关闭'};
    observation.textContent=descriptions[health.status]||descriptions.unknown;
    if(health.checked_at){const time=document.createElement('time');time.dateTime=health.checked_at;time.textContent=' · 最近检查 '+new Date(health.checked_at).toLocaleTimeString();observation.append(time);}box.append(observation);
    if(health.error_code){
      const errors={WORKSPACE_INSTANCE_STOPPED:'计算实例已停止，可暂停后恢复。',WORKSPACE_INSTANCE_MISSING:'计算实例不存在，请管理员检查运行资源。',WORKSPACE_IDE_UNHEALTHY:'IDE 服务无响应，可通过 SSH 排查或暂停后恢复。',WORKSPACE_SSH_UNHEALTHY:'SSH 服务无响应，可通过 Web IDE 排查或暂停后恢复。',WORKSPACE_SERVICES_UNHEALTHY:'IDE 与 SSH 均未通过检查，可暂停后恢复。',WORKSPACE_DOCKER_UNAVAILABLE:'无法连接运行节点，请管理员检查 Worker 与 Docker。',WORKSPACE_RESOURCE_CONFLICT:'实例归属、镜像或持久卷不匹配，请管理员检查。',WORKSPACE_HEALTH_CHECK_FAILED:'无法完成服务检查，可暂停后恢复，或联系管理员。'};
      const error=document.createElement('p');error.className='runtime-error';error.textContent=health.error_code+' · '+(errors[health.error_code]||'请管理员检查运行节点。');box.append(error);
    }
  }
  if(runtime.phase&&runtime.phase!=='queued'){
    const checks=document.createElement('div');checks.className='runtime-checks';
    for(const [label,ready] of [['持久卷',runtime.volume_ready],['代码',runtime.code_ready],['IDE',runtime.ide_ready],['SSH',runtime.ssh_ready]]){const item=document.createElement('span'),service=['IDE','SSH'].includes(label),unknown=workspace.status==='ready'&&service&&['unknown','stale'].includes(health.status);item.className=ready&&!unknown?'success':'';item.textContent=label+' / '+(unknown?'待重新检查':ready?service?'运行正常':'准备完成':['paused','recycled'].includes(workspace.status)&&service?'已停止':workspace.status==='ready'&&service?'不可用':'待检查');checks.append(item);}box.append(checks);
  }
  if(runtime.error_code){
    const errors={WORKSPACE_IMAGE_PULL_FAILED:'检查镜像 digest、镜像仓库权限和网络。',WORKSPACE_CODE_PREPARATION_FAILED:'检查 Git 准备镜像、仓库授权、来源分支及 Commit。',WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE:'仓库凭据已撤销或创建者不再具备团队开发权限，请检查项目仓库授权。',WORKSPACE_REPOSITORY_BINDING_CHANGED:'项目仓库授权已变化，请按当前配置新建开发空间。',WORKSPACE_GIT_HELPER_UNAVAILABLE:'请管理员检查可信 Git 准备镜像配置。',WORKSPACE_GIT_ENCRYPTION_UNAVAILABLE:'请管理员检查 Worker 的凭据加密配置。',WORKSPACE_GIT_SECRET_DELIVERY_FAILED:'临时 Git 认证交付失败，请重试或联系管理员检查运行时。',WORKSPACE_GIT_HELPER_CLEANUP_FAILED:'Git 临时资源清理失败，请管理员检查后重试。',WORKSPACE_READINESS_TIMEOUT:'检查 IDE 健康路径、SSH 端口及镜像启动配置。',WORKSPACE_OWNER_NOT_ELIGIBLE:'Owner 已不具备团队开发权限，请先恢复有效成员关系。',WORKSPACE_DOCKER_UNAVAILABLE:'检查运行时 Worker 与 Docker Engine 连接。',WORKSPACE_RESOURCE_CONFLICT:'同名资源的归属或固定输入不匹配，需要管理员检查。'};
    errors.REGISTRY_CREDENTIAL_UNAVAILABLE='镜像仓库凭据已撤销、归属权限已变化或 Worker 未配置解密密钥，请登记新凭据和环境版本。';
    Object.assign(errors,{
      WORKSPACE_RUNTIME_UNAVAILABLE:'当前运行时 Worker 尚未配置，请联系管理员。',
      WORKSPACE_KUBERNETES_UNAVAILABLE:'检查 Kubernetes API 连通性和 Worker 集群认证。',
      WORKSPACE_KUBERNETES_ACCESS_DENIED:'检查 Workspace 专用命名空间的资源权限。',
      WORKSPACE_KUBERNETES_USER_INVALID:'Kubernetes 开发镜像需配置非 root 数字 UID:GID。',
      WORKSPACE_KUBERNETES_CREDENTIALS_UNSUPPORTED:'当前 Kubernetes 适配暂不支持此凭证或模型绑定。',
      WORKSPACE_NETWORK_CONFIGURATION_INVALID:'检查开发空间的 DNS、网关及允许访问的网络范围。',
      WORKSPACE_NETWORK_BASELINE_MISSING:'管理员需配置开发空间命名空间的默认拒绝策略。',
      WORKSPACE_NETWORK_BASELINE_INVALID:'开发空间的网络隔离基线不符合要求。',
      WORKSPACE_NETWORK_MISSING:'已登记的网络策略缺失，请管理员检查。',
      WORKSPACE_VOLUME_MISSING:'原持久卷缺失，请管理员检查存储，避免覆盖工作数据。',
      WORKSPACE_VOLUME_LOST:'持久卷失效，请管理员检查存储。',
      WORKSPACE_POD_TERMINATED:'计算 Pod 已退出，请检查容器或初始化日志。'
    });
    const error=document.createElement('p');error.className='runtime-error';error.textContent=runtime.error_code+' · '+(errors[runtime.error_code]||'请管理员检查运行时配置后重试。');box.append(error);
  }
  const member=selectedMembership();
  const canManage=RockRoles.has(member,'admin')||(RockRoles.canDevelop(member)&&workspace.owner_user_id===state.user?.id);
  const actions=document.createElement('div');actions.className='workspace-actions';
  if(workspace.ide_available){
    const open=document.createElement('button');open.className='button';open.type='button';open.dataset.openWorkspaceIde=workspace.id;open.textContent='打开 Web IDE';actions.append(open);
  }
  if(workspace.ssh_available){const ssh=document.createElement('button');ssh.className='button';ssh.type='button';ssh.dataset.workspaceSsh=workspace.id;ssh.textContent='SSH 连接';actions.append(ssh);}
  if(workspace.status==='failed'&&canManage){
    const retry=document.createElement('button');retry.className='button';retry.type='button';retry.dataset.retryWorkspace=workspace.id;retry.textContent=runtime.action&&runtime.action!=='create'?'重试'+({pause:'暂停',resume:'恢复',recycle:'回收'}[runtime.action]||'操作'):'重试创建';actions.append(retry);
  }
  if(canManage){
    for(const [action,label,enabled] of [['pause','暂停',workspace.status==='ready'],['resume','恢复',workspace.status==='paused'],['recycle','回收实例',['ready','paused','failed'].includes(workspace.status)]]){
      if(!enabled)continue;const button=document.createElement('button');button.className='button';button.type='button';button.dataset.workspaceAction=action;button.dataset.workspaceId=workspace.id;button.textContent=label;actions.append(button);
    }
  }
  if(actions.childElementCount)box.append(actions);
  return box;
}

async function openWorkspaceIDE(event){
  const button=event.target.closest('[data-open-workspace-ide]');if(!button)return;
  const workspace=state.workspaces.find(value=>value.id===button.dataset.openWorkspaceIde);if(!workspace)return;
  const popup=window.open('about:blank','_blank');
  if(!popup){showFeedback('浏览器拦截了新窗口，请允许此页面打开弹出窗口后重试。','error');return;}
  popup.opener=null;popup.document.title='正在连接 Web IDE';popup.document.body.textContent='正在连接开发空间…';
  // Keep the cross-origin POST Origin verifiable without sending the console URL.
  const referrer=popup.document.createElement('meta');referrer.name='referrer';referrer.content='strict-origin';popup.document.head.append(referrer);
  const teamID=$('#team-select').value,projectID=$('#workspace-project-select').value,token=state.authKey;
  button.disabled=true;button.setAttribute('aria-busy','true');
  try{
    const result=await request('连接 Web IDE','POST','/v1/teams/'+teamID+'/projects/'+projectID+'/workspaces/'+workspace.id+'/ide-ticket',{auth:true,teamID,sensitive:true});
    if(!result.ok){popup.close();showFeedback(authMessage(result),'error');return;}
    if(state.authKey!==token||$('#team-select').value!==teamID||$('#workspace-project-select').value!==projectID){popup.close();return;}
    if(popup.closed){showFeedback('连接窗口已关闭，请重新打开 Web IDE。','error');return;}
    const form=popup.document.createElement('form'),input=popup.document.createElement('input');
    form.method='POST';form.action=result.payload.data.url;input.type='hidden';input.name='ticket';input.value=result.payload.data.ticket;form.append(input);popup.document.body.replaceChildren(form);form.submit();
  }catch{popup.close();showFeedback('无法打开连接窗口，请重试。','error');}
  finally{button.disabled=false;button.removeAttribute('aria-busy');}
}

function scheduleWorkspaceRefresh(){
  clearTimeout(state.workspacePollTimer);
  if(!$('#workspace-auto-refresh').checked||!state.workspaces.some(value=>['requested','provisioning','pausing','resuming','recycling','ready'].includes(value.status)))return;
  state.workspacePollTimer=setTimeout(()=>{
    if(document.hidden||document.activeElement?.closest('.workspace-note-form')){scheduleWorkspaceRefresh();return;}
    loadWorkspaces({background:true});
  },state.workspaces.some(value=>['requested','provisioning','pausing','resuming','recycling'].includes(value.status))?3000:10000);
}

async function retryWorkspace(event){
  const button=event.target.closest('[data-retry-workspace]');if(!button)return;
  const workspace=state.workspaces.find(value=>value.id===button.dataset.retryWorkspace);if(!workspace)return;
  const teamID=$('#team-select').value,projectID=$('#workspace-project-select').value;
  button.disabled=true;
  const result=await request('重试 Workspace 操作','POST','/v1/teams/'+encodeURIComponent(teamID)+'/projects/'+encodeURIComponent(projectID)+'/workspaces/'+workspace.id+'/retry',{auth:true,teamID,command:true,body:{expected_version:workspace.version}});
  if($('#team-select').value!==teamID||$('#workspace-project-select').value!==projectID)return;
  if(!result.ok){showFeedback(authMessage(result),'error');button.disabled=false;return;}
  showFeedback('重试请求已接受。Operation ID: '+result.item.operationID,'success');await loadWorkspaces();
}

async function changeWorkspaceLifecycle(event){
  const button=event.target.closest('[data-workspace-action]');if(!button)return;
  const workspace=state.workspaces.find(value=>value.id===button.dataset.workspaceId);if(!workspace)return;
  const action=button.dataset.workspaceAction,label={pause:'暂停',resume:'恢复',recycle:'回收实例'}[action];if(!label)return;
  if(action==='recycle'&&!window.confirm('回收 '+workspace.name+' 的运行实例？终端进程将结束，实例内未保存到持久卷的定制将丢失。仓库文件、持久卷和平台备注会保留。'))return;
  const teamID=$('#team-select').value,projectID=$('#workspace-project-select').value,token=state.authKey;
  button.disabled=true;button.setAttribute('aria-busy','true');
  const result=await request(label+' Workspace','POST','/v1/teams/'+teamID+'/projects/'+projectID+'/workspaces/'+workspace.id+'/'+action,{auth:true,teamID,command:true,body:{expected_version:workspace.version}});
  if(state.authKey!==token||$('#team-select').value!==teamID||$('#workspace-project-select').value!==projectID)return;
  if(!result.ok){showFeedback(authMessage(result),'error');button.disabled=false;button.removeAttribute('aria-busy');return;}
  showFeedback(label+'请求已接受，等待 Worker 执行。Operation ID: '+result.item.operationID,'success');await loadWorkspaces();
}

async function loadWorkspaces({background=false}={}){
  const teamID=$('#team-select').value,projectID=$('#workspace-project-select').value,token=state.authKey,generation=++state.workspaceRequest;
  if(!state.authKey||!teamID||!projectID){state.workspaces=[];renderWorkspaces([],!state.authKey?'登录并选择团队后查询开发空间。':!teamID?'请选择一个有效团队。':'请选择一个工程项目。');return;}
  const path='/v1/teams/'+encodeURIComponent(teamID)+'/projects/'+encodeURIComponent(projectID)+'/workspaces';
  const result=await request('项目开发空间','GET',path,{auth:true,teamID,background});
  if(state.workspaceRequest!==generation||state.authKey!==token||$('#team-select').value!==teamID||$('#workspace-project-select').value!==projectID)return;
  if(!result.ok){state.workspaces=[];renderWorkspaces([],authMessage(result));return;}
  state.workspaces=Array.isArray(result.payload?.data)?result.payload.data:[];renderWorkspaces(state.workspaces);
}

async function createWorkspace(event){
  event.preventDefault();
  if(!state.authKey){window.RockNavigation.navigate('/login');return;}
  const form=event.currentTarget,data=new FormData(form),teamID=$('#team-select').value,projectID=$('#workspace-project-select').value,submit=form.querySelector('button[type="submit"]');
  if(!teamID||!projectID){showFeedback('请先选择有效团队和工程项目。','error');return;}
  const ownerUserID=data.get('owner_user_id');if(!ownerUserID){showFeedback('请先加载并选择有效的 Workspace Owner。','error');$('#workspace-owner-select').focus();return;}
  const body={owner_user_id:ownerUserID,source_branch:data.get('source_branch'),source_commit:data.get('source_commit'),work_branch:data.get('work_branch'),note:data.get('note')};
  if(data.get('model_binding_id')){body.model_binding_id=data.get('model_binding_id');body.authorize_model_credential=data.get('authorize_model_credential')==='on';}
  if(data.get('image_source')==='catalogue'){
    if(!data.get('environment_version_id')){showFeedback('请先选择已登记的环境版本。','error');$('#workspace-environment-select').focus();return;}
    body.environment_version_id=data.get('environment_version_id');
  }else body.image_reference=data.get('image_reference');
  submit.disabled=true;
  try{
    const path='/v1/teams/'+encodeURIComponent(teamID)+'/projects/'+encodeURIComponent(projectID)+'/workspaces';
    const result=await request('创建开发空间记录','POST',path,{auth:true,teamID,body,command:true});
    if(result.ok){showFeedback('Workspace 创建请求已接受。Operation ID: '+(result.payload?.data?.operation_id||'未返回'),'success');form.reset();updateWorkspaceProjectSelect();updateWorkspaceOwnerSelect();fillEnvironmentSelect($('#workspace-environment-select'),'');await loadEnvironmentVersions(true);await applyWorkspaceProjectDefault();await loadWorkspaces();}
    else showFeedback(authMessage(result)+' 错误码：'+(result.payload?.error?.code||'UNKNOWN_ERROR')+(result.item.requestID?' · Request ID: '+result.item.requestID:''),'error');
  }finally{submit.disabled=false;}
}

async function updateWorkspaceNote(event){
  const form=event.target.closest('.workspace-note-form');if(!form)return;
  event.preventDefault();const teamID=$('#team-select').value,projectID=$('#workspace-project-select').value,data=new FormData(form),submit=form.querySelector('button[type="submit"]');
  const path='/v1/teams/'+encodeURIComponent(teamID)+'/projects/'+encodeURIComponent(projectID)+'/workspaces/'+encodeURIComponent(form.dataset.workspace)+'/note';
  submit.disabled=true;
  try{
    const result=await request('更新 Workspace 备注','PATCH',path,{auth:true,teamID,body:{expected_version:Number(form.dataset.version),note:data.get('note')},command:true});
    if(result.ok){showFeedback('备注已更新，不触发运行时操作。Operation ID: '+(result.payload?.data?.operation_id||'未返回'),'success');await loadWorkspaces();}
    else showFeedback(authMessage(result)+' 错误码：'+(result.payload?.error?.code||'UNKNOWN_ERROR')+(result.item.requestID?' · Request ID: '+result.item.requestID:''),'error');
  }finally{submit.disabled=false;}
}

async function createProject(event){
  event.preventDefault();
  if(!state.authKey){window.RockNavigation.navigate('/login');return;}
  const form=event.currentTarget,data=new FormData(form),teamID=$('#team-select').value,token=state.authKey,submit=$('#submit-project-create'),cancel=$('#cancel-project-create'),feedback=$('#project-create-feedback');
  if(!teamID)return;
  const body={
    name:data.get('name').trim(),
    repository_url:data.get('repository_url').trim()||undefined, description:data.get('description')
  };
  submit.disabled=true;cancel.disabled=true;feedback.hidden=true;submit.setAttribute('aria-busy','true');
  try{
    const result=await request('创建项目','POST','/v1/teams/'+encodeURIComponent(teamID)+'/projects',{auth:true,teamID,body,command:true});
    if(state.authKey!==token||$('#team-select').value!==teamID)return;
    if(result.ok){$('#project-create-dialog').close();form.reset();resetProjectSearch();if(location.pathname==='/projects')showFeedback('项目已创建。','success');await loadProjects();}
    else{feedback.hidden=false;feedback.className='inline-feedback error';feedback.textContent=authMessage(result);if($('#project-create-dialog').open)feedback.focus();}
  }finally{submit.disabled=false;cancel.disabled=false;submit.removeAttribute('aria-busy');}
}

function currentTeamID(form){return new FormData(form).get('team_id')||$('#team-select').value;}
function dateTimeValue(value){return value?new Date(value).toISOString():undefined;}

async function submitCommand(event){
  event.preventDefault();const form=event.currentTarget,kind=form.dataset.commandForm,submit=form.querySelector('button[type="submit"]');
  if(!state.authKey){window.RockNavigation.navigate('/login');return;}
  let path,body,teamID='',label='';
  if(kind==='create'){
    path='/v1/teams';body={slug:new FormData(form).get('slug'),name:new FormData(form).get('name')};label='创建团队';
  }else if(kind==='grant'){
    const data=new FormData(form);teamID=data.get('team_id');if(!teamID){showFeedback('请选择目标团队。','error');return;}
    path='/v1/teams/'+encodeURIComponent(teamID)+'/memberships';body={user_id:data.get('user_id'),role:data.get('role')};
    const effectiveAt=dateTimeValue(data.get('effective_at')),expiresAt=dateTimeValue(data.get('expires_at'));if(effectiveAt)body.effective_at=effectiveAt;if(expiresAt)body.expires_at=expiresAt;label='授予成员关系';
  }else{
    const data=new FormData(form);teamID=data.get('team_id');if(!teamID){showFeedback('请选择目标团队。','error');return;}
    path='/v1/teams/'+encodeURIComponent(teamID)+'/memberships/'+encodeURIComponent(data.get('membership_id'))+'/revoke';body={expected_version:Number(data.get('expected_version'))};label='撤销成员关系';
  }
  submit.disabled=true;
  try{
    const result=await request(label,'POST',path,{auth:true,teamID,body,command:true});
    if(result.ok){showFeedback(label+'命令已被控制面接受。Operation ID: '+(result.payload?.data?.operation_id||'未返回'),'success');form.reset();if(kind!=='create')updateTeamSelects();}
    else showFeedback(authMessage(result)+' 错误码：'+(result.payload?.error?.code||'UNKNOWN_ERROR')+(result.item.requestID?' · Request ID: '+result.item.requestID:''),'error');
  }finally{submit.disabled=false;}
}

function selectCommand(name){
  state.activeCommand=name;
  for(const button of document.querySelectorAll('[data-command-tab]')){const active=button.dataset.commandTab===name;button.classList.toggle('active',active);button.setAttribute('aria-selected',String(active));}
  for(const form of document.querySelectorAll('[data-command-form]'))form.hidden=form.dataset.commandForm!==name;
}

function toast(message){const element=$('#toast');window.clearTimeout(state.toastTimer);element.textContent=message;element.hidden=false;state.toastTimer=window.setTimeout(()=>{element.hidden=true;},2800);}

function clearIdentity(){
  if(state.user?.id)try{sessionStorage.removeItem('rock.business-return.'+state.user.id);}catch{}
  if(state.user?.id)try{sessionStorage.removeItem('rock.current-team.'+state.user.id);}catch{}
  state.sessionID='';state.user=null;state.teams=[];state.noTeams=false;state.projects=[];state.workspaceOwners=[];state.workspaces=[];
  resetEnvironmentCatalogue();
  $('#context-result').hidden=true;setAuthStatus('pending','未登录','请使用邮箱和密码登录');hideFeedback();renderIdentity();
  document.dispatchEvent(new Event('rock-identity'));
  renderProjects([],'登录并选择团队后查询项目。');
  updateWorkspaceProjectSelect();updateWorkspaceOwnerSelect();renderWorkspaces([],'登录并选择团队后查询开发空间。');
}
$('#refresh-health').addEventListener('click',checkHealth);
$('#refresh-identity').addEventListener('click',loadIdentity);
$('#team-select').addEventListener('change',rememberTeam);
$('#load-context').addEventListener('click',loadTeamContext);
$('#refresh-projects').addEventListener('click',loadProjects);
$('#refresh-workspaces').addEventListener('click',loadWorkspaces);
$('#refresh-environments').addEventListener('click',loadDevelopmentEnvironments);
$('#environment-create-form').addEventListener('submit',createDevelopmentEnvironment);
$('#environment-version-form').addEventListener('submit',createDevelopmentEnvironmentVersion);
$('#version-environment-select').addEventListener('change',()=>loadEnvironmentVersions());
$('#workspace-environment-select').addEventListener('change',()=>{state.workspaceDefaultRequest++;loadEnvironmentVersions(true);});
$('#workspace-environment-version').addEventListener('change',()=>{state.workspaceDefaultRequest++;updateWorkspaceVersionDetail();});
for(const radio of document.querySelectorAll('[name="image_source"]'))radio.addEventListener('change',()=>{state.workspaceDefaultRequest++;updateWorkspaceImageSource();});
$('#team-select').addEventListener('change',async()=>{if($('#project-create-dialog').open)$('#project-create-dialog').close();$('#context-result').hidden=true;state.projects=[];state.workspaces=[];renderProjects([],'正在查询团队项目…');updateWorkspaceProjectSelect();renderWorkspaces([],'请选择有效项目。');updateTeamSelects();renderProjectDetail('正在查询项目…');await Promise.all([loadTeamContext(),loadDevelopmentEnvironments()]);await loadProjects();});
$('#project-create-form').addEventListener('submit',createProject);
$('#open-project-create').addEventListener('click',()=>{if(!$('#open-project-create').disabled){$('#project-create-feedback').hidden=true;$('#project-create-dialog').showModal();}});
$('#cancel-project-create').addEventListener('click',()=>{if(!$('#cancel-project-create').disabled)$('#project-create-dialog').close();});
$('#project-create-dialog').addEventListener('cancel',event=>{if($('#submit-project-create').disabled)event.preventDefault();});
document.addEventListener('rock-navigation',()=>{
  if(location.pathname!=='/projects'&&$('#project-create-dialog').open)$('#project-create-dialog').close();
  if(location.pathname==='/projects/detail')syncProjectDetail();else renderProjectDetail();
});
function navigateProjectView(view,extra={},focus=false){
  const project=detailProject();if(!project)return;
  const url=new URL(projectViewURL(project,view,extra),location.origin);
  window.RockNavigation.navigate(url.pathname,{search:url.search,focus});
}
for(const button of document.querySelectorAll('[data-project-view]'))button.addEventListener('click',()=>navigateProjectView(button.dataset.projectView));
$('.project-detail-tabs').addEventListener('keydown',event=>{const tabs=[...document.querySelectorAll('[data-project-view]:not([hidden])')],index=tabs.indexOf(document.activeElement);if(index<0)return;const next=event.key==='ArrowRight'?(index+1)%tabs.length:event.key==='ArrowLeft'?(index+tabs.length-1)%tabs.length:event.key==='Home'?0:event.key==='End'?tabs.length-1:-1;if(next<0)return;event.preventDefault();tabs[next].focus();navigateProjectView(tabs[next].dataset.projectView);});
$('#project-settings-select').addEventListener('change',loadProjectConfiguration);
$('#project-default-environment').addEventListener('change',()=>loadProjectDefaultVersions());
$('#project-default-version').addEventListener('change',updateProjectDefaultDetail);
$('#project-default-form').addEventListener('submit',saveProjectDefault);
$('#workspace-project-select').addEventListener('change',()=>{const selected=state.projects.find(project=>project.id===$('#workspace-project-select').value);if(selected)$('#workspace-source-branch').value=selected.default_branch;applyWorkspaceProjectDefault();loadWorkspaces();});
$('#workspace-create-form').addEventListener('submit',createWorkspace);
$('#workspaces-list').addEventListener('submit',updateWorkspaceNote);
$('#workspaces-list').addEventListener('click',retryWorkspace);
$('#workspaces-list').addEventListener('click',openWorkspaceIDE);
$('#workspaces-list').addEventListener('click',changeWorkspaceLifecycle);
$('#workspace-auto-refresh').addEventListener('change',scheduleWorkspaceRefresh);
for(const form of document.querySelectorAll('[data-command-form]'))form.addEventListener('submit',submitCommand);
for(const button of document.querySelectorAll('[data-command-tab]'))button.addEventListener('click',()=>selectCommand(button.dataset.commandTab));
$('.command-tabs').addEventListener('keydown',event=>{
  const tabs=Array.from(document.querySelectorAll('[data-command-tab]')),current=tabs.indexOf(document.activeElement);
  if(current<0)return;
  const next=event.key==='ArrowRight'?(current+1)%tabs.length:event.key==='ArrowLeft'?(current+tabs.length-1)%tabs.length:event.key==='Home'?0:event.key==='End'?tabs.length-1:-1;
  if(next<0)return;event.preventDefault();tabs[next].focus();selectCommand(tabs[next].dataset.commandTab);
});
$('#clear-history').addEventListener('click',()=>{state.history=[];renderHistory();$('#response-meta').textContent='尚无请求';$('#response-body').textContent='等待 API 请求';});

try{sessionStorage.removeItem('rock.control-plane.api-token');}catch{}
renderIdentity();resetEnvironmentCatalogue();checkHealth();
window.RockIdentityReady=(async()=>{
  try{const response=await fetch('/v1/auth/session',{cache:'no-store'});if(response.ok){const payload=await response.json();state.sessionID=payload.data.session_id;}}catch{}
  if(state.authKey)await loadIdentity();else window.RockNavigation.navigate('/login',{replace:true});
})();
