'use strict';
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const assert=require('node:assert/strict');
const path=require('node:path');
const assets=path.resolve(__dirname,'../../backend/internal/controlplane/web/assets');
const teams=['Alpha','Beta'].map(name=>({team_id:name.toLowerCase(),name,slug:name.toLowerCase(),role:'developer'}));
const project={id:'engine',name:'交付服务',team_id:'alpha',slug:'engine',status:'active',default_branch:'main',repository_url:'https://git.example/app.git'};
const image={id:'image',registry_host:'registry.example:5000',repository:'alpha/engine',digest:'sha256:'+'a'.repeat(64),created_at:'2026-12-01T01:02:03Z'};
const run={id:'98765432-old',workflow_uid:'old-uid',configuration:{version:1},branch:'main',commit:'f00dd00d'+'a'.repeat(32),status:'succeeded',artifact_status:'candidate',artifact_reference:'registry.example:5000/alpha/engine:v1',artifact_digest:image.digest};
const origin={project_id:project.id,run_id:run.id,branch:run.branch,commit_sha:run.commit,registry_key:'default',registry_version:1,workflow_template:'team/publish',definition_version:2,image_reference:run.artifact_reference,availability:'available',checked_at:image.created_at,release_blocker:'VERIFICATION_REQUIRED'};
const app={id:'portal',team_id:'alpha',name:'Portal',slug:'portal',version:1,created_at:image.created_at,components:['frontend','backend'].map(id=>({id,key:id,project_id:'engine',template:{port:8080,version:1},depends_on:[]}))};
const releases=[],bindings=[];

