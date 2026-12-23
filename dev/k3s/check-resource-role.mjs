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
  const logs = await read(root(team) + path, role === 'viewer' ? 403 : 200)
  if (role !== 'viewer') assert.ok(logs.logs.includes('rock-drill-recovered'))
}
