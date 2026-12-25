'use strict';
// Shared by the platform directory and team-administration.js.
const membershipUI=(()=>{
  const errors={
    LAST_MEMBERSHIP:'这是该用户最后一个长期有效的团队，请先为其分配其他团队。',
    MEMBERSHIP_ALREADY_ACTIVE:'该用户已是团队成员。',
    MEMBERSHIP_NOT_ACTIVE:'成员关系已失效，请刷新成员列表。',
    CONCURRENT_MODIFICATION:'成员信息已变更，请刷新成员列表后重试。'
  };

  function picker({selected=['developer'],id}){
    const group=document.createElement('fieldset'),legend=document.createElement('legend');
    group.className='choice-group';
    legend.textContent='团队角色';
    group.append(legend);
    const options=Object.keys(teamRoleNames);
    const inputs=options.map(role=>{
      const label=document.createElement('label'),input=document.createElement('input');
      input.type='checkbox';
      input.name='roles';
      input.value=role;
      input.defaultChecked=selected.includes(role);
      label.append(input,teamRoleNames[role]);
      group.append(label);
      return input;
    });
    group.addEventListener('change',event=>{
      if(!event.target.checked)return;
      for(const input of inputs){
        if(input!==event.target&&(input.value==='viewer'||event.target.value==='viewer'))input.checked=false;
      }
    });
    if(id){
      group.id=id;
      $('#'+id).closest('.field').replaceWith(group);
    }
    function read(){
      const roles=options.filter((role,index)=>inputs[index].checked);
      return roles.includes('viewer')&&roles.length>1?[]:roles;
    }
    return {group,read};
  }

  function roleBadges(roles){
    const badges=document.createElement('div');
    badges.className='workspace-actions';
    for(const role of roles){
      const badge=document.createElement('span');
      badge.className='badge neutral';
      badge.textContent=teamRoleNames[role];
      badges.append(badge);
    }
    return badges;
  }

  function memberRow(value,{platform=false,save,revoke}){
    const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),detail=document.createElement('p');
    row.className='project-row';
    row.dataset[platform?'accountMembership':'teamMember']=value.id;
    heading.className='project-row-heading';
    name.textContent=value.display_name;
    const active=value.status==='active',now=Date.now();
    const expired=value.status==='expired'||(active&&value.expires_at&&Date.parse(value.expires_at)<=now);
    const pending=Date.parse(value.effective_at)>now;
    status.textContent=expired?'已到期':!active?'已撤销':pending?'待生效':'有效';
    status.className='badge '+(active&&!expired&&!pending?'success':'neutral');
    heading.append(name,status);
    detail.textContent=value.email+' / 版本 '+value.version;
    const summary=document.createElement('div'),roles=teamRoles(value),badges=roleBadges(roles);
    summary.className='project-row-heading workspace-actions';
    summary.append(badges);
    row.append(heading,detail,summary);
    if(!active||!roles.length||!Number.isInteger(value.version))return row;
    if(!platform&&value.user_id===state.user.id)return row;

    function button(text,action,style=''){
      const node=document.createElement('button');
      node.type='button';
      node.className='button'+style;
      node.textContent=text;
      node.addEventListener('click',action);
      return node;
    }
    const actions=document.createElement('div');
    actions.className='admin-actions';
    const edit=button('编辑角色',()=>{
      const editor=picker({selected:roles}),buttons=document.createElement('div');
      buttons.className='admin-actions';
      const cancel=button('取消',()=>{
        summary.replaceChildren(badges,actions);
        edit.focus();
      });
      const submit=button('保存角色',()=>{
        const selected=editor.read();
        if(selected.length)save(submit,{membership_id:value.id,user_id:value.user_id,roles:selected,expected_version:value.version});
      },' primary');
      editor.group.addEventListener('change',()=>{submit.disabled=!editor.read().length;});
      buttons.append(cancel,submit);
      summary.replaceChildren(editor.group,buttons);
      editor.group.querySelector('input').focus();
    });
    const remove=button(platform?'撤销成员关系':'移除',()=>revoke(remove),' danger');
    if(platform)remove.dataset.revokeAccountMembership=value.id;
    actions.append(edit,remove);
    summary.append(actions);
    return row;
  }
  return {errors,picker,memberRow,roleBadges};
})();