(async()=>{
  const browser=await chromium.launch();
  try {
    origin.project_name=project.name;origin.digest=image.digest;
    origin.id='source';origin.policy_version=3;
    const page=await browser.newPage({viewport:{width:1440,height:900},permissions:['clipboard-read','clipboard-write']});
    await require('./legacy-delivery-fixture.cjs')(page);
    page.setDefaultTimeout(4000);
    const errors=[];
    page.on('pageerror',error=>{errors.push(error.message);console.error(error.message);});
    let delayed,unblock,denied=false,enabled=false,attemptKey='',deployment;
    await page.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url()),p=url.pathname;
      if (req.resourceType()==='document') return route.fulfill({path:path.join(assets,'index.html')});
      if (/^\/[\w.-]+\.(js|css|woff2)$/.test(p)) return route.fulfill({path:path.join(assets,p)});
      let data=[];
      if(p==='/v1/auth/session')data={session_id:'fixture'};
      if(p==='/v1/me')data={id:'dev',display_name:'开发人员'};
      if(p==='/v1/me/teams')data=teams;
      if(p==='/v1/teams/alpha/projects')data=[project];
      if(p.endsWith('/ci/configuration'))data={platform_available:true};
      if(p.endsWith('/ci/runs'))data=[{...run,id:'new',artifact_status:'none',artifact_reference:'',artifact_digest:''}];
      if(p.endsWith('/ci/runs/'+run.id))data=run;
      if(p.endsWith('/ci/runs/new/logs'))data={content:'checks passed'};
      if(p.endsWith('/artifact-origins')){
        data={origins:[origin]};
        if(!url.searchParams.has('run_id'))data.origins.push({...origin,id:'other',latest_verification:{image:'registry.example:5000/alpha/engine@sha256:'+'b'.repeat(64)}});
      }
      if(p.endsWith('/applications'))data={items:[app]};
      if(p.endsWith('/applications/portal'))data=app;
      if(p.endsWith('/delivery'))data={environments:['test','production','unknown'].map(id=>({id,name:id,protection:id,access_level:id==='production'?'approval':'normal'})),targets:['test','production','unknown'].map(id=>({id,environment_id:id,kind:'kubernetes',name:'cluster',namespace:'qa',version:4}))};
      if(p.endsWith('/applications/portal/bindings')||p.endsWith('/bindings/b1/config-versions')){
        data=bindings;
        if(req.method()==='POST'){
          const body=req.postDataJSON();
          assert.ok(req.headers()['idempotency-key']);
          assert.equal(body.expected_version,bindings[0]?.version||0);
          assert.equal(body.target_id,'test');assert.equal(body.target_version,4);
          const version=body.expected_version+1;
          bindings[0]={id:'b1',generation:0,environment:'测试环境',environment_id:'test',target_id:'test',target:'cluster',namespace:'qa',protection:'test',access_level:'normal',version,config:{...body,created_at:image.created_at}};
          data={binding_id:'b1',version};
        }
      }
      if(p.endsWith('/bindings/b1/plan')){
        assert.deepEqual(req.postDataJSON(),{release_id:'r2',config_version:2,expected_generation:0});
        data={plan_hash:image.digest,plan:{revision:2,binding:bindings[0],resources:bindings[0].config,expires_at:new Date(Date.now()+300000),components:releases[1].release.components.map(c=>({name:'portal-'+c.key,port:8080,image:c.image,changes:[{kind:'Deployment',action:c.key==='backend'?'update':'unchanged',fields:c.key==='backend'?['image','replicas']:[]},{kind:'Service',action:'unchanged'}]}))}};
        data.execution_enabled=enabled;data.plan.release_id='r2';
      }
      if(p.endsWith('/bindings/b1/deployments')){
        data=deployment?[deployment]:[];
        if(req.method()==='POST'){
          assert.equal(req.postDataJSON().release_id,'r2');
          assert.equal(req.postDataJSON().reason,'QA 验证');
          assert.equal(req.postDataJSON().rollback_safety,'reversible');
          assert.equal(req.postDataJSON().exit_plan,'停止测试流量并人工下线');
          const key=req.headers()['idempotency-key'];assert.ok(key);
          if(!attemptKey){attemptKey=key;return route.abort('failed');}
          assert.equal(key,attemptKey);
          deployment={id:'d1',config_version:2,generation:1,status:'uncertain',created_at:image.created_at,reason:'QA 验证'};
          data={deployment_id:'d1'};
        }
      }
      if(p.endsWith('/deployments/d1')){
        data={deployment:{...deployment,snapshot:{revision:2}},events:[{component:'portal-backend',kind:'Deployment',code:'WRITE_NOT_CONFIRMED',created_at:image.created_at}]};
      }
      if(p.includes('/applications/portal/releases/')){
        const index=p.endsWith('/latest')?releases.length:Number(p.split('/').pop());
        if(!index)return route.fulfill({status:404,json:{error:{code:'RELEASE_NOT_FOUND'}}});
        data=releases[index-1];
      }
      if(p.endsWith('/applications/portal/releases')){
        const {baseline,changes}=req.postDataJSON();
        assert.equal(baseline,releases.length);
        assert.equal(changes.length,baseline?1:2);
        const components=app.components.map(c=>{
          const origin_id=changes.find(s=>s.component_id===c.id)?.origin_id||'source';
          return {...c,origin_id,verification_id:'fixture',image:'registry.example:5000/alpha/engine@sha256:'+(origin_id==='source'?'a':'b').repeat(64)};
        });
        releases.push({release:{id:'r'+(baseline+1),components,application_version:1,revision:baseline+1,baseline,created_at:image.created_at,content_hash:image.digest},changed_components:changes.map(s=>s.component_id)});
        data={revision:baseline+1};
      }
      if(p.endsWith('/source/verifications')){
        assert.deepEqual(req.postDataJSON(),{policy_version:3});
        assert.ok(req.headers()['idempotency-key']);
        origin.latest_verification={id:'verify-1',image:image.registry_host+'/'+image.repository+'@'+image.digest,policy_version:3,workflow_name:'rock-verify-demo',namespace:'rock',workflow_uid:'uid-1',step:'Succeeded'};
        origin.verification_status='passed';origin.release_blocker='';data={verification_id:'verify-1'};
      }
      if(p.includes('/artifacts')) {
        assert.equal(req.headers()['x-active-team-id'],p.split('/')[3]);
        if(denied)return route.fulfill({status:403,json:{error:{message:'无访问权限'}}});
        if(delayed && p.includes('/alpha/'))await delayed;
        data=p.endsWith('/image')?{...image,origins:[origin]}:{items:p.includes('/beta/')||url.searchParams.get('registry_key')==='missing'?[]:[image]};
      }
      await route.fulfill({json:{data}});
    });
    await page.goto('https://rock.test/artifacts?view=catalog&team=alpha');
    await page.locator('#catalog-filter input').first().fill('missing');
    await page.click('#catalog-filter button');
    await page.getByText('没有匹配的制品或来源。').waitFor();
    await page.click('#catalog-filter a');
    await page.click('#catalog-content td a');
    await page.reload();
    const ciLink=page.locator('#catalog-content a[href*="view=integration"]');
    await ciLink.waitFor();
    assert.match(await page.innerText('#catalog-content'),/publish \/ v2/);
    origin.workflow_template='container-build@1';origin.definition_version=0;
    await page.click('#artifact-refresh');
    await page.locator('#catalog-content').getByText('Rock 流水线').waitFor();
    assert.match(await page.innerText('#catalog-content'),/运行记录/);
    assert.doesNotMatch(await page.innerText('#catalog-content'),/argo|workflow|namespace|\bpod\b|工作流|命名空间|container-build@1|v0\b/i);
    const sourceURL=new URL(await ciLink.getAttribute('href'),page.url());
    assert.deepEqual(Object.fromEntries(sourceURL.searchParams),{team:'alpha',project:project.id,view:'integration',run:run.id});
    await page.click('.catalog-digest button');
    assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),image.digest);
    assert.match(await page.innerText('#catalog-content'),/等待项目验证/);
    await page.evaluate(()=>document.fonts.ready);
    if(process.env.ROCK_ARTIFACT_SCREENSHOT)await page.screenshot({path:process.env.ROCK_ARTIFACT_SCREENSHOT});
    await ciLink.click();
    await page.locator('#ci-artifact').filter({hasText:'等待项目验证'}).waitFor();
    assert.match(await page.innerText('#ci-artifact'),/可用/);
    assert.match(await page.innerText('#ci-detail-title'),/98765432/);
    assert.ok((await page.innerText('#ci-inputs')).includes(run.commit));
    await page.getByRole('link',{name:'查看制品来源'}).click();
    await ciLink.waitFor();
    assert.equal(new URL(page.url()).searchParams.get('run_id'),run.id);
    await page.click('#catalog-content a[href*="view=verification"]');
    await page.click('.verify-line button');
    await page.click('.verify-source summary');
    assert.ok((await page.innerText('.verify-source')).includes(image.digest));
    assert.doesNotMatch(await page.innerText('.verify-source'),/workflow|rock-verify-demo|uid-1/i);
    await page.click('.verify-line a');
    await page.getByRole('link',{name:'已通过'}).waitFor();
    await ciLink.click();
    await page.locator('#ci-artifact').filter({hasText:'已通过'}).waitFor();
    assert.doesNotMatch(await page.innerText('#ci-artifact'),/不可发布/);
    await page.click('[data-ci-run="new"] button');
    assert.match(await page.innerText('#ci-artifact'),/未输出制品/);
    await page.click('#ci-logs-open');
    await page.getByText('checks passed',{exact:true}).first().waitFor();
    await page.keyboard.press('Escape');
    await page.click('#project-tab-overview');
    await page.locator('#project-overview-view').getByRole('link',{name:'查看全部'}).click();
    assert.equal(new URL(page.url()).searchParams.get('project'),project.id);
    await page.getByRole('button',{name:'发布版本'}).click();
    for(const key of ['frontend','backend'])await page.getByLabel(key+' 制品来源').selectOption('source');
    await page.click('#release-submit');
    await page.getByText('frontend · 新增').waitFor();
    await page.selectOption('#release-version','new');
    await page.getByLabel('backend 制品来源').selectOption('other');
    await page.click('#release-submit');
    await page.getByText('backend · 已变更').waitFor();
    await page.getByText('frontend · 未变更').waitFor();
    await page.selectOption('#release-version','1');
    await page.getByText('backend · 新增').waitFor();
    assert.ok(!(await page.innerText('#release-body')).includes('b'.repeat(64)));
    await page.click('#release-close');
    await page.getByRole('button',{name:'环境绑定'}).click();
    await page.getByText('暂无环境绑定。').waitFor();
    assert.ok(await page.isHidden('#binding-save'));
    teams[0].role='admin';
    await page.reload();
    await page.getByRole('button',{name:'环境绑定'}).click();
    await page.waitForSelector('#binding-env');
    assert.equal(await page.locator('#binding-env option').count(),1);
    await page.click('#binding-save');
    await page.getByText('已保存配置 C1。').waitFor();
    assert.ok(await page.isDisabled('#binding-target'));
    await page.fill('#binding-replicas','3');
    await page.click('#binding-save');
    await page.getByText('已保存配置 C2。').waitFor();
    assert.equal(bindings[0].config.replicas,3);
    await page.click('#plan-preview');
    await page.getByText('portal-backend · 端口 8080').waitFor();
    assert.equal(await page.locator('#plan-result section').count(),2);
    await page.getByText('Deployment · 更新（镜像、副本数）').waitFor();
    if(process.env.ROCK_PLAN_SCREENSHOT)await page.screenshot({path:process.env.ROCK_PLAN_SCREENSHOT});
    assert.equal(await page.locator('.plan-confirm').count(),0);
    enabled=true;
    await page.click('#plan-preview');
    await page.getByLabel('部署原因').fill('QA 验证');
    await page.getByLabel('数据迁移').selectOption('reversible');
    await page.getByRole('button',{name:'确认部署'}).click();
    assert.equal(await page.getByLabel('首发退出方案').evaluate(input=>input.validity.valueMissing),true);
    await page.getByLabel('首发退出方案').fill('停止测试流量并人工下线');
    page.on('dialog',dialog=>dialog.accept());
    await page.getByRole('button',{name:'确认部署'}).click();
    await page.getByRole('button',{name:'重试提交'}).click();
    await page.locator('#deploy-list summary').click();
    await page.getByText(/portal-backend · Deployment · 无法确认写入结果/).waitFor();
    await page.fill('#binding-memory','768');
    assert.ok(await page.isDisabled('#plan-preview'));
    assert.equal(await page.locator('#plan-result section').count(),0);
    await page.click('#binding-close');
    teams[0].role='developer';
    await page.reload();
    await page.getByRole('button',{name:'环境绑定'}).click();
    await page.waitForSelector('#binding-env');
    assert.ok(await page.isDisabled('#binding-replicas'));
    assert.ok(await page.isHidden('#binding-save'));
    await page.goto('https://rock.test/artifacts?view=catalog&team=alpha');
    await page.locator('#catalog-content td a').waitFor();
    denied=true;
    await page.click('#artifact-refresh');
    await page.locator('#catalog-status').getByText('无访问权限').waitFor();
    denied=false;
    delayed=new Promise(resolve=>{unblock=resolve;});
    const response=page.waitForResponse(r=>r.url().includes('/alpha/artifacts'));
    await page.click('#artifact-refresh');
    await page.selectOption('#team-select','beta',{force:true});
    await page.getByText('当前团队暂无已登记制品。').waitFor();
    unblock();await response;
    assert.equal(await page.innerText('#catalog-content'),'');
    assert.deepEqual(errors,[]);
    console.log('Artifact browser checks passed');
  } finally {await browser.close();}
})().catch(error=>{console.error(error);process.exitCode=1;});
