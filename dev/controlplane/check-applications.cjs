'use strict';
// Run only against an isolated preview. The fixture keeps its two projects and archived application.
const fs=require('node:fs');
const assert=require('node:assert/strict');
const {randomUUID}=require('node:crypto');
const {request}=require(process.env.ROCK_PLAYWRIGHT_MODULE||'playwright');
const fixture=require('../../.local/controlplane-dev/bootstrap.json');
const base='http://127.0.0.1:8090';

(async()=>{
  assert.equal(process.env.ROCK_ISOLATED_PREVIEW,'1');
  const client=await request.newContext({baseURL:base,extraHTTPHeaders:{Origin:base,'X-Rock-CSRF':'1'}});
  try {
    const login=await client.post('/v1/auth/login',{data:{email:fixture.user.email,password:fs.readFileSync('.local/controlplane-dev/login-password.txt','utf8').trim()}});
    assert.ok(login.ok());
    async function call(method,path,data,key=randomUUID()) {
      const response=await client.fetch('/v1/teams/'+fixture.team.id+path,{method,headers:{'X-Active-Team-Id':fixture.team.id,'Idempotency-Key':key},data});
      const payload=await response.json();
      if(!response.ok()&&response.status()!==409)throw Error(path+' '+JSON.stringify(payload.error));
      return {status:response.status(),...payload.data};
    }
    let projects=await call('GET','/projects');
    for(const slug of ['workbench-frontend','workbench-backend']){
      if(!Object.values(projects).some(p=>p.slug===slug))await call('POST','/projects',{slug,name:slug,repository_url:`https://git.example.org/demo/${slug}.git`});
    }
    projects=Object.values(await call('GET','/projects')).filter(p=>p.slug?.startsWith('workbench-'));
    assert.equal(projects.length,2);
    const components=projects.map(p=>({id:randomUUID(),key:p.slug.split('-')[1],project_id:p.id,template:{version:1,port:8080},depends_on:[]}));
    components.find(c=>c.key==='frontend').depends_on.push(components.find(c=>c.key==='backend').id);
    const payload={slug:'check-'+randomUUID().slice(0,8),name:'Workbench',components};
    const key=randomUUID();
    const created=await call('POST','/applications',payload,key);
    assert.equal(created.status,200);
    assert.equal((await call('POST','/applications',payload,key)).application_id,created.application_id);
    const path='/applications/'+created.application_id;
    const read=await call('GET',path);assert.equal(read.components.length,2);assert.equal(read.components[0].key,'backend');
    const updates=await Promise.all(['A','B'].map(name=>call('PATCH',path,{expected_version:1,name,components})));
    assert.deepEqual(updates.map(u=>u.status).sort(),[200,409]);
    assert.equal((await call('PATCH',path,{expected_version:2,archived:true})).version,3);
    assert.equal((await call('GET',path)).archived,true);
    assert.deepEqual(await call('GET',path+'?version=1'),read);
    console.log('Application create, replay, dependencies, concurrent edits, archive and historical snapshot passed');
  } finally {await client.dispose();}
})().catch(e=>{console.error(e);process.exitCode=1;});
