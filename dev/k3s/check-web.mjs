// Only run against the disposable database created by drill-helm.sh.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'

const [base, mode] = process.argv.slice(2)
const password = readFileSync(0, 'utf8')
const username = process.env.ROCK_DRILL_LOGIN || 'admin@example.com'
const teamID = process.env.ROCK_DRILL_TEAM || '22222222-2222-4222-8222-222222222222'
const origin = process.env.ROCK_DRILL_ORIGIN || 'http://127.0.0.1:8090'
const tls = origin.startsWith('https://')
const resourceDrill = process.env.ROCK_DRILL_RESOURCES === '1'
const expectedSchema = Number(process.env.ROCK_DRILL_SCHEMA)
const nativeNS = resourceDrill && process.env.ROCK_DRILL_NAMESPACE
const compareWeb = mode === 'server' && process.env.ROCK_DRILL_COMPARE_WEB === '1'
const web = 'backend/internal/controlplane/web'
const entries = compareWeb ? JSON.parse(readFileSync(`${web}/dist/routes.json`)) : []
function compare(path, content) {
  const hash = bytes => createHash('sha256').update(bytes).digest('hex')
  assert.equal(hash(content), hash(readFileSync(`${web}/${path}`)), `embedded ${path}`)
}
const routes = `/ /login /register /workbench /releases /applications /runtime /artifacts
  /team/artifacts /team/workflows /team/environments /admin /admin/users
  /admin/teams /admin/settings /team/overview /team/members /team/credentials /projects
  /projects/detail?team=22222222-2222-4222-8222-222222222222&project=test /workspaces
  /environments /settings/models /settings/credentials /settings/ssh-keys /settings/identity
  /system/status /system/commands /system/requests /observability /team/discovery`.split(/\s+/)
