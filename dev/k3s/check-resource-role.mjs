// Invoked only for a freshly registered account in the drill's disposable database.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const [base, actor, other, role] = process.argv.slice(2)
const {ROCK_DRILL_NAMESPACE:ns, ROCK_DRILL_TEAM:team, ROCK_DRILL_ORIGIN:origin, ROCK_DRILL_POD_UID:uid} = process.env
assert.match(ns, /^rock-helm-drill-[a-z0-9]{5}$/)
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
const login = await fetch(base + '/v1/auth/login', {
  method:'POST', redirect:'error', signal:AbortSignal.timeout(10000),
  headers:{origin, 'X-Rock-CSRF':'1', 'Content-Type':'application/json'},
  body:JSON.stringify({email:`${ns}@example.com`, password:readFileSync(0, 'utf8')}),
})
assert.equal(login.status, 200)
const cookie = login.headers.get('set-cookie').split(';')[0]
async function read(path, status = 200, active = team) {
  const response = await fetch(base + path, {redirect:'error', signal:AbortSignal.timeout(20000),
    headers:{cookie, 'X-Active-Team-Id':active}})
  assert.equal(response.status, status, `${role}: ${path}`)
  const body = await response.json()
  if (status !== 200) assert.ok(!body.data && body.error && !JSON.stringify(body).includes('rock-drill-'))
  return body.data
}
const me = await read('/v1/me')
assert.equal(me.id, actor)
assert.equal(me.platform_admin, false)
const teams = await read('/v1/me/teams')
const membership = teams.find(t => t.team_id === team)
const root = id => `/v1/teams/${id}/resources/namespaces`
if (process.env.ROCK_DRILL_GRANTS === '1') {
  await read('/v1/admin/namespace-grants',403)
  await read('/v1/admin/namespaces',403)
  await read(`/v1/teams/${team}/namespace-grants`,role === 'admin' ? 200 : 403)
}
const pods = `/${ns}/pods`
if (process.env.ROCK_DRILL_WORKSPACE === '1') {
  const events = `/${ns}/events`
  await read(root(other) + events, 403, other)
  const data = await read(root(team) + events, role === 'revoked' ? 403 : 200)
  if (data) assert.ok(data.items.some(e => e.object.uid === uid && e.reason === 'Started'))
}
assert.ok(teams.some(t => t.team_id === other))
assert.deepEqual(await read(root(other), 200, other), [])
await read(root(other) + pods, 403, other)
if (role === 'revoked') {
  assert.ok(!membership)
  await read(root(team) + pods, 403)
  console.log('Resources: revoked membership denied')
} else {
  assert.deepEqual(membership.roles, [role])
  assert.deepEqual(await read(root(team)), [ns])
  await read(root(team) + pods, 400, other)
  await read(`${root(team)}/${ns}-denied/pods`, 403)
  const {items} = await read(root(team) + pods)
  const pod = items.find(item => item.uid === uid)
  assert.ok(pod?.name.startsWith('rock-fault-'))
  const path = `${pods}/${pod.name}/${uid}/logs/demo`
  const fixed = process.env.ROCK_DRILL_ROLE_ACCESS === '1'
  const logs = await read(root(team) + path, fixed || role !== 'viewer' ? 200 : 403)
  if (fixed || role !== 'viewer') assert.ok(logs.logs.includes('rock-drill-recovered'))
  const endpoint = `${root(team)}/${ns}`
  if (process.env.ROCK_DRILL_EDITS==='1') {
    const allowed=role==='admin'||role==='developer'
    const item=(await read(`${endpoint}/services`)).items.find(i=>i.name==='drill-service')
    const path=`${endpoint}/services/drill-service/${item.uid}`
    if (process.env.ROCK_DRILL_OVERWRITE==='1') {
      let history
      for (let attempt=0;attempt<20;attempt++) {
        history=await read(`${path}/history`)
        if (history.versions[0]?.diverged) break
        await new Promise(resolve=>setTimeout(resolve,250))
      }
      assert.deepEqual(history.versions[0]?.diverged,['port:0/targetPort'])
      assert.deepEqual(history.versions[1]?.edit?.managers,['Helm'])
      assert.ok(history.versions[1].edit.actor)
      assert.ok(!history.comparison_incomplete)
      assert.equal(item.ports[0].target_port,'9080')
      console.log(`History: ${role} saw Rock change and external overwrite`)
    }
    const live=await read(`${path}/edit`,allowed?200:403)
    const response=await fetch(`${base}${path}/changes/preflight`,{
      method:'POST',redirect:'error',signal:AbortSignal.timeout(30000),
      headers:{cookie,origin,'X-Active-Team-Id':team,'X-Rock-CSRF':'1','Content-Type':'application/json'},
      body:JSON.stringify({resourceVersion:live?.resourceVersion||'1',section:'port:0',values:{targetPort:'9090'}}),
    })
    assert.equal(response.status,allowed?200:403,`${role}: edit preflight`)
  }
  if (fixed) {
    let fields = false
    for (const [kind, name] of [['configmaps','drill-config'],['secrets','drill-secret']]) {
      const status = role === 'viewer' || (fields && role==='release_manager' && kind==='secrets') ? 403 : 200
      const list = await read(`${endpoint}/${kind}`, status)
      const item = list?.items.find(item => item.name === name)
      if (status === 200) assert.ok(item?.uid)
      const view = await read(`${endpoint}/${kind}/${name}/${item?.uid || uid}/yaml`, status)
      if (process.env.ROCK_DRILL_HISTORY==='1') {
        const history=await read(`${endpoint}/${kind}/${name}/${item?.uid || uid}/history`,status)
        if (status===200) assert.equal(history.versions.length,kind==='secrets'?2:10)
      }
      if (status === 200) {
        assert.ok(view.yaml.includes(name))
        assert.ok(!JSON.stringify(list).includes('private-drill-'))
        if (kind==='configmaps') fields = view.yaml.includes('private-drill-config-value')
        if (fields && kind==='secrets') {
          assert.ok(view.yaml.includes('private-drill-secret-key') && view.yaml.includes('[redacted]'))
          assert.ok(!view.yaml.includes('private-drill-secret-value') && !view.yaml.includes(Buffer.from('private-drill-secret-value').toString('base64')))
        }
        if (!fields) assert.ok(!view.yaml.includes('private-drill-'))
      } else {
        await read(`${endpoint}/${kind}/${name}/${uid}/details`,403)
      }
    }
  }
  if (process.env.ROCK_DRILL_ROLE_CREATE === '1') {
    const allowed = role === 'admin' || role === 'developer'
    const documents = [{apiVersion:'v1',kind:'ConfigMap',metadata:{name:`role-${role.replace('_','-')}`}}]
    async function submit(action, plan_id) {
      const response = await fetch(`${base}${endpoint}/${action}`, {
        method:'POST', redirect:'error', signal:AbortSignal.timeout(30000),
        headers:{cookie,origin,'X-Active-Team-Id':team,'X-Rock-CSRF':'1','Content-Type':'application/json'},
        body:JSON.stringify({documents, plan_id}),
      })
      assert.equal(response.status, allowed ? 200 : 403, `${role}: ${action}`)
      return (await response.json()).data
    }
    const plan = await submit('preflight')
    if (allowed) assert.ok(plan?.plan_id)
    const result = await submit('create', allowed ? plan.plan_id : uid)
    if (allowed) assert.equal(result.items[0].status, 'created')
    console.log(`Resources: ${role} configmaps=${role !== 'viewer'} create=${allowed}`)
  }
}
