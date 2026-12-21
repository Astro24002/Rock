// Opt-in integration check. Uses an isolated schema and labelled Docker resources.
'use strict';
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),assert=require('node:assert/strict');
const {execFileSync,spawn}=require('node:child_process');
const http=require('node:http');
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const root=path.resolve(__dirname,'../..'),local=path.join(root,'.local/controlplane-dev');
const settings=Object.fromEntries(fs.readFileSync(local+'/compose.env','utf8').trim().split('\n').map(line=>[line.slice(0,line.indexOf('=')),line.slice(line.indexOf('=')+1)]));
const manifest=JSON.parse(fs.readFileSync(local+'/bootstrap.json','utf8'));
const suffix=crypto.randomBytes(4).toString('hex'),database='rock_ide_check_'+suffix,namespace='rock-ide-check-'+suffix;
const apiContainer=namespace+'-api',gatewayContainer=namespace+'-gateway',workerContainer=namespace+'-worker';
const environment={...process.env,ROCK_CONTROL_PLANE_DATABASE_DSN:`rock_dev:${settings.ROCK_DEV_DB_PASSWORD}@tcp(database:3306)/${database}?parseTime=true&loc=UTC`};
const base='http://127.0.0.1:18090',image=process.env.ROCK_IDE_TEST_IMAGE;
const testSSH=process.env.ROCK_IDE_TEST_SSH==='1';let sshDir,sshKey,sshConfig,sshKnownHosts,sshAlias,sshJump;const sshProcesses=[];
const testBuild=process.env.ROCK_IDE_TEST_BUILD==='1';
assert.ok(image?.includes('@sha256:'),'ROCK_IDE_TEST_IMAGE must be a locally available image digest');
const auth=require('./test-session.cjs')(input=>sql(`USE ${database};\n`+input),base);
let databaseCreated=false,browser;const containers=[];
function docker(args,input){try{return execFileSync('docker',args,{input,encoding:'utf8',env:environment,stdio:['pipe','pipe','pipe']}).trim();}catch(error){throw new Error(String(error.stderr||error.message).replaceAll(settings.ROCK_DEV_DB_PASSWORD,'[redacted]'));}}
function sql(input){return docker(['exec','-i','rock-controlplane-dev-database-1','sh','-c','MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -uroot'],input);}
async function api(method,route,body){
  const response=await fetch(base+route,{method,headers:{...auth.headers(manifest.user.id),'X-Active-Team-Id':manifest.team.id,'Content-Type':'application/json','Idempotency-Key':crypto.randomUUID()},body:body===undefined?undefined:JSON.stringify(body)});
  return {status:response.status,payload:await response.json()};
}
async function until(check,label){for(let attempt=0;attempt<180;attempt++){const value=await check();if(value)return value;await new Promise(resolve=>setTimeout(resolve,500));}throw new Error('Timed out: '+label);}
function run(name,args){docker(['run','-d','--name',name,'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN',...args]);containers.push(name);}
const gatewayEnv=['-e','ROCK_WORKSPACE_URL_TEMPLATE=http://{workspace_id}.localhost:18093','-e','ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='+base,'-e','ROCK_WORKSPACE_NAMESPACE='+namespace];
const gatewaySSHArgs=testSSH?['--group-add',String(process.getgid()),'-p','127.0.0.1:12223:2223','-e','ROCK_WORKSPACE_SSH_HOST_KEY_FILE=/config/ssh_gateway_key','-v',local+'/ssh_gateway_key:/config/ssh_gateway_key:ro']:[];
if(testSSH)gatewayEnv.push('-e','ROCK_WORKSPACE_SSH_PUBLIC_ADDRESS=127.0.0.1:12223','-e','ROCK_WORKSPACE_SSH_HOST_PUBLIC_KEY_FILE=/config/ssh_gateway_key.pub','-v',local+'/ssh_gateway_key.pub:/config/ssh_gateway_key.pub:ro');
function sshRun(command,alias=sshAlias){return execFileSync('ssh',['-F',sshConfig,'-o','BatchMode=yes','-o','ConnectTimeout=5',alias,command],{encoding:'utf8',stdio:['ignore','pipe','pipe'],timeout:15000}).trim();}
async function sshLongSession(){const child=spawn('ssh',['-F',sshConfig,'-o','BatchMode=yes',sshAlias,'printf ssh-connected; sleep 120'],{stdio:['ignore','pipe','pipe']});sshProcesses.push(child);let output='',errors='';child.stderr.on('data',data=>errors+=data);child.stdout.on('data',data=>output+=data);await until(()=>{if(child.exitCode!==null)throw new Error('SSH session exited before readiness: '+errors.slice(0,400));return output.includes('ssh-connected');},'persistent SSH connection');return child;}
async function gatewayRequest(host,route,method='GET',body,extra={}){
  return new Promise((resolve,reject)=>{
    const request=http.request({hostname:'127.0.0.1',port:18093,path:route,method,headers:{Host:host,...extra}},response=>{
      response.resume();response.on('end',()=>resolve(new Response(null,{status:response.statusCode,headers:response.headers})));
    });request.on('error',reject);request.end(body===undefined?undefined:String(body));
  });
}
(async()=>{
  try{
    if(testSSH){sshDir=fs.mkdtempSync(local+'/ssh-check-');sshKey=sshDir+'/id_ed25519';sshConfig=sshDir+'/config';sshKnownHosts=sshDir+'/known_hosts';execFileSync('ssh-keygen',['-q','-t','ed25519','-N','','-f',sshKey]);}
    sql(`CREATE DATABASE ${database} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL PRIVILEGES ON ${database}.* TO 'rock_dev'@'%';`);databaseCreated=true;
    const dir=root+'/backend/controlplane/migrations';
    sql(`USE ${database};\n`+fs.readdirSync(dir).filter(name=>name.endsWith('.up.sql')).sort().map(name=>fs.readFileSync(dir+'/'+name,'utf8')).join('\n'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000026_team_registries.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000024_ci_environment.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000023_system_argo.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000022_project_ci.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000020_team_git_credentials.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000019_deployment_keys.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000018_user_login.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000017_ai_models.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000016_environment_publish_credentials.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000015_environment_registry_credentials.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000014_project_git_credentials.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000013_credentials.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000012_environment_builds.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000011_environment_checks.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000010_workspace_ssh.down.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000010_workspace_ssh.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000011_environment_checks.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000012_environment_builds.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000013_credentials.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000014_project_git_credentials.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000015_environment_registry_credentials.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000016_environment_publish_credentials.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000017_ai_models.up.sql','utf8'));
    if(testBuild){const volume=namespace+'-registry';docker(['volume','create','--label','rock.controlplane.namespace='+namespace,volume]);run(namespace+'-registry',['-p','127.0.0.1:15001:5000','--label','rock.controlplane.namespace='+namespace,'-v',volume+':/var/lib/registry','registry:2']);await until(async()=>{try{return(await fetch('http://127.0.0.1:15001/v2/')).ok;}catch{return false;}},'isolated registry');}
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000018_user_login.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000019_deployment_keys.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000020_team_git_credentials.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000022_project_ci.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000023_system_argo.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000024_ci_environment.up.sql','utf8'));
    sql(`USE ${database};\n`+fs.readFileSync(dir+'/000026_team_registries.up.sql','utf8'));
    console.log('Isolated migrations 1-20 and migrations 10-20 down/up passed');
    docker(['run','--rm','--user',String(process.getuid()),'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN','-v',local+'/bootstrap.json:/config/bootstrap.json:ro','-v',local+'/login-password.txt:/config/login-password.txt:ro','--entrypoint','/controlplane-dev','rock-controlplane-dev:local','seed','-dir','/config']);
    run(gatewayContainer,[...gatewayEnv,...gatewaySSHArgs,'-p','127.0.0.1:18093:8093','--label','rock.controlplane.namespace='+namespace,'--label','rock.controlplane.role=gateway','--entrypoint','/controlplane-gateway','rock-controlplane-dev:local']);
    run(apiContainer,[...gatewayEnv,...(testBuild?['-e','ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX=localhost:15001/rock-images']:[]),'-p','127.0.0.1:18090:8090','-e','ROCK_CONTROL_PLANE_HTTP_ADDRESS=:8090','rock-controlplane-dev:local']);
    await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API readiness');
    assert.equal((await api('POST',`/v1/teams/${manifest.team.id}/projects`,{slug:'ide-check',repository_url:'https://github.com/octocat/Hello-World.git',default_branch:'master'})).status,200);
    const project=(await api('GET',`/v1/teams/${manifest.team.id}/projects`)).payload.data[0],workspacePath=`/v1/teams/${manifest.team.id}/projects/${project.id}/workspaces`;
    assert.equal((await api('POST',`/v1/teams/${manifest.team.id}/development-environments`,{slug:'ide-check',name:'Isolated IDE check'})).status,200);
    const env=(await api('GET',`/v1/teams/${manifest.team.id}/development-environments`)).payload.data[0];
    assert.equal((await api('POST',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`,{name:'v1',image_reference:image,ssh_port:2222,ssh_user:testSSH?'coder':''})).status,200);
    const version=(await api('GET',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`)).payload.data[0];
    const commit=execFileSync('git',['ls-remote','https://github.com/octocat/Hello-World.git','refs/heads/master'],{encoding:'utf8'}).split(/\s+/)[0];
    const workspaceInput={source_branch:'master',source_commit:commit,work_branch:'work/ide-check',environment_version_id:version.id,note:'Keep code and note through lifecycle'};
    assert.equal((await api('POST',workspacePath,workspaceInput)).status,200);
    let workspace=(await api('GET',workspacePath)).payload.data[0];
    assert.equal((await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket')).status,409);
    run(workerContainer,['--user','0:0','-v','/var/run/docker.sock:/var/run/docker.sock','--entrypoint','/controlplane-worker','rock-controlplane-dev:local','-once','-namespace',namespace,'-gateway-container',gatewayContainer]);
    await until(()=>docker(['inspect','-f','{{.State.Running}}',workerContainer])==='false','Worker completion');
    assert.equal(docker(['inspect','-f','{{.State.ExitCode}}',workerContainer]),'0',docker(['logs',workerContainer]));
    workspace=(await api('GET',workspacePath)).payload.data[0];assert.equal(workspace.status,'ready',JSON.stringify(workspace.runtime));assert.equal(workspace.ide_available,true);assert.equal(workspace.ssh_available,false);
    const originalWorkspace=structuredClone(workspace);
    run(namespace+'-reconcile',['--user','0:0','-v','/var/run/docker.sock:/var/run/docker.sock',...(testBuild?['-e','ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX=localhost:15001/rock-images']:[]),'--entrypoint','/controlplane-worker','rock-controlplane-dev:local','-namespace',namespace,'-gateway-container',gatewayContainer]);
    console.log('Pinned Git checkout and real Workspace readiness passed');
    const host=workspace.id+'.localhost:18093',origin='http://'+host;
    assert.equal((await gatewayRequest(host,'/')).status,401);
    assert.equal((await gatewayRequest('evil.localhost:18093','/')).status,404);
    let response=await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket');assert.equal(response.status,200);const ticket=response.payload.data.ticket;
    const exchange=()=>gatewayRequest(host,'/_rock/connect','POST',new URLSearchParams({ticket}),{'Origin':base,'Content-Type':'application/x-www-form-urlencoded'});
    const concurrent=await Promise.all([exchange(),exchange()]);assert.deepEqual(concurrent.map(value=>value.status).sort(),[303,401]);
    const cookie=concurrent.find(value=>value.status===303).headers.get('set-cookie').split(';')[0];
    assert.equal((await gatewayRequest(host,'/healthz','GET',undefined,{Cookie:cookie})).status,200);
    assert.equal((await gatewayRequest(host,'/','POST','x',{'Cookie':cookie,'Origin':'https://evil.example'})).status,403);
    assert.equal((await gatewayRequest(crypto.randomUUID()+'.localhost:18093','/','GET',undefined,{Cookie:cookie})).status,401);
    browser=await chromium.launch({headless:true,args:['--no-sandbox']});const context=await browser.newContext({viewport:{width:1440,height:1000}}),page=await context.newPage(),errors=[];
    page.on('pageerror',error=>errors.push(error.message));await auth.browser(page,manifest.user.id);
    await page.locator('#team-select option[value="'+manifest.team.id+'"]').waitFor({state:'attached'});await page.locator('#team-select').selectOption(manifest.team.id);
    await page.locator('.side-link[href="/environments"]').click();await page.locator('#version-environment-select option[value="'+env.id+'"]').waitFor({state:'attached'});await page.locator('#version-environment-select').selectOption(env.id);
    const checkPath=`/v1/teams/${manifest.team.id}/development-environment-versions/${version.id}/checks`;
    await page.locator('[data-check-environment-version="'+version.id+'"]').waitFor();await page.locator('[data-check-environment-version="'+version.id+'"]').click();
    const checked=await until(async()=>{const response=await api('GET',checkPath);assert.equal(response.status,200);const check=response.payload.data[0];if(check?.status==='failed')throw new Error(JSON.stringify(check));return check?.status==='passed'?check:false;},'environment image check from UI');
    assert.ok(Object.values(checked.result).every(Boolean));assert.equal(checked.image_reference,image);
    await page.locator('[data-environment-check="'+version.id+'"] [data-environment-check-status="passed"]').waitFor();
    assert.equal(docker(['ps','-aq','--filter','label=rock.controlplane.namespace='+namespace,'--filter','label=rock.controlplane.workspace='+checked.id]),'');
    assert.equal(docker(['volume','ls','-q','--filter','label=rock.controlplane.namespace='+namespace,'--filter','label=rock.controlplane.workspace='+checked.id]),'');
    await page.locator('#environments-section').screenshot({path:local+'/environment-check-desktop.png'});
    await page.setViewportSize({width:375,height:812});await page.locator('#environments-section').screenshot({path:local+'/environment-check-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.setViewportSize({width:1440,height:1000});
    // A declared but absent AI tool fails the contract and still cleans its empty volume.
    assert.equal((await api('POST',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`,{name:'missing-tool',image_reference:image,ssh_port:2222,ai_tools:['codex']})).status,200);
    const badVersion=(await api('GET',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`)).payload.data.find(value=>value.name==='missing-tool');
    const badPath=`/v1/teams/${manifest.team.id}/development-environment-versions/${badVersion.id}/checks`;assert.equal((await api('POST',badPath,{})).status,200);
    const bad=await until(async()=>{const response=await api('GET',badPath);const check=response.payload.data[0];return check?.status==='failed'?check:false;},'missing AI tool fails image contract');
    assert.equal(bad.error_code,'ENVIRONMENT_AI_TOOL_MISSING');assert.equal(bad.result.cleanup_ready,true);
    assert.equal(docker(['volume','ls','-q','--filter','label=rock.controlplane.namespace='+namespace,'--filter','label=rock.controlplane.workspace='+bad.id]),'');
    assert.equal((await api('GET',workspacePath)).payload.data[0].runtime.instance_id,originalWorkspace.runtime.instance_id);
    console.log('Environment image contract: UI success, immutable digest, missing-tool failure and disposable resource cleanup passed');
    if(testBuild){
      const buildPath=`/v1/teams/${manifest.team.id}/development-environments/${env.id}/builds`;
      docker(['exec',originalWorkspace.runtime.instance_id,'sh','-c','printf private-workspace > /workspace/rock-private-build-canary']);
      const script='test ! -e /workspace/rock-private-build-canary\nsleep 3\nprintf \'#!/bin/sh\\nprintf image-built\\n\' > /usr/local/bin/rock-image-marker\nchmod 755 /usr/local/bin/rock-image-marker';
      await page.locator('#build-source-version option[value="'+version.id+'"]').waitFor({state:'attached'});await page.locator('#build-source-version').selectOption(version.id);
      await page.locator('#build-version-name').fill('custom');await page.locator('#build-script').fill(script);await page.locator('#submit-environment-build').click();
      await until(async()=>{const values=(await api('GET',buildPath)).payload.data;return values[0]&&['pending','running'].includes(values[0].status);},'build accepted from UI');
      assert.equal((await api('POST',buildPath,{name:'parallel',source_version_id:version.id,script:'true'})).status,409);
      const built=await until(async()=>{const values=(await api('GET',buildPath)).payload.data;if(values[0]?.status==='failed')throw new Error(JSON.stringify(values[0]));return values[0]?.status==='succeeded'?values[0]:false;},'image build and publish');
      await page.locator('[data-environment-build="'+built.id+'"] [data-build-status="succeeded"]').waitFor();
      assert.ok(built.image_reference.startsWith('localhost:15001/rock-images/'+namespace+'/'));assert.ok(built.image_reference.includes('@sha256:'));
      const published=(await api('GET',`/v1/teams/${manifest.team.id}/development-environment-versions/${built.version_id}`)).payload.data;
      assert.equal(published.image_reference,built.image_reference);assert.notEqual(published.id,version.id);
      assert.equal(docker(['run','--rm','--network','none','--entrypoint','/usr/local/bin/rock-image-marker',built.image_reference]),'image-built');
      assert.equal(docker(['run','--rm','--network','none','--entrypoint','sh',built.image_reference,'-c','test ! -e /workspace/rock-private-build-canary; test -z "${ROCK_CONTROL_PLANE_DATABASE_DSN-}"; test ! -e /var/run/docker.sock; echo clean']),'clean');
      assert.equal(docker(['image','inspect',built.image_reference,'--format','{{json .Config.Entrypoint}}']),'["/usr/local/bin/rock-workspace-start"]');
      assert.equal(docker(['image','inspect',built.image_reference,'--format','{{json .Config.Cmd}}']),docker(['image','inspect',image,'--format','{{json .Config.Cmd}}']));
      assert.equal(docker(['exec',originalWorkspace.runtime.instance_id,'cat','/workspace/rock-private-build-canary']),'private-workspace');
      assert.equal(docker(['ps','-aq','--filter','label=rock.controlplane.environment-build='+built.id]),'');
      assert.equal(docker(['network','ls','-q','--filter','label=rock.controlplane.environment-build='+built.id]),'');
      const builtChecks=`/v1/teams/${manifest.team.id}/development-environment-versions/${built.version_id}/checks`;assert.equal((await api('POST',builtChecks,{})).status,200);
      await until(async()=>{const check=(await api('GET',builtChecks)).payload.data[0];if(check?.status==='failed')throw new Error(JSON.stringify(check));return check?.status==='passed';},'published image IDE/SSH contract');
      const before=(await api('GET',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`)).payload.data.length;
      assert.equal((await api('POST',buildPath,{name:'broken',source_version_id:version.id,script:'exit 17'})).status,200);
      const failed=await until(async()=>{const value=(await api('GET',buildPath)).payload.data[0];return value?.status==='failed'?value:false;},'script failure');assert.equal(failed.error_code,'ENVIRONMENT_BUILD_SCRIPT_FAILED');assert.equal(failed.image_reference||'','');
      assert.equal((await api('GET',`/v1/teams/${manifest.team.id}/development-environments/${env.id}/versions`)).payload.data.length,before);
      assert.equal(docker(['ps','-aq','--filter','label=rock.controlplane.environment-build='+failed.id]),'');
      await page.locator('[data-environment-build="'+failed.id+'"] [data-build-status="failed"]').waitFor();
      await page.locator('#environments-section').screenshot({path:local+'/environment-build-desktop.png'});await page.setViewportSize({width:375,height:812});await page.locator('#environments-section').screenshot({path:local+'/environment-build-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.setViewportSize({width:1440,height:1000});
      assert.equal((await api('POST',`/v1/teams/${manifest.team.id}/projects`,{slug:'zz-image-build-check',repository_url:'https://github.com/octocat/Spoon-Knife.git'})).status,200);
      const target=(await api('GET',`/v1/teams/${manifest.team.id}/projects`)).payload.data.find(value=>value.slug==='zz-image-build-check');
      // Keep the additional Workspace out of the original project's UI flow.
      const reusePath=`/v1/teams/${manifest.team.id}/projects/${target.id}/workspaces`;
      const reuseInput={source_branch:'main',source_commit:execFileSync('git',['ls-remote',target.repository_url,'refs/heads/main'],{encoding:'utf8'}).split(/\s+/)[0],work_branch:'work/image-reuse',environment_version_id:built.version_id};
      assert.equal((await api('POST',reusePath,reuseInput)).status,200);
      const reused=await until(async()=>{const value=(await api('GET',reusePath)).payload.data[0];if(value?.status==='failed')throw new Error(JSON.stringify(value.runtime));return value?.status==='ready'?value:false;},'Workspace from published environment');
      assert.equal(docker(['exec',reused.runtime.instance_id,'/usr/local/bin/rock-image-marker']),'image-built');assert.equal(reused.image_reference,built.image_reference);
      assert.equal((await api('POST',reusePath+'/'+reused.id+'/recycle',{expected_version:reused.version})).status,200);
      await until(async()=>(await api('GET',reusePath)).payload.data[0]?.status==='recycled','recycle image reuse Workspace');
      console.log('Environment build UI, registry digest, clean inputs, IDE/SSH contract, failed recipe cleanup and Workspace reuse passed');
    }
    if(testSSH){
      await page.locator('#account-menu-toggle').click();await page.locator('#identity-link').click();await page.locator('.workspace-tabs a[href="/settings/ssh-keys"]').click();
      await page.locator('#ssh-key-name').fill('Isolated OpenSSH test');await page.locator('#ssh-key-public').fill(fs.readFileSync(sshKey+'.pub','utf8'));await page.locator('#register-ssh-key').click();
      await until(async()=>{const result=await api('GET','/v1/me/ssh-keys');return result.status===200&&result.payload.data.length===1;},'personal public key registration from UI');
      assert.equal((await api('POST','/v1/me/ssh-keys',{name:'duplicate',public_key:fs.readFileSync(sshKey+'.pub','utf8')})).status,409);
    }
    await page.locator('.side-link[href="/workspaces"]').click();const button=page.locator('[data-open-workspace-ide="'+workspace.id+'"]');await button.waitFor();
    const handoffRequests=[];context.on('request',r=>{if(r.url().includes('/_rock/connect'))handoffRequests.push({method:r.method(),origin:r.headers().origin||'(missing)'});});
    const popupPromise=page.waitForEvent('popup');await button.click();const popup=await popupPromise;
    try { await popup.waitForURL(value=>value.origin===origin&&value.pathname!=='/_rock/connect');await popup.waitForLoadState('domcontentloaded'); }
    catch(error) { console.error('Gateway browser response:',popup.url(),handoffRequests,(await popup.locator('body').innerText()).slice(0,500)); throw error; }
    assert.equal(await popup.evaluate(()=>window.opener),null);
    assert.equal(await popup.evaluate(()=>sessionStorage.getItem('rock.control-plane.api-token')),null);
    assert.equal(await popup.evaluate(()=>document.cookie.includes('rock_ide_')),false);
    assert.equal(JSON.parse(await page.locator('#response-body').innerText()).data.ticket,'[已隐藏]');
    assert.ok((await context.cookies(origin)).some(value=>value.name.startsWith('rock_ide_')&&value.httpOnly));
    if(process.env.ROCK_IDE_TEST_REAL==='1'){
      await popup.locator('.monaco-workbench').waitFor({timeout:60000});
      const trust=popup.getByRole('button',{name:/Yes, I trust|Trust Folder/i});try{await trust.first().click({timeout:5000});}catch{}
      const welcome=popup.getByRole('button',{name:'Mark Done'});if(await welcome.count())await welcome.first().click();
      await popup.getByRole('treeitem',{name:/^README/}).dblclick();
      const editor=popup.locator('.part.editor .monaco-editor:visible').first();await editor.waitFor();await editor.click();await popup.keyboard.press('Control+Home');await popup.keyboard.type('Rock Web IDE edit verified\n');await popup.keyboard.press('Control+s');
      await popup.screenshot({path:local+'/ide-edit-debug.png'});
      await until(()=>docker(['exec',workspace.runtime.instance_id,'git','-C','/workspace','diff','--','README']).includes('Rock Web IDE edit verified'),'saved editor changes');
      await popup.keyboard.press('Control+Shift+p');const quick=popup.locator('.quick-input-widget input');await quick.fill('>Terminal: Create New Terminal');await popup.locator('.quick-input-widget .monaco-list-row').filter({hasText:'Terminal: Create New Terminal'}).first().click();
      await popup.getByRole('button',{name:'Trust Folder & Continue'}).click({timeout:10000});
      await popup.locator('.xterm-screen').first().waitFor();
      const terminal=popup.locator('.xterm-helper-textarea').first();await terminal.waitFor({state:'visible'});await terminal.focus();await popup.keyboard.type('printf terminal-ok > /workspace/gateway-terminal-check.txt');await popup.keyboard.press('Enter');
      await popup.screenshot({path:local+'/ide-terminal-debug.png'});
      await until(()=>{try{return docker(['exec',workspace.runtime.instance_id,'cat','/workspace/gateway-terminal-check.txt'])==='terminal-ok';}catch{return false;}},'IDE terminal execution');
      await popup.screenshot({path:local+'/ide-connected.png'});
      assert.equal(await popup.evaluate(()=>fetch('/healthz').then(r=>r.status)),200);
    }else{
      assert.equal(await popup.evaluate(()=>fetch('/healthz').then(r=>r.status)),200);
    }
    // Recreated gateway retains database sessions; Worker restores isolated networks.
    docker(['rm','-f',gatewayContainer]);containers.splice(containers.indexOf(gatewayContainer),1);
    run(gatewayContainer,[...gatewayEnv,...gatewaySSHArgs,'-p','127.0.0.1:18093:8093','--label','rock.controlplane.namespace='+namespace,'--label','rock.controlplane.role=gateway','--entrypoint','/controlplane-gateway','rock-controlplane-dev:local']);
    await until(async()=>{try{return(await gatewayRequest(host,'/healthz','GET',undefined,{Cookie:cookie})).status===200;}catch{return false;}},'gateway recreation and session recovery');
    let membershipSSH;
    if(testSSH){
      const info=await until(async()=>{const response=await api('GET',workspacePath+'/'+workspace.id+'/ssh-connection');return response.status===200?response.payload.data:false;},'SSH public keys and host identity synchronized');
      sshAlias='rock-'+workspace.id;sshJump=sshAlias+'-gateway';
      fs.writeFileSync(sshConfig,info.config.replaceAll('~/.ssh/id_ed25519',sshKey).replaceAll('~/.ssh/rock_known_hosts',sshKnownHosts),{mode:0o600});fs.writeFileSync(sshKnownHosts,info.known_hosts,{mode:0o600});
      assert.equal(sshRun('printf ssh-ok > /workspace/ssh-check.txt; cat /workspace/ssh-check.txt'),'ssh-ok');assert.equal(docker(['exec',workspace.runtime.instance_id,'cat','/workspace/ssh-check.txt']),'ssh-ok');
      assert.equal(execFileSync('ssh',['-tt','-F',sshConfig,'-o','BatchMode=yes',sshAlias,'test -t 0 && printf ssh-pty-ok'],{encoding:'utf8',stdio:['ignore','pipe','pipe'],timeout:15000}).trim(),'ssh-pty-ok');
      assert.throws(()=>sshRun('id',sshJump),/failed|prohibited/i);
      assert.throws(()=>execFileSync('ssh',['-F',sshConfig,'-o','BatchMode=yes','-W','database:3306',sshJump],{encoding:'utf8',stdio:['ignore','pipe','pipe'],timeout:10000}),/prohibited|failed/i);
      const wrong=sshDir+'/wrong';execFileSync('ssh-keygen',['-q','-t','ed25519','-N','','-f',wrong]);
      fs.writeFileSync(sshConfig,info.config.replaceAll('~/.ssh/id_ed25519',wrong).replaceAll('~/.ssh/rock_known_hosts',sshKnownHosts));assert.throws(()=>sshRun('id'),/denied|closed/i);
      fs.writeFileSync(sshConfig,info.config.replaceAll('~/.ssh/id_ed25519',sshKey).replaceAll('~/.ssh/rock_known_hosts',sshKnownHosts));
      fs.writeFileSync(sshKnownHosts,info.known_hosts.replace(info.known_hosts.split('\n')[1],sshAlias+' '+fs.readFileSync(wrong+'.pub','utf8').trim()));assert.throws(()=>sshRun('id'),/IDENTIFICATION HAS CHANGED|verification failed/i);fs.writeFileSync(sshKnownHosts,info.known_hosts);
      await page.bringToFront();await page.locator('#refresh-workspaces').click();await page.locator('[data-workspace-ssh="'+workspace.id+'"]').click();await page.locator('#ssh-connection-dialog').waitFor();
      assert.ok((await page.locator('#ssh-connection-content').innerText()).includes(info.gateway_fingerprint));await page.locator('#ssh-connection-dialog').screenshot({path:local+'/ssh-desktop.png'});
      await page.setViewportSize({width:390,height:844});await page.locator('#ssh-connection-dialog').screenshot({path:local+'/ssh-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
      const download=page.waitForEvent('download');await page.getByRole('button',{name:'下载 SSH 配置',exact:true}).click();assert.equal((await download).suggestedFilename(),'rock_config');await page.locator('#ssh-connection-dialog button[type="submit"]').click();
      membershipSSH=await sshLongSession();console.log('OpenSSH login, command, strict host verification and restricted jump target passed');
    }
    await page.locator('#workspaces-section').screenshot({path:local+'/ide-desktop.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    await page.setViewportSize({width:390,height:844});await page.locator('#workspaces-section').screenshot({path:local+'/ide-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));assert.deepEqual(errors,[]);
    // Revocation must affect both a new connection and an existing browser session.
    sql(`USE ${database}; UPDATE team_memberships SET status='revoked' WHERE user_id='${manifest.user.id}' AND team_id='${manifest.team.id}';`);
    assert.equal(await popup.evaluate(()=>fetch('/healthz').then(r=>r.status)),403);
    if(testSSH)await until(()=>membershipSSH.exitCode!==null||membershipSSH.signalCode!==null,'SSH membership revocation closes established connection');
    sql(`USE ${database}; UPDATE team_memberships SET status='active' WHERE user_id='${manifest.user.id}' AND team_id='${manifest.team.id}';`);
    await popup.close();await page.bringToFront();await page.setViewportSize({width:1440,height:1000});
    // Health freshness is enforced by API and Gateway even while the Worker is offline.
    let healthWorkspace;
    for(const offset of [-95000,3600000]){
      docker(['stop',namespace+'-reconcile']);
      const oldHealthTicket=(await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket')).payload.data.ticket;
      const invalidCheck=new Date(Date.now()+offset).toISOString();
      sql(`USE ${database}; UPDATE workspaces SET runtime_details=JSON_SET(runtime_details,'$.health.checked_at','${invalidCheck}') WHERE id='${workspace.id}';`);
      healthWorkspace=(await api('GET',workspacePath)).payload.data[0];
      assert.equal(healthWorkspace.status,'ready');assert.equal(healthWorkspace.health.status,'stale');assert.equal(healthWorkspace.ide_available,false);assert.equal(healthWorkspace.ssh_available,false);
      assert.equal((await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket')).status,409);
      await page.locator('#refresh-workspaces').click();await page.locator('[data-workspace-health="stale"]').waitFor();
      assert.equal(await page.locator('[data-open-workspace-ide="'+workspace.id+'"]').count(),0);
      await page.locator('#workspaces-section').screenshot({path:local+'/health-stale.png'});
      docker(['start',namespace+'-reconcile']);
      await until(async()=>{healthWorkspace=(await api('GET',workspacePath)).payload.data[0];return healthWorkspace.health.status==='healthy';},'monitor recovers from expired or future observation');
      assert.equal((await gatewayRequest(host,'/_rock/connect','POST',new URLSearchParams({ticket:oldHealthTicket}),{'Origin':base,'Content-Type':'application/x-www-form-urlencoded'})).status,401,'fresh checks never revive credentials from before a gap');
    }
    const manualResponse=await page.locator('#response-body').innerText();
    // A real out-of-band stop must be visible without changing the desired lifecycle or files.
    docker(['stop',workspace.runtime.instance_id]);
    await until(async()=>{healthWorkspace=(await api('GET',workspacePath)).payload.data[0];return healthWorkspace.health.error_code==='WORKSPACE_INSTANCE_STOPPED';},'stopped instance is observed');
    assert.equal(healthWorkspace.status,'ready');assert.equal(healthWorkspace.version,originalWorkspace.version);assert.equal(healthWorkspace.ide_available,false);assert.equal(healthWorkspace.ssh_available,false);
    assert.equal(await page.locator('#response-body').innerText(),manualResponse,'background health refresh preserves the manually inspected API response');
    await page.locator('#refresh-workspaces').click();await page.locator('[data-workspace-health="degraded"]').waitFor();
    await page.locator('#workspaces-section').screenshot({path:local+'/health-desktop.png'});
    await page.setViewportSize({width:375,height:812});await page.locator('#workspaces-section').screenshot({path:local+'/health-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    docker(['start',workspace.runtime.instance_id]);
    await until(async()=>{healthWorkspace=(await api('GET',workspacePath)).payload.data[0];return healthWorkspace.health.status==='healthy'&&healthWorkspace.ide_available;},'same instance recovers healthy');
    assert.equal(healthWorkspace.runtime.instance_id,originalWorkspace.runtime.instance_id);assert.equal(healthWorkspace.runtime.volume_name,originalWorkspace.runtime.volume_name);assert.equal(healthWorkspace.note,originalWorkspace.note);
    assert.equal((await gatewayRequest(host,'/healthz','GET',undefined,{Cookie:cookie})).status,401,'outage permanently revokes old sessions');
    if(testSSH)assert.equal(sshRun('cat /workspace/ssh-check.txt'),'ssh-ok');
    await page.setViewportSize({width:1440,height:1000});await page.locator('#refresh-workspaces').click();await page.locator('[data-workspace-health="healthy"]').waitFor();
    console.log('Runtime health outage, freshness gap, credential revocation, recovery and desktop/mobile UI passed');
    const waitStatus=async status=>until(async()=>{
      const result=await api('GET',workspacePath);assert.equal(result.status,200);
      const value=result.payload.data.find(value=>value.id===originalWorkspace.id);
      assert.notEqual(value.status,'failed',JSON.stringify(value.runtime));
      if(value.status===status){workspace=value;return value;}return false;
    },'Workspace '+status);
    const actionButton=action=>page.locator(`[data-workspace-id="${workspace.id}"][data-workspace-action="${action}"]`);
    // Two Workers exercise database claims and dedicated-connection execution locks.
    run(namespace+'-competing-worker',['--user','0:0','-v','/var/run/docker.sock:/var/run/docker.sock','--entrypoint','/controlplane-worker','rock-controlplane-dev:local','-namespace',namespace,'-gateway-container',gatewayContainer]);
    const unusedTicket=(await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket')).payload.data.ticket;
    if(testSSH)await until(()=>{try{return sshRun('true')==='';}catch{return false;}},'restored membership public key resynchronization');
    const pausedSSH=testSSH?await sshLongSession():null;
    await actionButton('pause').click();await waitStatus('paused');
    if(testSSH){await until(()=>pausedSSH.exitCode!==null||pausedSSH.signalCode!==null,'pause terminates SSH');assert.throws(()=>sshRun('id'),/denied|closed/i);}
    assert.equal(workspace.ide_available,false);
    assert.equal(docker(['inspect','-f','{{.State.Running}}',originalWorkspace.runtime.instance_id]),'false');
    assert.equal((await api('POST',workspacePath+'/'+workspace.id+'/ide-ticket')).status,409);
    assert.equal((await gatewayRequest(host,'/healthz','GET',undefined,{Cookie:cookie})).status,401);
    assert.equal((await gatewayRequest(host,'/_rock/connect','POST',new URLSearchParams({ticket:unusedTicket}),{'Origin':base,'Content-Type':'application/x-www-form-urlencoded'})).status,401);
    await actionButton('resume').waitFor({timeout:15000});
    await page.locator('#workspaces-section').screenshot({path:local+'/lifecycle-paused.png'});
    await actionButton('resume').click();await waitStatus('ready');
    assert.equal(workspace.runtime.instance_id,originalWorkspace.runtime.instance_id);
    assert.equal(workspace.runtime.volume_name,originalWorkspace.runtime.volume_name);
    assert.equal(workspace.image_reference,originalWorkspace.image_reference);
    assert.equal(workspace.source_commit,originalWorkspace.source_commit);
    assert.equal(workspace.note,workspaceInput.note);
    assert.notEqual(workspace.runtime.access_generation,originalWorkspace.runtime.access_generation);
    assert.equal((await gatewayRequest(host,'/healthz','GET',undefined,{Cookie:cookie})).status,401,'resume must not reactivate old browser sessions');
    const newPopupPromise=page.waitForEvent('popup');await button.waitFor({timeout:15000});await button.click();const resumedPopup=await newPopupPromise;
    await resumedPopup.waitForURL(value=>value.origin===origin&&value.pathname!=='/_rock/connect');await resumedPopup.waitForLoadState('domcontentloaded');
    assert.equal(await resumedPopup.evaluate(()=>fetch('/healthz').then(r=>r.status)),200);
    if(process.env.ROCK_IDE_TEST_REAL==='1'){
      await resumedPopup.locator('.monaco-workbench').waitFor({timeout:60000});
      assert.ok(docker(['exec',workspace.runtime.instance_id,'cat','/workspace/README']).includes('Rock Web IDE edit verified'));
      assert.equal(docker(['exec',workspace.runtime.instance_id,'cat','/workspace/gateway-terminal-check.txt']),'terminal-ok');
    }
    await resumedPopup.close();await page.bringToFront();
    if(testSSH){
      assert.equal(sshRun('cat /workspace/ssh-check.txt'),'ssh-ok');const revokedSSH=await sshLongSession();
      await page.locator('#account-menu-toggle').click();await page.locator('#identity-link').click();await page.locator('.workspace-tabs a[href="/settings/ssh-keys"]').click();await page.locator('#refresh-ssh-keys').click();await page.locator('[data-revoke-ssh-key]').waitFor();page.once('dialog',dialog=>dialog.accept());await page.locator('[data-revoke-ssh-key]').click();
      await until(async()=>(await api('GET','/v1/me/ssh-keys')).payload.data[0].status==='revoked','UI public key revocation');
      await until(()=>revokedSSH.exitCode!==null||revokedSSH.signalCode!==null,'revoked public key closes established SSH');assert.throws(()=>sshRun('id'),/denied|closed/i);console.log('SSH membership revocation, pause/resume, file retention and public key revocation passed');
    }
    console.log('Pause/resume kept instance, pinned inputs, edited files and volume; revoked old sessions');
    await page.locator('.side-link[href="/workspaces"]').click();await actionButton('pause').click();await waitStatus('paused');await actionButton('recycle').waitFor({timeout:15000});
    page.once('dialog',dialog=>dialog.dismiss());await actionButton('recycle').click();
    assert.equal((await api('GET',workspacePath)).payload.data.find(value=>value.id===workspace.id).status,'paused');
    page.once('dialog',dialog=>dialog.accept());await actionButton('recycle').click();await waitStatus('recycled');
    assert.equal(workspace.note,workspaceInput.note);assert.equal(workspace.runtime.volume_name,originalWorkspace.runtime.volume_name);assert.equal(workspace.runtime.instance_id||'','');
    assert.throws(()=>docker(['inspect',originalWorkspace.runtime.instance_id]),/no such/i);
    assert.throws(()=>docker(['network','inspect','rock-net-'+workspace.id]),/not found|no such/i);
    docker(['volume','inspect',originalWorkspace.runtime.volume_name]);
    if(process.env.ROCK_IDE_TEST_REAL==='1')assert.equal(docker(['run','--rm','--network','none','--read-only','-v',originalWorkspace.runtime.volume_name+':/workspace:ro','--entrypoint','/bin/sh',image,'-c','cat /workspace/gateway-terminal-check.txt']),'terminal-ok');
    await until(async()=>{await page.locator('#refresh-workspaces').click();return(await page.locator('.workspace-runtime').innerText()).includes('计算实例已回收');},'recycled UI state');
    await page.locator('#workspaces-section').screenshot({path:local+'/lifecycle-desktop.png'});
    await page.setViewportSize({width:390,height:844});await page.locator('#workspaces-section').screenshot({path:local+'/lifecycle-mobile.png'});
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));assert.deepEqual(errors,[]);
    docker(['stop',namespace+'-reconcile',namespace+'-competing-worker']);
    assert.equal((await api('POST',workspacePath,workspaceInput)).status,200,'recycled Workspace releases its active branch reservation');
    console.log(JSON.stringify({result:'passed',realIDE:process.env.ROCK_IDE_TEST_REAL==='1',ssh:testSSH,checks:[...(testBuild?['image build UI, registry digest, clean inputs, failure cleanup and Workspace reuse']:[]),'migrations 1-18 and migrations 10/11/12/13/14/15/16/17/18 down/up','environment image contract, fixed digest and missing-tool failure','disposable environment check resources cleaned','requested Workspace cannot connect','real Worker attaches isolated gateway network','unauthenticated and wrong-host denied','MariaDB concurrent single-use exchange','HTTP proxy and origin rejection','cross-Workspace cookie rejected','UI popup, CSP and isolated origin','no control token or session cookie visible to IDE JavaScript','gateway recreation restores networking and preserves sessions','membership revocation blocks existing session','two Workers execute lifecycle requests','pause stops actual compute and denies tickets','resume preserves instance, image, Commit, volume and note','resume requires new IDE session','recycle confirmation cancel and accept','recycle removes instance and network but retains volume','recycle releases work branch reservation','desktop/mobile layout',...(testSSH?['personal SSH key registration and revocation in UI','OpenSSH command and PTY','strict host key verification and wrong-key denial','gateway shell and arbitrary TCP forwarding denied','SSH membership and key revocation closes established connections','SSH files and host keys survive pause/resume','SSH config downloads preserve filenames']:[]),...(process.env.ROCK_IDE_TEST_REAL==='1'?['code-server editor saves actual repository changes','code-server terminal executes command through WebSocket','edited and uncommitted files persist across resume and recycle']:[])]},null,2));
  }finally{
    for(const child of sshProcesses)if(child.exitCode===null)child.kill('SIGTERM');
    if(browser)await browser.close();
    for(const name of containers.reverse())docker(['rm','-f',name]);
    for(const kind of ['container','network','volume']){
      const ids=docker([...(kind==='container'?['ps','-a']:[kind,'ls']),'-q','--filter','label=rock.controlplane.namespace='+namespace]).split('\n').filter(Boolean);
      for(const id of ids)docker([kind,'rm',...(kind==='container'?['-f']:[]),id]);
    }
    if(testBuild){const ids=docker(['image','ls','-q','--filter','label=rock.controlplane.namespace='+namespace]).split('\n').filter(Boolean);for(const id of new Set(ids))docker(['image','rm','-f',id]);}
    if(databaseCreated)sql(`REVOKE ALL PRIVILEGES ON ${database}.* FROM 'rock_dev'@'%'; DROP DATABASE ${database};`);
    if(sshDir)fs.rmSync(sshDir,{recursive:true,force:true});
  }
})().catch(error=>{console.error(error.stack);process.exitCode=1;});