if ([66,67,68,69,71].includes(expectedSchema)) routes.push('/admin/registries')
if (expectedSchema === 66) routes.push('/admin/artifacts')
const resources = new Set()
let platformWorkspace = false
async function request(path, status, opts = {}) {
  const r = await fetch(base + path, {redirect:'error', signal:AbortSignal.timeout(10000), ...opts})
  assert.equal(r.status, status, `${mode}: ${path} returned ${r.status}, expected ${status}`)
  return r
}
for (const path of routes) {
  const r = await request(path, 200)
  assert.match(r.headers.get('content-type'), /^text\/html/)
  assert.equal(r.headers.get('cache-control'), 'no-store')
  assert.equal(r.headers.get('x-content-type-options'), 'nosniff')
  assert.equal(r.headers.get('referrer-policy'), 'no-referrer')
  assert.match(r.headers.get('content-security-policy'), /script-src 'self';.*frame-ancestors 'none'/)
  const html = await r.text()
  if (path === '/admin') {
    const namespaceMount = html.includes('id="platform-namespaces"')
    if (namespaceMount) routes.push('/admin/namespaces')
    if (html.includes('id="environment-reclaims"')) {
      routes.push('/admin/environment-types','/admin/reclaims','/admin/users/detail','/admin/audit','/team/audit')
      if (!namespaceMount) await request('/admin/namespaces',404)
      for (const retired of ['/runtime/headlamp','/headlamp/','/team/deployments']) await request(retired,404)
    } else routes.push('/team/deployments')
  }
  if (path === '/admin/namespaces') assert.ok(html.includes('id="platform-namespaces"'))
  // Older chart revisions in upgrade and rollback drills still use the tabbed admin page.
  if (path === '/admin' && html.includes('id="platform-overview"')) {
    platformWorkspace = true
    routes.push('/admin/status')
  }
  if (compareWeb) {
    const entry = entries.find(e => e.path === path.split('?')[0])?.entry
    compare({identity:'dist/index.html', console:'dist/console.html', legacy:'assets/index.html'}[entry], html)
  }
  if (['/', '/login', '/register'].includes(path)) assert.doesNotMatch(html, /class="app-shell"/)
  for (const [, url] of html.matchAll(/(?:src|href)="(\/[^"?]+\.(?:js|css))(?:\?[^" ]*)?"/g)) resources.add(url)
}
assert.ok(resources.size > 0)
for (const path of resources) {
  const r = await request(path, 200)
  assert.match(r.headers.get('content-type'), path.endsWith('.js') ? /javascript/ : /text\/css/)
  const content = await r.text()
  assert.ok(content.length)
  if (compareWeb) compare((path.startsWith('/assets/') ? 'dist' : 'assets') + path, content)
}
if ([67,68,69,71].includes(expectedSchema)) await request('/admin/artifacts', 404)
for (const path of ['/unknown', '/v1/unknown', '/assets/missing.js', '/missing.js']) {
  assert.doesNotMatch(await (await request(path, 404)).text(), /<!doctype html>/i)
}
for (const path of ['/readyz','/healthz']) await (await request(path, 200)).text()
await request('/v1/me', 401)
const headers = {origin, 'X-Rock-CSRF':'1', 'content-type':'application/json'}
if (process.env.ROCK_DRILL_PRIVATE_HTTP === '1') {
  for (const rejected of [{...headers, origin:'http://10.0.0.1:31888'}, {...headers, origin:'http://10.0.0.2:31887'}]) {
    const r = await request('/v1/auth/login', 403, {method:'POST', headers:rejected, body:'{}'})
    assert.equal((await r.json()).error.code, 'INVALID_ORIGIN')
  }
  await request('/v1/auth/login', 403, {method:'POST', headers:{origin}, body:'{}'})
}
const login = await request('/v1/auth/login', 200, {method:'POST', headers, body:JSON.stringify({email:username,password})})
const session = login.headers.get('set-cookie') || ''
assert.ok(session.startsWith('rock_session=') && session.includes('HttpOnly') && session.includes('SameSite=Strict'), 'session cookie policy')
assert.equal(session.includes('; Secure'), tls, 'Secure cookie flag')
const cookie = session.split(';')[0]
const me = (await (await request('/v1/me', 200, {headers:{cookie}})).json()).data
assert.equal(me.email, username === 'admin' ? 'admin@rock.invalid' : username)
const memberships = (await (await request('/v1/me/teams', 200, {headers:{cookie}})).json()).data
assert.ok(memberships.some(t => t.team_id === teamID))
const managed = memberships.some(t => t.is_default)
const r5Schema = [64,65,66,67,68,69,71].includes(expectedSchema)
if (r5Schema) assert.ok(routes.includes('/admin/reclaims'), 'Expected R5 admin routes')
if (routes.includes('/admin/reclaims')) {
  const get = async (path, code=200) => (await (await request('/v1/'+path,code,{headers:{cookie}})).json()).data
  const status = await get('admin/status')
  assert.ok(r5Schema, 'Missing or unsupported R5 drill schema')
  assert.equal(status.schema_version,expectedSchema)
  assert.equal(status.checks.find(check=>check.name==='database').state,'ok')
  const tasks = await get('admin/status/tasks')
  assert.ok(tasks.items.length)
  await get('admin/status/logs/other',422)
  const restricted = process.env.ROCK_DRILL_NO_RBAC === '1'
  const batch = await get('admin/status/logs/server?tailLines=200',restricted?503:200)
  if (!restricted) assert.equal(typeof batch.logs,'string')
  if (process.env.ROCK_DRILL_MARIADB_DIGEST && !restricted) {
    for (const c of ['wait-database','migrate']) await get('admin/status/logs/'+c+'?tailLines=200')
  }
  await get('admin/status/permissions')
  await get('admin/audit')
  await get('admin/logins')
  await get('admin/settings/general')
  await get('me/sessions')
  assert.equal(me.headlamp,undefined)
  console.log('Platform: schema, tasks, logs, permissions, audit, settings and sessions OK')
}
// Submit the identical command on every revision, including the restored old server.
const replay = await request('/v1/teams', 200, {method:'POST',
  headers:{...headers, cookie, 'Idempotency-Key':'helm-drill-replay'},
  body:JSON.stringify({slug:'drill-replay', name:'Helm-drill'})})
