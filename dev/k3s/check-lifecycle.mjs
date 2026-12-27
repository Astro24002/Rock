// Run only in the disposable local Helm fixture. No production login bypass.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { setTimeout as delay } from 'node:timers/promises'

const [ns, uid] = process.argv.slice(2)
const kubectl = (...args) => execFileSync('kubectl', ['--request-timeout=15s', ...args], {encoding:'utf8'}).trim()
const get = (...args) => JSON.parse(kubectl('get', ...args, '-o', 'json'))
assert.match(ns, /^rock-helm-drill-[a-z0-9]{5}$/)
assert.equal(process.env.ROCK_DRILL_FIXTURE, '1')
assert.equal(kubectl('config','view','--minify','-o','jsonpath={.clusters[0].cluster.server}'), 'https://127.0.0.1:6443')
const installation = get('namespace',ns)
assert.equal(installation.metadata.uid,uid)
assert.equal(installation.metadata.labels['rock.dev/purpose'],'local-helm-drill')
const base = 'http://' + get('service','rock-server','-n',ns).spec.clusterIP + '/v1'
let team, root
const headers = {origin:process.env.ROCK_DRILL_ORIGIN, 'X-Rock-CSRF':'1','Content-Type':'application/json'}
async function api(path, method='GET', body, status=200, errorCode) {
  const h = {...headers,'Idempotency-Key':randomUUID()}
  if (root && path.startsWith(root+'/')) h['X-Active-Team-Id']=team
  const response = await fetch(base+path,{method,headers:h,redirect:'error',signal:AbortSignal.timeout(30000),body:JSON.stringify(body)})
  const data = await response.json()
  assert.equal(response.status,status,path+' '+response.status+' '+data.error?.code)
  if (errorCode) assert.equal(data.error?.code,errorCode,path)
  if (path === '/auth/login') headers.cookie = response.headers.get('set-cookie').split(';')[0]
  return data.data
}
await api('/auth/login','POST',{email:process.env.ROCK_DRILL_LOGIN,password:readFileSync(0,'utf8')})
const slug = 'drill-'+uid.slice(0,8)
const email = slug+'@example.invalid'
const user = await api('/admin/users','POST',{email})
const userPath = '/admin/users/'+user.user_id
const profile = await api(userPath)
assert.equal(profile.display_name,slug)
async function requireChange(){
  const response = await fetch(base+'/auth/login',{method:'POST',redirect:'error',headers:{
    origin:headers.origin,'X-Rock-CSRF':'1','Content-Type':'application/json'
  },body:JSON.stringify({email,password:'Rock@1234'})})
  assert.equal(response.status,403)
  const result = await response.json()
  assert.equal(result.error.code,'PASSWORD_CHANGE_REQUIRED')
  assert.ok(result.data.change_token && result.data.captcha_png)
}
await requireChange()
await api(userPath+'/reset-password','POST',{expected_version:profile.version},422)
await api(userPath+'/reset-password','POST',{expected_version:profile.version,confirm:true})
assert.equal((await api(userPath)).version,profile.version+1)
await requireChange()
console.log('PASS: email-only creation, reset confirmation and mandatory change challenge')
await api('/teams','POST',{name:slug.toUpperCase()})
team = (await api('/admin/teams')).find(t=>t.slug===slug).id
await api('/teams/'+team+'/memberships','POST',{user_id:(await api('/me')).id,role:'admin'})
root = '/teams/'+team
await api(root+'/projects','POST',{name:'Drill',repository_url:'https://example.invalid/drill/app.git',default_branch:'main'})
const [project] = await api(root+'/projects')
await api(root+'/applications','POST',{name:'Drill',slug:'drill',components:[{
  id:randomUUID(),key:'demo',project_id:project.id,template:{version:1,port:8080}
}]})
const [app] = (await api(root+'/applications')).items
const saved = await api(root+'/applications/'+app.id+'?version=1')
assert.equal(saved.components[0].project_id,project.id)
assert.equal(saved.components[0].template.port,8080)
assert.equal(app.version,1)
console.log('PASS: explicit team membership, project and versioned application')

