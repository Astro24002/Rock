// Real HTTPS Git, MariaDB, Docker Worker and browser check; all test state is isolated.
'use strict';
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),https=require('node:https'),assert=require('node:assert/strict');
const {execFileSync,spawn,spawnSync}=require('node:child_process');
const {chromium}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const root=path.resolve(__dirname,'../..'),local=root+'/.local/controlplane-dev';
const settings=Object.fromEntries(fs.readFileSync(local+'/compose.env','utf8').trim().split('\n').map(line=>[line.slice(0,line.indexOf('=')),line.slice(line.indexOf('=')+1)]));
const manifest=JSON.parse(fs.readFileSync(local+'/bootstrap.json','utf8')),teamID=manifest.team.id;
const suffix=crypto.randomBytes(4).toString('hex'),namespace='rock-git-check-'+suffix,database='rock_git_check_'+suffix;
const base='http://127.0.0.1:18092',gateway=namespace+'-gateway',helperImage=namespace+':local',image=process.env.ROCK_GIT_TEST_IMAGE;
assert.ok(image?.includes('@sha256:'),'ROCK_GIT_TEST_IMAGE must identify a locally available IDE/SSH image');
const secret=crypto.randomBytes(24).toString('hex'),wrongSecret=crypto.randomBytes(24).toString('hex'),username='git-check';
const authorization='Basic '+Buffer.from(username+':'+secret).toString('base64');
const environment={...process.env,ROCK_CONTROL_PLANE_DATABASE_DSN:`rock_dev:${settings.ROCK_DEV_DB_PASSWORD}@tcp(database:3306)/${database}?parseTime=true&loc=UTC`};
const containers=[],sensitive=[secret,wrongSecret,authorization.slice(6),settings.ROCK_DEV_DB_PASSWORD];
let temp,browser,server,receiver,versionID,databaseCreated=false,helperBuilt=false,sequence=0,authenticated=0,redirectHits=0;
function redact(value){for(const v of sensitive)value=value.replaceAll(v,'[redacted]');return value;}
function docker(args,input){const result=spawnSync('docker',args,{input,env:environment,encoding:'utf8',stdio:['pipe','pipe','pipe'],maxBuffer:64*1024*1024});if(result.status!==0)throw new Error(redact(String(result.stderr||result.error?.message||'Docker command failed')));return (result.stdout+(args[0]==='logs'?result.stderr:'')).trim();}
function sql(input){return docker(['exec','-i','rock-controlplane-dev-database-1','sh','-c','MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -N -B -uroot'],input);}
function query(input){return sql(`USE ${database};\n`+input);}
function run(name,args){docker(['run','-d','--name',name,'--network','rock-controlplane-dev_default','--label','rock.controlplane.namespace='+namespace,'-e','ROCK_CONTROL_PLANE_DATABASE_DSN',...args]);containers.push(name);}
const auth=require('./test-session.cjs')(query,base);
async function api(method,route,body,key=crypto.randomUUID()){
  const response=await fetch(base+route,{method,headers:{...auth.headers(manifest.user.id),'X-Active-Team-Id':teamID,'Idempotency-Key':key,'Content-Type':'application/json'},body:body===undefined?undefined:JSON.stringify(body)});
  const text=await response.text();assert.ok(!text.includes(secret)&&!text.includes(wrongSecret),'API must not expose Git credentials');return {status:response.status,payload:JSON.parse(text)};
}
async function until(check,label){for(let n=0;n<400;n++){if(await check())return;await new Promise(resolve=>setTimeout(resolve,300));}throw new Error('Timed out: '+label);}
function git(args,cwd){return execFileSync('git',args,{cwd,encoding:'utf8',stdio:['ignore','pipe','pipe']}).trim();}
async function listen(s,address){await new Promise((resolve,reject)=>{s.once('error',reject);s.listen(0,address,resolve);});return s.address().port;}
async function workerOnce(trusted=helperImage){
  const name=namespace+'-worker-'+(++sequence);
  run(name,['--user','0:0','-v','/var/run/docker.sock:/var/run/docker.sock','-e','ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json','-e','ROCK_WORKSPACE_GIT_HELPER_IMAGE='+trusted,'-v',local+'/credential-keyring.json:/config/credential-keyring.json:ro','--entrypoint','/controlplane-worker','rock-controlplane-dev:local','-once','-namespace',namespace,'-gateway-container',gateway]);
  await until(()=>docker(['inspect','-f','{{.State.Running}}',name])==='false','Worker completion');assert.equal(docker(['inspect','-f','{{.State.ExitCode}}',name]),'0',docker(['logs',name]));
  const diagnostics=docker(['logs',name]).split('\n').filter(line=>line.includes('Docker request failed'));if(diagnostics.length)console.log(diagnostics.join('\n'));
}
const projectsPath=`/v1/teams/${teamID}/projects`,credentialsPath=`/v1/teams/${teamID}/credentials`;
async function project(slug,url){assert.equal((await api('POST',projectsPath,{slug,repository_url:url,default_branch:'main'})).status,200);return(await api('GET',projectsPath)).payload.data.find(p=>p.slug===slug);}
async function register(name,endpoint,value=secret,ownership='personal'){const result=await api('POST',credentialsPath,{name,kind:'git_https',endpoint,username,secret:value,ownership});assert.equal(result.status,200);return result.payload.data.operation_id;}
async function bind(p,id){const result=await api('PATCH',projectsPath+'/'+p.id+'/repository-credential',{expected_version:p.config_version,credential_id:id});assert.equal(result.status,200);return(await api('GET',projectsPath)).payload.data.find(value=>value.id===p.id);}
async function requestWorkspace(p,commit,branch){const route=projectsPath+'/'+p.id+'/workspaces';assert.equal((await api('POST',route,{source_branch:'main',source_commit:commit,work_branch:branch,environment_version_id:versionID})).status,200);return {route,value:(await api('GET',route)).payload.data.find(w=>w.work_branch===branch)};}
async function outcome(item,status,code){const w=(await api('GET',item.route)).payload.data.find(w=>w.id===item.value.id);assert.equal(w.status,status,JSON.stringify(w.runtime));if(code)assert.equal(w.runtime.error_code,code);return w;}
(async()=>{
  try{
    temp=fs.mkdtempSync(local+'/private-git-check-');fs.chmodSync(temp,0o700);
    const host=docker(['network','inspect','rock-controlplane-dev_default','--format','{{(index .IPAM.Config 0).Gateway}}']);
    execFileSync('openssl',['req','-x509','-newkey','rsa:2048','-nodes','-keyout',temp+'/key.pem','-out',temp+'/ca.crt','-days','1','-subj','/CN=Rock private Git integration','-addext','subjectAltName=IP:'+host,'-addext','basicConstraints=critical,CA:TRUE'],{stdio:'ignore'});
    const tls={key:fs.readFileSync(temp+'/key.pem'),cert:fs.readFileSync(temp+'/ca.crt')};
    fs.mkdirSync(temp+'/rock');fs.mkdirSync(temp+'/source');git(['init','-b','main'],temp+'/source');git(['config','user.email','git-check@example.invalid'],temp+'/source');git(['config','user.name','Git integration check'],temp+'/source');
    fs.mkdirSync(temp+'/source/docs');fs.writeFileSync(temp+'/source/docs/test.html','<script>window.repositoryInjected=true</script>\n');fs.writeFileSync(temp+'/source/binary.dat',Buffer.from([0,1,2]));fs.writeFileSync(temp+'/source/large.txt','x'.repeat(300*1024));
    fs.writeFileSync(temp+'/source/README.md','Private Git pinned commit\n');git(['add','.'],temp+'/source');git(['commit','-m','Initial'],temp+'/source');const first=git(['rev-parse','HEAD'],temp+'/source');
    fs.writeFileSync(temp+'/source/README.md','New branch head\n');git(['commit','-am','Advance branch'],temp+'/source');const tip=git(['rev-parse','HEAD'],temp+'/source');
    git(['checkout','--orphan','unrelated'],temp+'/source');git(['commit','--allow-empty','-m','Unrelated'],temp+'/source');const unrelated=git(['rev-parse','HEAD'],temp+'/source');git(['checkout','main'],temp+'/source');git(['clone','--bare',temp+'/source',temp+'/rock/private.git'],temp);
    for(let n=1;n<=6;n++){
      const when=`2030-01-0${n}T00:00:00Z`,tree=git(['rev-parse','main^{tree}'],temp+'/source');
      const commit=execFileSync('git',['-c','user.name=Git integration check','-c','user.email=git-check@example.invalid','commit-tree',tree,'-p',tip,'-m','Branch '+n],{cwd:temp+'/rock/private.git',encoding:'utf8',env:{...process.env,GIT_AUTHOR_DATE:when,GIT_COMMITTER_DATE:when}}).trim();
      git(['update-ref','refs/heads/feature/'+n,commit],temp+'/rock/private.git');
    }
    const backend=git(['--exec-path'],root)+'/git-http-backend';
    receiver=https.createServer(tls,(req,res)=>{redirectHits++;res.writeHead(200);res.end();});const receiverPort=await listen(receiver,host);
    server=https.createServer(tls,(req,res)=>{
      const url=new URL(req.url,'https://'+host);
      if(url.pathname.startsWith('/rock/redirect.git/')){res.writeHead(302,{Location:`https://${host}:${receiverPort}/capture`});res.end();return;}
      if(req.headers.authorization!==authorization){res.writeHead(401,{'WWW-Authenticate':'Basic realm="Git test"'});res.end();return;}
      authenticated++;
      const child=spawn(backend,[],{env:{...process.env,GIT_PROJECT_ROOT:temp,GIT_HTTP_EXPORT_ALL:'1',PATH_INFO:url.pathname,QUERY_STRING:url.search.slice(1),REQUEST_METHOD:req.method,CONTENT_TYPE:req.headers['content-type']||'',CONTENT_LENGTH:req.headers['content-length']||'',REMOTE_USER:username,SERVER_PROTOCOL:'HTTP/1.1'},stdio:['pipe','pipe','ignore']});
      let headers=Buffer.alloc(0),sent=false;req.pipe(child.stdin);child.stdin.on('error',()=>{});
      child.stdout.on('data',data=>{if(sent){res.write(data);return;}headers=Buffer.concat([headers,data]);const end=headers.indexOf('\r\n\r\n');if(end<0)return;const values={},lines=headers.subarray(0,end).toString().split('\r\n');let status=200;for(const line of lines){const colon=line.indexOf(':');if(colon<0)continue;const name=line.slice(0,colon),value=line.slice(colon+1).trim();if(name.toLowerCase()==='status')status=Number(value.split(' ')[0]);else values[name]=value;}res.writeHead(status,values);sent=true;res.write(headers.subarray(end+4));headers=Buffer.alloc(0);});
      child.on('close',()=>{if(!sent)res.writeHead(502);res.end();});res.on('close',()=>child.kill());
    });const port=await listen(server,host),origin=`https://${host}:${port}`,repository=origin+'/rock/private.git';
    docker(['build','--quiet','-f',root+'/dev/git-helper/Dockerfile.test','-t',helperImage,temp]);helperBuilt=true;
    sql(`CREATE DATABASE ${database} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; GRANT ALL PRIVILEGES ON ${database}.* TO 'rock_dev'@'%';`);databaseCreated=true;
    const migrations=root+'/backend/controlplane/migrations';query(fs.readdirSync(migrations).filter(name=>name.endsWith('.up.sql')).sort().map(name=>fs.readFileSync(migrations+'/'+name,'utf8')).join('\n'));
    query(fs.readFileSync(migrations+'/000026_team_registries.down.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.down.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.down.sql','utf8'));query(fs.readFileSync(migrations+'/000022_project_ci.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000021_repository_cache.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000020_team_git_credentials.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000019_deployment_keys.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000018_user_login.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000017_ai_models.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000016_environment_publish_credentials.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000015_environment_registry_credentials.down.sql','utf8'));
    query(fs.readFileSync(migrations+'/000014_project_git_credentials.down.sql','utf8'));query(fs.readFileSync(migrations+'/000014_project_git_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000015_environment_registry_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000016_environment_publish_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000017_ai_models.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000018_user_login.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000019_deployment_keys.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000020_team_git_credentials.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000021_repository_cache.up.sql','utf8'));
    query(fs.readFileSync(migrations+'/000022_project_ci.up.sql','utf8'));query(fs.readFileSync(migrations+'/000023_system_argo.up.sql','utf8'));query(fs.readFileSync(migrations+'/000024_ci_environment.up.sql','utf8'));query(fs.readFileSync(migrations+'/000026_team_registries.up.sql','utf8'));
    docker(['run','--rm','--user',String(process.getuid()),'--network','rock-controlplane-dev_default','-e','ROCK_CONTROL_PLANE_DATABASE_DSN','-v',local+'/bootstrap.json:/config/bootstrap.json:ro','-v',local+'/login-password.txt:/config/login-password.txt:ro','--entrypoint','/controlplane-dev','rock-controlplane-dev:local','seed','-dir','/config']);
    const gatewayEnv=['-e','ROCK_WORKSPACE_URL_TEMPLATE=http://{workspace_id}.localhost:18094','-e','ROCK_CONTROL_PLANE_PUBLIC_ORIGIN='+base,'-e','ROCK_WORKSPACE_NAMESPACE='+namespace];
    run(gateway,[...gatewayEnv,'-p','127.0.0.1:18094:8093','--label','rock.controlplane.role=gateway','--entrypoint','/controlplane-gateway','rock-controlplane-dev:local']);
    run(namespace+'-api',[...gatewayEnv,'--group-add',String(process.getgid()),'-p','127.0.0.1:18092:8090','-e','SSL_CERT_FILE=/config/git-test-ca.crt','-v',temp+'/ca.crt:/config/git-test-ca.crt:ro','-e','ROCK_CREDENTIAL_KEYRING_FILE=/config/credential-keyring.json','-v',local+'/credential-keyring.json:/config/credential-keyring.json:ro','rock-controlplane-dev:local']);
    await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API readiness');
    const environmentsPath=`/v1/teams/${teamID}/development-environments`;
    assert.equal((await api('POST',environmentsPath,{slug:'private-git-check',name:'Private Git check'})).status,200);
    const developmentEnvironment=(await api('GET',environmentsPath)).payload.data[0];
    assert.equal((await api('POST',environmentsPath+'/'+developmentEnvironment.id+'/versions',{name:'v1',image_reference:image,ssh_port:2222,ssh_user:'coder'})).status,200);
    versionID=(await api('GET',environmentsPath+'/'+developmentEnvironment.id+'/versions')).payload.data[0].id;
    let p=await project('private-check',repository);const id=await register('git-check',origin,secret,'team');
    assert.equal((await api('PATCH',projectsPath+'/'+p.id+'/repository-credential',{expected_version:1})).status,400);
    assert.equal((await api('PATCH',projectsPath+'/'+p.id+'/repository-credential',{expected_version:1,credential_id:id,owner_user_id:manifest.user.id})).status,400);
    browser=await chromium.launch({headless:true,args:['--no-sandbox']});const page=await browser.newPage({viewport:{width:1440,height:1000}}),errors=[],fileRequests=[];page.on('pageerror',e=>errors.push(e.message));page.on('request',request=>{if(/\/repository\/(tree|blob)$/.test(new URL(request.url()).pathname))fileRequests.push(request.url());});
    await auth.browser(page,manifest.user.id);await page.locator(`#team-select option[value="${teamID}"]`).waitFor({state:'attached'});await page.locator('#team-select').selectOption(teamID);await page.locator('.side-link[href="/projects"]').click();await page.locator(`[data-project-id="${p.id}"]`).click();await page.locator('[data-project-view="settings"]').click();
    await page.locator(`#project-repository-credential option[value="${id}"]`).waitFor({state:'attached'});await page.locator('#project-repository-credential').selectOption(id);
    assert.equal(await page.locator('#project-repository-save').isEnabled(),false);await page.locator('#project-repository-grant').check();await page.locator('#project-repository-save').click();
    await page.locator('#project-repository-feedback').filter({hasText:'仓库授权已保存'}).waitFor();p=(await api('GET',projectsPath)).payload.data.find(value=>value.id===p.id);assert.equal(p.repository_credential_id,id);assert.equal(p.config_version,2);
    assert.equal((await api('PATCH',projectsPath+'/'+p.id+'/repository-credential',{expected_version:1,credential_id:null})).status,409);
    const repositoryPath=projectsPath+'/'+p.id+'/repository',snapshot=(await api('GET',repositoryPath)).payload.data;
    assert.equal(snapshot.commit.sha,tip);assert.equal(snapshot.branch,'main');assert.equal(snapshot.main_branch,'main');assert.equal(snapshot.branches.length,8);assert.equal(snapshot.commits.length,2);
    assert.deepEqual(snapshot.branches.slice(0,6).map(value=>value.name),['main','feature/6','feature/5','feature/4','feature/3','feature/2']);assert.ok(snapshot.branches.every(value=>value.updated_at));
    const repositoryRequests=authenticated;const localView=(await api('GET',repositoryPath)).payload.data,localBranch=(await api('GET',repositoryPath+'?branch=unrelated')).payload.data;assert.equal(localView.cached,true);assert.equal(localBranch.branch,'unrelated');assert.equal(localBranch.commits.length,1);assert.equal(authenticated,repositoryRequests);assert.equal(Date.parse(localView.next_sync_at)-Date.parse(localView.fetched_at),30*60*1000);
    const tree=(await api('GET',repositoryPath+'/tree?'+new URLSearchParams({snapshot:snapshot.snapshot_id}))).payload.data;assert.ok(tree.entries.some(value=>value.name==='docs'&&value.kind==='directory'));
    assert.equal((await api('GET',repositoryPath+'/blob?'+new URLSearchParams({snapshot:snapshot.snapshot_id,path:'README.md'}))).payload.data.content,'New branch head\n');
    assert.equal((await api('GET',repositoryPath+'/tree?'+new URLSearchParams({snapshot:snapshot.snapshot_id,path:'../secret'}))).status,400);
    await page.locator('[data-project-view="repository"]').click();await page.locator('#repository-connection').filter({hasText:'已连接'}).waitFor();await page.locator('#repository-commits').waitFor();assert.equal(await page.locator('.repository-commit').count(),2);assert.equal(await page.locator('#repository-files,#repository-files-tab,#repository-tree,#repository-file,#repository-breadcrumbs').count(),0);
    assert.equal(await page.locator('#project-detail-slug,#project-detail-repository,#project-detail-branch,#project-detail-description').count(),0);
    const branches=page.locator('#repository-branches');
    assert.equal(await branches.inputValue(),'main');
    assert.deepEqual(await branches.locator('option').evaluateAll(nodes=>nodes.map(node=>node.value)),['main','feature/6','feature/5','feature/4','feature/3','feature/2','feature/1','unrelated']);
    for(const width of [1440,1280,1024]){
      await page.setViewportSize({width,height:1000});
      const url=await page.locator('#repository-url').boundingBox(), select=await branches.boundingBox();
      assert.ok(url.x+url.width<=select.x);assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    }
    await branches.selectOption('unrelated');await page.locator('#repository-commit-list strong').filter({hasText:'Unrelated'}).waitFor();
    await branches.selectOption('main');await page.locator('#repository-commit-list strong').filter({hasText:'Advance branch'}).waitFor();
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));assert.deepEqual(errors,[]);
    assert.equal(authenticated,repositoryRequests,'opening and switching branches must only read local metadata');
    git(['update-ref','-d','refs/heads/feature/1'],temp+'/rock/private.git');git(['update-ref','-d','refs/heads/feature/2'],temp+'/rock/private.git');let releaseRefresh,refreshStarted;const release=new Promise(resolve=>{releaseRefresh=resolve;}),started=new Promise(resolve=>{refreshStarted=resolve;});const forcedRoute=/\/repository\?.*refresh=true/;await page.route(forcedRoute,async route=>{refreshStarted();await release;await route.continue();});await page.locator('#repository-refresh').click();await started;assert.equal(await page.locator('#repository-data').isVisible(),true);assert.equal(await page.locator('.repository-commit').count(),2);releaseRefresh();await page.waitForFunction(()=>document.querySelector('#repository-branches').options.length===6);await page.unroute(forcedRoute);assert.ok(authenticated>repositoryRequests,'refresh must contact the remote');assert.equal(await page.locator('.repository-commit').count(),2);assert.equal(await branches.inputValue(),'main');assert.deepEqual(fileRequests,[]);
    await page.route(forcedRoute,route=>route.fulfill({status:502,contentType:'application/json',body:JSON.stringify({error:{code:'REPOSITORY_CONNECTION_FAILED',message:'同步失败'}})}));await page.locator('#repository-refresh').click();await page.locator('#repository-connection').filter({hasText:'同步失败'}).waitFor();assert.equal(await page.locator('#repository-data').isVisible(),true);assert.equal(await page.locator('.repository-commit').count(),2);await page.unroute(forcedRoute);
    await page.locator('[data-project-view="settings"]').click();
    console.log('Local-only reads/branch switching, 30-minute sync interval, forced remote refresh, retained history during sync/failure, branch ordering/collapse and no file requests passed');
    const persisted=(await api('GET',repositoryPath)).payload.data,beforeRestart=authenticated;docker(['restart',namespace+'-api']);await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API restart');const afterRestart=(await api('GET',repositoryPath)).payload.data;assert.equal(afterRestart.cached,true);assert.equal(afterRestart.fetched_at,persisted.fetched_at);assert.equal(authenticated,beforeRestart,'restart must reuse persisted local metadata');
    git(['update-ref','refs/heads/background-sync',tip],temp+'/rock/private.git');query(`UPDATE repository_caches SET attempted_at = DATE_SUB(UTC_TIMESTAMP(6), INTERVAL 31 MINUTE) WHERE project_id = '${p.id}';`);docker(['restart',namespace+'-api']);await until(async()=>{try{return(await fetch(base+'/readyz')).ok;}catch{return false;}},'API background sync restart');await until(async()=>{const view=(await api('GET',repositoryPath)).payload.data;return view.branches.some(branch=>branch.name==='background-sync');},'overdue automatic repository synchronization');assert.ok(authenticated>beforeRestart,'overdue repositories must synchronize without an open repository page');console.log('Persisted cache survives API restart without Git requests; overdue repositories synchronize automatically in the API process');
    const success=await requestWorkspace(p,first,'work/private');assert.equal(success.value.repository_credential_id,id);await workerOnce();let ready=await outcome(success,'ready');
    assert.ok(authenticated>0);assert.notEqual(first,tip);assert.equal(docker(['exec',ready.runtime.instance_id,'git','-C','/workspace','rev-parse','HEAD']),first);assert.equal(docker(['exec',ready.runtime.instance_id,'git','-C','/workspace','remote','get-url','origin']),repository);
    const inspect=docker(['inspect',ready.runtime.instance_id]);assert.ok(sensitive.slice(0,3).every(value=>!inspect.includes(value)));
    docker(['exec',ready.runtime.instance_id,'sh','-c','test ! -e /run/rock-git/config']);
    const checkout=execFileSync('docker',['cp',ready.runtime.instance_id+':/workspace/.','-'],{maxBuffer:32*1024*1024});assert.ok(sensitive.slice(0,3).every(value=>!checkout.includes(Buffer.from(value))),'persistent checkout must not contain credentials');
    assert.equal(docker(['ps','-aq','--filter','label=rock.controlplane.namespace='+namespace,'--filter','label=rock.controlplane.git-preparation=true']),'');
    await page.locator('.side-link[href="/workspaces"]').click();await page.locator('#refresh-workspaces').click();await page.locator(`[data-open-workspace-ide="${ready.id}"]`).waitFor();const popupPromise=page.waitForEvent('popup');await page.locator(`[data-open-workspace-ide="${ready.id}"]`).click();const popup=await popupPromise;await popup.locator('.monaco-workbench').waitFor({timeout:60000});await popup.close();await page.locator('.side-link[href="/projects"]').click();
    await page.locator(`[data-project-id="${p.id}"]`).click();await page.locator('[data-project-view="settings"]').click();await page.locator('#project-repository-form').screenshot({path:local+'/private-git-desktop.png'});await page.setViewportSize({width:375,height:812});await page.locator('#project-repository-form').screenshot({path:local+'/private-git-mobile.png'});assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));await page.setViewportSize({width:1440,height:1000});assert.deepEqual(errors,[]);
    console.log('HTTPS authentication, explicit project grant UI, migration 14, fixed ancestor Commit, secret-free checkout and real Web IDE passed');

    const badCommit=await requestWorkspace(p,unrelated,'work/unrelated');await workerOnce();await outcome(badCommit,'failed','WORKSPACE_CODE_PREPARATION_FAILED');
    const beforeTLS=authenticated,untrusted=await requestWorkspace(p,first,'work/untrusted-ca');await workerOnce('rock-git-helper:local');await outcome(untrusted,'failed','WORKSPACE_CODE_PREPARATION_FAILED');assert.equal(authenticated,beforeTLS);
    const badID=await register('wrong-password',origin,wrongSecret);p=await bind(p,badID);const badPassword=await requestWorkspace(p,first,'work/wrong-password');await workerOnce();await outcome(badPassword,'failed','WORKSPACE_CODE_PREPARATION_FAILED');
    let redirect=await project('redirect-check',origin+'/rock/redirect.git');redirect=await bind(redirect,id);const redirected=await requestWorkspace(redirect,first,'work/redirect');await workerOnce();await outcome(redirected,'failed','WORKSPACE_CODE_PREPARATION_FAILED');assert.equal(redirectHits,0);
    p=await bind(p,id);const stale=await requestWorkspace(p,first,'work/stale-binding');p=await bind(p,null);await workerOnce();await outcome(stale,'failed','WORKSPACE_REPOSITORY_BINDING_CHANGED');
    p=await bind(p,id);const queued=await requestWorkspace(p,first,'work/revoked');assert.equal((await api('POST',credentialsPath+'/'+id+'/revoke',{})).status,200);const beforeRevoke=authenticated;await workerOnce();await outcome(queued,'failed','WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE');assert.equal(authenticated,beforeRevoke);
    assert.equal((await api('POST',projectsPath+'/'+p.id+'/workspaces',{source_branch:'main',source_commit:first,work_branch:'work/blocked',image_reference:image})).status,404);
    ready=(await api('GET',success.route)).payload.data.find(value=>value.id===ready.id);assert.equal((await api('POST',success.route+'/'+ready.id+'/pause',{expected_version:ready.version})).status,200);await workerOnce();ready=await outcome(success,'paused');
    assert.equal((await api('POST',success.route+'/'+ready.id+'/resume',{expected_version:ready.version})).status,200);await workerOnce();ready=await outcome(success,'ready');assert.equal(authenticated,beforeRevoke);assert.equal(docker(['exec',ready.runtime.instance_id,'git','-C','/workspace','rev-parse','HEAD']),first);
    for(const name of containers){const logs=docker(['logs',name]);assert.ok(sensitive.slice(0,3).every(value=>!logs.includes(value)),'service logs must not contain credentials');}
    const audit=query('SELECT command_payload FROM operations; SELECT payload FROM outbox_messages; SELECT runtime_details FROM workspaces;');assert.ok(sensitive.slice(0,3).every(value=>!audit.includes(value)),'audit/runtime records must not contain credentials');
    assert.equal(docker(['ps','-aq','--filter','label=rock.controlplane.namespace='+namespace,'--filter','label=rock.controlplane.git-preparation=true']),'');
    console.log('Wrong Commit/password/CA rejection, redirects blocked, binding changes, queued revocation, preserved pause/resume, helper cleanup and redacted logs passed');
    console.log(JSON.stringify({result:'passed',migrations:'1-21, 14/15/16/17/18/19/20/21 down/up',screenshots:['repository-browser-desktop.png','repository-branches-expanded-desktop.png','private-git-desktop.png','private-git-mobile.png']},null,2));
  } finally {
    if(browser)await browser.close();
    const owned=docker(['ps','-aq','--filter','label=rock.controlplane.namespace='+namespace]);if(owned)docker(['rm','-f',...owned.split('\n')]);
    const networks=docker(['network','ls','-q','--filter','label=rock.controlplane.namespace='+namespace]);if(networks)docker(['network','rm',...networks.split('\n')]);
    const volumes=docker(['volume','ls','-q','--filter','label=rock.controlplane.namespace='+namespace]);if(volumes)docker(['volume','rm',...volumes.split('\n')]);
    if(helperBuilt)docker(['image','rm',helperImage]);
    if(databaseCreated)sql(`DROP DATABASE ${database}; REVOKE ALL PRIVILEGES ON ${database}.* FROM 'rock_dev'@'%';`);
    if(server)await new Promise(resolve=>server.close(resolve));if(receiver)await new Promise(resolve=>receiver.close(resolve));
    if(temp)fs.rmSync(temp,{recursive:true,force:true});
  }
})().catch(error=>{console.error(redact(error.stack||String(error)));process.exitCode=1;});