const operation = (await replay.json()).data.operation_id
assert.match(operation, /^[0-9a-f-]{36}$/)
if (process.env.ROCK_DRILL_OPERATION) assert.equal(operation, process.env.ROCK_DRILL_OPERATION)
if (process.env.ROCK_DRILL_HEADLAMP === '1' || resourceDrill) {
  const team = `/v1/teams/${teamID}`
  const scoped = {...headers,cookie,'X-Active-Team-Id':teamID}
  async function read(path) {
    return (await (await request(team + path, 200, {headers:scoped})).json()).data
  }
  async function create(path, data) {
    return (await request(team + path, 200, {method:'POST',
      headers:{...scoped,'Idempotency-Key':'helm-drill-' + path.slice(1)},
      body:JSON.stringify(data)})).json()
  }
  if (!process.env.ROCK_DRILL_OPERATION) {
    await create('/projects', {name:'Drill',repository_url:'https://example.invalid/drill/app.git',default_branch:'main'})
    const [project] = await read('/projects')
    await create('/applications', {name:'Drill',slug:'drill',components:[{
      id:'33333333-3333-4333-8333-333333333333',key:'demo',project_id:project.id,template:{version:1,port:8080}
    }]})
  }
  const [project] = await read('/projects')
  const [app] = (await read('/applications')).items
  const saved = await read(`/applications/${app.id}?version=1`)
  assert.equal(saved.components[0].project_id,project.id)
  assert.equal(saved.components[0].template.port,8080)
  assert.equal(saved.slug,'drill')
  assert.equal(app.version,1)
  console.log(`Delivery: project ${project.id}, application ${app.id} version 1`)
}
// A nonexistent route cannot cause a write, even on versions without a global limit.
await request('/v1/unknown', mode === 'legacy-direct' ? 404 : 413, {method:'POST',body:'x'.repeat(4*1024*1024+1)})
console.log(`${mode}: ${routes.length} pages, ${resources.size} resources, headers, 404s, health, session, team and body limit OK`)

