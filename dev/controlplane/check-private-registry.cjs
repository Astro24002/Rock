// Isolated MariaDB, HTTPS Basic Registry, real Docker Worker and browser verification.
'use strict';
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),http=require('node:http'),https=require('node:https'),assert=require('node:assert/strict');
const {execFileSync,spawnSync}=require('node:child_process');
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const root=path.resolve(__dirname,'../..'),local=root+'/.local/controlplane-dev';
const settings=Object.fromEntries(fs.readFileSync(local+'/compose.env','utf8').trim().split('\n').map(line=>[line.slice(0,line.indexOf('=')),line.slice(line.indexOf('=')+1)]));
const manifest=JSON.parse(fs.readFileSync(local+'/bootstrap.json','utf8')),teamID=manifest.team.id;
const suffix=crypto.randomBytes(4).toString('hex'),namespace='rock-registry-check-'+suffix,database='rock_registry_check_'+suffix;
const base='http://127.0.0.1:18095',gateway=namespace+'-gateway',image=process.env.ROCK_REGISTRY_TEST_IMAGE;
assert.ok(image?.includes('@sha256:'),'ROCK_REGISTRY_TEST_IMAGE must identify a local IDE/SSH image');
const secret=crypto.randomBytes(24).toString('hex'),publishSecret=crypto.randomBytes(24).toString('hex'),wrongSecret=crypto.randomBytes(24).toString('hex'),username='registry-check';
const authorization='Basic '+Buffer.from(username+':'+secret).toString('base64');
const publishAuthorization='Basic '+Buffer.from(username+':'+publishSecret).toString('base64');
const sensitive=[secret,wrongSecret,publishSecret,authorization.slice(6),publishAuthorization.slice(6),settings.ROCK_DEV_DB_PASSWORD];
const environment={...process.env,ROCK_CONTROL_PLANE_DATABASE_DSN:`rock_dev:${settings.ROCK_DEV_DB_PASSWORD}@tcp(database:3306)/${database}?parseTime=true&loc=UTC`};
const containers=[],images=new Set();let browser,server,temp,registryPort,publishPrefix,databaseCreated=false,sequence=0,authenticated=0,denied=0,pushes=0,outputPulls=0;
function redact(text){for(const value of sensitive)text=text.replaceAll(value,'[redacted]');return text;}
function docker(args,input){const result=spawnSync('docker',args,{input,env:environment,encoding:'utf8',stdio:['pipe','pipe','pipe'],maxBuffer:64*1024*1024});if(result.status!==0)throw new Error(redact(String(result.stderr||result.error?.message||'Docker command failed')));return(result.stdout+(args[0]==='logs'?result.stderr:'')).trim();}
function sql(input){return docker(['exec','-i','rock-controlplane-dev-database-1','sh','-c','MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -N -B -uroot'],input);}
function query(input){return sql(`USE ${database};\n`+input);}
function run(name,args){docker(['run','-d','--name',name,'--network','rock-controlplane-dev_default','--label','rock.controlplane.namespace='+namespace,'-e','ROCK_CONTROL_PLANE_DATABASE_DSN',...args]);containers.push(name);}
const auth=require('./test-session.cjs')(query,base),envPath=`/v1/teams/${teamID}/development-environments`,credentialsPath=`/v1/teams/${teamID}/credentials`;
async function api(method,route,body,key=crypto.randomUUID()){
  const response=await fetch(base+route,{method,headers:{...auth.headers(manifest.user.id),'X-Active-Team-Id':teamID,'Idempotency-Key':key,'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body)});
  const text=await response.text();assert.ok(sensitive.every(value=>!text.includes(value)),'API must not expose Registry credentials');return{status:response.status,payload:JSON.parse(text)};
}
async function until(check,label){for(let attempt=0;attempt<400;attempt++){if(await check())return;await new Promise(resolve=>setTimeout(resolve,300));}throw new Error('Timed out: '+label);}
async function workerOnce(){
  const name=namespace+'-worker-'+(++sequence);
  run(name,['--user','0:0','-v','/var/run/docker.sock:/var/run/docker.sock','-e','ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json','-v',local+'/credential-keyring.json:/config/credential-keyring.json:ro','--entrypoint','/controlplane-worker','rock-controlplane-dev:local','-once','-namespace',namespace,'-gateway-container',gateway,'-image-registry-prefix',publishPrefix]);
  await until(()=>docker(['inspect','-f','{{.State.Running}}',name])==='false','Worker completion');assert.equal(docker(['inspect','-f','{{.State.ExitCode}}',name]),'0',docker(['logs',name]));
}
async function register(name,endpoint,value=secret){const result=await api('POST',credentialsPath,{name,kind:'registry',endpoint,username,secret:value});assert.equal(result.status,200);return result.payload.data.operation_id;}
async function check(version,status,code){const route=`/v1/teams/${teamID}/development-environment-versions/${version.id}/checks`;assert.equal((await api('POST',route,{})).status,200);await workerOnce();const value=(await api('GET',route)).payload.data[0];assert.equal(value.status,status,JSON.stringify(value));if(code)assert.equal(value.error_code,code);return value;}
(async()=>{
  try{
    temp=fs.mkdtempSync(local+'/private-registry-check-');fs.chmodSync(temp,0o700);
    const registryVolume=namespace+'-registry';docker(['volume','create','--label','rock.controlplane.namespace='+namespace,registryVolume]);
    run(namespace+'-registry',['-p','127.0.0.1::5000','-v',registryVolume+':/var/lib/registry','registry:2']);
    registryPort=Number(JSON.parse(docker(['inspect',namespace+'-registry']))[0].NetworkSettings.Ports['5000/tcp'][0].HostPort);
    await until(async()=>{try{return(await fetch(`http://127.0.0.1:${registryPort}/v2/`)).ok;}catch{return false;}},'Registry readiness');
    const seed=`localhost:${registryPort}/rock/ide:check`;images.add(seed);docker(['tag',image,seed]);docker(['push',seed]);
    const digest=JSON.parse(docker(['image','inspect',seed]))[0].RepoDigests.find(value=>value.startsWith(`localhost:${registryPort}/rock/ide@`)).split('@')[1];
    execFileSync('openssl',['req','-x509','-newkey','rsa:2048','-nodes','-keyout',temp+'/key.pem','-out',temp+'/cert.pem','-days','1','-subj','/CN=Rock Registry integration','-addext','subjectAltName=IP:127.0.0.1'],{stdio:'ignore'});
    // Docker treats loopback Registries as development endpoints. Production
    // CA trust belongs to the operator's Engine, never to a user-supplied flag.
    server=https.createServer({key:fs.readFileSync(temp+'/key.pem'),cert:fs.readFileSync(temp+'/cert.pem')},(req,res)=>{
      const output=req.url.startsWith('/v2/derived/'),rootRequest=req.url==='/v2/';
      if(req.headers.authorization!==(output?publishAuthorization:authorization)&&!(rootRequest&&req.headers.authorization===publishAuthorization)){denied++;res.writeHead(401,{'WWW-Authenticate':'Basic realm="Rock Registry test"','Docker-Distribution-API-Version':'registry/2.0'});res.end();return;}
      authenticated++;
      if(output){if(['POST','PATCH','PUT'].includes(req.method))pushes++;else outputPulls++;}
      const headers={...req.headers,'x-forwarded-proto':'https'};delete headers.authorization;
      const upstream=http.request({host:'127.0.0.1',port:registryPort,path:req.url,method:req.method,headers},response=>{const outgoing={...response.headers};if(outgoing.location){const location=new URL(outgoing.location,`https://${req.headers.host}`);outgoing.location=`https://${req.headers.host}${location.pathname}${location.search}`;}res.writeHead(response.statusCode,outgoing);response.pipe(res);});
      upstream.on('error',()=>{res.writeHead(502);res.end();});req.pipe(upstream);res.on('close',()=>upstream.destroy());
    });await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});
    const port=server.address().port,origin=`https://127.0.0.1:${port}`,privateImage=`127.0.0.1:${port}/rock/ide@${digest}`;images.add(privateImage);
    publishPrefix=`127.0.0.1:${port}/derived`;
    sql(`CREATE DATABASE ${database} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL PRIVILEGES ON ${database}.* TO 'rock_dev'@'%';`);databaseCreated=true;
    const migrations=root+'/backend/controlplane/migrations';query(fs.readdirSync(migrations).filter(name=>name.endsWith('.up.sql')).sort().map(name=>fs.readFileSync(migrations+'/'+name,'utf8')).join('\n'));
    query(fs.readFileSync(migrations+'/000026_team_registries.down.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.down.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.down.sql','utf8'));query(fs.readFileSync(migrations+'/000022_project_ci.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000020_team_git_credentials.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000019_deployment_keys.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000018_user_login.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000017_ai_models.down.sql','utf8'));
    const down=fs.readFileSync(migrations+'/000015_environment_registry_credentials.down.sql','utf8'),publishDown=fs.readFileSync(migrations+'/000016_environment_publish_credentials.down.sql','utf8');query(publishDown);query(down);query(fs.readFileSync(migrations+'/000015_environment_registry_credentials.up.sql','utf8'));query(fs.readFileSync(migrations+'/000016_environment_publish_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000017_ai_models.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000018_user_login.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000019_deployment_keys.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000020_team_git_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000022_project_ci.up.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.up.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.up.sql','utf8'));query(fs.readFileSync(migrations+'/000026_team_registries.up.sql','utf8'));
    docker(['run','--rm','--user',String(process.getuid()),'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN','-v',local+'/bootstrap.json:/config/bootstrap.json:ro','-v',local+'/login-password.txt:/config/login-password.txt:ro','--entrypoint','/controlplane-dev','rock-controlplane-dev:local','seed','-dir','/config']);
    const gatewayEnv=['-e','ROCK_WORKSPACE_URL_TEMPLATE=http://{workspace_id}.localhost:18096','-e','ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='+base,'-e','ROCK_WORKSPACE_NAMESPACE='+namespace];
    run(gateway,[...gatewayEnv,'-p','127.0.0.1:18096:8093','--label','rock.controlplane.role=gateway','--entrypoint','/controlplane-gateway','rock-controlplane-dev:local']);
    run(namespace+'-api',[...gatewayEnv,'--group-add',String(process.getgid()),'-p','127.0.0.1:18095:8090','-e','ROCK_ENVIRONMENT_IMAGE_REGISTRY_PREFIX='+publishPrefix,'-e','ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json','-v',local+'/credential-keyring.json:/config/credential-keyring.json:ro','rock-controlplane-dev:local']);
    await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API readiness');
    assert.equal((await api('POST',envPath,{slug:'private-registry',name:'Private Registry check'})).status,200);const env=(await api('GET',envPath)).payload.data[0];
    const id=await register('private-registry',origin),wrongID=await register('wrong-password',origin,wrongSecret),foreignID=await register('wrong-origin','https://other.example.com');
    const publishID=await register('publisher',origin,publishSecret);
    const versionBody={name:'v1',image_reference:privateImage,registry_credential_id:id,ssh_port:2222,ssh_user:'coder'};
    assert.equal((await api('POST',envPath+'/'+env.id+'/versions',{...versionBody,registry_credential_id:foreignID})).status,404);
    browser=await chromium.launch({headless:true,args:['--no-sandbox']});const page=await browser.newPage({viewport:{width:1440,height:1000}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
    await auth.browser(page,manifest.user.id);await page.locator(`#team-select option[value="${teamID}"]`).waitFor({state:'attached'});await page.locator('#team-select').selectOption(teamID);await page.locator('.side-link[href="/environments"]').click();
    await page.locator(`#version-environment-select option[value="${env.id}"]`).waitFor({state:'attached'});await page.locator('#version-environment-select').selectOption(env.id);
    await page.locator('#environment-version-name').fill('v1');await page.locator('#environment-image-reference').fill(privateImage);await page.locator('#environment-ssh-port').fill('2222');await page.locator('#environment-ssh-user').fill('coder');
    await page.locator(`#environment-registry-credential option[value="${id}"]`).waitFor({state:'attached'});assert.equal(await page.locator(`#environment-registry-credential option[value="${foreignID}"]`).count(),0);await page.locator('#environment-registry-credential').selectOption(id);
    const submit=page.locator('#environment-version-form button[type="submit"]');await submit.click();assert.equal((await api('GET',envPath+'/'+env.id+'/versions')).payload.data.length,0,'Grant confirmation is required');await page.locator('#environment-registry-grant').check();
    await page.locator('#environment-version-form').screenshot({path:local+'/private-registry-desktop.png'});await page.setViewportSize({width:375,height:812});await page.locator('#environment-version-form').screenshot({path:local+'/private-registry-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.setViewportSize({width:1440,height:1000});
    await submit.click();await page.locator('#environment-feedback').filter({hasText:'新版本已登记'}).waitFor();let versions=(await api('GET',envPath+'/'+env.id+'/versions')).payload.data;const version=versions[0];assert.equal(version.registry_credential_id,id);
    assert.throws(()=>query(down),/constraint|CONSTRAINT/,'Downgrade must reject a bound credential');
    const passed=await check(version,'passed');assert.ok(Object.values(passed.result).every(Boolean));assert.ok(authenticated>0&&denied>0);
    assert.equal((await api('POST',envPath+'/'+env.id+'/versions',{...versionBody,name:'wrong',registry_credential_id:wrongID})).status,200);
    assert.equal((await api('POST',envPath+'/'+env.id+'/versions',{...versionBody,name:'anonymous',registry_credential_id:null})).status,200);
    versions=(await api('GET',envPath+'/'+env.id+'/versions')).payload.data;
    const beforeBad=authenticated;await check(versions.find(v=>v.name==='wrong'),'failed','ENVIRONMENT_IMAGE_UNAVAILABLE');await check(versions.find(v=>v.name==='anonymous'),'failed','ENVIRONMENT_IMAGE_UNAVAILABLE');assert.equal(authenticated,beforeBad,'Cached private images still require authentication');
    const buildPath=envPath+'/'+env.id+'/builds',recipe={source_version_id:version.id,name:'derived',script:'printf registry-check > /opt/registry-check'};
    assert.equal((await api('POST',buildPath,{...recipe,publish_credential_id:foreignID})).status,404);
    await page.locator(`#build-source-version option[value="${version.id}"]`).waitFor({state:'attached'});await page.locator('#build-source-version').selectOption(version.id);await page.locator('#build-version-name').fill(recipe.name);await page.locator('#build-script').fill(recipe.script);
    await page.locator(`#build-publish-credential option[value="${publishID}"]`).waitFor({state:'attached'});assert.equal(await page.locator(`#build-publish-credential option[value="${foreignID}"]`).count(),0);await page.locator('#build-publish-credential').selectOption(publishID);
    await page.locator('#submit-environment-build').click();assert.equal((await api('GET',buildPath)).payload.data.length,0,'Publication grant is required');await page.locator('#build-publish-grant').check();
    await page.locator('#environment-build-form').screenshot({path:local+'/private-publish-desktop.png'});await page.setViewportSize({width:375,height:812});await page.locator('#environment-build-form').screenshot({path:local+'/private-publish-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.setViewportSize({width:1440,height:1000});
    await page.locator('#submit-environment-build').click();await page.locator('#build-feedback').filter({hasText:'构建已受理'}).waitFor();
    assert.throws(()=>query(publishDown),/constraint|CONSTRAINT/,'Downgrade must preserve explicit publication grants');
    await workerOnce();const build=(await api('GET',buildPath)).payload.data[0];assert.equal(build.status,'succeeded',JSON.stringify(build));assert.equal(build.publish_credential_id,publishID);assert.equal(build.registry_prefix,publishPrefix);images.add(build.image_reference);assert.ok(pushes>0,'Private publication must authenticate writes');
    const derived=(await api('GET',envPath+'/'+env.id+'/versions')).payload.data.find(v=>v.id===build.version_id);assert.equal(derived.registry_credential_id,publishID);await check(derived,'passed');assert.ok(outputPulls>0,'New version must authenticate its own pull');
    for(const [name,publish_credential_id] of [['anonymous-output',null],['wrong-publish-password',wrongID]]){assert.equal((await api('POST',buildPath,{...recipe,name,script:'true',publish_credential_id})).status,200);const before=pushes;await workerOnce();const failed=(await api('GET',buildPath)).payload.data[0];assert.equal(failed.status,'failed');assert.equal(failed.error_code,'ENVIRONMENT_BUILD_PUBLISH_FAILED');assert.equal(pushes,before,'Unauthorized push cannot write');assert.equal((await api('GET',`/v1/teams/${teamID}/development-environment-versions/${failed.version_id}`)).status,404);}
    const projectsPath=`/v1/teams/${teamID}/projects`;assert.equal((await api('POST',projectsPath,{slug:'registry-workspace',repository_url:'https://github.com/octocat/Hello-World.git',default_branch:'master'})).status,200);const project=(await api('GET',projectsPath)).payload.data[0],workspacePath=projectsPath+'/'+project.id+'/workspaces';
    const commit=execFileSync('git',['ls-remote',project.repository_url,'refs/heads/master'],{encoding:'utf8'}).split(/\s+/)[0];
    assert.equal((await api('POST',workspacePath,{source_branch:'master',source_commit:commit,work_branch:'work/private',environment_version_id:derived.id})).status,200);await workerOnce();let workspace=(await api('GET',workspacePath)).payload.data[0];assert.equal(workspace.status,'ready',JSON.stringify(workspace.runtime));assert.equal(workspace.environment_version_id,derived.id);assert.equal(docker(['exec',workspace.runtime.instance_id,'cat','/opt/registry-check']),'registry-check');
    for(const value of sensitive)assert.ok(!docker(['inspect',workspace.runtime.instance_id]).includes(value));
    docker(['exec',workspace.runtime.instance_id,'sh','-c','test ! -e /root/.docker/config.json; test ! -e /home/coder/.docker/config.json; printf persisted > /workspace/registry-check']);
    await page.locator('.side-link[href="/projects"]').click();await page.locator('#refresh-projects').click();await page.locator('.side-link[href="/workspaces"]').click();await page.locator('#refresh-workspaces').click();await page.locator(`[data-open-workspace-ide="${workspace.id}"]`).waitFor();const popupPromise=page.waitForEvent('popup');await page.locator(`[data-open-workspace-ide="${workspace.id}"]`).click();const popup=await popupPromise;await popup.locator('.monaco-workbench').waitFor({timeout:60000});await popup.close();
    assert.equal((await api('POST',buildPath,{...recipe,name:'revoked-publication',publish_credential_id:publishID})).status,200);assert.equal((await api('POST',credentialsPath+'/'+publishID+'/revoke',{})).status,200);const beforePublishRevoke=authenticated;await workerOnce();const revokedBuild=(await api('GET',buildPath)).payload.data[0];assert.equal(revokedBuild.error_code,'REGISTRY_CREDENTIAL_UNAVAILABLE');assert.equal(authenticated,beforePublishRevoke);assert.equal((await api('POST',`/v1/teams/${teamID}/development-environment-versions/${derived.id}/checks`,{})).status,404);
    const checkPath=`/v1/teams/${teamID}/development-environment-versions/${version.id}/checks`;assert.equal((await api('POST',checkPath,{})).status,200);assert.equal((await api('POST',credentialsPath+'/'+id+'/revoke',{})).status,200);const beforeRevoke=authenticated;await workerOnce();const revoked=(await api('GET',checkPath)).payload.data[0];assert.equal(revoked.status,'failed');assert.equal(revoked.error_code,'REGISTRY_CREDENTIAL_UNAVAILABLE');assert.equal(authenticated,beforeRevoke);
    assert.equal((await api('POST',checkPath,{})).status,404);assert.equal((await api('POST',workspacePath,{source_branch:'master',source_commit:commit,work_branch:'work/revoked',environment_version_id:version.id})).status,404);
    for(const action of ['pause','resume']){assert.equal((await api('POST',workspacePath+'/'+workspace.id+'/'+action,{expected_version:workspace.version})).status,200);await workerOnce();workspace=(await api('GET',workspacePath)).payload.data[0];assert.equal(workspace.status,action==='pause'?'paused':'ready');}
    assert.equal(authenticated,beforeRevoke);assert.equal(docker(['exec',workspace.runtime.instance_id,'cat','/workspace/registry-check']),'persisted');assert.deepEqual(errors,[]);
    for(const name of containers){const logs=docker(['logs',name]);assert.ok(sensitive.every(value=>!logs.includes(value)),'Logs must not contain credentials');}
    const audit=query('SELECT command_payload FROM operations; SELECT payload FROM outbox_messages; SELECT runtime_details FROM workspaces;');assert.ok(sensitive.every(value=>!audit.includes(value)),'Audit/runtime records must not contain credentials');
    console.log(JSON.stringify({result:'passed',migrations:'1-18, 15/16/17/18 down/up and bound rollback refusal',checks:['explicit Web authorization and origin filtering','real HTTPS Basic authentication and pinned digest','private image contract and clean temporary resources','wrong password and anonymous cached pull denied','private base build, authenticated push and output credential binding','anonymous and wrong-password publication denied without version creation','real Web IDE from private build output and secret-free configuration','queued pull/publication revocation and preserved pause/resume','redacted logs and audits','desktop/mobile layout'],screenshots:['private-registry-desktop.png','private-registry-mobile.png','private-publish-desktop.png','private-publish-mobile.png']},null,2));
  }finally{
    if(browser)await browser.close();
    const owned=docker(['ps','-aq','--filter','label=rock.controlplane.namespace='+namespace]);if(owned)docker(['rm','-f',...owned.split('\n')]);
    const networks=docker(['network','ls','-q','--filter','label=rock.controlplane.namespace='+namespace]);if(networks)docker(['network','rm',...networks.split('\n')]);
    const volumes=docker(['volume','ls','-q','--filter','label=rock.controlplane.namespace='+namespace]);if(volumes)docker(['volume','rm',...volumes.split('\n')]);
    const built=docker(['image','ls','--filter','label=rock.controlplane.namespace='+namespace,'--format','{{.Repository}}:{{.Tag}}']);if(built)for(const value of built.split('\n'))if(!value.includes('<none>'))images.add(value);
    for(const reference of images)spawnSync('docker',['image','rm',reference],{stdio:'ignore'});
    if(databaseCreated)sql(`DROP DATABASE ${database}; REVOKE ALL PRIVILEGES ON ${database}.* FROM 'rock_dev'@'%';`);
    if(server){server.closeAllConnections();await new Promise(resolve=>server.close(resolve));}
    if(temp)fs.rmSync(temp,{recursive:true,force:true});
  }
})().catch(error=>{console.error(redact(error.stack||String(error)));process.exitCode=1;});