(() => {
  let offset=0,query='',generation=0,teamsGeneration=0,membersGeneration=0,lookupGeneration=0,identityKey='',busy=false,lookupBusy=false,selectedTeam='',teams=[];
  const grantRoles=membershipUI.picker({id:'account-role'});
  const firstRoles=membershipUI.picker({id:'account-first-roles'});
  firstRoles.group.addEventListener('change',controls);
  $('#account-first-team').addEventListener('change',controls);
  grantRoles.group.addEventListener('change',controls);
  const allowed=()=>Boolean(state.user?.platform_admin);
  const accountMenu=$('#account-menu');
  document.addEventListener('click',event=>{if(!accountMenu.contains(event.target))accountMenu.open=false;});
  document.addEventListener('keydown',event=>{if(event.key==='Escape'&&accountMenu.open){accountMenu.open=false;$('#account-menu-toggle').focus();}});
  document.addEventListener('rock-navigation',()=>{accountMenu.open=false;});
  function feedback(selector,message,error=false){const box=$(selector);box.hidden=!message;box.className='inline-feedback '+(error?'error':'success');box.textContent=message;if(error&&!box.closest('[data-page]').hidden)box.focus();}
  function message(result){return {INVALID_CREDENTIALS:'邮箱或密码不正确。',LOGIN_RATE_LIMITED:'登录尝试过多，请稍后再试。',ACCOUNT_EXISTS:'邮箱或资源用户名已被使用。',TEAM_SLUG_ALREADY_EXISTS:'团队标识已存在，请使用其他标识。',INVALID_COMMAND:'请检查输入内容。',INVALID_ORIGIN:'请求来源与平台地址不一致，请使用平台配置的访问地址。',INVALID_CSRF:'请求安全校验失败，请刷新页面后重试。'}[result.payload?.error?.code]||authMessage(result);}
  function controls(){
    $('#admin-access').hidden=allowed();$('#admin-content').hidden=!allowed();$('#refresh-admin-health').disabled=!allowed();
    $('#system-config-access').hidden=allowed();$('#system-config-content').hidden=!allowed();
    $('#accounts-access').hidden=allowed();$('#accounts-content').hidden=!allowed();$('#refresh-accounts').disabled=!allowed()||busy;
    $('#teams-access').hidden=allowed();$('#teams-content').hidden=!allowed();$('#refresh-teams').disabled=!allowed()||busy;
    $('#open-create-account').disabled=!allowed()||busy;$('#open-create-team').disabled=!allowed()||busy;
    $('#create-account').disabled=!allowed()||busy||!$('#account-first-team').value||!firstRoles.read().length;$('#create-account-team').disabled=!allowed()||busy;
    for(const button of document.querySelectorAll('[data-close-admin-dialog],[data-manage-team],#close-team-detail'))button.disabled=busy;
    grantRoles.group.disabled=!allowed()||busy;
    $('#account-members-list').inert=busy;
    $('#search-team-users').disabled=!allowed()||busy||lookupBusy;
    $('#account-selected-user').disabled=!allowed()||busy||lookupBusy||$('#account-selected-user').options.length<2;
    $('#grant-account-team').disabled=!allowed()||busy||lookupBusy||!$('#account-selected-user').value||!selectedTeam||!grantRoles.read().length;
  }
  function openLogin(notice=''){
    try{if(notice)sessionStorage.setItem('rock.login.notice',notice);else sessionStorage.removeItem('rock.login.notice');}catch{}
    window.RockNavigation.navigate('/login',{replace:true});
  }
  $('#logout-button').addEventListener('click',async()=>{
    const button=$('#logout-button');button.disabled=true;
    try{const result=await request('退出登录','POST','/v1/auth/logout',{body:{}});if(!result.ok){showFeedback(message(result),'error');return;}clearIdentity();openLogin();}
    finally{button.disabled=false;}
  });
  $('#password-change-form').addEventListener('submit',async event=>{
    event.preventDefault();const body={current_password:$('#password-current').value,new_password:$('#password-next').value},button=$('#password-change-submit');$('#password-current').value='';$('#password-next').value='';button.disabled=true;
    try{const result=await request('修改密码','POST','/v1/me/password',{auth:true,body});body.current_password='';body.new_password='';if(!result.ok){feedback('#password-feedback',message(result),true);return;}clearIdentity();openLogin('password-changed');}
    finally{body.current_password='';body.new_password='';button.disabled=false;}
  });
  function renderUsers(values,more){
    const list=$('#accounts-list');list.replaceChildren();$('#accounts-count').textContent=String(values.length);$('#accounts-previous').disabled=offset===0;$('#accounts-next').disabled=!more;$('#accounts-page').textContent='第 '+(offset/50+1)+' 页';
    if(!values.length){list.textContent='没有匹配的用户。';return;}
    for(const value of values){
      const row=document.createElement('article'),heading=document.createElement('div'),name=document.createElement('strong'),status=document.createElement('span'),email=document.createElement('p');
      row.className='project-row';row.dataset.accountUser=value.id;heading.className='project-row-heading';name.textContent=value.display_name;
      status.className='badge '+(value.can_login?'success':'neutral');
      status.textContent=value.status!=='active'?'已停用':value.has_team===false?'待分配团队':value.can_login?'可登录':'未设置密码';
      heading.append(name,status);email.textContent=value.email;row.append(heading,email);list.append(row);
    }
  }
  async function loadUsers(){
    if(!allowed())return;const key=state.authKey,serial=++generation;
    const result=await request('用户目录','GET','/v1/admin/users?offset='+offset+'&q='+encodeURIComponent(query),{auth:true});
    if(serial!==generation||key!==state.authKey||!allowed())return;if(!result.ok){feedback('#accounts-feedback',message(result),true);return;}
    renderUsers(result.payload.data.items,result.payload.data.has_more);
  }
  function renderTeams(){
    const list=$('#account-teams-list');list.replaceChildren();$('#account-teams-count').textContent=String(teams.length);
    if(!teams.length)list.textContent='暂无团队。';
    for(const value of teams){
      const row=document.createElement('article'),details=document.createElement('div'),name=document.createElement('strong'),slug=document.createElement('p'),button=document.createElement('button');
      row.className='project-row team-directory-row';row.dataset.accountTeam=value.id;row.setAttribute('aria-current',String(value.id===selectedTeam));name.textContent=value.name;slug.textContent=value.slug;details.append(name,slug);
      button.type='button';button.className='button';button.dataset.manageTeam=value.id;button.textContent='管理成员';button.addEventListener('click',()=>{$('#account-grant-form').reset();selectedTeam=value.id;feedback('#teams-feedback','');renderTeams();$('#account-members-title').focus();loadMembers();});row.append(details,button);list.append(row);
    }
    const selected=teams.find(value=>value.id===selectedTeam);$('#account-team-detail').hidden=!selected;$('#account-members-title').textContent=selected?selected.name+' 的成员':'团队成员';controls();
  }
  async function loadTeams(preferredSlug=''){
    if(!allowed())return;const key=state.authKey,serial=++teamsGeneration;
    const result=await request('平台团队','GET','/v1/admin/teams',{auth:true});
    if(key!==state.authKey||serial!==teamsGeneration||!allowed())return;if(!result.ok){feedback('#teams-feedback',message(result),true);return;}
    teams=result.payload.data;if(preferredSlug)selectedTeam=teams.find(value=>value.slug===preferredSlug)?.id||selectedTeam;
    if(!teams.some(value=>value.id===selectedTeam))selectedTeam='';
    renderTeams();await loadMembers();
  }
  async function loadMemberUsers(){
    if(!allowed())return;const key=state.authKey,serial=++lookupGeneration,select=$('#account-selected-user'),selected=select.value;
    lookupBusy=true;controls();$('#team-user-search-status').textContent='正在查询用户…';
    try{
      const result=await request('团队成员用户搜索','GET','/v1/admin/users?offset=0&q='+encodeURIComponent($('#team-user-search').value),{auth:true});
      if(key!==state.authKey||serial!==lookupGeneration||!allowed())return;
      if(!result.ok){$('#team-user-search-status').textContent='用户查询失败。';feedback('#teams-feedback',message(result),true);return;}
      const users=result.payload.data.items.filter(value=>value.status==='active');select.replaceChildren(new Option('选择用户',''));
      for(const value of users)select.add(new Option(value.display_name+' / '+value.email,value.id));
      if(users.some(value=>value.id===selected))select.value=selected;
      $('#team-user-search-status').textContent=result.payload.data.has_more?'匹配超过 50 位用户，请缩小搜索范围。':users.length?'找到 '+users.length+' 位用户。':'没有匹配的有效用户。';
    }finally{if(serial===lookupGeneration){lookupBusy=false;controls();}}
  }
  function saveMember(button,teamID,body){
    if(!allowed()||!teamID||teamID!==selectedTeam||location.pathname!=='/admin/teams')return;
    const edit=Boolean(body.membership_id);
    return mutate(button,()=>request(edit?'编辑团队角色':'分配团队','POST','/v1/teams/'+encodeURIComponent(teamID)+'/memberships',{auth:true,command:true,body}),
      edit?'成员角色已更新。':'用户已加入团队。',async()=>{
        if(!edit)$('#account-grant-form').reset();
        if(body.user_id===state.user?.id)await loadIdentity();
        else await loadMembers();
      });
  }
  async function loadMembers(){
    const teamID=selectedTeam,key=state.authKey,serial=++membersGeneration,list=$('#account-members-list');controls();list.replaceChildren();
    if(!allowed()||!teamID){list.textContent='选择团队后查看成员。';return;}
    list.textContent='正在查询成员…';
    const result=await request('团队成员','GET','/v1/admin/teams/'+encodeURIComponent(teamID)+'/memberships',{auth:true});
    if(key!==state.authKey||teamID!==selectedTeam||serial!==membersGeneration||!allowed())return;list.replaceChildren();
    if(!result.ok){list.textContent=message(result);return;}if(!result.payload.data.length){list.textContent='此团队还没有成员。';return;}
    for(const value of result.payload.data){
      list.append(membershipUI.memberRow(value,{
        platform:true,
        save:(button,body)=>saveMember(button,teamID,body),
        revoke:button=>{
          if(busy||!allowed()||teamID!==selectedTeam||!confirm('撤销 '+value.display_name+' 在此团队的成员关系？'))return;
          mutate(button,()=>request('撤销团队成员','POST','/v1/teams/'+encodeURIComponent(teamID)+'/memberships/'+encodeURIComponent(value.id)+'/revoke',{auth:true,command:true,body:{expected_version:value.version}}),
            '成员关系已撤销。',()=>value.user_id===state.user?.id?loadIdentity():loadMembers());
        }
      }));
    }
  }
  async function mutate(button,action,success,refresh){
    if(busy)return;const key=state.authKey,dialog=button.closest('dialog'),target=button.closest('[data-page]').dataset.page==='/admin/users'?'#accounts-feedback':'#teams-feedback',errorTarget=dialog?(dialog.id==='account-create-dialog'?'#account-create-feedback':'#team-create-feedback'):target;busy=true;controls();button.disabled=true;button.setAttribute('aria-busy','true');
    try{
      const result=await action();
      if(key!==state.authKey||!allowed())return;
      if(!result.ok){
        const memberError=errorTarget==='#teams-feedback'&&membershipUI.errors[result.payload?.error?.code];
        feedback(errorTarget,memberError||message(result),true);
        return;
      }
      if(dialog?.open)dialog.close();
      feedback(target,success);
      await refresh(result);
    }
    finally{busy=false;button.disabled=false;button.removeAttribute('aria-busy');controls();}
  }
  $('#account-create-form').addEventListener('submit',async event=>{
    event.preventDefault();const form=event.currentTarget,body=Object.fromEntries(new FormData(form));$('#account-password').value='';
    body.roles=firstRoles.read();
    try{await mutate($('#create-account'),()=>request('创建用户','POST','/v1/admin/users',{auth:true,command:true,body}),'用户已创建。',async()=>{form.reset();offset=0;query=body.email;$('#account-search').value=query;await loadUsers();});}finally{body.password='';}
  });
  $('#account-grant-form').addEventListener('submit',event=>{
    event.preventDefault();
    const user_id=$('#account-selected-user').value,roles=grantRoles.read();
    if(!user_id||lookupBusy||!roles.length)return;
    saveMember($('#grant-account-team'),selectedTeam,{user_id,roles});
  });
  const teamSlug=$('#account-team-slug');
  teamSlug.addEventListener('input',()=>teamSlug.setCustomValidity(''));
  teamSlug.addEventListener('blur',()=>{teamSlug.value=teamSlug.value.trim().toLowerCase();teamSlug.setCustomValidity('');});
  teamSlug.addEventListener('invalid',()=>teamSlug.setCustomValidity(teamSlug.validity.valueMissing?'请输入团队标识。':'团队标识只能使用英文字母、数字和中间的连字符（-），且不能以连字符开头或结尾。'));
  $('#account-team-create-form').addEventListener('reset',()=>teamSlug.setCustomValidity(''));
  $('#account-team-create-form').addEventListener('submit',async event=>{
    event.preventDefault();const slug=teamSlug.value.trim().toLowerCase();
    await mutate($('#create-account-team'),()=>request('创建团队','POST','/v1/teams',{auth:true,command:true,body:{slug,name:$('#account-team-name').value}}),'团队已创建，请为团队分配成员。',async()=>{await loadTeams(slug);});
  });
  $('#account-search-form').addEventListener('submit',event=>{event.preventDefault();offset=0;query=$('#account-search').value;loadUsers();});
  $('#accounts-previous').addEventListener('click',()=>{offset=Math.max(0,offset-50);loadUsers();});$('#accounts-next').addEventListener('click',()=>{offset+=50;loadUsers();});
  $('#close-team-detail').addEventListener('click',()=>{const previous=selectedTeam;selectedTeam='';renderTeams();document.querySelector('[data-manage-team="'+previous+'"]')?.focus();loadMembers();});
  $('#account-selected-user').addEventListener('change',controls);
  $('#team-user-search-form').addEventListener('submit',event=>{event.preventDefault();loadMemberUsers();});
  const counts = [...document.querySelectorAll('#platform-overview [data-count]')];
  const refreshOverview = $('#refresh-overview');
  const overviewUpdate = $('#overview-update');
  let overviewGeneration = 0;
  async function loadOverview() {
    if (!allowed() || location.pathname !== '/admin') return;
    const serial = ++overviewGeneration;
    refreshOverview.disabled = true;
    overviewUpdate.textContent = '正在更新…';
    const result = await request('平台概览', 'GET', '/v1/admin/overview', {auth:true, background:true});
    if (serial !== overviewGeneration || !allowed() || location.pathname !== '/admin') return;
    refreshOverview.disabled = false;
    const data = result.payload?.data;
    let valid = result.ok;
    for (const node of counts) {
      const value = data?.[node.dataset.count];
      const known = result.ok && Number.isSafeInteger(value) && value >= 0;
      node.textContent = known ? value.toLocaleString() : '-';
      valid = valid && known;
    }
    overviewUpdate.textContent = valid ? '更新于 ' + new Date().toLocaleTimeString('zh-CN') : '统计加载失败，请刷新重试';
    if (result.status === 403) RockNavigation.navigate('/workbench', {replace:true});
  }
  refreshOverview.addEventListener('click', () => { loadOverview(); checkHealth(); });
  function load() {
    controls();
    overviewGeneration++;
    for (const node of counts) node.textContent = '-';
    overviewUpdate.textContent = '';
    if (!allowed()) return;
    if (location.pathname === '/admin') return loadOverview();
    if (location.pathname === '/admin/status') return checkHealth();
    if (location.pathname === '/admin/users') return loadUsers();
    if (location.pathname === '/admin/teams') return Promise.all([loadTeams(),loadMemberUsers()]);
  }
  $('#refresh-admin-health').addEventListener('click',checkHealth);
  $('#refresh-accounts').addEventListener('click',loadUsers);
  $('#refresh-teams').addEventListener('click',load);
  async function loadFirstTeams(){
    const key=state.authKey,serial=++teamsGeneration,select=$('#account-first-team');
    select.replaceChildren(new Option('正在加载团队…',''));controls();
    const result=await request('所属团队','GET','/v1/admin/teams',{auth:true});
    if(key!==state.authKey||serial!==teamsGeneration||!allowed()||!$('#account-create-dialog').open)return;
    select.replaceChildren(new Option('选择团队',''));
    if(!result.ok)return feedback('#account-create-feedback',message(result),true);
    const teams=result.payload.data;
    if(!teams.length)return feedback('#account-create-feedback','请先在团队管理中创建业务团队。',true);
    for(const team of teams)select.add(new Option(team.name+' / '+team.slug,team.id));
    if(teams.length===1)select.value=teams[0].id;
    controls();
  }
  $('#open-create-account').addEventListener('click',()=>{if(allowed()&&!busy)loadFirstTeams();});
  for(const [openSelector,dialogSelector,feedbackSelector] of [['#open-create-account','#account-create-dialog','#account-create-feedback'],['#open-create-team','#team-create-dialog','#team-create-feedback']]){
    const dialog=$(dialogSelector);$(openSelector).addEventListener('click',()=>{if(allowed()&&!busy){feedback(feedbackSelector,'');dialog.showModal();}});
    dialog.querySelector('[data-close-admin-dialog]').addEventListener('click',()=>{if(!busy)dialog.close();});
    dialog.addEventListener('cancel',event=>{if(busy)event.preventDefault();});
    dialog.addEventListener('close',()=>{dialog.querySelector('form').reset();feedback(feedbackSelector,'');});
  }
  function identityChanged(){
    if(identityKey!==state.authKey||!allowed()){identityKey=state.authKey;offset=0;query='';selectedTeam='';teams=[];generation++;teamsGeneration++;membersGeneration++;lookupGeneration++;lookupBusy=false;for(const dialog of document.querySelectorAll('.admin-dialog[open]'))dialog.close();$('#account-create-form').reset();$('#account-team-create-form').reset();$('#account-search-form').reset();$('#team-user-search-form').reset();$('#account-grant-form').reset();$('#accounts-list').replaceChildren();$('#account-teams-list').replaceChildren();$('#account-members-list').replaceChildren();$('#account-team-detail').hidden=true;$('#account-selected-user').replaceChildren(new Option('选择用户',''));$('#team-user-search-status').textContent='';$('#accounts-count').textContent='0';$('#account-teams-count').textContent='0';feedback('#accounts-feedback','');feedback('#teams-feedback','');}
    load();
  }
  document.addEventListener('rock-identity',identityChanged);
  document.addEventListener('rock-session-expired',()=>{clearIdentity();openLogin('session-expired');});
  document.addEventListener('rock-navigation',()=>{for(const dialog of document.querySelectorAll('.admin-dialog[open]'))if(dialog.closest('[data-page]').dataset.page!==location.pathname)dialog.close();load();});
  window.addEventListener('pagehide',()=>{for(const selector of ['#account-password','#password-current','#password-next'])$(selector).value='';});
  controls();window.RockIdentityReady.then(identityChanged);
})();
