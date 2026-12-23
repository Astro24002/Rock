// After make frontend-build. No Rock, Headlamp or cluster required.
const {test} = require('node:test')
const assert = require('node:assert/strict')
const {createServer} = require('node:http')
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright')
const routes = require('./dist/routes.json')

function assets(route, path) {
  const entry = routes.find(p => p.path === path)?.entry
  const file = {identity:'/index.html', console:'/console.html', legacy:'/index.html'}[entry] || path
  const dir = entry === 'console' || entry === 'identity' || path.startsWith('/assets/')
    ? '/dist' : '/../backend/internal/controlplane/web/assets'
  return route.fulfill({path:__dirname + dir + file, headers:{'Content-Security-Policy':"default-src 'self'"}})
}

test('native workspace uses scoped lists, event UIDs and observed delivery links', async t => {
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:'http://rock.test'})
  const errors = [], reads = []
  page.setDefaultTimeout(5000)
  page.on('pageerror', err => errors.push(err.message))
  const teams = [{team_id:'a', name:'A', role:'admin'}, {team_id:'b', name:'B', role:'viewer'}]
  const at = '2026-12-23T00:00:00Z'
  const pod = {name:'api-7d8', uid:'current', status:'Running', created:at, ready:1, desired:1, restarts:0,
    containers:[{name:'api', image:'local/api:test', image_id:'observed-image', ready:true, restarts:0}]}
  const events = ['current','old'].map((uid, i) => ({uid:'event-'+i, object:{uid, kind:'pods', name:pod.name},
    at, count:1, type:i ? 'Warning' : 'Normal', reason:i ? 'BackOff' : 'Started'}))
  let release, denied = false, topology = 0, grants = ['dev','qa']
  const delay = new Promise(resolve => {release = resolve})
  await page.route('**/*', async route => {
    const {pathname:path,search} = new URL(route.request().url())
    const data = data => route.fulfill({json:{data}})
    if (path === '/v1/me') return data({id:'tester',display_name:'Test',headlamp:true})
    if (path === '/v1/me/teams') return data(teams)
    if (!path.includes('/resources/')) return path.startsWith('/v1/') || path.endsWith('z') ? data([]) : assets(route, path)
    const [,team,ns,kind] = path.match(/^\/v1\/teams\/(.)\/resources\/namespaces(?:\/([^/]+)\/(.+))?$/)
    assert.equal(search, '')
    assert.equal(route.request().headers()['x-active-team-id'], team)
    if (!ns) return data(team === 'a' ? grants : [])
    reads.push(`${ns}/${kind}`)
    if (kind === 'jobs') await delay
    if (kind === 'secrets' || (denied && kind.endsWith('/topology'))) {
      return route.fulfill({status:403,json:{error:{message:'访问已拒绝'}}})
    }
    if (kind.endsWith('/topology')) {
      topology++
      return data({nodes:[{kind:'replicasets',uid:'rs',name:'api-owner'}],applications:[
        {application:'App',application_id:'app',binding_id:'bind',version:'R1',component:'api',release_id:'r1'},
        {application:'App2',application_id:'app2',binding_id:'bind2'}]})
    }
    return data({items:kind === 'events' ? events : kind === 'pods' ? [pod] : [], observed_at:at})
  })
  const select = kind => page.locator(`[data-kind="${kind}"]`).click()
  await page.goto('/runtime/resources?team=a')
  await page.getByText(pod.name).waitFor()
  assert.deepEqual(reads, ['dev/pods'])
  assert.deepEqual(await page.locator('.resource-nav h2').allTextContents(), ['工作负载','网络','配置','存储','诊断'])
  assert.deepEqual(await page.locator('.resource-nav button').evaluateAll(nodes => nodes.map(n => n.ariaLabel)),
    ['Pods','Deployments','StatefulSets','DaemonSets','Jobs','CronJobs','Services','Ingresses','ConfigMaps','Secrets','PersistentVolumeClaims','Events'])
  for (const [width,height] of [[1280,720],[1366,768],[1440,900],[1920,1080]]) {
    await page.setViewportSize({width,height})
    for (const expanded of [true,false]) {
      assert.equal(await page.getAttribute('#nav-collapse','aria-expanded'), String(expanded))
      assert.ok(await page.evaluate(() => {
        const rect = sel => document.querySelector(sel).getBoundingClientRect()
        return rect('#sidebar').right <= rect('.resource-nav').left && rect('.resource-nav').right <= rect('.resource-content').left &&
          rect('[data-kind="events"]').bottom <= innerHeight && document.documentElement.scrollWidth <= innerWidth
      }), `${width} / ${expanded}`)
      await page.click('#nav-collapse')
    }
  }
  await select('secrets')
  await page.getByText('访问已拒绝').waitFor()
  await select('jobs')
  await page.waitForURL(/kind=jobs/)
  await select('events')
  await page.getByText('Started').waitFor()
  release()
  await page.getByLabel('事件类型').selectOption('Warning')
  await page.getByLabel('搜索事件').fill('backoff')
  await page.getByText(pod.name).click()
  await page.getByText(/已删除或重建/).waitFor()
  assert.equal(await page.locator('.workload-detail').count(), 0)
  await page.goBack()
  await page.getByText('Started').waitFor()
  await page.getByLabel('事件类型').selectOption('Normal')
  await page.getByText(pod.name).click()
  await page.getByText('observed-image').waitFor()
  assert.equal(topology, 0)
  await page.getByText('查看关联应用').click()
  await page.getByText('版本 R1').waitFor()
  assert.equal(await page.locator('.resource-binding').count(), 2)
  assert.deepEqual(await page.locator('.resource-binding').first().locator('a').evaluateAll(nodes => nodes.map(a => a.getAttribute('href'))),
    ['/applications?team=a&releases=app','/runtime?team=a&binding=bind'])
  await page.getByText('拓扑',{exact:true}).click()
  await page.getByText('ReplicaSet',{exact:true}).waitFor()
  assert.equal(topology, 1)
  await page.getByText('概览',{exact:true}).click()
  denied = true
  await page.getByLabel('刷新交付关联').click()
  await page.getByText(/交付关联查询失败/).waitFor()
  assert.equal(await page.locator('.resource-binding').count(), 0)
  await select('events')
  await page.locator('.resource-heading select').selectOption('qa')
  await page.waitForURL(/namespace=qa&kind=events/)
  await page.getByText('Started').waitFor()
  assert.equal(reads.at(-1), 'qa/events')
  grants = ['dev']
  await page.getByLabel('刷新资源管理').click()
  await page.getByText(/目标 Namespace 未授权/).waitFor()
  assert.equal(await page.locator('table').count(), 0)
  await page.click('#team-switch-trigger')
  await page.click('[data-team-option="b"]')
  await page.locator('.resource-grants').waitFor()
  assert.equal(new URL(page.url()).search, '')
  assert.equal(await page.locator('table').count(), 0)
  assert.deepEqual(errors, [])
})

