'use strict';
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const assert=require('node:assert/strict');
const path=require('node:path');
const assets=path.resolve(__dirname,'../../backend/internal/controlplane/web/assets');
const teams=[{team_id:'alpha',name:'研发团队',role:'admin',roles:['admin','release_manager']},{team_id:'beta',name:'测试团队',role:'developer'}];
const at='2026-12-17T10:18:42Z';
const image='registry.example/alpha/portal@sha256:'+'b'.repeat(64);
const pods=[1,2].map(i=>({uid:'uid'+i,name:'portal-backend-65869d6fcb-abc0'+i,node:'node-0'+i,phase:'Running',ready:true,digest:'sha256:'+'b'.repeat(64),restarts:i-1}));
const sample={environment_id:'qa',environment:'测试环境',protection:'test',access_level:'normal',binding_id:'b1',mode:'direct',application:'交付示例',target:'east-01',namespace:'qa',revision:2,release_id:'r2',generation:3,config_version:1,deployment_id:'d1',status:'succeeded',runtime:{last_success_at:at,last_attempt_at:at,health:'healthy',components:[{name:'portal-backend',image,health:'healthy',desired:2,ready:2,instances:pods}]}};
const overview=[sample,{...sample,application:'数据服务',binding_id:'b2',runtime:{health:'unknown',error:'STALE',last_success_at:at}},{...sample,application:'用户中心',environment:'预发环境',protection:'staging',environment_id:'staging',binding_id:'b3',namespace:'staging',status:'observing',runtime:{health:'progressing',last_success_at:at}}];
(async()=>{
 const browser=await chromium.launch();
 try{
  const page=await browser.newPage({viewport:{width:1440,height:900}});
  await require('./legacy-delivery-fixture.cjs')(page);
  page.setDefaultTimeout(5500);
  const errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  let logs=true,requests=0,joint=null,submitted=0,enabled=false,retryKey;
  const latest={id:'d1',binding_id:'b1',application:sample.application,environment:sample.environment,actor:'运维人员',revision:2,config_version:2,current_generation:3,current_version:2,generation:3,status:'succeeded',created_at:at,rollback_safety:'reversible',release_id:'r2'};
  const old={...latest,id:'d2',revision:1,generation:2,config_version:1,release_id:'r1',created_at:'2026-12-16T08:02:00Z'};
  const input={restore_from:'d2',release_id:'r1',config_version:2,expected_generation:3};
  const expires_at=new Date(Date.now()+300000).toISOString();
  const users=['me','second'].map((id,i)=>({user_id:id,id:'member-'+id,email:id+'@example.test',role:'admin',roles:teams[0].roles,version:1,status:'active',display_name:i?'审批人员':'运维人员'}));
  let current=0,policy={version:0},approval,preview,stageKey,stagePlan;
  let runtime=sample,scenario='',planCount=0,commands=0,planned,maintenanceKey,hold;
  const history=[{id:'d1',generation:3,created_at:at,updated_at:at,status:'succeeded',reason:'验证发布'}];
  const details=new Map();
  await page.route('**/*',async route=>{
   const req=route.request(),p=new URL(req.url()).pathname;
   if(req.resourceType()==='document')return route.fulfill({path:path.join(assets,['/workbench','/team/environments'].includes(p)?'../dist/console.html':'index.html')});
   if(/^\/assets\/[\w-]+\.js$/.test(p))return route.fulfill({path:path.join(assets,'../dist',p)});
   if(/^\/[\w.-]+\.(js|css|woff2)$/.test(p))return route.fulfill({path:path.join(assets,p)});
   let data=[];
   if(p==='/v1/auth/session')data={session_id:'session'};
   if(p==='/v1/me')data={id:users[current].user_id,display_name:users[current].display_name};
   if(p.endsWith('/memberships'))data=users;
   if(p.endsWith('/approvals/pending')&&current===1&&approval?.effective_status==='pending')data=[{id:'request',binding_id:'b1',deployment_id:'d1',environment:'生产环境',expires_at:approval.expires_at}];
   if(p.endsWith('/prod/approval-policy')){
    if(req.method()==='PUT'){
     assert.deepEqual(req.postDataJSON(),{version:0,publisher:'me',reviewer:'second'});
     policy={version:1,publisher:'me',reviewer:'second',publisher_membership:'member-me',reviewer_membership:'member-second'};
    }
    data=policy;
   }
   if(p.endsWith('/deployments/d1/approvals')){
    if(req.method()==='POST'){
     assert.ok(req.headers()['idempotency-key']);
     const body=req.postDataJSON();
     assert.equal(body.plan_hash,preview.plan_hash);
     assert.equal(body.target.replicas,5);
     approval={...body,id:'request',snapshot:preview,requested_by:'me',created_at:at,expires_at:'2026-12-17T10:48:42Z',policy_version:1,review_hash:'review',effective_status:'pending'};
    }
    data=approval?[approval]:[];
   }
   if(p.endsWith('/approvals/request/decision')){
    assert.equal(current,1);
    assert.deepEqual(req.postDataJSON(),{decision:'approve',review_hash:'review',comment:'已核对目标版本和恢复方案'});
    approval.effective_status='approved';
   }
   if(p==='/v1/me/teams')data=teams;
   if(p.includes('/bindings/')||p.endsWith('/runtime')||p.endsWith('/deployments')){
    assert.equal(req.headers()['x-active-team-id'],p.split('/')[3]);
    assert.equal(req.method(),/\/(plan|rollbacks|maintenance-plan|maintenance|stage\/deployments)$/.test(p)?'POST':'GET');
   }
   if(p.endsWith('/bindings/stage/plan')){
    assert.equal(current,0);
    assert.deepEqual(req.postDataJSON(),{approval_id:'request',release_id:'r2',config_version:3,expected_generation:0});
    stagePlan={...approval.snapshot,binding:approval.snapshot.destination,approval:{id:'request',review_hash:'review'},expires_at,
      components:[{image,name:'portal-backend',port:8080,changes:[{kind:'Deployment',action:'create'},{kind:'Service',action:'create'}]}]};
    data={plan_hash:'staging-plan',execution_enabled:true,plan:stagePlan};
   }
   if(p.endsWith('/bindings/stage/deployments')){
    assert.equal(current,0);
    assert.deepEqual(req.postDataJSON(),{approval_id:'request',release_id:'r2',config_version:3,expected_generation:0,plan_hash:'staging-plan',expires_at,reason:approval.reason,exit_plan:approval.recovery});
    const key=req.headers()['idempotency-key'];assert.ok(key);
    if(!stageKey){stageKey=key;return route.abort('failed');}
    assert.equal(key,stageKey);
    approval.effective_status='consumed';approval.consumed_by='d8';
    details.set('d8',{deployment:{id:'d8',generation:1,config_version:3,status:'succeeded',reason:approval.reason,created_at:at,snapshot:stagePlan},events:[]});
    data={deployment_id:'d8'};
   }
   if(p==='/v1/teams/alpha/deployments')data=[latest,old];
   if(p==='/v1/teams/alpha/applications')data={items:[{id:'portal',name:sample.application,slug:'portal',version:2},{id:'api',name:'数据服务',slug:'data-api',version:1}]};
   if(p==='/v1/teams/alpha/projects')data=[{id:'project',name:'交付示例后端',project_number:'R26001',slug:'portal-api',repository_url:'https://git.example/portal-api.git',activity:{code:{value:'main',at}}}];
   if(p.endsWith('/bindings/b1/plan')){
    assert.deepEqual(req.postDataJSON(),input);
    data={plan_hash:'hash',execution_enabled:enabled,plan:{expires_at,revision:1,binding:{version:3},components:[{name:'portal-backend',changes:[{kind:'Deployment',action:'update'}]}]}};
   }
   if(p.endsWith('/bindings/b1/rollbacks')){
    assert.deepEqual(req.postDataJSON(),{...input,plan_hash:'hash',expires_at,reason:'恢复 R1'});
    const key=req.headers()['idempotency-key'];assert.ok(key);
    if(!retryKey){retryKey=key;return route.abort('failed');}
    assert.equal(key,retryKey);data={deployment_id:'d3'};
   }
   if(p==='/v1/teams/alpha/runtime')data=overview;
   if(p.endsWith('/bindings/b1/runtime'))data={item:runtime,logs_enabled:logs};
   if(p.endsWith('/bindings/b2/runtime'))data={item:overview[1],logs_enabled:false};
   if(p.endsWith('/bindings/b1/deployments'))data=history;
   const resources={replicas:2,cpu_milli:500,memory_mi:512};
   if(p==='/v1/teams/alpha/bindings/b1/maintenance-plan'){
    planCount++;
    assert.ok(!req.headers()['idempotency-key']);
    const {maintenance}=req.postDataJSON(),{action,replicas}=maintenance;
    assert.ok(action==='restart'||action==='scale');
    const scale=action==='scale';
    if(scale)assert.ok(Number.isInteger(replicas)&&replicas>=1&&replicas<=100);
    const input={release_id:'r2',config_version:runtime.config_version,expected_generation:runtime.generation,maintenance:scale?{action,replicas}:{action}};
    assert.deepEqual(req.postDataJSON(),input);
    if(scenario==='hpa')return route.fulfill({status:409,json:{error:{code:'REPLICAS_MANAGED',message:'禁止覆盖'}}});
    const plan={maintenance:{action,before_replicas:2},release_id:'r2',revision:2,resources:{...resources,replicas:replicas??2},
     binding:{id:'b1',generation:runtime.generation,version:runtime.config_version+Number(scale)},
     components:['portal-backend','portal-web'].map(name=>({name,image,port:8080})),expires_at:new Date(Date.now()+(scenario==='expire'?850:300000)).toISOString()};
    if(scenario==='mismatch')plan.binding.generation++;
    data={plan,plan_hash:'hash-'+planCount,execution_enabled:scenario!=='disabled'};
    planned={input,...data};
    if(hold)await hold.promise;
   }
   if(p==='/v1/teams/alpha/bindings/b1/maintenance'){
    commands++;
    const {input,plan,plan_hash}=planned,scale=plan.maintenance.action==='scale';
    const reason=scale?'增加测试容量':'重启全部组件';
    assert.deepEqual(req.postDataJSON(),{...input,reason,plan_hash,expires_at:plan.expires_at});
    const key=req.headers()['idempotency-key'];assert.ok(key);
    if(scenario==='conflict')return route.fulfill({status:409,json:{error:{code:'CONFLICT',message:'部署已变化'}}});
    if(scenario==='retry'&&!maintenanceKey){maintenanceKey=key;return route.abort('failed');}
    if(scenario==='retry')assert.equal(key,maintenanceKey);
    const generation=runtime.generation+1,id='d'+generation,status=scale?'failed':'queued';
    const day=scale?'2026-12-19':'2026-12-18';
    const record={id,generation,config_version:plan.binding.version,status,reason,created_at:day+'T10:18:42Z',updated_at:day+'T10:19:42Z'};
    history.unshift({...record,maintenance:plan.maintenance});
    const events=[{created_at:record.created_at,status:'queued',code:scale?'SCALE_ACCEPTED':'RESTART_ACCEPTED'}];
    if(scale)events.push({created_at:record.updated_at,status:'failed',code:'ROLLOUT_FAILED',component:'portal-web'});
    details.set(id,{deployment:{...record,snapshot:plan},events});
    runtime={...runtime,generation,config_version:record.config_version,status,deployment_id:id};
    if(hold)await hold.promise;
    return route.fulfill({status:202,json:{data:{deployment_id:id,operation_id:id}}});
   }
   const detailID=p.match(/^\/v1\/teams\/alpha\/deployments\/(d\d+)$/)?.[1];
   if(details.has(detailID))data=details.get(detailID);
   if(/\/deployments\/d[45]\/verifications$/.test(p))data={policy_version:0,blockers:[]};
   if(p.endsWith('/deployments/d1/verifications')){
    assert.equal(req.headers()['x-active-team-id'],'alpha');
    if(req.method()==='POST'){
     assert.ok(req.headers()['idempotency-key']);
     assert.deepEqual(req.postDataJSON(),{policy_version:3});
     submitted++;
     joint={workflow_name:'rock-joint-fixture',status:'pending',created_at:at};
    }
    data={policy_version:3,latest:joint,valid:!!policy.version,blockers:[]};
   }
   if(p.endsWith('/environment-types'))data={types:[]};
   if(p.endsWith('/delivery'))data={environments:[{id:'prod',name:'生产环境',status:'active',protection:'production',access_level:'approval'},{id:'stage',name:'预发环境',status:'active',protection:'staging',access_level:'approval'}],targets:[{id:'t1',name:'east-02',environment_id:'prod',kind:'kubernetes',namespace:'prod',version:2},{id:'t2',name:'stage',environment_id:'stage',kind:'kubernetes',namespace:'stage',version:1}]};
   if(p.endsWith('/applications/portal/bindings'))data=[{target_id:'t2',protection:'staging',access_level:'approval',config:{...resources,replicas:3}}];
   if(p.endsWith('/deployments/d1'))data={deployment:{...latest,reason:'验证发布',snapshot:{revision:2,binding:{application_id:'portal'},resources,components:[{name:'portal-backend',port:8080,image}]}},events:[]};
   if(p.endsWith('/deployments/d2'))data={deployment:{...old,reason:'首次发布',snapshot:{revision:1,resources:{...resources,replicas:1},components:[{name:'portal-backend',port:8080,image:image.replace(/b{64}/,'a'.repeat(64))}]}},events:[]};
   if(p.endsWith('/deployments/d1/promotion-preview')){
    assert.equal(req.method(),'POST');
    assert.equal(req.headers()['x-active-team-id'],'alpha');
    const target=req.postDataJSON();
    assert.deepEqual(target,{target_id:'t1',target_version:2,...resources,replicas:5});
    data={revision:2,components:[{image}],source:resources,target,environment:'生产环境',blockers:['JOINT_VERIFICATION_REQUIRED','PRODUCTION_DISABLED']};
    if(policy.version)data=preview={...data,policy,components:[{image,name:'portal-backend'}],plan_hash:'sha256:'+'a'.repeat(64),target_name:'east-02',namespace:'prod',verification_id:'joint-fixture',blockers:['PRODUCTION_DISABLED']};
   }
   if(p.endsWith('/bindings/b1/events'))data=[{id:2,sampled_at:at,generation:3,health:'healthy',has_snapshot:true},{id:1,sampled_at:at,generation:2,health:'unknown',reason:'UNREACHABLE'}];
   if(p.endsWith('/bindings/b1/events/2'))data={id:2,snapshot:{...sample.runtime,components:[{...sample.runtime.components[0],instances:[{...pods[0],uid:'previous-pod'}]}]}};
   if(p.endsWith('/instances/uid1/logs')){requests++;data={content:'isolated-log <script>error()</script>'};}
   return route.fulfill({json:{data}});
  });
  const capture=async file=>{if(process.env.ROCK_RUNTIME_SHOTS)await page.screenshot({path:path.join(process.env.ROCK_RUNTIME_SHOTS,file+'.png')});};
  await page.goto('https://rock.test/workbench');
  await page.locator('.wb-choice').first().click();
  await page.waitForSelector('.wb-service.healthy');
  assert.equal(await page.locator('.wb-service').count(),3);
  await capture('workbench');
  await page.locator('.side-link[href="/releases"]').click();
  await page.waitForSelector('#wb-releases tbody');
  await capture('release-history');
  await page.fill('#wb-releases input','missing');
  await page.getByText('没有匹配的发布记录').waitFor();
  await page.fill('#wb-releases input','运维');
  await page.locator('#wb-releases .wb-name').last().click();
  await page.getByRole('button',{name:'预演回滚'}).click();
  await page.getByText('仅预演，未开启直接部署。').waitFor();
  assert.equal(await page.locator('.wb-diff').count(),2);
  assert.equal(await page.locator('.wb-recovery form').count(),0);
  await capture('recovery');
  enabled=true;
  await page.getByRole('button',{name:'预演回滚'}).click();
  await page.getByLabel('回滚原因').fill('恢复 R1');
  page.on('dialog',dialog=>dialog.accept());
  await page.getByRole('button',{name:'确认回滚'}).click();
  await page.getByRole('button',{name:'重试提交'}).click();
  await page.waitForURL('**/runtime?team=alpha&binding=b1');
  await page.goto('https://rock.test/runtime?team=alpha');
  await page.waitForSelector('#rt-content tbody tr');
  assert.equal(await page.locator('#rt-content tbody tr').count(),3);
  await capture('runtime-overview');
  await page.selectOption('#rt-environment','qa');
  await page.selectOption('#rt-health','unknown');
  assert.equal(await page.locator('#rt-content tbody tr').count(),1);
  await page.selectOption('#rt-health','');
  await page.fill('#rt-search','示例');
  await page.getByRole('link',{name:'交付示例'}).click();
  await page.waitForSelector('.rt-timeline');
  assert.equal(await page.locator('#rt-content a[href^="/observability"]').getAttribute('href'),'/observability?team=alpha&binding=b1');
  assert.ok(page.url().includes('binding=b1'));
  await page.reload();
  await page.waitForSelector('.rt-timeline');
  await page.getByRole('button',{name:'运行联合验证'}).waitFor();
  await capture('runtime-detail');
  await page.getByRole('button',{name:'晋级预演'}).click();
  await page.fill('.rt-preview input[name=replicas]','5');
  await page.getByRole('button',{name:'预演',exact:true}).click();
  await page.getByText('缺少有效的部署后联合验证',{exact:false}).waitFor();
  assert.deepEqual(await page.locator('#rt-release-body tbody tr').first().locator('td').allTextContents(),['副本数','2','5']);
  await capture('promotion-preview');
  await page.fill('.rt-preview input[name=replicas]','6');
  assert.equal(await page.locator('#rt-release-body tbody').count(),0);
  await page.click('#rt-release-close');
  await page.getByRole('button',{name:'运行联合验证'}).click();
  await page.getByText('等待执行',{exact:true}).waitFor();
  assert.equal(submitted,1);
  assert.equal(await page.locator('.rt-joint button').count(),0);
  joint.status='passed';
  await page.click('#rt-refresh');
  await page.locator('.rt-joint').getByText('证据失效').waitFor();
  assert.equal(await page.locator('.rt-joint .badge.success').count(),0);
  await page.getByRole('button',{name:'查看快照'}).click();
  await page.getByText('UID: previous-pod').waitFor();
  assert.ok((await page.innerText('#rt-release-body')).includes(pods[0].digest));
  assert.equal(await page.locator('#rt-release-body button').count(),0);
  await page.click('#rt-release-close');
  assert.equal(await page.locator('#rt-release-body').textContent(),'');
  await page.locator('.rt-timeline button').first().click();
  await page.getByText('portal-backend · 端口 8080').waitFor();
  assert.ok((await page.innerText('#rt-release-body')).includes(image));
  await page.click('#rt-release-close');
  await page.getByRole('button',{name:'查看日志'}).first().click();
  await page.getByText('isolated-log',{exact:false}).waitFor();
  assert.equal(requests,1);
  assert.equal(await page.locator('#rt-lines script').count(),0);
  await page.click('#rt-log-close');
  assert.ok(!(await page.locator('body').textContent()).includes('isolated-log'));
  await page.getByRole('button',{name:'查看日志'}).first().click();
  await page.getByText('isolated-log',{exact:false}).waitFor();
  pods[0].uid='replacement';
  await page.evaluate(()=>document.querySelector('#rt-refresh').click());
  await page.waitForSelector('#rt-log',{state:'hidden'});
  assert.equal(await page.locator('#rt-lines').textContent(),'');
  logs=false;
  await page.click('#rt-refresh');
  await page.waitForFunction(()=>!document.querySelector('#rt-refresh').disabled);
  assert.equal(await page.getByRole('button',{name:'查看日志'}).count(),0);
  await page.locator('.side-link[href="/team/overview"]').click();
  await page.locator('#team-runtime-list a').click();
  await page.locator('#rt-content .rt-warn').waitFor();
  assert.ok(page.url().includes('binding=b2'));
  assert.equal(await page.locator('#rt-content .badge.success').count(),0);
  await page.selectOption('#team-select','beta',{force:true});
  await page.getByText('当前团队暂无运行环境。').waitFor();
  assert.ok(!page.url().includes('binding='));
  assert.equal(await page.locator('#team-runtime-list a').count(),0);
  assert.ok(!(await page.innerText('#rt-content')).includes('portal-backend'));
  await page.selectOption('#team-select','alpha',{force:true});
  await page.locator('.side-link[href="/team/environments"]').click();
  await page.locator('#delivery-env-list article').filter({hasText:'生产环境'}).getByRole('button',{name:'审批授权'}).click();
  await page.selectOption('#policy-publisher','me');
  assert.equal(await page.locator('#policy-reviewer option[value=me]').evaluate(option=>option.disabled),true);
  assert.equal(await page.locator('#policy-save').isDisabled(),true);
  await page.selectOption('#policy-reviewer','second');
  await capture('approval-policy');
  await page.click('#policy-save');
  await page.getByText('审批授权已保存。').waitFor();
  await page.goto('https://rock.test/runtime?team=alpha&binding=b1');
  await page.getByRole('button',{name:'晋级预演'}).click();
  await page.selectOption('.rt-preview select','t2');
  assert.equal(await page.inputValue('.rt-preview input[name=replicas]'),'3');
  assert.equal(await page.locator('.rt-preview input[readonly]').count(),3);
  await page.selectOption('.rt-preview select','t1');
  await page.fill('.rt-preview input[name=replicas]','5');
  await page.getByRole('button',{name:'预演',exact:true}).click();
  await page.fill('textarea[name=reason]','发布已验证的 R2');
  await page.fill('textarea[name=recovery]','恢复 R1 的镜像及配置');
  await page.getByRole('button',{name:'提交审批'}).click();
  await page.getByRole('button',{name:'查看申请'}).click();
  assert.equal(await page.getByRole('button',{name:'批准',exact:true}).count(),0);
  await page.click('#rt-release-close');
  current=1;
  await page.goto('https://rock.test/workbench');
  await page.selectOption('#team-select','alpha',{force:true});
  await page.locator('.side-link[href="/team/overview"]').click();
  await page.locator('#team-review-list a').click();
  await page.fill('textarea[name=comment]','已核对目标版本和恢复方案');
  await capture('approval-review');
  await page.getByRole('button',{name:'批准',exact:true}).click();
  await page.getByText('已批准',{exact:true}).waitFor();
  assert.equal(await page.getByRole('button',{name:'去审批'}).count(),0);
  await page.locator('.side-link[href="/team/overview"]').click();
  await page.locator('#team-runtime-list a').waitFor();
  assert.equal(await page.locator('#team-review-list a').count(),0);

  const detail='https://rock.test/runtime?team=alpha&binding=b1';
  approval.snapshot={...preview,protection:'staging',access_level:'approval',namespace:'stage',environment:'预发环境',blockers:[],release_id:'r2',config_hash:'stage-config',destination:{id:'stage',version:3,generation:0}};
  await page.goto(detail);
  await page.getByRole('button',{name:'查看申请'}).click();
  assert.equal(await page.getByRole('button',{name:'预演预发部署'}).count(),0);
  current=0;
  await page.goto(detail);
  await page.getByRole('button',{name:'查看申请'}).click();
  await page.getByRole('button',{name:'预演预发部署'}).click();
  await page.getByRole('button',{name:'确认发布到预发'}).waitFor();
  await capture('staging-confirm');
  await page.getByRole('button',{name:'确认发布到预发'}).click();
  await page.getByRole('button',{name:'重试提交'}).click();
  await page.getByText('预发审批 request').waitFor();
  await page.click('#rt-release-close');
  await page.getByText('已用于部署',{exact:true}).waitFor();
  await page.getByRole('button',{name:'查看申请'}).click();
  await page.getByRole('button',{name:'查看预发部署'}).click();
  await page.getByText('预发审批 request').waitFor();
  await page.click('#rt-release-close');
  const dialog=page.locator('#rt-release'),reason=dialog.getByLabel('操作原因');
  const restart=page.getByRole('button',{name:'受控滚动重启',exact:true});
  const scale=page.getByRole('button',{name:'扩缩容',exact:true});
  const count=dialog.getByRole('spinbutton'),planButton=dialog.locator('.rt-maintenance button');
  const confirm=dialog.getByRole('button',{name:/^确认/});
  const close=()=>page.click('#rt-release-close');
  const refresh=async changes=>{
   runtime={...sample,...changes};
   await page.evaluate(()=>document.querySelector('#rt-refresh').click());
   await page.waitForFunction(()=>!document.querySelector('#rt-refresh').disabled);
  };
  await page.goto(detail);
  await restart.waitFor();
  for(const change of [{mode:'gitops'},{release_id:null},{status:'failed'},{status:'observing'},{protection:'production'},{protection:'unknown'},{access_level:'approval'}]){
   await refresh(change);
   assert.equal(await page.locator('.rt-heading button').count(),0);
  }
  await refresh({access_level:'protected',protection:'staging'});
  await restart.waitFor();
  teams[0].roles=['admin'];
  await page.reload();await page.locator('.rt-heading').waitFor();
  assert.equal(await page.locator('.rt-heading button').count(),0);
  teams[0].role='developer';teams[0].roles=['developer'];
  await page.reload();await page.locator('.rt-heading').waitFor();
  assert.equal(await page.locator('.rt-heading button').count(),0);
  await refresh({protection:'development'});
  await scale.click();
  assert.equal(planCount,0);
  for(const value of ['','0','101','1.5']){
   await count.fill(value);await planButton.click();
   assert.equal(planCount,0);
  }
  scenario='hpa';await count.fill('100');await planButton.click();
  await dialog.getByText(/HPA/).waitFor();
  assert.equal(await confirm.count(),0);
  scenario='disabled';await count.fill('1');await planButton.click();
  await dialog.getByText('仅预演，未开启直接部署。').waitFor();
  assert.equal(await dialog.locator('tbody tr').count(),2);
  assert.equal(await reason.count(),0);
  await capture('runtime-maintenance-disabled');
  scenario='mismatch';await planButton.click();
  await dialog.getByText(/计划与当前绑定不匹配/).waitFor();
  scenario='expire';await planButton.click();await reason.waitFor();
  await dialog.getByText(/计划已过期/).waitFor();
  assert.equal(await confirm.count(),0);
  scenario='';await planButton.click();await reason.waitFor();
  await count.fill('5');assert.equal(await confirm.count(),0);
  await planButton.click();await reason.waitFor();
  await refresh({generation:4});
  await dialog.getByText(/绑定、部署或权限已变更/).waitFor();
  assert.equal(await confirm.count(),0);
  await close();await refresh({});
  const delayResponse=()=>{
   let resolve;
   const promise=new Promise(done=>{resolve=done;});
   return {resolve,promise};
  };
  hold=delayResponse();
  await restart.click();
  const pending=page.waitForRequest('**/maintenance-plan');
  await planButton.click();await pending;
  await page.selectOption('#team-select','beta',{force:true});
  await page.getByText('当前团队暂无运行环境。').waitFor();
  const returned=page.waitForResponse('**/maintenance-plan');
  hold.resolve();await returned;hold=null;
  assert.equal(await dialog.isVisible(),false);
  assert.equal(await page.locator('#rt-release-body').textContent(),'');
  assert.equal(commands,0);

  await page.selectOption('#team-select','alpha',{force:true});
  await page.goto(detail);await restart.click();
  const before=planCount;
  assert.equal(await confirm.count(),0);
  await planButton.click();await reason.fill('   ');
  assert.equal(planCount,before+1);
  assert.ok(await confirm.isDisabled());
  await reason.fill(' 重启全部组件 ');
  assert.deepEqual(await dialog.locator('tbody td').allTextContents(),['portal-backend','2','2','portal-web','2','2']);
  await dialog.getByText(/配置 C1 → C1/).waitFor();
  await capture('runtime-restart-preview');
  assert.equal(commands,0);
  scenario='conflict';await confirm.click();
  await dialog.getByText(/部署已变化/).waitFor();
  assert.equal(await confirm.count(),0);
  scenario='retry';await planButton.click();await reason.fill('重启全部组件');await confirm.click();
  await dialog.getByRole('button',{name:'重试提交'}).click();
  await dialog.getByText(/RESTART_ACCEPTED/).waitFor();
  await dialog.locator('strong').filter({hasText:'部署 #4 · R2 / C1 · 已受理'}).waitFor();
  await page.locator('.rt-timeline').getByText('重启全部组件').waitFor();
  assert.equal(await restart.count(),0);
  runtime.status=history[0].status=details.get('d4').deployment.status='succeeded';
  await dialog.locator('strong').filter({hasText:'部署 #4 · R2 / C1 · 已完成'}).waitFor({timeout:8500});
  await close();await scale.click();await count.fill('5');await planButton.click();
  await reason.fill('增加测试容量');
  assert.deepEqual(await dialog.locator('tbody td').allTextContents(),['portal-backend','2','5','portal-web','2','5']);
  await dialog.getByText(/配置 C1 → C2/).waitFor();
  await dialog.getByText(/计划有效至/).waitFor();
  await capture('runtime-scale-preview');
  scenario='';await confirm.click();
  await dialog.getByText(/SCALE_ACCEPTED/).waitFor();
  await dialog.getByText(/portal-web · 失败 · ROLLOUT_FAILED/).waitFor();
  assert.equal(await dialog.locator('.deployment-issue strong').innerText(),'部署结果需核对 · portal-web');
  await dialog.locator('strong').filter({hasText:'部署 #5 · R2 / C2 · 失败'}).waitFor();
  await capture('runtime-maintenance-result');
  await close();
  await page.locator('.rt-timeline').getByText('增加测试容量').waitFor();
  assert.equal(await page.locator('.rt-heading button').count(),0);
  await capture('runtime-maintenance-history');
  await page.reload();
  await page.locator('.rt-timeline').getByText('部署 #4 · 受控滚动重启',{exact:true}).first().waitFor();
  await page.locator('.rt-timeline').getByText('部署 #5 · 扩缩容',{exact:true}).first().click();
  await dialog.getByText('扩缩容 · 部署详情').waitFor();
  await dialog.getByText(/配置 C1 → C2/).waitFor();
  assert.equal(commands,4);
  await close();
  await refresh({generation:5,deployment_id:'d5',config_version:2});
  await restart.click();await planButton.click();await reason.fill('重启全部组件');
  hold=delayResponse();
  const submitting=page.waitForRequest('**/maintenance');
  await confirm.click();await submitting;
  await page.selectOption('#team-select','beta',{force:true});
  await page.getByText('当前团队暂无运行环境。').waitFor();
  const accepted=page.waitForResponse('**/maintenance');
  hold.resolve();await accepted;
  assert.equal(await dialog.isVisible(),false);
  assert.equal(await page.locator('#rt-release-body').textContent(),'');
  assert.equal(commands,5);
  assert.deepEqual(errors,[]);
  console.log('Runtime, history, logs, team switch, joint verification, independent approval and controlled restart/scale passed');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