async function checkExternalNamespace() {
  const name = 'drill-external-'+randomUUID()
  const grant = '/admin/namespace-grants/'+name
  const namespaces = root+'/resources/namespaces'
  const configmaps = namespaces+'/'+name+'/configmaps'
  const before = await api(root+'/delivery')
  // Only the successful create response can authorize cleanup, never a lookup by name.
  const fixture = JSON.parse(kubectl('create','namespace',name,'-o','json')).metadata
  assert.equal(fixture.name,name)
  assert.ok(fixture.uid)
  try {
    const marker = JSON.parse(kubectl('create','configmap','grant-check','-n',name,'--from-literal=drill=1','-o','json')).metadata
    async function checkGrant(status,expected=[]) {
      const result = await api('/admin/namespaces?name='+name)
      assert.equal(result.discovery,'ok')
      assert.equal(result.items.length,1)
      const [row] = result.items
      assert.equal(row.name,name)
      assert.equal(row.uid,fixture.uid)
      assert.equal(row.source,'external')
      assert.equal(row.status,status)
      if (row.grants) {
        assert.equal(row.team_id,undefined)
        assert.deepEqual(row.grants.map(g=>g.team_id).sort(),[...expected].sort())
      } else {
        assert.equal(row.team_id,expected[0])
      }
      assert.equal(row.environment_id,undefined)
      assert.deepEqual(await api(root+'/delivery'),before)
      assert.equal((await api(namespaces)).includes(name),expected.includes(team))
      if (!expected.includes(team)) await api(configmaps,'GET',undefined,403,'RESOURCE_ACCESS_DENIED')
      return row
    }
    const list = await api('/admin/namespaces')
    assert.equal(list.discovery,'ok')
    assert.ok(list.items.some(item=>item.name===name && item.uid===fixture.uid))
    await checkGrant('available')
    await api(grant,'PUT',{uid:randomUUID(),team_id:team},409)
    await api(grant,'PUT',{uid:fixture.uid,team_id:team})
    const row = await checkGrant('assigned',[team])
    const revision = row.grants ? row.grants[0].revision : row.revision
    assert.ok(revision)
    await api(grant,'DELETE',{revision:randomUUID()},409)
    const {items} = await api(configmaps)
    assert.ok(items.some(item=>item.name===marker.name && item.uid===marker.uid))
    if (row.grants) {
      const secondSlug = slug+'-b'
      await api('/teams','POST',{name:secondSlug})
      const other = (await api('/admin/teams')).find(t=>t.slug===secondSlug).id
      await api(grant,'PUT',{uid:fixture.uid,team_id:other})
      const both = await checkGrant('assigned',[team,other])
      const second = both.grants.find(g=>g.team_id===other)
      assert.notEqual(second.revision,revision)
      await api(grant,'DELETE',{revision})
      const remaining = await checkGrant('assigned',[other])
      assert.equal(remaining.grants[0].revision,second.revision)
      await api(grant,'DELETE',{revision},409)
      await api(grant,'DELETE',{revision:second.revision})
    } else {
      await api(grant,'DELETE',{revision})
    }
    await checkGrant('available')
    const live = get('namespace',name)
    assert.equal(live.metadata.uid,fixture.uid)
    assert.equal(live.metadata.deletionTimestamp,undefined)
    assert.equal(live.status.phase,'Active')
    assert.equal(get('configmap',marker.name,'-n',name).metadata.uid,marker.uid)
  } finally {
    execFileSync('kubectl',['--request-timeout=15s','delete','--raw','/api/v1/namespaces/'+name,'-f','-'], {
      input: JSON.stringify({kind:'DeleteOptions',apiVersion:'v1',preconditions:{uid:fixture.uid}})
    })
  }
  console.log('PASS: external namespace grant, resource access and revoke without environment creation or Kubernetes deletion',name)
}
await checkExternalNamespace()