test('resource navigation, retry, safe restoration and registration', async t => {
  const requests = [], errors = []
  let status = 503, registration = 200, signedIn = false, allowRegistration = false
  const me = {id:'demo', display_name:'Test', email:'test@example.invalid'}
  const teams = [{team_id:'a', name:'A', role:'admin'}, {team_id:'b', name:'B', role:'viewer'}]
  const server = createServer((req, res) => {
    requests.push(req.url)
    if (status === 401) signedIn = false
    res.writeHead(status, {'Content-Type':'text/html'}).end('<main>Fixture</main>')
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => server.close())
  const base = `http://127.0.0.1:${server.address().port}`
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({baseURL:base, viewport:{width:1280, height:720}})
  page.setDefaultTimeout(5000)
  page.on('pageerror', e => errors.push(e.message))
  await page.route('**/*', route => {
    const {origin, pathname:path} = new URL(route.request().url())
    if (origin !== base) { errors.push('unexpected origin'); return route.abort() }
    if (path.startsWith('/headlamp/')) return route.continue()
    const data = (data, status = 200) => route.fulfill({status, json:{data}})
    if (path === '/v1/auth/registration') return data({enabled:allowRegistration}, registration)
    if (path === '/v1/auth/session') return data({session_id:'demo'}, signedIn ? 200 : 401)
    if (path === '/v1/auth/logout') { signedIn = false; return data({}) }
    if (path === '/v1/me') return data(me, signedIn ? 200 : 401)
    if (path === '/v1/me/teams') return data(teams)
    if (path.startsWith('/v1/') || path.endsWith('z')) return data([])
    return assets(route, path)
  })

  await page.goto('/register')
  await page.waitForURL(base + '/login')
  await page.waitForLoadState('networkidle')
  assert.equal(await page.locator('[href="/register"]').count(), 0)
  registration = 503
  await page.reload()
  await page.locator('[href="/register"]').waitFor()
  registration = 200
  allowRegistration = true
  await page.click('[href="/register"]')
  await page.locator('#register-form').waitFor()
  allowRegistration = false

  signedIn = true
  me.native_resources = true
  const resources = '/runtime/headlamp'
  const link = page.locator(`.side-link[href="${resources}"]`)
  for (const enabled of [false, true]) {
    if (enabled) me.headlamp = true
    for (const path of [enabled ? '/workbench' : resources, '/projects']) {
      await page.goto(path)
      await page.locator('#account-display-name').filter({hasText:me.display_name}).waitFor()
      if (!enabled && path === resources) assert.equal(page.url(), base + '/workbench')
      assert.equal(await link.isVisible(), enabled)
      await page.click('#global-search')
      await page.fill('#search-input', 'Headlamp')
      assert.equal(await page.locator(`#search-results a[href$="${resources}"]`).count(), Number(enabled))
      await page.click('#search-dialog button')
      await page.getByRole('link', {name:'资源管理'}).click()
      await page.locator('[data-page="/runtime/resources"]').waitFor()
      assert.equal(await link.isVisible(), enabled)
    }
  }
  assert.deepEqual(requests, [])
  await link.click()
  await page.getByRole('button', {name:'重试'}).waitFor()
  assert.deepEqual(requests, ['/headlamp/'])
  assert.equal(await page.locator('iframe').count(), 0)
  status = 200
  await page.getByText('重试', {exact:true}).click()
  const fixture = page.frameLocator('iframe').getByText('Fixture')
  await fixture.waitFor()
  await page.getByText('集群：rock').waitFor()
  await page.getByText(/所有登录用户共享/).waitFor()
  for (const team of teams) {
    await page.click('#team-switch-trigger')
    await page.click(`[data-team-option="${team.team_id}"]`)
    await fixture.waitFor()
    assert.equal(await page.locator('#team-select').inputValue(), team.team_id)
    assert.ok(await page.locator('#sidebar').evaluate(n => n.scrollHeight <= n.clientHeight))
  }
  const pod = '/headlamp/c/rock/pods/default/demo'
  await fixture.evaluate((_, path) => history.pushState({}, '', path + '?token=private#private'), pod)
  await page.waitForFunction(path => history.state.headlamp === path, pod)
  await page.reload()
  await fixture.waitFor()
  assert.equal(requests.at(-1), pod)
  assert.equal(page.url(), base + resources)
  status = 503
  await page.getByRole('button', {name:'刷新资源管理'}).click()
  await page.getByRole('button', {name:'重试'}).waitFor()
  status = 200
  await page.getByRole('button', {name:'重试'}).click()
  await fixture.waitFor()
  assert.equal(requests.at(-1), pod)
  await page.evaluate(() => history.replaceState({...history.state,headlamp:'https://example.invalid/'}, ''))
  await page.reload()
  await fixture.waitFor()
  assert.equal(requests.at(-1), '/headlamp/')
  await page.setViewportSize({width:390,height:844})
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  await page.click('#account-menu-toggle')
  await page.click('#logout-button')
  await page.waitForURL(base + '/login')
  assert.equal(signedIn, false)
  signedIn = true
  status = 401
  await page.goto('/workbench')
  await page.click('#sidebar-toggle')
  await link.click()
  await page.getByText('登录会话已失效，请重新登录。').waitFor()
  assert.deepEqual(errors, [])
})
