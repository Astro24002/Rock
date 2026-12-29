'use strict';
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const assert=require('node:assert/strict');
const path=require('node:path');
const assets=path.resolve(__dirname,'../../backend/internal/controlplane/web/assets');
const project={id:'sample',name:'demo-app',team_id:'alpha',slug:'r26001',status:'active',default_branch:'main',repository_url:'https://git.example/demo.git'};
const sha='a'.repeat(40),old='b'.repeat(40);
(async()=>{
  const browser=await chromium.launch();
  try {
    const page=await browser.newPage({viewport:{width:1440,height:900}});
    await require('./legacy-delivery-fixture.cjs')(page);
    page.setDefaultTimeout(6000);
    const tree='sha256:'+'c'.repeat(64);
    const errors=[];let saved,queued;
    let pilot=true,planReads=0,planRun,remoteDefault='main';
    let snapshotsEnabled=false,repositoryReads=0,failSnapshot=false,failRun=false;
    const archived={id:'archived',branch:'deleted/release',commit:old,tree_digest:'sha256:'+'d'.repeat(64),size:1200,file_count:4,created_at:new Date()};
    const snapshotWrites=[],snapshotReads=[];
    const logReads=[];
    const steps=[{name:'[0]',type:'StepGroup',status:'succeeded'},{id:'a',name:'build',type:'Pod',status:'succeeded',started_at:'2026-12-28T14:04:28Z',finished_at:'2026-12-28T14:04:52Z'},{id:'b',name:'publish',type:'Pod',status:'succeeded'}];
    const template={id:'container-build@1',name:'标准容器镜像构建',version:1,steps:[
      {id:'prepare',name:'获取源码'},{id:'check',name:'构建检查'},{id:'build',name:'构建镜像'},
      {id:'publish',name:'推送镜像'},{id:'verify',name:'制品核验'},{id:'record',name:'更新集成记录'}
    ]};
    const contextDigest='sha256:'+'e'.repeat(64);
    const pipelineSteps=[{id:'c',name:'prepare',type:'Pod',status:'succeeded',output_context_digest:contextDigest},
      {id:'d',name:'check',type:'Pod',status:'succeeded',input_context_digest:contextDigest,output_context_digest:contextDigest},...steps];
    let templates,availability='available',role='developer';
    const implementation=/argo|workflow|namespace|\bpod\b|工作流|命名空间|builtin\/dockerfile|rock-ci-p1|rock-dev/i;
    let preview,checks=0,confirmations=0,originDigest=tree;
    const plans=[],versions=[],writes=[],submissions=[];
    page.on('pageerror',e=>{errors.push(e.message);console.error(e.message);});
    await page.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url()),p=url.pathname;
      if(req.resourceType()==='document')return route.fulfill({path:path.join(assets,'index.html')});
      if(/^\/[\w.-]+\.(js|css|woff2)$/.test(p))return route.fulfill({path:path.join(assets,p)});
      let data=[];
      if(p==='/v1/auth/session')data={session_id:'fixture'};
      if(p==='/v1/me')data={id:'dev',display_name:'开发人员'};
      if(p==='/v1/me/teams')data=[{team_id:'alpha',name:'Alpha',role}];
      if(p.endsWith('/projects'))data=[project];
      if(p.endsWith('/repository')||p.includes('/repository/'))repositoryReads++;
      if(p.endsWith('/repository'))data={main_branch:remoteDefault,branch:url.searchParams.get('branch')||remoteDefault,branches:[{name:'main'},{name:'dev'}],commits:[{sha,message:'new'},{sha:old,message:'old'}],fetched_at:new Date()};
      if(p.endsWith('/repository/build-candidates')){
        assert.equal(url.searchParams.get('branch'),'dev');
        const commit=url.searchParams.get('commit');
        data={branch:'dev',commit,tree_digest:tree,items:commit===old?[]:[{context:'app-server',dockerfile:'Dockerfile',port:3000},{context:'push-server',dockerfile:'Dockerfile',port:3010}]};
      }
      if(p.endsWith('/ci/configuration'))data={dockerfile_enabled:pilot,snapshots_enabled:snapshotsEnabled,registries:[],run_parameters:[{name:'custom'}]};
      if(p.endsWith('/source-snapshots')&&req.method()==='POST'){
        const body=req.postDataJSON();
        snapshotWrites.push({body,key:req.headers()['idempotency-key']});
        if(failSnapshot)return route.fulfill({status:503,json:{error:{message:'快照存储不可用'}}});
        data={...archived,...body,id:'created-snapshot'};
      }
      if(p.includes('/source-snapshots')&&req.method()==='GET'){
        snapshotReads.push(p.split('/source-snapshots')[1]);
        if(p.endsWith('/source-snapshots'))data={items:[archived,{...archived,id:'missing'}]};
        else data={...archived,items:p.endsWith('/archived/candidates')?[{context:'app-server',dockerfile:'Dockerfile'}]:[]};
      }
      if(p.endsWith('/build-plans')&&req.method()==='GET'){
        planReads++;data={items:plans,pipeline_templates:templates};
      }
      if(p.endsWith('/ci/preflight')){
        const body=req.postDataJSON();checks++;
        assert.equal(body.snapshot_id,'archived');
        assert.equal(body.plans.length,2);
        const items=body.plans.map((plan,i)=>({...plan,build:{target:'harbor.example/nano-space/'+plan.id+':rock-123'},issue:checks===1&&i?'缺少 Dockerfile':''}));
        data=preview={batch:{batch_id:'batch1',expires_at:new Date().toISOString(),items},receipt:checks>1?'signed':''};
      }
      if(p.endsWith('/ci/batches')){
        assert.deepEqual(req.postDataJSON(),preview);
        assert.equal(req.headers()['idempotency-key'],'batch1');confirmations++;
        data={batch_id:'batch1',run_ids:['run2','run1']};
      }
      if(p.endsWith('/build-plans/p1/versions'))data={items:versions};
      if(p.includes('/build-plans')&&req.method()!=='GET'){
        const body=req.postDataJSON(),{expected_version,...fields}=body;
        writes.push({method:req.method(),path:p,body,key:req.headers()['idempotency-key']});
        const index=plans.findIndex(plan=>p.endsWith('/'+plan.id));
        const id=index<0?'p'+(plans.length+1):plans[index].id;
        data={...fields,id,version:(expected_version||0)+1,target:'harbor.example/nano-space/'+fields.image,updated_at:new Date()};
        if(index<0)plans.push(data);else plans[index]=data;
        if(id==='p1')versions.unshift(data);
      }
      if(p.endsWith('/platform-registries'))data={registries:[{key:'harbor',category:'image',identifier:'harbor.example',endpoint:'https://harbor.example'}],grants:[{registry_key:'harbor',team_id:'alpha',id:'g',namespace:'nano-space'}]};
      if(p.endsWith('/artifact-origins')){
        assert.equal(url.searchParams.get('run_id'),'run2');
        const origin={project_id:project.id,commit_sha:archived.commit,image_reference:plans[0].target+':rock-123',digest:tree};
        data={origins:[{...origin,run_id:'other',availability:'available',verification_status:'passed'},
          {...origin,run_id:'run2',digest:originDigest,availability,checked_at:steps[1].finished_at,release_blocker:'POLICY_REQUIRED'}]};
      }
      if(p.endsWith('/ci/runs/run2/logs')){
        const step=url.searchParams.get('step'),tail=url.searchParams.get('tail');
        logReads.push({step,tail});
        data={content:'logs: '+step,steps:pipelineSteps,status:'succeeded'};
      }
      if(p.endsWith('/ci/runs/run1/logs')){
        const step=url.searchParams.get('step'),tail=url.searchParams.get('tail');
        logReads.push({step,tail});
        const content=Array.from({length:100},(_,i)=>step+' line '+i+' · '+('sample output '.repeat(10))).join('\n');
        data={content:content+'\nrevision '+logReads.length,steps,status:logReads.length===1?'running':'succeeded'};
      }
      if(p.endsWith('/ci/runs')){
        data=[{id:'run1',branch:'dev',commit:sha,status:'succeeded',workflow_uid:'uid',steps,configuration:{version:1,workflow_template:'builtin/dockerfile',dockerfile:{context:'app-server',image:'nano-app-server',grant_id:'g',tree_digest:tree}}}];
        if(planRun)data.unshift(planRun);
        if(confirmations&&req.method()==='GET'){
          data=plans.slice(0,2).map((plan,i)=>({
            ...data[0],id:i?'run1':'run2',status:i?'failed':'succeeded',
            workflow_name:'rock-ci-'+plan.id,created_at:steps[1].started_at,
            artifact_status:i?'none':'candidate',artifact_reference:i?'':plan.target+':rock-123',
            artifact_digest:i?'':tree,
            steps:plan.pipeline_template?pipelineSteps:steps.filter(s=>s.name!=='build').map(s=>s.name==='publish'?{...s,status:'failed'}:s),
            configuration:{version:1,workflow_template:plan.pipeline_template||'builtin/dockerfile',namespace:'rock-dev',dockerfile:{
              ...plan,plan_name:plan.name,plan_id:plan.id,plan_version:plan.version,target:plan.target+':rock-123',
              batch_id:'batch1',snapshot_id:archived.id,tree_digest:archived.tree_digest
            }}
          }));
        }
        if(req.method()==='POST'){
          queued=req.postDataJSON();submissions.push(queued);
          if(failRun)return route.fulfill({status:503,json:{error:{message:'执行队列不可用'}}});
          if(queued.build_plan){
            const plan=plans[0];
            if(queued.build_plan.version!==plan.version)return route.fulfill({status:409,json:{error:{code:'BUILD_PLAN_CHANGED'}}});
            const {tree_digest,snapshot_id}=queued.build_plan;
            planRun={...data[0],id:'run2',branch:queued.branch,commit:queued.commit,configuration:{version:1,dockerfile:{...plan,plan_id:plan.id,plan_name:plan.name,plan_version:plan.version,tree_digest,snapshot_id}}};
          }
          data={operation_id:queued.build_plan?'run2':'run1'};
        }
      }
      if(p.endsWith('/applications')){
        data={items:[]};
        if(req.method()==='POST'){saved=req.postDataJSON();data={application_id:'created'};}
      }
      await route.fulfill({json:{data}});
    });
    await page.goto('https://rock.test/projects/detail?team=alpha&project=sample&view=repository');
    await page.waitForSelector('#repository-branches:enabled');
    assert.equal(await page.inputValue('#repository-branches'),'main');
    remoteDefault='dev';
    await page.click('#repository-refresh');
    await page.waitForSelector('#repository-branches:enabled');
    assert.equal(await page.inputValue('#repository-branches'),'dev');
    assert.equal(await page.locator('#repository-branches option[value=dev] .repo-branch-default').count(),1);
    await page.selectOption('#repository-branches','main');
    await page.click('#repository-refresh');
    await page.waitForSelector('#repository-branches:enabled');
    assert.equal(await page.inputValue('#repository-branches'),'main');
    assert.equal(await page.locator('#repository-branches option[value=main] .repo-branch-default').count(),0);
    await page.click('#project-tab-settings');
    assert.match(await page.innerText('#project-facts'),/默认分支\s+dev/);
    await page.click('#project-tab-repository');
    await page.selectOption('#repository-branches','dev');
    await page.click('#repository-scan');
    await page.waitForSelector('#source-items tr');
    await page.selectOption('#source-commit',old);
    await page.getByText('本次提交中没有找到 Dockerfile。').waitFor();
    assert.ok(await page.isDisabled('#source-create'));
    await page.selectOption('#source-commit',sha);
    await page.waitForSelector('#source-items tr');
    if(process.env.ROCK_SCAN_SCREENSHOT)await page.screenshot({path:process.env.ROCK_SCAN_SCREENSHOT});
    await page.click('#source-create');
    await page.waitForSelector('#app-dialog[open]');
    assert.equal(new URL(page.url()).pathname,'/applications');
    assert.equal(await page.inputValue('#app-slug'),'demo-app');
    assert.equal(await page.locator('.app-component').count(),2);
    assert.equal(saved,undefined);
    await page.locator('.app-component').first().locator('input[type=checkbox]').check();
    await page.click('#app-save');
    await page.waitForSelector('#app-dialog[open]',{state:'hidden'});
    assert.deepEqual(saved.components.map(c=>[c.key,c.project_id,c.template.port]),[['app-server','sample',3000],['push-server','sample',3010]]);
    assert.deepEqual(saved.components[0].depends_on,[saved.components[1].id]);
    await page.goto('https://rock.test/projects/detail?team=alpha&project=sample');
    await page.waitForSelector('#project-overview-view .po-git');
    assert.deepEqual(await page.locator('[data-project-view]').allTextContents(),['概览','代码仓库','开发空间','流水线','构建产物','项目设置']);
    await page.click('#project-tab-integration');
    await page.click('#ci-runs a');
    assert.equal(new URL(page.url()).searchParams.get('run'),'run1');
    await page.waitForSelector('#ci-steps button:enabled');
    assert.equal(await page.locator('#ci-steps .ci-step').count(),2);
    assert.doesNotMatch(await page.innerText('#project-integration-view'),implementation);
    assert.match(await page.innerText('#ci-steps'),/24s/);
    await page.getByRole('button',{name:'构建镜像日志'}).click();
    assert.equal(await page.locator('#ci-log-steps button').count(),3);
    await page.locator('#ci-logs').filter({hasText:'revision 1'}).waitFor();
    assert.deepEqual(logReads,[{step:'build',tail:'200'}]);
    await page.locator('#ci-logs').evaluate(el=>el.scrollTop=0);
    await page.waitForSelector('#ci-log-latest',{timeout:8500});
    assert.equal(await page.locator('#ci-logs').evaluate(el=>el.scrollTop),0);
    await page.click('#ci-log-latest');
    assert.match(await page.innerText('#ci-logs'),/revision 2/);
    await page.click('[data-step=publish]');
    await page.locator('#ci-logs').filter({hasText:'publish line 1'}).waitFor();
    await page.selectOption('#ci-log-tail','500');
    await page.locator('#ci-logs').filter({hasText:'revision 4'}).waitFor();
    assert.deepEqual(logReads.at(-1),{step:'publish',tail:'500'});
    await page.fill('#ci-log-filter','LINE 98');
    assert.equal((await page.innerText('#ci-logs')).split('\n').length,1);
    await page.uncheck('#ci-log-wrap');
    assert.equal(await page.locator('#ci-logs').evaluate(el=>getComputedStyle(el).whiteSpace),'pre');
    await page.fill('#ci-log-filter','');
    await page.check('#ci-log-wrap');
    if(process.env.ROCK_CI_LOG_SCREENSHOT)await page.locator('#ci-logs-dialog').screenshot({path:process.env.ROCK_CI_LOG_SCREENSHOT});
    await page.click('#ci-logs-dialog [data-ci-close]');
    await page.locator('.topbar .breadcrumb').getByRole('link',{name:'流水线',exact:true}).click();
    await page.click('#ci-run-open');
    await page.waitForSelector('#ci-context option',{state:'attached'});
    assert.equal(await page.inputValue('#ci-branch'),'dev');
    assert.equal(await page.inputValue('#ci-destination'),'g');
    assert.equal(await page.inputValue('#ci-image'),'nano-app-server');
    await page.selectOption('#ci-commit',old);
    await page.getByText('该提交中没有 Dockerfile。').waitFor();
    assert.ok(await page.isDisabled('#ci-run-submit'));
    await page.selectOption('#ci-commit',sha);
    await page.selectOption('#ci-context','push-server');
    await page.fill('#ci-image','nano-push-server');
    await page.click('#ci-run-submit');
    await page.waitForSelector('#ci-run-dialog[open]',{state:'hidden'});
    assert.deepEqual(queued,{branch:'dev',commit:sha,dockerfile:{context:'push-server',image:'nano-push-server',grant_id:'g',tree_digest:tree}});
    await page.locator('.topbar .breadcrumb').getByRole('link',{name:'流水线',exact:true}).click();
    const row=page.locator('#ci-plan-summary');
    const returnPlan=()=>page.locator('#page-ancestors a[href*="pipeline="]').click();
    const action=name=>row.getByRole('button',{name,exact:true});
    const save=async()=>{
      await page.click('#ci-plan-save');
      await page.waitForSelector('#ci-plan-dialog[open]',{state:'hidden'});
    };
    await page.click('#ci-plan-new');
    assert.ok(await page.isHidden('#ci-plan-template'));
    assert.equal(await page.locator('#ci-plan-contexts option[value="app-server"]').count(),1);
    await page.fill('#ci-plan-name','服务端');
    await page.fill('#ci-plan-context','../bad');
    await page.fill('#ci-plan-image','bad/name');
    await page.click('#ci-plan-save');
    await page.getByText(/请输入相对目录/).waitFor();
    await page.fill('#ci-plan-context','app-server');
    await page.click('#ci-plan-save');
    await page.getByText(/请输入小写镜像名称/).waitFor();
    assert.equal(writes.length,0);
    await page.fill('#ci-plan-image','server');
    await save();
    const body={name:'服务端',context:'app-server',grant_id:'g',image:'server',enabled:true};
    assert.deepEqual(writes[0].body,body);
    await action('编辑').click();
    await page.fill('#ci-plan-image','server-api');
    await save();
    body.image='server-api';
    assert.deepEqual(writes[1].body,{...body,expected_version:1});
    await action('停用').click();
    await action('启用').waitFor();
    assert.ok(await action('运行').isDisabled());
    assert.deepEqual(writes[2].body,{...body,expected_version:2,enabled:false});
    await action('启用').click();
    await action('停用').waitFor();
    assert.deepEqual(writes[3].body,{...body,expected_version:3});
    await action('历史版本').click();
    await page.waitForSelector('#ci-versions tr');
    assert.equal(await page.locator('#ci-versions tr').count(),4);
    assert.match(await page.locator('#ci-versions tr').last().textContent(),/v1.*nano-space\/server/);
    await page.click('#ci-versions-dialog [data-ci-close]');
    await action('复制').click();
    await page.fill('#ci-plan-name','备用');
    await page.fill('#ci-plan-context','.');
    await save();
    assert.deepEqual(writes[4].body,{...body,name:'备用',context:'.'});
    assert.deepEqual(writes.map(w=>w.method),['POST','PATCH','PATCH','PATCH','POST']);
    assert.ok(writes.every(w=>w.key&&w.path==='/v1/teams/alpha/projects/sample/build-plans'+(w.method==='PATCH'?'/p1':'')));
    assert.equal(new Set(writes.map(w=>w.key)).size,5);
    await page.locator('#ci-plan-list a[aria-current]').filter({hasText:'备用'}).waitFor();
    await action('运行').click();
    await page.getByText(/未在构建目录「\.」/).waitFor();
    assert.ok(await page.isDisabled('#ci-run-submit'));
    await page.click('#ci-run-dialog [data-ci-close]');
    await page.click('#ci-plan-list [data-plan="p1"]');
    await row.getByText('服务端').waitFor();
    await action('运行').click();
    assert.ok(await page.isHidden('#ci-source-mode'));
    assert.ok(await page.isHidden('#ci-dockerfile'));
    assert.equal(await page.locator('#ci-run-fields input').count(),0);
    await page.selectOption('#ci-commit',old);
    await page.getByText(/未在构建目录「app-server」/).waitFor();
    assert.ok(await page.isDisabled('#ci-run-submit'));
    await page.selectOption('#ci-commit',sha);
    await page.click('#ci-run-submit');
    const runBody={branch:'dev',commit:sha,build_plan:{id:'p1',version:4,tree_digest:tree}};
    await page.locator('#ci-inputs').getByText('服务端 · v4').waitFor();
    assert.deepEqual(queued,runBody);
    await page.click('#ci-retry');
    await page.waitForSelector('#ci-retry:enabled');
    assert.deepEqual(submissions,[submissions[0],runBody,runBody]);
    plans[0]={...plans[0],version:5};
    await page.click('#ci-retry');
    await page.locator('#ci-feedback').getByText(/请重新选择流水线/).waitFor();
    assert.equal(submissions.length,3);
    await returnPlan();
    await action('运行').click();
    await page.waitForSelector('#ci-run-submit:enabled');
    plans[0]={...plans[0],version:6};
    await page.click('#ci-run-submit');
    await page.locator('#ci-run-feedback').getByText(/请重新选择流水线/).waitFor();
    await page.waitForSelector('#ci-run-dialog [data-ci-close]:enabled');
    assert.ok(await page.isDisabled('#ci-run-submit'));
    assert.deepEqual(submissions.slice(3),[{...runBody,build_plan:{...runBody.build_plan,version:5}}]);
    await page.click('#ci-run-dialog [data-ci-close]');
    assert.deepEqual(snapshotReads,[]);
    assert.deepEqual(snapshotWrites,[]);
    snapshotsEnabled=true;
    await page.reload();
    await page.click('#ci-run-open');
    await page.waitForSelector('#ci-context option',{state:'attached'});
    assert.ok(await page.isHidden('#ci-source-mode'));
    await page.click('#ci-run-dialog [data-ci-close]');
    const gitMode=page.locator('#ci-source-mode [data-source=git]');
    const historyMode=page.locator('#ci-source-mode [data-source=snapshot]');
    await action('运行').click();
    assert.ok(await page.isDisabled('#ci-run-submit'));
    await historyMode.click();
    await page.waitForSelector('#ci-snapshot:enabled');
    await gitMode.click();
    await page.waitForSelector('#ci-run-submit:enabled');
    assert.deepEqual(snapshotWrites,[]);
    failSnapshot=true;
    await page.click('#ci-run-submit');
    await page.locator('#ci-run-feedback').getByText('快照存储不可用').waitFor();
    assert.equal(submissions.length,4);
    failSnapshot=false;failRun=true;
    await page.locator('#ci-run-form').evaluate(form=>{form.requestSubmit();form.requestSubmit();});
    await page.locator('#ci-run-feedback').getByText('执行队列不可用').waitFor();
    assert.equal(snapshotWrites.length,2);
    for(const write of snapshotWrites){
      assert.ok(write.key);
      assert.deepEqual(write.body,{branch:'dev',commit:sha,tree_digest:tree});
    }
    assert.equal(submissions.length,5);
    failRun=false;
    await page.click('#ci-run-submit');
    await page.waitForSelector('#ci-run-dialog[open]',{state:'hidden'});
    const gitRun={branch:'dev',commit:sha,build_plan:{id:'p1',version:6,tree_digest:tree,snapshot_id:'created-snapshot'}};
    assert.deepEqual(submissions.slice(4),[gitRun,gitRun]);
    assert.equal(snapshotWrites.length,2);

    const beforeHistory=repositoryReads;
    await returnPlan();
    await action('运行').click();
    await historyMode.click();
    await page.selectOption('#ci-snapshot','missing');
    await page.getByText(/未在构建目录「app-server」/).waitFor();
    assert.ok(await page.isDisabled('#ci-run-submit'));
    await page.selectOption('#ci-snapshot','archived');
    await page.waitForSelector('#ci-run-submit:enabled');
    assert.equal(submissions.length,6);
    await page.click('#ci-run-submit');
    await page.waitForSelector('#ci-run-dialog[open]',{state:'hidden'});
    await page.locator('#ci-inputs').getByText(archived.branch).waitFor();
    await page.click('#ci-retry');
    await page.waitForSelector('#ci-retry:enabled');
    const archivedRun={branch:archived.branch,commit:old,build_plan:{id:'p1',version:6,tree_digest:archived.tree_digest,snapshot_id:archived.id}};
    assert.deepEqual(submissions.slice(6),[archivedRun,archivedRun]);
    assert.equal(repositoryReads,beforeHistory);
    assert.equal(snapshotWrites.length,2);
    assert.deepEqual(snapshotReads,['','','/missing/candidates','/archived/candidates','/archived/candidates']);
    await returnPlan();
    await action('运行').click();
    await gitMode.click();
    await page.waitForSelector('#ci-run-submit:enabled');
    assert.equal(await page.inputValue('#ci-branch'),'dev');
    await page.click('#ci-run-dialog [data-ci-close]');
    assert.equal(snapshotWrites.length,2);
    assert.equal(submissions.length,8);
    templates=[template];
    await page.click('#ci-refresh');
    await row.getByText(/旧版构建/).waitFor();
    assert.equal(await page.locator('#ci-selected-preview li').count(),2);
    assert.equal(await page.innerText('#ci-plans-title'),'流水线');
    assert.equal(await page.innerText('#ci-records-title'),'运行记录');
    await action('编辑').click();
    assert.equal(await page.inputValue('#ci-plan-template'),template.id);
    assert.deepEqual(await page.locator('#ci-plan-preview li').allTextContents(),template.steps.map(s=>s.name));
    assert.equal(await page.innerText('#ci-preview-project'),project.name);
    assert.equal(await page.innerText('#ci-preview-directory'),body.context);
    assert.equal(await page.innerText('#ci-preview-image'),body.image);
    assert.doesNotMatch(await page.innerText('#ci-plan-dialog'),implementation);
    await page.waitForSelector('#ci-plan-save:enabled');
    if(process.env.ROCK_CI_PLAN_SCREENSHOT)await page.locator('#ci-plan-dialog').screenshot({path:process.env.ROCK_CI_PLAN_SCREENSHOT});
    await save();
    assert.deepEqual(writes.at(-1).body,{...body,expected_version:6,pipeline_template:template.id});
    await row.getByText(/标准容器镜像构建 · v1/).waitFor();
    await action('运行').click();
    assert.equal(await page.locator('#ci-run-preview li').count(),6);
    await page.click('#ci-run-dialog [data-ci-close]');
    await page.click('#ci-plan-new');
    await page.fill('#ci-plan-name','推送服务');
    await page.fill('#ci-plan-context','push-server');
    await page.fill('#ci-plan-image','nano-push-server');
    await save();
    assert.deepEqual(writes.at(-1).body,{name:'推送服务',image:'nano-push-server',context:'push-server',grant_id:'g',enabled:true,pipeline_template:template.id});
    await page.click('#ci-refresh');
    await page.waitForSelector('#ci-refresh:enabled');
    await page.click('#ci-batch-open');
    const boxes=page.locator('#ci-batch-items input');
    await boxes.nth(0).check();await boxes.nth(1).check();
    await page.click('#ci-batch-check');
    await page.getByText('缺少 Dockerfile',{exact:true}).waitFor();
    assert.ok(await page.isHidden('#ci-batch-submit'));
    await page.click('#ci-batch-check');
    await page.waitForSelector('#ci-batch-submit:enabled');
    assert.match(await page.locator('#ci-batch-items').textContent(),/rock-123/);
    await boxes.nth(1).uncheck();
    assert.ok(await page.isHidden('#ci-batch-submit'));
    await boxes.nth(1).check();await page.click('#ci-batch-check');
    await page.click('#ci-batch-submit');
    await page.waitForSelector('#ci-batch-dialog',{state:'hidden'});
    await page.waitForSelector('#ci-refresh:enabled');
    assert.equal(confirmations,1);
    await page.waitForSelector('#ci-siblings button');
    assert.ok(await page.isHidden('#ci-browser'));
    assert.equal(await page.locator('#ci-siblings button').count(),2);
    assert.match(await page.innerText('#ci-artifact'),/rock-123/);
    const panel=page.locator('#ci-artifact');
    await panel.filter({hasText:'未配置验证策略'}).waitFor();
    const stage=id=>page.locator(`#ci-steps [data-stage="${id}"]`);
    assert.deepEqual(await page.locator('#ci-steps strong').allTextContents(),template.steps.map(s=>s.name));
    assert.equal(await page.locator('#ci-steps button').count(),6);
    assert.match(await stage('verify').innerText(),/已核验/);
    assert.match(await stage('record').innerText(),/已记录/);
    assert.match(await page.innerText('#ci-inputs'),/标准容器镜像构建 · v1/);
    assert.doesNotMatch(await page.innerText('#project-integration-view'),implementation);
    const positions=await page.locator('#ci-steps strong').evaluateAll(nodes=>nodes.map(n=>n.getBoundingClientRect().top));
    assert.equal(new Set(positions).size,1);
    const logCount=logReads.length;
    await stage('prepare').click();
    assert.match(await page.innerText('#ci-step-inputs'),/deleted\/release/);
    assert.ok((await page.innerText('#ci-step-inputs')).includes(archived.tree_digest));
    assert.ok((await page.innerText('#ci-step-outputs')).includes(contextDigest));
    assert.doesNotMatch(await page.innerText('#ci-logs-dialog'),implementation);
    if(process.env.ROCK_CI_IO_SCREENSHOT)await page.locator('#ci-logs-dialog').screenshot({path:process.env.ROCK_CI_IO_SCREENSHOT});
    const next=()=>page.locator('#ci-step-outputs button').first().click();
    await next();
    assert.ok((await page.innerText('#ci-step-inputs')).includes(contextDigest));
    await next();
    assert.match(await page.innerText('#ci-step-inputs'),/未记录/);
    assert.match(await page.innerText('#ci-step-outputs'),/image.tar/);
    await next();
    assert.match(await page.innerText('#ci-step-outputs'),/rock-123/);
    await next();
    assert.match(await page.innerText('#ci-step-outputs'),/已核验/);
    assert.ok(await page.isHidden('#ci-logs-tab'));
    await next();
    assert.match(await page.innerText('#ci-step-outputs'),/#run2/);
    assert.ok(await page.isHidden('#ci-logs-tab'));
    await page.click('#ci-step-inputs button');
    assert.match(await page.innerText('#ci-logs-title'),/制品核验/);
    assert.equal(logReads.length,logCount);
    await page.click('#ci-logs-dialog [data-ci-close]');
    await stage('prepare').click();
    await page.click('#ci-logs-tab');
    await page.locator('#ci-logs').filter({hasText:'logs: prepare'}).waitFor();
    assert.ok(await page.isHidden('#ci-step-io'));
    await page.click('#ci-io-tab');
    assert.ok(await page.isHidden('#ci-logs'));
    await page.click('#ci-logs-dialog [data-ci-close]');
    await page.click('#ci-logs-open');
    assert.ok(await page.isHidden('#ci-step-tabs'));
    assert.deepEqual(await page.locator('#ci-log-steps button').allTextContents(),['全部步骤',...template.steps.slice(0,4).map(s=>s.name)]);
    await page.locator('#ci-log-status').filter({hasText:'已结束'}).waitFor();
    for(const {id} of template.steps.slice(0,4)){
      await page.click(`#ci-log-steps [data-step=${id}]`);
      await page.locator('#ci-logs').filter({hasText:'logs: '+id}).waitFor();
      assert.deepEqual(logReads.at(-1),{step:id,tail:'200'});
    }
    await page.click('#ci-logs-dialog [data-ci-close]');
    assert.doesNotMatch(await panel.innerText(),/已通过/);
    assert.equal(new URL(await panel.getByText('项目验证').getAttribute('href'),page.url()).searchParams.get('run'),'run2');
    originDigest=archived.tree_digest;
    await page.click('#ci-refresh');
    await panel.filter({hasText:'与本次构建不一致'}).waitFor();
    assert.equal(await panel.locator('.badge').count(),0);
    assert.match(await stage('verify').innerText(),/暂无记录/);
    originDigest=tree;
    availability='rejected';
    await page.click('#ci-refresh');
    await stage('verify').getByText('已拒绝').waitFor();
    availability='available';
    await page.locator('#ci-siblings button').nth(1).click();
    await page.waitForSelector('#ci-siblings button');
    assert.match(await page.innerText('#ci-detail-title'),/run1/);
    assert.match(await page.innerText('#ci-steps'),/失败/);
    assert.equal(await page.locator('#ci-steps .ci-step').count(),2);
    assert.match(await page.innerText('#ci-steps'),/暂无记录/);
    assert.doesNotMatch(await page.innerText('#ci-steps'),/已跳过|通过|制品核验|更新集成记录/);
    assert.match(await page.innerText('#ci-retry'),/仅重跑此流水线/);
    assert.match(await page.innerText('#ci-artifact'),/暂无/);
    await page.locator('#ci-siblings button').first().click();
    await page.waitForSelector('#ci-siblings button');
    assert.match(await page.innerText('#ci-detail-title'),/run2/);
    await panel.filter({hasText:'未配置验证策略'}).waitFor();
    if(process.env.ROCK_CI_DETAIL_SCREENSHOT)await page.locator('#ci-detail').screenshot({path:process.env.ROCK_CI_DETAIL_SCREENSHOT});
    await page.setViewportSize({width:390,height:844});
    assert.ok(await page.locator('#ci-steps').evaluate(el=>el.scrollWidth<=el.clientWidth));
    if(process.env.ROCK_CI_MOBILE_SCREENSHOT)await page.locator('#ci-detail').screenshot({path:process.env.ROCK_CI_MOBILE_SCREENSHOT});
    await page.setViewportSize({width:1440,height:900});
    await returnPlan();
    await page.waitForSelector('#ci-run-table a');
    for(const [width,height] of [[1920,1080],[2560,1440],[3840,2160]]){
      await page.setViewportSize({width,height});
      const body=await page.locator('#project-detail-section').boundingBox();
      assert.equal(body.width,width-208-2*32,`pipeline width at ${width}`);
      assert.equal(body.x,240);
      assert.ok((await page.locator('.topbar .breadcrumb').boundingBox()).y<64);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=document.documentElement.clientWidth));
      for(const [selector,size] of [['#ci-run-table table',14],['#ci-run-table .badge',12],['#ci-run-table .ci-run-select',13],['#ci-run-open',14]]){
        assert.equal(await page.locator(selector).first().evaluate(el=>getComputedStyle(el).fontSize),`${size}px`,selector);
      }
    }
    await page.setViewportSize({width:1440,height:900});
    assert.equal(await page.locator('#ci-runs [data-ci-run]').count(),1);
    assert.equal(new URL(page.url()).searchParams.get('pipeline'),'p1');
    if(process.env.ROCK_CI_BROWSER_SCREENSHOT)await page.screenshot({path:process.env.ROCK_CI_BROWSER_SCREENSHOT});
    await page.click('#ci-plan-list [data-plan=""]');
    await page.click('.ci-batch-header button');
    assert.equal(await page.locator('#ci-runs tr[data-batch]:visible').count(),0);
    await page.click('.ci-batch-header button');
    assert.equal(await page.locator('#ci-runs tr[data-batch]:visible').count(),2);
    await page.click('#project-tab-overview');
    assert.equal(await page.locator('.project-detail-heading a,.project-detail-heading button').count(),0);
    await page.click('#project-tab-integration');
    await page.click('#ci-runs a');
    role='viewer';
    await page.reload();
    await stage('prepare').click();
    assert.ok(await page.isVisible('#ci-step-inputs'));
    assert.ok(await page.isHidden('#ci-logs-tab'));
    await page.click('#ci-logs-dialog [data-ci-close]');
    role='developer';
    const reads=planReads;
    pilot=false;
    await page.reload();
    await page.waitForSelector('#ci-runs tr');
    assert.ok(await page.isHidden('#ci-plans'));
    assert.ok(await page.isDisabled('#ci-retry'));
    assert.equal(planReads,reads);
    assert.deepEqual(errors,[]);
    assert.equal(logReads.length,10);
    console.log('Source draft, temporary Dockerfile CI, snapshots, versioned Rock pipelines, stage logs and legacy runs OK');
  }finally{await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