const name = slug+'-dev'
assert.equal(kubectl('get','ns',name,'--ignore-not-found','-o','name'),'')
await api('/admin/environment-types','POST',{slug,name:slug,scope:'teams',team_ids:[team],note:'R5 drill'},201)
const types = (await api(root+'/environment-types')).types
assert.equal(types.filter(t=>t.builtin).length,4)
const custom = types.find(t=>t.slug===slug)
assert.ok(custom)
const type = types.find(t=>t.slug==='dev')
assert.equal(type.namespace,name)
const path = root+'/delivery/environments'
const created = await api(path,'POST',{type_id:type.id,note:'isolated'},201)
const obj = get('namespace',name)
assert.equal(obj.metadata.labels['rock.dev/creation-operation'],created.operation_id)
// If a later assertion fails, the isolated server will be uninstalled. Clean
// only our original fixture by UID; never delete a replacement by name.
process.on('exit', code => {
  if (code && obj.metadata.uid && /^drill-[a-f0-9]{8}-dev$/.test(name)) {
    execFileSync('kubectl',['delete','--raw','/api/v1/namespaces/'+name,'-f','-'], {
      input: JSON.stringify({kind:'DeleteOptions',apiVersion:'v1',preconditions:{uid:obj.metadata.uid}})
    })
  }
})
const catalogue = await api(root+'/delivery')
const env = catalogue.environments.find(e=>e.id===created.id)
assert.equal(env.status,'active')
const target = catalogue.targets.find(t=>t.environment_id===env.id)
assert.equal(target.namespace,name)
assert.ok((await api(root+'/resources/namespaces')).includes(name))
await api(path,'POST',{type_id:type.id},409)
await api('/admin/teams/'+team+'/environment-types','PUT',{type_ids:[]})
await api('/admin/environment-types/'+custom.id,'DELETE',{expected_version:custom.version},409)
const revised = (await api('/admin/environment-types')).types.find(t=>t.id===custom.id)
await api('/admin/environment-types/'+custom.id,'DELETE',{expected_version:revised.version})
// Zero replicas: never pull a test image or execute a workload.
kubectl('create','deployment','tag-check','-n',name,'--replicas=0','--image=example.invalid/drill:v1')
const preview = await api(root+'/discovery/targets/'+target.id+'?read_only=true')
assert.equal(preview.namespace_uid,obj.metadata.uid)
assert.equal(preview.deployments[0].name,'tag-check')
const edit = root+'/resources/namespaces/'+name+'/deployments/tag-check/'+preview.deployments[0].uid
const live = await api(edit+'/edit')
const image = live.sections.find(s=>s.key.startsWith('image:'))
const change = {resourceVersion:live.resourceVersion,changes:[{section:image.key,values:{image:'example.invalid/drill:v2'}}]}
const checked = await api(edit+'/changes/preflight','POST',change)
assert.equal(checked.image_identity_risk,true)
change.plan_id = checked.plan_id
await api(edit+'/changes/apply','POST',change,409)
await api(edit+'/changes/apply','POST',{...change,acknowledge_image_identity:true})
assert.equal(get('deployment','tag-check','-n',name).spec.template.spec.containers[0].image,'example.invalid/drill:v2')
console.log('PASS: SA discovery, IMAGE_TAG preflight, refused without confirmation, applied once')
await api(path+'/'+env.id,'DELETE',{expected_version:env.version,confirm_name:env.name})
assert.equal(get('namespace',name).metadata.uid,obj.metadata.uid)
assert.ok(!(await api(root+'/resources/namespaces')).includes(name))
const reclaim = async () => (await api('/admin/reclaims?team_id='+team)).reclaims.find(r=>r.uid===obj.metadata.uid)
const row = await reclaim()
assert.equal(row.status,'pending')
const prefix = '/admin/reclaims/'+row.id
// Simulate the cluster operator providing list access only in this drill namespace.
const resources = kubectl('api-resources','--namespaced','--verbs=list','-o','name').split(/\s+/).filter(r=>!r.endsWith('.metrics.k8s.io'))
kubectl('create','role','inventory','-n',name,'--verb=list','--resource='+resources.join(','))
kubectl('create','rolebinding','inventory','-n',name,'--role=inventory','--serviceaccount='+ns+':rock-server')
await delay(1200)
const plan = await api(prefix+'/preflight','POST',{})
assert.equal(plan.name,name)
assert.equal(plan.pvc_risk,false)
await api(prefix+'/confirm','POST',{plan_id:plan.plan_id,confirm_name:name},202)
for (let n=0;n<45 && (await reclaim()).status==='reclaiming';n++) await delay(1000)
assert.equal((await reclaim()).status,'completed')
assert.equal(kubectl('get','ns',name,'--ignore-not-found','-o','name'),'')
console.log('PASS: team type, namespace UID, duplicate conflict, retire, inventory and reclaim',name)
