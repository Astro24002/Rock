// Isolated MariaDB/API/browser check against a TLS Argo REST fixture, not a Kubernetes cluster.
'use strict';
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),https=require('node:https'),assert=require('node:assert/strict');
const {execFileSync,spawnSync}=require('node:child_process');
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const root=path.resolve(__dirname,'../..'),local=root+'/.local/controlplane-dev';
const settings=Object.fromEntries(fs.readFileSync(local+'/compose.env','utf8').trim().split('\n').map(line=>[line.slice(0,line.indexOf('=')),line.slice(line.indexOf('=')+1)]));
const manifest=JSON.parse(fs.readFileSync(local+'/bootstrap.json','utf8')),teamID=manifest.team.id;
const suffix=crypto.randomBytes(4).toString('hex'),database='rock_ci_check_'+suffix,container='rock-ci-check-'+suffix,base='http://127.0.0.1:18099';
const secret=crypto.randomBytes(24).toString('hex'),sha='a'.repeat(40),digest='sha256:'+'b'.repeat(64),workflows=new Map();
const environment={...process.env,ROCK_CONTROL_PLANE_DATABASE_DSN:`rock_dev:${settings.ROCK_DEV_DB_PASSWORD}@tcp(database:3306)/${database}?parseTime=true&loc=UTC`};
let browser,server,temp,databaseCreated=false,containerCreated=false,outage=false,creates=0;
function redact(text){return String(text).replaceAll(secret,'[redacted]').replaceAll(settings.ROCK_DEV_DB_PASSWORD,'[redacted]');}
function docker(args,input){const result=spawnSync('docker',args,{input,env:environment,encoding:'utf8',maxBuffer:16*1024*1024});if(result.status!==0)throw new Error(redact(result.stderr||result.error?.message));return result.stdout.trim();}
function sql(text){return docker(['exec','-i','rock-controlplane-dev-database-1','sh','-c','MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -N -B -uroot'],text);}
function query(text){return sql(`USE ${database};\n`+text);}
const auth=require('./test-session.cjs')(query,base);
async function api(method,route,body,key=crypto.randomUUID(),activeTeam=teamID,userID=manifest.user.id){const response=await fetch(base+route,{method,headers:{...auth.headers(userID),'X-Active-Team-Id':activeTeam,'Idempotency-Key':key,'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body)});const text=await response.text();assert.ok(!text.includes(secret));return {status:response.status,payload:JSON.parse(text)};}
async function until(check,label){for(let i=0;i<180;i++){if(await check())return;await new Promise(resolve=>setTimeout(resolve,300));}throw new Error('Timed out: '+label);}
(async()=>{try{
  temp=fs.mkdtempSync(local+'/ci-check-');fs.chmodSync(temp,0o700);
  const mappedSecrets=new Map();
  fs.writeFileSync(temp+'/kube-token',secret,{mode:0o644});
  const host=docker(['network','inspect','rock-controlplane-dev_default','--format','{{(index .IPAM.Config 0).Gateway}}']);
  execFileSync('openssl',['req','-x509','-newkey','rsa:2048','-nodes','-keyout',temp+'/key.pem','-out',temp+'/ca.crt','-days','1','-subj','/CN=Rock Argo fixture','-addext','subjectAltName=IP:'+host,'-addext','basicConstraints=critical,CA:TRUE'],{stdio:'ignore'});
  server=https.createServer({key:fs.readFileSync(temp+'/key.pem'),cert:fs.readFileSync(temp+'/ca.crt')},async(req,res)=>{
    if(req.url.startsWith('/v2/')){
      if(req.headers.authorization!=='Basic '+Buffer.from('reader:'+secret).toString('base64')){res.writeHead(401);res.end();return;}
      if(req.url.includes('/manifests/')){
        const helm=req.url==='/v2/fixture-ci/app/manifests/v2';
        res.end(JSON.stringify({schemaVersion:2,config:{mediaType:helm?'application/vnd.cncf.helm.config.v1+json':'application/vnd.oci.image.config.v1+json'}}));return;
      }
      res.end(JSON.stringify(req.url.startsWith('/v2/_catalog')?{repositories:['other/private','fixture-ci/app','release-ci/backend']}:{tags:['v1','v2']}));return;
    }
    res.setHeader('Content-Type','application/json');if(req.headers.authorization!=='Bearer '+secret){res.writeHead(401);res.end('{}');return;}
    if(outage){res.writeHead(503);res.end('{}');return;}
    if(req.url==='/apis/authorization.k8s.io/v1/selfsubjectaccessreviews'){
      res.writeHead(201);res.end(JSON.stringify({status:{allowed:true}}));return;
    }
    if(req.url.startsWith('/api/v1/namespaces/ci/secrets')){
      const name=req.url.split('/').pop();
      if(req.method==='GET'){
        const stored=mappedSecrets.get(name);
        res.writeHead(stored?200:404);res.end(JSON.stringify(stored?{metadata:stored.metadata}:{}));return;
      }
      let raw='';for await(const chunk of req)raw+=chunk;
      const obj=JSON.parse(raw);
      assert.equal(obj.metadata.labels['rock.dev/team-id'],teamID);
      if(req.method==='PUT')assert.equal(obj.metadata.resourceVersion,'1');
      obj.metadata.resourceVersion='1';mappedSecrets.set(obj.metadata.name,obj);
      res.writeHead(req.method==='POST'?201:200);res.end('{}');return;
    }
    const url=new URL(req.url,'https://fixture'),parts=url.pathname.split('/'),name=parts[5];
    if(url.pathname==='/api/v1/workflow-templates/ci'){res.end(JSON.stringify({metadata:{},items:['build','invalid'].map(name=>({metadata:{name}}))}));return;}
    if(url.pathname==='/api/v1/workflow-templates/ci/build'){res.end(JSON.stringify({metadata:{name:'build',namespace:'ci',uid:'template-uid',resourceVersion:'4'},spec:{entrypoint:'test',arguments:{parameters:[{name:'custom',value:'retained'}]},templates:[{name:'test',inputs:{parameters:[{name:'git-revision',valueFrom:{configMapKeyRef:{name:'fixture-environment',key:'fixture-git-revision'}}}]},container:{image:'example.invalid/fixture:1'}}]}}));return;}
    if(url.pathname==='/api/v1/workflow-templates/ci/invalid'){res.end(JSON.stringify({metadata:{name:'invalid',namespace:'ci'},spec:{templates:[{name:'deploy'}]}}));return;}
    if(req.method==='POST'&&url.pathname==='/api/v1/workflows/ci'){
      let body='';for await(const chunk of req)body+=chunk;const workflow=JSON.parse(body).workflow;
      assert.equal(workflow.spec.arguments.parameters.find(p=>p.name==='commit').value,creates===2?'b'.repeat(40):sha);assert.ok(!body.includes(secret));
      assert.equal(workflow.spec.arguments.parameters.find(p=>p.name==='registry-namespace').value,manifest.team.slug);
      assert.equal(workflow.spec.arguments.parameters.find(p=>p.name==='registry').value,new URL(origin).host);
      assert.equal(workflow.spec.arguments.parameters.find(p=>p.name==='git-revision').value,creates===2?'b'.repeat(40):sha);
      const params=Object.fromEntries(workflow.spec.arguments.parameters.map(p=>[p.name,p.value]));
      assert.equal(params['git-repo-url'],'https://example.invalid/org/fixture.git');
      assert.equal(params['build-script-relative-path'],'container/build.sh');
      assert.ok(!Object.hasOwn(params,'image-version-add-git-hash'));
      assert.equal(params['extra-env-configmap-name'],'');
      for(const kind of ['git','registry']){
        assert.equal(params[kind+'-credentials-secret-name'],creates===2?(kind==='registry'?'custom-registry':'fixture-git'):undefined);
      }
      if(workflows.has(workflow.metadata.name)){res.writeHead(409);res.end('{}');return;}
      creates++;workflow.metadata.uid=crypto.randomUUID();workflow.status={phase:'Running',startedAt:new Date().toISOString(),nodes:{test:{displayName:'build-and-test',type:'Pod',phase:'Running'}}};workflows.set(workflow.metadata.name,workflow);res.end(JSON.stringify(workflow));return;
    }
    const workflow=workflows.get(name);if(!workflow){res.writeHead(404);res.end('{}');return;}
    if(parts[6]==='log'){res.end(JSON.stringify({result:{podName:'build',content:'checks passed '+secret}})+'\n');return;}
    if(parts[6]==='terminate'){workflow.spec.shutdown='Terminate';workflow.status.phase='Failed';workflow.status.finishedAt=new Date().toISOString();}
    res.end(JSON.stringify(workflow));
  });await new Promise(resolve=>server.listen(0,host,resolve));const origin=`https://${host}:${server.address().port}`;
  sql(`CREATE DATABASE ${database} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL PRIVILEGES ON ${database}.* TO 'rock_dev'@'%';`);databaseCreated=true;
  const migrations=root+'/backend/controlplane/migrations';query(fs.readdirSync(migrations).filter(n=>n.endsWith('.up.sql')).sort().map(n=>fs.readFileSync(migrations+'/'+n,'utf8')).join('\n'));
  query(fs.readFileSync(migrations+'/000026_team_registries.down.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.down.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.down.sql','utf8'));query(fs.readFileSync(migrations+'/000022_project_ci.down.sql','utf8'));query(fs.readFileSync(migrations+'/000022_project_ci.up.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.up.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.up.sql','utf8'));query(fs.readFileSync(migrations+'/000026_team_registries.up.sql','utf8'));
  query(fs.readFileSync(migrations+'/000032_team_credential_kinds.up.sql','utf8'));
  query(fs.readFileSync(migrations+'/000035_ci_secret_mode.up.sql','utf8'));
  docker(['run','--rm','--user',String(process.getuid()),'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN','-v',local+'/bootstrap.json:/config/bootstrap.json:ro','-v',local+'/login-password.txt:/config/login-password.txt:ro','--entrypoint','/controlplane-dev','rock-controlplane-dev:local','seed','-dir','/config']);
  docker(['run','-d','--name',container,'--group-add',String(process.getgid()),'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN','-e','ROCK_CONTROL_PLANE_HTTP_ADDRESS=:8090','-e','ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='+base,'-p','127.0.0.1:18099:8090','-e','ROCK_K8S_API_URL='+origin,'-e','ROCK_K8S_CA_FILE=/config/ca.crt','-e','ROCK_K8S_TOKEN_FILE=/config/kube-token','-v',temp+'/kube-token:/config/kube-token:ro','-e','SSL_CERT_FILE=/config/ca.crt','-v',temp+'/ca.crt:/config/ca.crt:ro','-e','ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json','-v',local+'/credential-keyring.json:/config/credential-keyring.json:ro','rock-controlplane-dev:local']);containerCreated=true;
  await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API readiness');
  const projects=`/v1/teams/${teamID}/projects`;
  assert.equal((await api('POST',projects,{slug:'ci-fixture',repository_url:'https://example.invalid/org/fixture.git',default_branch:'configured-but-missing'})).status,200);
  const project=(await api('GET',projects)).payload.data[0],ci=projects+'/'+project.id+'/ci';
  const key=crypto.createHash('sha256').update(JSON.stringify([project.id,teamID,project.config_version,project.repository_url,project.default_branch,project.repository_credential_id||null])).digest('hex');
  const commit={sha,message:'Fixed commit CI fixture',author:'Fixture',committed_at:new Date().toISOString()};
  const data={overview:{main_branch:'main',default_branch:'main',branches:[{name:'main',commit:sha,updated_at:new Date().toISOString()}],branch:'main',commit,commits:[commit],empty:false,fetched_at:new Date().toISOString()},histories:{main:{commits:[commit],limited:false}}};
  const earlierSHA='b'.repeat(40);
  data.overview.branches.push({name:'release',commit:sha,updated_at:commit.committed_at});
  data.histories.release={commits:[commit,{...commit,sha:earlierSHA,message:'Earlier release commit'}],limited:false};
  query(`INSERT INTO repository_caches (project_id,team_id,config_key,data,synced_at,attempted_at,last_error) VALUES ('${project.id}','${teamID}','${key}',UNHEX('${Buffer.from(JSON.stringify(data)).toString('hex')}'),UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),'');`);
  browser=await chromium.launch({headless:true,args:['--no-sandbox']});const page=await browser.newPage({viewport:{width:1440,height:1000}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
  await auth.browser(page,manifest.user.id);await page.locator(`#team-select option[value="${teamID}"]`).waitFor({state:'attached'});await page.locator('#team-select').selectOption(teamID);
  await page.goto(base+'/admin/settings/integrations');await page.locator('#system-config-content').waitFor();
  await page.locator('#system-argo-server').fill(origin);await page.locator('#system-argo-namespace').fill('ci');await page.locator('#system-argo-token').fill(secret);await page.locator('#system-argo-save').click();
  await page.locator('#system-argo-feedback').filter({hasText:'配置已保存'}).waitFor();await page.locator('#system-argo-status').filter({hasText:'版本 1'}).waitFor();
  assert.equal(await page.locator('#system-argo-token').inputValue(),'');
  await page.locator('#system-argo-check').click();await page.locator('#system-argo-feedback').filter({hasText:'连接正常'}).waitFor();
  for(const width of [1440,1280,1024]){await page.setViewportSize({width,height:1000});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.screenshot({path:local+`/system-argo-${width}.png`});}
  await page.locator('#system-argo-save').click();await page.locator('#system-argo-status').filter({hasText:'版本 2'}).waitFor();
  const detail=base+`/projects/detail?team=${teamID}&project=${project.id}&view=integration`;await page.goto(detail);
  await page.goto(base+'/team/artifacts');
  const addRegistry = page.locator('#artifact-add');
  const saveRegistry = page.locator('#artifact-form button[type="submit"]');
  await addRegistry.click();
  await page.locator('#artifact-endpoint').fill(origin);
  await page.locator('#artifact-namespace').fill('fixture-ci');await page.locator('#artifact-user').fill('reader');await page.locator('#artifact-password').fill(secret);
  await saveRegistry.click();await page.locator('#artifact-admin-status').filter({hasText:'已保存'}).waitFor();
  await addRegistry.click();await page.locator('#artifact-key').fill('release');
  await page.locator('#artifact-endpoint').fill(origin);await page.locator('#artifact-namespace').fill('release-ci');await page.locator('#artifact-user').fill('reader');await page.locator('#artifact-password').fill(secret);
  await saveRegistry.click();
  const editRelease = page.getByRole('button',{name:'编辑仓库 release',exact:true});
  await editRelease.click();
  assert.equal(await page.locator('#artifact-key').isEditable(),true);
  assert.equal(await page.locator('#artifact-namespace').inputValue(),'release-ci');
  await page.locator('#artifact-namespace').fill('discarded');
  await page.locator('#artifact-cancel').click();
  await editRelease.click();
  assert.equal(await page.locator('#artifact-namespace').inputValue(),'release-ci');
  await saveRegistry.click();
  await page.locator('#artifact-dialog').waitFor({state:'hidden'});
  await editRelease.waitFor();
  await page.clock.install();
  await page.reload();
  await editRelease.waitFor();
  assert.equal(await page.locator('#team-select').inputValue(),teamID);
  assert.equal(await page.locator('#artifact-directory tbody tr').count(),2);
  await addRegistry.click();
  await page.locator('#artifact-category').selectOption('other');
  await page.locator('#artifact-key').fill('packages');
  await page.locator('#artifact-endpoint').fill(origin);
  assert.equal(await page.locator('#artifact-namespace').evaluate(input=>input.required),false);
  await saveRegistry.click();
  await page.getByRole('button',{name:'编辑仓库 packages'}).waitFor();
  assert.equal(await page.locator('#artifact-directory tbody tr').count(),3);
  const rows = page.locator('#artifact-directory tbody tr');
  await rows.filter({hasText:'packages'}).getByRole('cell',{name:'其他',exact:true}).waitFor();
  const releaseRow = rows.filter({hasText:'release-ci'});
  await releaseRow.getByText('正常',{exact:true}).waitFor();
  assert.equal(await releaseRow.locator('td').nth(5).textContent(),'1');
  await rows.filter({hasText:'packages'}).getByTitle(/仓库拒绝访问/).waitFor();
  const nextProbe = () => page.waitForResponse(response => response.url().endsWith('/content?registry_key=release'));
  await Promise.all([nextProbe(),page.clock.fastForward(60000)]);
  await Promise.all([nextProbe(),releaseRow.getByRole('button',{name:'健康检测 release'}).click()]);
  for(const width of [1024,1440]){
    await page.setViewportSize({width,height:1000});
    assert.ok(await releaseRow.evaluate(row=>{
      const [check,edit]=row.querySelectorAll('button');
      return check.offsetTop===edit.offsetTop && [...row.cells].every(cell=>getComputedStyle(cell).whiteSpace==='nowrap');
    }));
  }
  assert.deepEqual((await api('GET',ci+'/templates')).payload.data,[]);
  const teamDefinitions='/v1/teams/'+teamID+'/workflow-definitions';
  for(const name of ['build','invalid']){
    const inputs=name==='invalid'?{parameters:[{name:'missing-input'}]}:{};
    const yaml=JSON.stringify({apiVersion:'argoproj.io/v1alpha1',kind:'Workflow',metadata:{name},spec:{entrypoint:'test',templates:[{name:'test',inputs,container:{image:'example.invalid/fixture:1'}}]}});
    assert.equal((await api('POST',teamDefinitions,{name,yaml})).status,201);
  }
  const otherTarget={registry_key:'packages',expected_version:0,enabled:true,workflow_template:'team/build',environment_parameters:{'build-script-relative-path':'container/build.sh'}};
  assert.equal((await api('PATCH',ci+'/configuration',otherTarget)).status,400);
  assert.equal((await api('PATCH',ci+'/configuration',{...otherTarget,registry_key:'release',workflow_template:'build'})).status,400);
  assert.equal((await api('POST',ci+'/preview',{workflow_template:'build'})).status,400);
  assert.deepEqual((await api('GET',ci+'/templates')).payload.data.sort(),['team/build','team/invalid']);
  await page.setViewportSize({width:1440,height:1000});
  await page.screenshot({path:local+'/team-artifact-directory.png'});
  await addRegistry.click();
  await page.locator('#artifact-category').selectOption('helm');
  await page.locator('#artifact-key').fill('charts');
  await page.locator('#artifact-endpoint').fill(origin);await page.locator('#artifact-namespace').fill('fixture-ci');await page.locator('#artifact-user').fill('reader');await page.locator('#artifact-password').fill(secret);
  await saveRegistry.click();
  await page.getByRole('button',{name:'编辑仓库 charts'}).waitFor();
  await page.goto(base+'/artifacts');await page.locator('#team-select').selectOption(teamID);
  await page.locator('.oci-inventory-sync').getByText(/读取时间/).waitFor();
  const inventory = page.locator('#artifact-list tbody tr');
  assert.deepEqual(await inventory.filter({has:page.getByTitle('团队 · default')}).locator('.oci-image-tag').allTextContents(),['v1']);
  assert.deepEqual(await inventory.filter({hasText:'Helm Chart'}).locator('.oci-image-tag').allTextContents(),['v2']);
  assert.deepEqual(await inventory.filter({hasText:'release-ci'}).locator('.oci-artifact-path strong').allTextContents(),['backend','backend']);
  assert.deepEqual(await inventory.filter({hasText:'release-ci'}).locator('.oci-image-tag').allTextContents(),['v1','v2']);
  assert.equal(await inventory.filter({hasText:'private'}).count(),0);
  await page.goto(detail);
  await page.locator('#ci-empty').filter({hasText:'尚未配置'}).waitFor();assert.equal(await page.locator('#ci-run-open').isDisabled(),true);
  await page.locator('#ci-config-open').click();assert.equal(await page.locator('#ci-credential,#ci-server,#ci-namespace').count(),0);
  assert.equal(await page.locator('#ci-config-dialog .ci-config-source').count(),0);
  assert.deepEqual(await page.locator('#ci-config-form fieldset > legend').allTextContents(),['选择工作流','工作流参数']);
  assert.equal(await page.getByRole('group',{name:'选择工作流',exact:true}).getByLabel('团队工作流').count(),1);
  await page.waitForFunction(()=>!document.querySelector('#ci-template').disabled);
  assert.deepEqual((await page.locator('#ci-template option').evaluateAll(options=>options.map(o=>o.value))).sort(),['','team/build','team/invalid']);
  assert.equal(await page.locator('#ci-enabled').count(),0);
  await page.locator('#ci-env-registry').selectOption('release');
  assert.equal(await page.locator('#ci-env-registry option:checked').textContent(),'release');
  assert.equal(await page.locator('#ci-env-registry option[value="packages"]').count(),0);
  assert.equal(await page.locator('#ci-env-registry-namespace').textContent(),manifest.team.slug);
  assert.equal(await page.locator('#ci-env-git-revision').textContent(),'configured-but-missing');
  assert.equal(await page.locator('#ci-env-git-url').textContent(),'https://example.invalid/org/fixture.git');
  assert.equal(await page.locator('#ci-env-script').evaluate(el=>el.validity.valueMissing),true);
  await page.locator('#ci-env-script').fill('container/build.sh');
  await page.locator('#ci-template').selectOption('team/invalid');await page.locator('#ci-preview-status').filter({hasText:'missing-input'}).waitFor();
  await page.locator('#ci-template').selectOption('team/build');
  assert.deepEqual(await page.locator('#ci-environment label').allTextContents(),['Registry','Registry Namespace','Registry Credentials','KubernetesSecret','git-repo-url','git-revision','Git-Credentials','KubernetesSecret','extra-env-configmap-name','build-script-relative-path']);
  const gridPositions=await page.locator('.ci-environment-grid > .field').evaluateAll(fields=>fields.slice(0,6).map(field=>field.getBoundingClientRect().top));
  assert.deepEqual(gridPositions.slice(0,3),Array(3).fill(gridPositions[0]));
  assert.deepEqual(gridPositions.slice(3),Array(3).fill(gridPositions[3]));
  assert.ok(gridPositions[0]<gridPositions[3]);
  assert.equal(await page.locator('#ci-preview-summary,#ci-review').count(),0);
  assert.equal(creates,0);assert.deepEqual((await api('GET',ci+'/runs')).payload.data,[]);
  await page.locator('#ci-config-save').click();await page.locator('#ci-config-dialog').waitFor({state:'hidden'});
  const teamNav=page.locator('#team-admin-navigation');
  assert.deepEqual(await teamNav.locator('.side-link').allTextContents(),['团队概览','成员管理','研发资源','环境管理']);
  await teamNav.getByText('环境管理').click();
  await page.getByRole('navigation',{name:'环境管理',exact:true}).getByText('部署连接').click();
  await page.reload();
  await page.getByRole('heading',{name:'部署连接',exact:true}).waitFor();
  assert.equal(await teamNav.locator('.active').textContent(),'环境管理');
  await teamNav.getByText('研发资源').click();
  const resources=page.getByRole('navigation',{name:'研发资源',exact:true});
  await resources.getByText('制品仓库').click();
  await resources.getByText('工作流').click();
  assert.equal(await resources.locator('[aria-current="page"]').textContent(),'工作流');
  assert.equal(await teamNav.locator('.active').textContent(),'研发资源');
  await page.locator('#workflow-add').click();
  const workflowSave=page.getByRole('button',{name:'保存工作流'});
  await page.locator('#workflow-name').fill('导入工作流');
  const imported='apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: imported-\nspec:\n  workflowTemplateRef:\n    name: build\n';
  await page.locator('#workflow-yaml').fill(imported.replace('kind: Workflow','kind: WorkflowTemplate'));
  await workflowSave.click();
  await page.locator('#workflow-error').filter({hasText:'必须'}).waitFor();
  await page.locator('#workflow-file').setInputFiles({name:'workflow.yaml',mimeType:'text/yaml',buffer:Buffer.from(imported)});
  await workflowSave.click();
  await page.locator('#workflow-definitions summary').filter({hasText:'导入工作流'}).click();
  assert.equal(await page.locator('#workflow-definitions pre').filter({hasText:'workflowTemplateRef'}).textContent(),imported);
  const workflowViews=page.getByRole('group',{name:'工作流视图'}), sectionContent=page.locator('#workflow-definitions details[open] pre');
  await workflowViews.getByRole('button',{name:'METADATA',exact:true}).click();
  assert.equal(await page.getByLabel('metadata.generateName',{exact:true}).inputValue(),'imported-');
  await workflowViews.getByRole('button',{name:'SPEC',exact:true}).click();
  assert.equal(await page.getByLabel('spec.workflowTemplateRef.name',{exact:true}).inputValue(),'build');
  await workflowViews.getByRole('button',{name:'JSON/YAML',exact:true}).click();
  await page.getByLabel('清单格式').selectOption('JSON');
  assert.equal(JSON.parse(await sectionContent.textContent()).kind,'Workflow');
  await page.getByLabel('清单格式').selectOption('YAML');
  assert.equal(await sectionContent.textContent(),imported);
  const editImported=page.getByRole('button',{name:'编辑工作流 导入工作流',exact:true});
  await editImported.click();
  await page.locator('#workflow-yaml').fill(imported.replace('name: build','name: discarded'));
  await page.locator('#workflow-cancel').click();
  await editImported.click();
  await page.waitForFunction(raw=>document.querySelector('#workflow-yaml').value===raw,imported);
  const updated=imported.replace('name: build','name: release');
  await page.locator('#workflow-yaml').fill(updated);
  await workflowSave.click();
  await page.locator('#workflow-definitions summary').filter({hasText:'release'}).click();
  assert.equal(await page.locator('#workflow-definitions pre').filter({hasText:'name: release'}).textContent(),updated);
  const workflowURL='/v1/teams/'+teamID+'/workflow-definitions/'+encodeURIComponent('导入工作流');
  assert.equal((await api('PUT',workflowURL,{yaml:imported,expected_version:1})).status,409);
  await page.locator('#workflow-add').click();
  await page.locator('#workflow-mode').selectOption('manual');
  await page.locator('#workflow-name').fill('manual-ci');
  await page.locator('#workflow-image').fill('example.invalid/test:1');
  await workflowSave.click();
  await page.locator('#workflow-definitions summary').filter({hasText:'manual-ci'}).waitFor();
  await page.reload();
  await page.locator('#workflow-definitions summary').filter({hasText:'manual-ci'}).click();
  await page.locator('#workflow-definitions pre').filter({hasText:'kind: Workflow'}).waitFor();
  const manualPanel=page.locator('#workflow-definitions details[open]');
  await manualPanel.getByRole('button',{name:'SPEC',exact:true}).click();
  await manualPanel.getByRole('button',{name:'添加 spec',exact:true}).click();
  await manualPanel.getByLabel('字段名').fill('serviceAccountName');
  await manualPanel.getByRole('button',{name:'确认添加'}).click();
  await manualPanel.getByLabel('spec.serviceAccountName',{exact:true}).fill('argo');
  await manualPanel.getByRole('button',{name:'METADATA',exact:true}).click();
  await manualPanel.getByRole('button',{name:'添加 metadata',exact:true}).click();
  await manualPanel.getByLabel('字段名').fill('labels');
  await manualPanel.getByLabel('值类型').selectOption({label:'对象'});
  await manualPanel.getByRole('button',{name:'确认添加'}).click();
  await manualPanel.getByRole('button',{name:'添加 metadata.labels',exact:true}).click();
  await manualPanel.getByLabel('字段名').fill('team');
  await manualPanel.getByRole('button',{name:'确认添加'}).click();
  await manualPanel.getByLabel('metadata.labels.team',{exact:true}).fill('build');
  const [savedDraft]=await Promise.all([
    page.waitForResponse(r=>r.request().method()==='PUT' && r.url().endsWith('/workflow-definitions/manual-ci')),
    manualPanel.getByRole('button',{name:'保存配置'}).click()
  ]);
  assert.equal(savedDraft.status(),200);
  await page.reload();
  await page.locator('#workflow-definitions summary').filter({hasText:'manual-ci'}).click();
  await manualPanel.getByLabel('清单格式').selectOption('JSON');
  const savedManifest=JSON.parse(await manualPanel.locator('pre').textContent());
  assert.equal(savedManifest.spec.serviceAccountName,'argo');
  assert.equal(savedManifest.metadata.labels.team,'build');
  await page.locator('.workflow-binding-list > summary').click();
  await page.locator('#team-workflows-list a').filter({hasText:'build'}).click();
  await page.locator('#ci-config-summary').filter({hasText:'build'}).waitFor();
  await page.locator('#ci-config-open').click();
  assert.equal(await page.locator('#ci-env-registry-namespace').textContent(),manifest.team.slug);
  await page.locator('#ci-config-dialog [data-ci-close]').click();
  await page.locator('#ci-check').click();await page.locator('#ci-feedback').filter({hasText:'检查通过'}).waitFor();
  assert.throws(()=>query(fs.readFileSync(migrations+'/000023_system_argo.down.sql','utf8')),/CONSTRAINT|constraint/);
  assert.equal((await api('GET',ci+'/configuration')).status,200,'guarded rollback preserves CI tables');
  const viewer=crypto.randomUUID(),outsider=crypto.randomUUID();
  for(const id of [viewer,outsider])query(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES ('${id}','${id}@example.invalid','CI viewer','u-${id.slice(0,18)}','active',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));`);
  query(`INSERT INTO team_memberships (id,team_id,user_id,role,status,effective_at,source,version,created_at,updated_at) VALUES ('${crypto.randomUUID()}','${teamID}','${viewer}','viewer','active',DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 1 MINUTE),'ci-check',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));`);
  assert.equal((await api('GET',ci+'/runs',undefined,crypto.randomUUID(),teamID,viewer)).status,200);
  assert.equal((await api('GET','/v1/teams/'+teamID+'/workflows',undefined,crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('POST','/v1/teams/'+teamID+'/workflow-definitions',{yaml:imported},crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('PUT',workflowURL,{yaml:imported,expected_version:2},crypto.randomUUID(),teamID,viewer)).status,403);
  const registryRoute='/v1/teams/'+teamID+'/artifact-registry';
  assert.equal((await api('PUT',registryRoute,{},crypto.randomUUID(),teamID,viewer)).status,403);
  assert.deepEqual((await api('GET',registryRoute+'/content',undefined,crypto.randomUUID(),teamID,viewer)).payload.data,['fixture-ci/app']);
  assert.equal((await api('GET',registryRoute+'/content?repository=other/private')).status,400);
  assert.equal((await api('PATCH',ci+'/configuration',{expected_version:1,workflow_template:'team/build',enabled:true,environment_parameters:{registry:'foreign.example'}})).status,400);
  assert.equal((await api('POST',ci+'/preview',{workflow_template:'team/build'},crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('POST',ci+'/runs',{branch:'main',commit:sha,definition_version:1},crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('GET',ci+'/runs',undefined,crypto.randomUUID(),teamID,outsider)).status,403);
  assert.equal((await api('GET','/v1/admin/settings/argo',undefined,crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('PATCH','/v1/admin/settings/argo',{expected_version:2,server_url:origin,namespace:'ci',enabled:true,token:secret},crypto.randomUUID(),teamID,viewer)).status,403);
  assert.equal((await api('PATCH',ci+'/configuration',{expected_version:1,workflow_template:'team/build',enabled:true,server_url:origin,credential_id:crypto.randomUUID()})).status,400,'project must reject connection overrides');
  const foreign=crypto.randomUUID();query(`INSERT INTO teams (id,slug,name,status,config_version,created_at,updated_at) VALUES ('${foreign}','foreign-ci','Foreign CI','active',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6)); INSERT INTO team_memberships (id,team_id,user_id,role,status,effective_at,source,version,created_at,updated_at) VALUES ('${crypto.randomUUID()}','${foreign}','${manifest.user.id}','admin','active',DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 1 MINUTE),'ci-check',1,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));`);
  assert.equal((await api('GET',`/v1/teams/${foreign}/projects/${project.id}/ci/runs`,undefined,crypto.randomUUID(),foreign)).status,404);
  assert.equal((await api('POST',ci+'/runs',{branch:'main',commit:'c'.repeat(40),definition_version:1})).status,409);
  await page.locator('#ci-run-open').click();
  await page.waitForFunction(()=>!document.querySelector('#ci-run-submit').disabled);
  assert.equal(await page.locator('#ci-branch').inputValue(),'main');
  assert.equal(await page.locator('#ci-commit').inputValue(),sha);
  const commitSelect=page.locator('#ci-commit');
  assert.equal(await commitSelect.locator('selectedcontent .ci-commit-sha').textContent(),sha.slice(0,8));
  await commitSelect.click();
  const commitOption=commitSelect.locator('option:checked');
  const shaBox=await commitOption.locator('.ci-commit-sha').boundingBox();
  const timeBox=await commitOption.locator('.ci-commit-time').boundingBox();
  assert.ok(timeBox.x>=shaBox.x+shaBox.width && Math.abs(timeBox.y-shaBox.y)<5);
  assert.equal(await commitOption.locator('.ci-commit-time').textContent(),await page.evaluate(at=>new Date(at).toLocaleString('zh-CN',{hour12:false}),commit.committed_at));
  await page.keyboard.press('Escape');
  assert.equal(await page.locator('#ci-branch option').count(),2);
  assert.equal(await page.locator('#ci-run-add-hash').count(),0);await page.locator('#ci-run-submit').click();await page.locator('#ci-run-dialog').waitFor({state:'hidden'});
  await until(async()=>{const runs=(await api('GET',ci+'/runs')).payload.data;return runs.length===1&&runs[0].status==='running';},'Workflow dispatch');assert.equal(creates,1);
  const run=(await api('GET',ci+'/runs')).payload.data[0];
  const workflow=workflows.get(run.workflow_name);workflow.status.phase='Succeeded';workflow.status.nodes.test.phase='Succeeded';workflow.status.finishedAt=new Date().toISOString();workflow.status.outputs={parameters:[{name:'artifact_reference',value:`${new URL(origin).host}/${manifest.team.slug}/fixture`},{name:'artifact_digest',value:digest}]};
  workflow.status.outputs.parameters.push({name:'deployed_image',value:'registry.example/app:test'},{name:'deployed_at',value:workflow.status.finishedAt});
  await page.locator('#ci-runs .badge').filter({hasText:'通过'}).waitFor({timeout:25000});await page.locator('#ci-artifact').filter({hasText:digest}).waitFor();
  const cardActivity=(await api('GET',projects)).payload.data.find(p=>p.id===project.id).activity;
  assert.equal(cardActivity.code.value,'main');
  assert.equal(cardActivity.integration.value,'main');
  assert.equal(cardActivity.deployment.value,'registry.example/app:test');
  assert.equal(Date.parse(cardActivity.deployment.at),Date.parse(workflow.status.finishedAt));
  for(const width of [1440,1280,1024]){await page.setViewportSize({width,height:1000});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.screenshot({path:local+`/project-ci-${width}.png`});}
  await page.locator('#ci-logs-open').click();await page.locator('#ci-logs').filter({hasText:'checks passed [redacted]'}).waitFor();assert.ok(!(await page.locator('#ci-logs').textContent()).includes(secret));await page.locator('#ci-logs-dialog [data-ci-close]').click();
  const requestKey=crypto.randomUUID(),body={branch:'main',commit:sha,definition_version:1};const first=await api('POST',ci+'/runs',body,requestKey),replay=await api('POST',ci+'/runs',body,requestKey);assert.equal(first.status,200);assert.equal(first.payload.data.operation_id,replay.payload.data.operation_id);
  await until(async()=>{const r=(await api('GET',ci+'/runs')).payload.data.find(r=>r.id===first.payload.data.operation_id);return r.status==='running';},'second run');assert.equal(creates,2);
  outage=true;query(`UPDATE outbox_messages SET available_at=UTC_TIMESTAMP(6) WHERE aggregate_id='${first.payload.data.operation_id}';`);
  await until(async()=>{const r=(await api('GET',ci+'/runs')).payload.data.find(r=>r.id===first.payload.data.operation_id);return r.error_code==='ARGO_UNAVAILABLE'&&r.status==='running';},'outage retained status');outage=false;
  assert.equal((await api('POST',ci+'/runs/'+first.payload.data.operation_id+'/cancel',{})).status,200);query(`UPDATE outbox_messages SET available_at=UTC_TIMESTAMP(6) WHERE aggregate_id='${first.payload.data.operation_id}';`);
  await until(async()=>{const r=(await api('GET',ci+'/runs')).payload.data.find(r=>r.id===first.payload.data.operation_id);return r.status==='canceled';},'cancel');
  assert.equal(creates,2);assert.deepEqual(errors,[]);
  assert.equal((await api('PATCH',ci+'/configuration',{expected_version:1,workflow_template:'team/invalid',enabled:true,environment_parameters:{'build-script-relative-path':'container/build.sh'}})).status,200);
  await page.goto(detail);await page.locator('#ci-config-summary').filter({hasText:'invalid'}).waitFor();
  await page.locator('#ci-check').click();await page.locator('#ci-feedback').filter({hasText:'missing-input'}).waitFor();
  const invalid=await api('POST',ci+'/runs',{branch:'main',commit:sha,definition_version:1});assert.equal(invalid.status,200);
  await until(async()=>{const r=(await api('GET',ci+'/runs')).payload.data.find(r=>r.id===invalid.payload.data.operation_id);return r?.status==='failed'&&r.error_code==='CI_TEMPLATE_INVALID'&&r.error_message.includes('missing-input');},'invalid template terminal failure');
  await page.locator('#ci-refresh').click();await page.locator(`[data-ci-run="${invalid.payload.data.operation_id}"] .ci-run-select`).click();
  await page.locator('#ci-detail-error').filter({hasText:'missing-input'}).waitFor();assert.equal(await page.locator('#ci-logs-open').isDisabled(),true);
  assert.equal(query(`SELECT status FROM outbox_messages WHERE aggregate_id='${invalid.payload.data.operation_id}';`),'published');assert.equal(creates,2);assert.deepEqual(errors,[]);
  const audit=query('SELECT command_payload FROM operations; SELECT payload FROM outbox_messages;');assert.ok(!audit.includes(secret));assert.ok(!docker(['logs',container]).includes(secret));
  await page.goto(base+'/team/artifacts');
  await page.getByRole('button',{name:'编辑仓库 default',exact:true}).click();
  await page.locator('#artifact-key').fill('release');
  await saveRegistry.click();
  await page.locator('#artifact-form-error').filter({hasText:'仓库标识已被使用'}).waitFor();
  await page.locator('#artifact-key').fill('renamed');
  await page.locator('#artifact-namespace').fill('');
  await saveRegistry.click();
  await page.getByRole('button',{name:'编辑仓库 renamed',exact:true}).waitFor();
  assert.equal((await api('GET',ci+'/configuration')).payload.data.configuration.registry_key,'renamed');
  assert.equal((await api('GET',registryRoute+'?registry_key=default')).payload.data,null);
  assert.deepEqual((await api('GET',registryRoute+'/content?registry_key=renamed')).payload.data,['other/private','fixture-ci/app','release-ci/backend']);
  assert.deepEqual((await api('GET',registryRoute+'/content?registry_key=renamed&repository=other/private')).payload.data,['v1','v2']);
  const teamManifest = 'apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  name: project-run\nspec:\n  arguments:\n    parameters:\n      - name: profile\n  workflowTemplateRef:\n    name: build\n';
  assert.equal((await api('POST','/v1/teams/'+teamID+'/workflow-definitions',{name:'project-run',yaml:teamManifest})).status,201);
  const delivery='/v1/teams/'+teamID+'/delivery';
  await page.goto(base+'/team/environments');
  await page.locator('#delivery-env-add').click();
  await page.locator('#delivery-name').fill('测试环境');
  await page.locator('#delivery-form button[type=submit]').click();
  await page.locator('#delivery-env-list strong').getByText('测试环境',{exact:true}).or(page.locator('#delivery-env-list strong').filter({hasText:'测试环境'})).first().waitFor();
  await page.goto(base+'/team/deployments');
  await page.locator('[data-deploy-kind=compose]').click();
  await page.locator('#delivery-target-add').click();
  await page.locator('#delivery-name').fill('compose-test');
  await page.locator('#delivery-form button[type=submit]').click();
  await page.locator('#delivery-target-list strong').filter({hasText:'compose-test'}).waitFor();
  await page.locator('[data-deploy-kind=kubernetes]').click();
  await page.locator('#delivery-target-add').click();
  await page.locator('#delivery-name').fill('kube-test');
  await page.locator('#delivery-url').fill(origin);
  await page.locator('#delivery-namespace').fill('ci');
  await page.locator('#delivery-token').fill(secret);
  await page.locator('#delivery-ca').fill(fs.readFileSync(temp+'/ca.crt','utf8'));
  await page.locator('#delivery-form button[type=submit]').click();
  await page.locator('#delivery-target-list').getByRole('button',{name:'检查连接'}).click();
  await page.locator('#delivery-target-status').filter({hasText:'连接正常'}).waitFor();
  const catalogue=(await api('GET',delivery)).payload.data;
  assert.equal(catalogue.targets.length,2);
  assert.ok(catalogue.targets.every(t=>t.environment_id===catalogue.environments[0].id));
  assert.equal((await api('DELETE',delivery+'/environments/'+catalogue.environments[0].id)).status,409);
  assert.equal((await api('GET',delivery,undefined,crypto.randomUUID(),teamID,viewer)).status,403);
  await page.goto(base+'/team/credentials');
  assert.deepEqual(await page.locator('#team-credentials-list h3').allTextContents().then(async v=>{
    if(v.length)return v;await page.locator('#team-credentials-list h3').first().waitFor();
    return page.locator('#team-credentials-list h3').allTextContents();
  }),['GIT 凭证','REGISTRY 凭证','其他']);
  await page.locator('#team-credential-open').click();
  await page.locator('#team-credential-kind').selectOption('registry');
  await page.locator('#team-credential-name').fill('registry-test');
  await page.locator('#team-credential-endpoint').fill('https://example.invalid');
  await page.locator('#team-credential-username').fill('fixture');
  await page.locator('#team-credential-secret').fill(secret);
  await page.locator('#team-credential-submit').click();
  const registryRow=page.locator('#team-credentials-list article').filter({hasText:'registry-test'});
  await registryRow.getByRole('button',{name:'映射到 K8s'}).click();
  await page.locator('#team-credentials-feedback').filter({hasText:'已映射到 ci/'}).waitFor();
  const [mappedName]=mappedSecrets.keys();
  assert.equal(mappedSecrets.get(mappedName).type,'kubernetes.io/dockerconfigjson');
  await registryRow.getByRole('button',{name:'编辑'}).click();
  assert.equal(await page.locator('#team-credential-secret').inputValue(),'');
  await page.locator('#team-credential-name').fill('registry-test-updated');
  await page.locator('#team-credential-secret').fill(secret+'-updated');
  await page.locator('#team-credential-submit').click();
  await registryRow.getByText('registry-test-updated',{exact:true}).waitFor();
  await registryRow.getByRole('button',{name:'映射到 K8s'}).click();
  await page.locator('#team-credentials-feedback').filter({hasText:'已映射到 ci/'}).waitFor();
  assert.equal(JSON.parse(mappedSecrets.get(mappedName).stringData['.dockerconfigjson']).auths['example.invalid'].auth,Buffer.from('fixture:'+secret+'-updated').toString('base64'));
  page.once('dialog',dialog=>dialog.accept());
  await registryRow.getByRole('button',{name:'删除'}).click();
  await registryRow.waitFor({state:'detached'});
  assert.ok(!(await api('GET','/v1/teams/'+teamID+'/ci-secret-refs')).payload.data.some(r=>r.name===mappedName));
  for(const kind of ['git','registry']){
    await page.locator('#team-credential-open').click();
    await page.locator('#team-credential-kind').selectOption(kind+'_secret');
    await page.locator('#team-credential-name').fill('fixture-'+kind);
    await page.locator('#team-credential-submit').click();
    await page.locator('#team-credentials-list strong').filter({hasText:'fixture-'+kind}).waitFor();
  }
  assert.equal((await api('POST',ci+'/preview',{workflow_template:'team/project-run',environment_parameters:{'git-credentials-secret-name':'fixture-registry'}})).status,400);
  await page.goto(detail);
  await page.locator('#ci-config-open').click();
  await page.locator('#ci-template').selectOption('team/project-run');
  for(const kind of ['git','registry']){
    await page.locator('#ci-'+kind+'-secret-options option[value="fixture-'+kind+'"]').waitFor({state:'attached'});
    await page.locator('#ci-'+kind+'-secret-options').selectOption('fixture-'+kind);
  }
  await page.locator('#ci-registry-custom').check();
  assert.equal(await page.getByRole('combobox',{name:'Git-Credentials',exact:true}).isVisible(),true);
  assert.equal(await page.getByRole('textbox',{name:'Registry Credentials Secret',exact:true}).isVisible(),true);
  await page.locator('#ci-registry-secret').fill('custom-registry');
  await page.locator('#ci-env-registry').selectOption('release');
  await page.locator('#ci-config-save').click();
  await page.locator('#ci-config-dialog').waitFor({state:'hidden'});
  await page.locator('#ci-config-open').click();
  await page.waitForFunction(()=>!document.querySelector('#ci-registry-custom').disabled);
  assert.equal(await page.locator('#ci-registry-custom').isChecked(),true);
  assert.equal(await page.locator('#ci-git-custom').isChecked(),false);
  assert.equal(await page.locator('#ci-registry-secret').inputValue(),'custom-registry');
  assert.equal(await page.locator('#ci-git-secret-options').inputValue(),'fixture-git');
  await page.locator('#ci-config-dialog [data-ci-close]').click();
  await page.locator('#ci-run-open').click();
  await page.locator('#ci-branch').selectOption('release');
  await page.locator('#ci-commit').selectOption(earlierSHA);
  await page.locator('#ci-run-fields input[name="profile"]').fill('smoke');
  await page.locator('#ci-run-submit').click();
  await until(()=>[...workflows.values()].some(w=>w.metadata.annotations['rock.dev/template-version']==='team/project-run:1'),'team template dispatch');
  const submission=[...workflows.values()].find(w=>w.metadata.annotations['rock.dev/template']==='team/project-run');
  assert.equal(submission.spec.workflowTemplateRef.name,'build');
  assert.equal(submission.spec.arguments.parameters.find(p=>p.name==='profile').value,'smoke');
  await page.locator('#ci-refresh').click();
  await page.locator('[data-ci-run="'+submission.metadata.labels['rock.dev/run-id']+'"] .ci-run-select').click();
  await page.locator('#ci-inputs dd').filter({hasText:'smoke'}).waitFor();
  await page.goto(base+'/admin/settings');
  const quotaURL='/v1/admin/settings/project-quotas/'+teamID;
  const defaults={total_limit:20,daily_limit:3,monthly_limit:20};
  await page.locator('#quota-team').selectOption(teamID);
  for(const [name,value] of Object.entries(defaults)){
    await until(async()=>await page.locator('#project-quota-form [name="'+name+'"]').inputValue()===String(value),name);
  }
  assert.equal((await api('PUT',quotaURL,defaults,crypto.randomUUID(),teamID,viewer)).status,403);
  const createProject=n=>api('POST',projects,{name:'Quota '+n,repository_url:'https://example.invalid/quota/'+n+'.git'});
  const concurrent=await Promise.all([1,2,3,4].map(createProject));
  assert.deepEqual(concurrent.map(r=>r.status).sort(),[200,200,409,409]);
  const numbers=(await api('GET',projects)).payload.data.map(p=>p.project_number).sort();
  const prefix='R'+String(new Date().getUTCFullYear()).slice(-2);
  assert.deepEqual(numbers,['001','002','003'].map(n=>prefix+n));
  for(const limit of ['monthly_limit','total_limit']){
    assert.equal((await api('PUT',quotaURL,{...defaults,daily_limit:8,[limit]:3})).status,200);
    const rejected=await createProject(5);
    assert.equal(rejected.status,409);
    assert.equal(rejected.payload.error.code,'PROJECT_LIMIT_REACHED');
  }
  await page.locator('#project-quota-form [name="daily_limit"]').fill('4');
  await page.locator('#project-quota-form button').click();
  await page.locator('#quota-status').filter({hasText:'已保存'}).waitFor();
  assert.deepEqual((await api('GET',quotaURL)).payload.data,{...defaults,daily_limit:4});
  assert.equal((await createProject(5)).status,200);
  console.log('Passed: automatic project numbers; concurrent team limits; admin quota form and access control.');
  console.log('Passed: migrations 22/23 guarded down/up; platform Argo configuration/connection check; retained encrypted Token; simplified project CI; viewer/outsider/cross-team/admin permissions; fixed-Commit dispatch; status/steps/artifact/logs; duplicate requests; outage recovery; cancellation; invalid template errors/check/terminal outbox; 1440/1280/1024 layouts; secret-free audit. TLS REST fixture, no real cluster execution.');
}finally{if(browser)await browser.close();if(containerCreated)docker(['rm','-f',container]);if(server)await new Promise(resolve=>server.close(resolve));if(databaseCreated)sql(`DROP DATABASE ${database};`);if(temp)fs.rmSync(temp,{recursive:true,force:true});}})().catch(e=>{console.error(redact(e.stack));process.exitCode=1;});