if (mode === 'server' && process.env.ROCK_PLAYWRIGHT_MODULE) {
  const { createRequire } = await import('node:module')
  const { chromium } = createRequire(import.meta.url)(process.env.ROCK_PLAYWRIGHT_MODULE)
  const args = process.env.ROCK_DRILL_PRIVATE_HTTP === '1'
    ? [`--proxy-server=http://127.0.0.1:${process.env.ROCK_DRILL_PORT || 18097}`]
    : ['--no-proxy-server']
  if (tls) {
    assert.ok(process.env.ROCK_DRILL_SPKI)
    args.push(`--host-resolver-rules=MAP ${new URL(origin).hostname}:443 127.0.0.1:${process.env.ROCK_DRILL_PORT || 18097}`,
      `--ignore-certificate-errors-spki-list=${process.env.ROCK_DRILL_SPKI}`)
  }
  const browser = await chromium.launch({args})
  try {
    const context = await browser.newContext({ viewport: {width: 1366, height: 768} })
    const page = await context.newPage()
    page.setDefaultTimeout(20000)
    const failures = []
    const proxyAttempt = url => {
      if (nativeNS && /^\/headlamp(?:\/|$)/.test(new URL(url).pathname)) failures.push('Headlamp traffic')
    }
    page.context().on('request', req => proxyAttempt(req.url()))
    page.on('websocket', socket => proxyAttempt(socket.url()))
    page.on('pageerror', error => failures.push(error.name))
    page.on('requestfailed', req => console.error(new URL(req.url()).pathname, req.failure()?.errorText))
    async function submitAuth(path, expected) {
      const result = page.waitForResponse(r => r.url() === `${origin}/v1/auth/${path}` && r.request().method() === 'POST')
      await page.click('#login-submit')
      const response = await result
      if (response.status() !== expected) {
        const code = (await response.json().catch(() => null))?.error?.code
        assert.fail(`${path} returned ${response.status()}: ${code || 'unknown error'}`)
      }
    }
    const roleFixture = nativeNS && process.env.ROCK_DRILL_OLD_UID && !process.env.ROCK_DRILL_REVOKED
    await page.goto(`${origin}/register`)
    if (managed) {
      await request('/v1/auth/register', 403, {method:'POST',headers,body:'{}'})
      if (roleFixture) {
        const teams = (await (await request('/v1/admin/teams',200,{headers:{cookie}})).json()).data
        const other = teams.find(t => t.slug === 'drill-replay')
        await request('/v1/admin/users',200,{method:'POST',headers:{...headers,cookie,'Idempotency-Key':'drill-role-user'},
          body:JSON.stringify({email:`${nativeNS}@example.com`,display_name:'Rock drill',password,team_id:other.id,role:'viewer'})})
      }
    } else {
      // Released baselines still have a registration page.
      await page.fill('#register-name', 'Rock drill')
      await page.fill('#register-email', roleFixture ? `${nativeNS}@example.com` : `drill-${Date.now()}@example.com`)
      await page.fill('#register-password', password)
      await page.fill('#register-confirm', password)
      await submitAuth('register', 201)
    }
    await page.waitForURL(`${origin}/login`)
    if (managed) assert.equal(await page.locator('[href="/register"]').count(),0)
    assert.equal(await page.locator('.app-shell,.sidebar,.topbar').count(), 0)
    assert.equal(await page.locator('#login-password').getAttribute('autocomplete'), 'current-password')
    await page.fill('#login-email', username)
    await page.fill('#login-password', password)
    await submitAuth('login', 200)
    await page.waitForURL(`${origin}/workbench`)
    await page.locator('#account-display-name').waitFor()
    if ((username === 'admin' || process.env.ROCK_DRILL_FIXTURE === '1') && !nativeNS) {
      let calls = 0
      page.on('request', req => { if (new URL(req.url()).pathname.startsWith('/headlamp/')) calls++ })
      if (me.native_resources) {
        await page.getByRole('link', {name:'资源管理'}).click()
        const chooser = page.locator('.wb-chooser .wb-choice').first()
        await chooser.or(page.locator('.resource-grants')).first().waitFor()
        if (await chooser.isVisible()) await chooser.click()
        await page.getByText(/当前团队暂无已授权的 Namespace/).waitFor()
      }
      if (me.headlamp) {
        assert.ok(me.headlamp && me.headlamp_unconfigured)
        await page.getByRole('link', {name:'Headlamp'}).click()
        await page.getByText(/未配置集群 Token/).waitFor()
      }
      assert.equal(await page.locator('iframe').count(), 0)
      assert.equal(calls, 0)
      await request('/headlamp/', 404, {headers:{cookie}})
    }
    const auth = (await page.context().cookies(origin)).find(c => c.name === 'rock_session')
    assert.ok(auth && auth.httpOnly && auth.sameSite === 'Strict' && auth.secure === tls)
    if (platformWorkspace && me.platform_admin) {
      await request('/v1/admin/overview', 401)
      const overview = (await (await request('/v1/admin/overview', 200, {headers:{cookie}})).json()).data
      assert.ok(overview.users >= 1 && overview.teams >= 1)
      const platform = await context.newPage()
      try {
        await platform.goto(origin + '/admin')
        await platform.locator('#overview-update').filter({hasText:'更新于'}).waitFor()
        assert.equal(await platform.locator('#team-switch-trigger').isVisible(), false)
        const counters = ['users','teams','projects','applications','environments']
        if (await platform.locator('#delivery-activity').count()) counters.push('builds_succeeded_24h','builds_failed_24h','deployments_succeeded_24h','deployments_failed_24h')
        for (const name of counters) {
          assert.equal(Number((await platform.locator('[data-count="'+name+'"]').textContent()).replaceAll(',','')), overview[name])
        }
        await platform.locator('#platform-navigation a[href="/admin/status"]').click()
        await platform.locator('#admin-ready-status').filter({hasText:'就绪'}).waitFor()
        console.log('Platform: authenticated overview, counts and health OK')
      } finally { await platform.close() }
    }
    if (nativeNS) {
      if (process.env.ROCK_DRILL_ASSIGN === '1') {
        assert.match(nativeNS, /^rock-helm-drill-[a-z0-9]{5}$/)
        await page.goto(`${origin}/admin/namespaces`)
        await page.fill('#ns-search input', nativeNS)
        await page.click('#ns-search [type=submit]')
        await page.selectOption('#ns-list select', teamID)
        if (process.env.ROCK_DRILL_ROLE_ACCESS === '1') {
          assert.equal(await page.locator('#ns-list input[type=checkbox]').count(), 0)
        } else {
          await page.check('#ns-list [name=logs]')
          await page.check('#ns-list [name=secret_metadata]')
        }
        await page.click('#ns-list [data-save]')
        await page.locator('#ns-status').filter({hasText:'已保存'}).waitFor()
        console.log('Namespace assigned in Rock with get-only Kubernetes discovery')
        if (process.env.ROCK_DRILL_CREATE === '1') {
          const endpoint = `${origin}/v1/teams/${teamID}/resources/namespaces/${nativeNS}`
          const headers = {'X-Active-Team-Id':teamID, 'X-Rock-CSRF':'1', origin}
          const docs = [{apiVersion:'v1',kind:'ConfigMap',metadata:{name:'rock-create-demo'},data:{message:'original'}},
            {apiVersion:'v1',kind:'Service',metadata:{name:'rock-create-demo'},spec:{ports:[{port:80}]}}]
          await page.goto(`${origin}/runtime/resources?team=${teamID}&namespace=${nativeNS}`)
          await page.getByRole('button',{name:'新增资源'}).click()
          const create = page.getByRole('button',{name:/^(创建资源|确认创建)$/})
          const verify = async () => {
            assert.ok(await create.isDisabled())
            const response = page.waitForResponse(r => r.url() === `${endpoint}/preflight`)
            await page.getByRole('button',{name:'预检查',exact:true}).click()
            const result = (await (await response).json()).data
            assert.ok(result?.plan_id,JSON.stringify(result?.items))
            await page.getByText(/5(?: 分钟|m )内有效/).waitFor()
            if (result.preview) await page.getByLabel('待提交清单').waitFor()
            return result
          }
          const select = page.getByRole('combobox',{name:'资源类型'})
          await select.waitFor()
          if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/deployment-form.png`})
          const kinds = await select.locator('option').evaluateAll(options => options.map(o=>o.value))
          assert.equal(kinds.length,10)
          for (const kind of kinds) {
            await select.selectOption(kind)
            assert.equal(await select.inputValue(),kind)
            if (kind === 'Ingress' && await page.getByRole('combobox',{name:'后端服务'}).count()) {
              await page.getByLabel('资源名称').fill('rock.check')
              await page.getByLabel('域名').fill('demo.example.invalid')
              await page.getByLabel('Ingress Class').fill(`missing-${nativeNS}`)
              await page.getByRole('combobox',{name:'后端服务'}).click()
              await page.getByRole('option',{name:'drill-service',exact:true}).click()
              await page.getByRole('combobox',{name:'服务端口'}).click()
              await page.getByRole('option',{name:'8080',exact:true}).click()
              page.once('dialog',dialog => dialog.accept())
            }
            await verify()
          }
          await select.selectOption('ConfigMap')
          await page.getByLabel('资源名称').fill('rock-form-demo')
          await page.getByLabel('配置项值 1').fill('form')
          await verify()
          await create.click()
          await page.getByText('已创建',{exact:true}).waitFor()
          await page.getByRole('button',{name:'JSON',exact:true}).click()
          await page.getByLabel('资源清单').fill(JSON.stringify({...docs[0],metadata:{name:'rock-json-demo'},data:{message:'json'}}))
          const jsonPlan = await verify()
          await create.click()
          await page.getByText('已创建',{exact:true}).waitFor()
          assert.equal((await page.request.post(`${endpoint}/create`,{headers,data:{documents:docs}})).status(),400)
          if (jsonPlan.preview) {
            const draft = {apiVersion:'networking.k8s.io/v1',kind:'Ingress',metadata:{name:'drill-normalize',namespace:nativeNS,resourceVersion:'123'},
              spec:{ingressClassName:'higress-community',rules:[{host:'demo.example.invalid',http:{paths:[{path:'/push',pathType:'Prefix',
                backend:{service:{name:'drill-service',port:{number:8080}}}}]}}],tls:[{hosts:['demo.example.invalid'],secretName:'demo-tls'}]},
              status:{loadBalancer:{ingress:[{ip:'192.0.2.1'}]}}}
            await page.getByLabel('资源清单').fill(JSON.stringify(draft))
            await page.getByRole('button',{name:'YAML',exact:true}).click()
            await verify()
            const review = page.getByLabel('待提交清单')
            assert.match(await review.innerText(),/已移除.*status.*metadata.resourceVersion/)
            const yaml = await review.locator('pre').innerText()
            assert.doesNotMatch(yaml,/resourceVersion|status:|192\.0\.2\.1/)
            assert.match(yaml,/path: \/push/)
            assert.match(yaml,/secretName: demo-tls/)
            assert.ok(await page.getByRole('button',{name:'确认创建'}).isEnabled())
            console.log('Ingress: normalized YAML review and real cluster dry run passed, no create requested')
          }
          console.log('Creation: ten Form templates passed dry run, Form and JSON writes checked, no-plan request rejected')
          await page.getByLabel('资源文件').setInputFiles({name:'batch.json',mimeType:'application/json',buffer:Buffer.from(JSON.stringify(docs))})
          await page.getByRole('button',{name:'YAML',exact:true}).click()
          const preflight = page.waitForResponse(r => r.url() === `${endpoint}/preflight`)
          await page.getByRole('button',{name:'预检查',exact:true}).click()
          const plan = (await (await preflight).json()).data
          assert.ok(plan?.plan_id, JSON.stringify(plan?.items.map(item => item.message)))
          const list = async () => (await (await page.request.get(`${endpoint}/configmaps`,{headers})).json()).data.items
          assert.ok(!(await list()).some(r => r.name === 'rock-create-demo'))
          if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/create.png`})
          const submit = documents => page.request.post(`${endpoint}/create`,{headers,data:{documents,plan_id:plan.plan_id}})
          assert.equal((await submit(docs.slice(1))).status(),409)
          await create.click()
          await page.getByText('已创建',{exact:true}).nth(1).waitFor()
          assert.equal((await submit(docs)).status(),409)
          assert.ok((await list()).some(r => r.name === 'rock-create-demo'))
          const again = await page.request.post(`${endpoint}/preflight`,{headers,data:{documents:docs}})
          const duplicate = (await again.json()).data
          assert.ok(!duplicate.plan_id && duplicate.items.every(i => i.status === 'failed'))
          await page.getByRole('button',{name:'查看资源'}).first().click()
          await page.locator('.workload-row.expanded, .workload-detail .resource-title').filter({hasText:'rock-create-demo'}).waitFor()
          console.log('Creation: JSON import, YAML, dry run, two objects, changed and reused plans rejected, duplicate denied, UID located')
        }
      }
      const { checkResources } = await import('./check-resources.mjs')
      await checkResources(page, me, origin, teamID, nativeNS)
    }
    await page.click('.side-link[href="/projects"]')
    await page.reload()
    await page.locator('#account-display-name').waitFor()
    assert.deepEqual(failures, [])
    console.log('Browser: account policy, login, legacy console and refresh OK')
  } finally {
    await browser.close()
  }
}
