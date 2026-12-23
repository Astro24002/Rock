// Run only through the disposable K3s drill. No Kubernetes credentials in Chromium.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE)
const [namespace, state] = process.argv.slice(2)
const origin = process.env.ROCK_DRILL_ORIGIN
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
assert.match(namespace, /^rock-(helm-drill|hl-probe)-[a-z0-9]{5}$/)
const probe = namespace.startsWith('rock-hl-probe-')

async function run(browser) {
  const page = await browser.newPage({baseURL: origin, viewport:{width:1440,height:900},locale:'en-US'})
  page.setDefaultTimeout(20000)
  const api = page.request
  const headers = {origin,'X-Rock-CSRF':'1'}
  const sockets = []
  page.on('websocket', socket => {
    if (!new URL(socket.url()).pathname.endsWith('/log')) return
    const stream = {socket, frames:0}
    sockets.push(stream)
    socket.on('framereceived', () => stream.frames++)
  })
  if (probe) {
    await page.goto('/')
  } else {
    assert.equal((await api.get('/headlamp/')).status(),401)
    assert.equal((await api.post('/v1/auth/register',{headers,data:{}})).status(),403)
    await page.goto('/login')
    await page.fill('#login-email',process.env.ROCK_DRILL_LOGIN || 'admin@example.com')
    await page.fill('#login-password',fs.readFileSync(0,'utf8'))
    await page.click('#login-submit')
    await page.waitForURL(origin+'/workbench')
    const legacy = process.env.ROCK_DRILL_RESOURCES === '1' && process.env.ROCK_DRILL_030_DIGEST
    await page.getByRole('link', {name:legacy ? /^资源管理$/ : /Headlamp/}).click()
    if (state === 'offline') {
      await page.getByRole('button',{name:'重试'}).waitFor()
      assert.equal((await api.get('/headlamp/')).status(),503)
      assert.ok((await api.get('/readyz')).ok())
      assert.ok((await api.get('/v1/me')).ok())
      console.log('Headlamp offline: 503, retry and working Rock session')
      return
    }
    assert.equal((await api.get('/headlamp/clusters/rock/me')).status(),200)
  }
  const frame = () => page.locator('iframe').contentFrame()
  const welcome = frame().getByRole('dialog',{name:'Welcome to Headlamp'})
  await welcome.getByRole('checkbox',{name:"Don't show again"}).check()
  await welcome.getByRole('button',{name:'Close'}).click()
  const detail = `/headlamp/c/rock/deployments/${namespace}/rock-fault`
  // The test SA has no cluster-wide list rights. Enter the namespaced deep link.
  await page.frames()[1].goto(origin+detail)
  await frame().getByText('Deployment: rock-fault',{exact:true}).first().waitFor()
  const pod = frame().locator(`a[href*="/pods/${namespace}/rock-fault-"]`).first()
  await pod.waitFor()
  const podPath = new URL(await pod.getAttribute('href'), origin).pathname
  await pod.click()
  await frame().getByRole('button',{name:'Show Logs',exact:true}).first().waitFor()
  // Headlamp opens a transient details drawer. Test its actual deep link separately.
  await page.frames()[1].goto(origin+podPath)
  if (!probe) {
    await page.waitForFunction(path => history.state.headlamp === path, podPath)
    await page.reload()
  }
  const logs = frame().getByRole('button',{name:'Show Logs',exact:true}).first()
  await logs.waitFor()
  assert.equal(new URL(page.frames()[1].url()).pathname,podPath)
  if (state==='failed') await frame().getByText(/Back-off restarting failed container/).first().waitFor()
  else await frame().getByText('Running',{exact:true}).first().waitFor()
  await logs.click()
  await frame().locator('.xterm-rows').filter({hasText:`rock-drill-${state}`}).first().waitFor()
  if (state === 'recovered') assert.equal(await frame().locator('.xterm-rows').filter({hasText:'rock-drill-failed'}).count(),0)
  assert.ok(sockets.length,'expected Kubernetes log WebSocket')
  if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${namespace}-${state}.png`})
  console.log(`Deployment → ${podPath.split('/').at(-1)} → reload → ${state} logs and status OK`)
  if (state === 'recovered') {
    // Headlamp may replace the initial connection when opening the log viewer.
    const live = () => sockets.find(s => s.frames >= 2 && !s.socket.isClosed())
    const deadline = Date.now() + 15000
    while (!live() && Date.now() < deadline) await page.waitForTimeout(200)
    assert.ok(live(), 'expected an active log stream with multiple frames')
    const {socket} = live()
    if (!probe) {
      const closed = socket.waitForEvent('close',{timeout:10000})
      assert.ok((await api.post('/v1/auth/logout',{headers,data:{}})).ok())
      assert.equal((await api.get('/headlamp/')).status(),401)
      await closed
      console.log('Logout: new requests rejected and active log WebSocket closed')
    }
  }
}

chromium.launch({args:['--no-proxy-server']}).then(async browser => {
  try { await run(browser) } finally { await browser.close() }
}).catch(error => {console.error(error);process.exitCode=1})
