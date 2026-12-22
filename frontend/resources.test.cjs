// After make frontend-build. No Rock, Headlamp or cluster required.
const {test} = require('node:test')
const assert = require('node:assert/strict')
const {createServer} = require('node:http')
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright')
const routes = require('./dist/routes.json')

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
    const entry = routes.find(p => p.path === path)?.entry
    const file = {identity:'/index.html', console:'/console.html', legacy:'/index.html'}[entry] || path
    const dir = entry === 'console' || entry === 'identity' || path.startsWith('/assets/')
      ? '/dist' : '/../backend/internal/controlplane/web/assets'
    return route.fulfill({path:__dirname + dir + file, headers:{'Content-Security-Policy':"default-src 'self'"}})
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
