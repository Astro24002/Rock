// Only the disposable Helm drill uses this non-interactive login fixture.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

export async function provisionTeam(base, email, password, platformOnly) {
  const headers = {origin:process.env.ROCK_DRILL_ORIGIN, 'X-Rock-CSRF':'1', 'Content-Type':'application/json'}
  async function api(path, body, expected = 200) {
    const response = await fetch(base + '/v1/' + path, {method:body ? 'POST' : 'GET', redirect:'error',
      signal:AbortSignal.timeout(10000), headers:{...headers,'Idempotency-Key':`first-login-${path.replaceAll('/', '-')}`},body:JSON.stringify(body)})
    assert.equal(response.status, expected, path)
    if (path === 'auth/login') headers.cookie = response.headers.get('set-cookie').split(';')[0]
    return (await response.json()).data
  }
  await api('auth/login', {email, password})
  const memberships = await api('me/teams')
  if (platformOnly) assert.deepEqual(memberships, [])
  if (memberships.length && !(process.env.ROCK_DRILL_RESOURCES === '1' && memberships.some(t => t.platform))) return
  const me = await api('me')
  assert.equal(me.platform_admin, true)
  if (!memberships.length) assert.equal((await api('admin/overview')).teams, 0)
  await api('teams',{slug:'drill-business',name:'Drill business'})
  const team = (await api('admin/teams')).find(t => t.slug === 'drill-business')
  assert.deepEqual(await api('me/teams'), memberships)
  headers['X-Active-Team-Id'] = team.id
  await api(`teams/${team.id}/projects`, undefined, 403)
  delete headers['X-Active-Team-Id']
  await api(`teams/${team.id}/memberships`,{user_id:me.id,role:'admin'})
  const business = (await api('me/teams')).find(t => t.team_id === team.id)
  assert.equal(business.role, 'admin')
  if (!memberships.length) assert.equal(business.is_default, true)
  console.log('Platform: team creation grants no business access until explicit membership')
}

if (import.meta.main) {
  assert.equal(process.env.ROCK_DRILL_FIXTURE, '1')
  await provisionTeam(process.argv[2], process.env.ROCK_DRILL_LOGIN, readFileSync(0,'utf8'), true)
}
