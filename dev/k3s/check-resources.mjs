import assert from 'node:assert/strict'

const workloads = [
  {kind:'pods', label:'Pod', name:process.env.ROCK_DRILL_POD_NAME},
  {kind:'deployments', label:'Deployment', name:'external-demo'},
  {kind:'replicasets', label:'ReplicaSet'},
  {kind:'statefulsets', label:'StatefulSet', name:'drill-stateful'},
  {kind:'daemonsets', label:'DaemonSet', name:'drill-daemon'},
  {kind:'jobs', label:'Job', name:'drill-job'},
  {kind:'cronjobs', label:'CronJob', name:'drill-cron'},
]
const fixtures = [
  {kind:'services', label:'Service', name:'drill-service'},
  {kind:'ingresses', label:'Ingress', name:'drill-ingress'},
  {kind:'configmaps', label:'ConfigMap', name:'drill-config'},
  {kind:'secrets', label:'Secret', name:'drill-secret'},
  {kind:'persistentvolumeclaims', label:'PVC', name:'drill-pvc'},
]
const encodedSecret = Buffer.from('private-drill-secret-value').toString('base64')

function checkRedaction(text, source) {
  // Do not print the response (which may contain other Secrets) on failure.
  assert.ok(!/private-drill-|envFrom|secretKeyRef/.test(text) && !text.includes(encodedSecret), `Leak in ${source}`)
}

function checkFixture({kind, name}, items, ns) {
  for (const item of items) {
    assert.ok(typeof item.uid === 'string' && item.uid.length > 0, kind)
    assert.ok(typeof item.name === 'string' && item.name.length > 0, kind)
    assert.ok(typeof item.created === 'string' && Number.isFinite(Date.parse(item.created)), kind)
    if ('terminating' in item) assert.equal(typeof item.terminating, 'boolean')
    if (kind === 'configmaps' || kind === 'secrets') {
      assert.ok(Object.keys(item).every(key => ['uid','name','created','terminating'].includes(key)),
        `Non-metadata field in ${kind}`)
    }
  }
  const item = items.find(i => i.name === name)
  assert.ok(item, `Missing ${name}`)
  assert.ok(!item.terminating, name)
  if (kind === 'services') {
    assert.equal(item.service_type, 'ClusterIP')
    assert.ok(Array.isArray(item.cluster_ips) && item.cluster_ips.length > 0 && item.cluster_ips.every(ip => typeof ip === 'string'))
    assert.deepEqual(item.ports, [{name:'http', port:8080, protocol:'TCP', target_port:'9080'}])
  } else if (kind === 'ingresses') {
    assert.equal(item.ingress_class, `missing-${ns}`)
    assert.equal(item.routes.length, 1)
    const [route] = item.routes
    assert.equal(route.host, `${ns}.invalid`)
    assert.equal(route.path, '/drill')
    assert.equal(route.path_type, 'Prefix')
    assert.equal(route.service, 'drill-service')
    assert.equal(route.port, '8080')
    assert.ok(!route.default)
  } else if (kind === 'persistentvolumeclaims') {
    assert.equal(item.phase, 'Pending')
    assert.equal(item.storage_class, `missing-${ns}`)
    assert.deepEqual(item.access_modes, ['ReadWriteOnce'])
    assert.equal(item.requested, '1Mi')
    assert.ok(!item.capacity && !item.volume)
  }
}

async function diagnose(page, get, ns, pod, deployment, replica, workspace) {
  const old = process.env.ROCK_DRILL_OLD_UID
  const state = old ? 'recovered' : 'failed'
  const marker = `rock-drill-${state}`
  const path = `/${ns}/pods/${pod.name}/${pod.uid}`
  assert.equal(pod.uid, process.env.ROCK_DRILL_POD_UID)
  assert.equal(pod.ready, old ? 1 : 0)
  assert.equal(deployment.ready, pod.ready)
  assert.equal(deployment.desired, 1)
  assert.ok(pod.containers.some(c => c.name === 'demo' && c.ready === Boolean(old)))
  if (old) {
    assert.notEqual(pod.uid, old)
    await get(`/${ns}/pods/${process.env.ROCK_DRILL_OLD_NAME}/${old}/logs/demo`, 409)
    for (const action of ['logs/demo','events','metrics','yaml','topology']) {
      assert.equal((await get(`/${ns}/pods/${pod.name}/${old}/${action}`, 409)).error.code, 'RESOURCE_CHANGED')
    }
  } else {
    assert.ok(pod.restarts > 0)
  }
  assert.equal((await get(`/${ns}-denied/pods/${pod.name}/${pod.uid}/logs/demo`, 403)).error.code, 'RESOURCE_ACCESS_DENIED')
  const {events} = (await get(path + '/events')).data
  assert.ok(Array.isArray(events) && events.every(e => e.type && e.reason && e.count > 0 && Date.parse(e.at)))
  assert.equal(events.some(e => e.reason === 'BackOff' && e.type === 'Warning'), !old)
  const {logs, truncated} = (await get(path + '/logs/demo')).data
  assert.ok(typeof logs === 'string' && logs.includes(marker) && Buffer.byteLength(logs) <= 65536 && logs.split('\n').length <= 200)
  assert.equal(typeof truncated, 'boolean')
  if (old) assert.ok(!logs.includes('rock-drill-failed'))

  const {nodes, applications} = (await get(`/${ns}/deployments/rock-fault/${deployment.uid}/topology`)).data
  assert.deepEqual(applications, [])
  for (const [kind, item] of [['deployments',deployment], ['replicasets',replica], ['pods',pod]]) {
    const node = nodes.find(n => n.uid === item.uid)
    assert.ok(node && node.kind === kind && node.name === item.name && node.status)
    if (item === replica) assert.equal(node.owner_uid, deployment.uid)
    if (item === pod) {
      assert.equal(node.owner_uid, replica.uid)
      assert.deepEqual(node.containers, ['demo'])
    }
  }
  if (old) assert.ok(!nodes.some(n => n.uid === old))

  const detail = page.locator('.workload-detail')
  const tab = name => detail.getByRole('button', {name, exact:true}).click()
  const button = name => page.getByRole('button', {name, exact:true})
  await button(workspace ? 'Deployments' : 'Deployment').click()
  await button('rock-fault').click()
  if (workspace) {
    await button('查看关联应用').click()
    await detail.locator('.resource-delivery').getByText(/暂无可确认/).waitFor()
  }
  await tab('拓扑')
  await detail.locator('.resource-topology').getByText(pod.name, {exact:true}).waitFor()
  if (workspace) {
    await detail.locator('.resource-topology').getByText(replica.name, {exact:true}).waitFor()
    await button('Events').click()
    await page.getByLabel('事件类型').selectOption(old ? 'Normal' : 'Warning')
    await page.getByLabel('搜索事件').fill(old ? 'Started' : 'BackOff')
    if (process.env.ROCK_DRILL_SCREENSHOTS) {
      await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${ns}-events-${state}.png`, fullPage:true})
    }
    await button(pod.name).first().click()
  } else {
    await button('Pod').click()
    await button(pod.name).click()
  }
  await detail.getByText(pod.uid, {exact:true}).waitFor()
  await page.reload()
  if (!workspace) await button(pod.name).click()
  await detail.getByText(pod.uid, {exact:true}).waitFor()
  await detail.getByText(old ? '已就绪' : '未就绪', {exact:true}).waitFor()
  await tab('事件')
  await detail.getByText(old ? 'Started' : 'BackOff', {exact:true}).first().waitFor()
  await tab('日志')
  await detail.locator('pre').filter({hasText:marker}).waitFor()
  assert.equal(await detail.getByLabel('日志容器').inputValue(), 'demo')
  if (old) assert.ok(!(await detail.innerText()).includes('rock-drill-failed'))
  if (process.env.ROCK_DRILL_SCREENSHOTS) {
    await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${ns}-native-${state}.png`, fullPage:true})
  }
  const [response] = await Promise.all([
    page.waitForResponse(r => new URL(r.url()).pathname.endsWith(path + '/metrics')),
    tab('指标'),
  ])
  const sample = await response.json()
  if (response.status() === 503) {
    assert.ok(!sample.data && sample.error?.code === 'RESOURCE_METRICS_UNAVAILABLE')
    await detail.getByRole('alert').filter({hasText:'指标暂不可用'}).waitFor()
    assert.equal(await detail.locator('.resource-metrics').count(), 0)
  } else {
    assert.equal(response.status(), 200)
    const {metrics, sampled_at} = sample.data
    assert.ok(Date.parse(sampled_at))
    const usage = metrics.find(m => m.container === 'demo')
    assert.ok(usage?.cpu && usage.memory)
    for (const value of [usage.cpu, usage.memory]) {
      await detail.locator('.resource-metrics').getByText(value, {exact:true}).first().waitFor()
    }
  }
  await tab('概览')
  await detail.getByText(pod.uid, {exact:true}).waitFor()
  console.log(`Native: Deployment -> ReplicaSet -> ${pod.name}, ${state}, events, logs, metrics ${response.status()}${old ? ', stale UID rejected' : ''}`)
}

export async function checkResources(page, me, origin, team, ns) {
  assert.match(ns, /^rock-helm-drill-[a-z0-9]{5}$/)
  assert.equal(me.native_resources, true)
  if (me.headlamp) assert.equal(me.headlamp_unconfigured, true)
  const base = `${origin}/v1/teams/${team}/resources/namespaces`
  const headers = {'X-Active-Team-Id': team}
  async function get(suffix, status = 200) {
    const response = await page.request.get(base + suffix, {headers})
    if (response.status() !== status) {
      const code = (await response.json().catch(() => null))?.error?.code
      assert.fail(`${suffix} returned ${response.status()} ${code || ''}, expected ${status}`)
    }
    assert.equal(response.headers()['cache-control'], 'no-store')
    const body = await response.json()
    if (status !== 200) assert.ok(!body.data && body.error && !JSON.stringify(body).includes('rock-drill-'))
    checkRedaction(JSON.stringify(body), suffix)
    return body
  }
  for (const route of ['/headlamp/', '/headlamp/clusters/rock/me']) {
    assert.equal((await page.request.get(origin + route, {maxRedirects:0})).status(), 404)
  }
  assert.deepEqual((await get('')).data, [ns])
  assert.equal((await get(`/${ns}-denied/pods`, 403)).error.code, 'RESOURCE_ACCESS_DENIED')
  await get(`/${ns}/pods?watch=true`, 400)
  await get(`/${ns}/serviceaccounts`, 400)
  await page.goto(`${origin}/runtime/resources?team=${team}`)
  await page.getByRole('link', {name:'资源管理'}).waitFor()
  await page.locator('.resource-nav').waitFor()
  const workspace = await page.locator('[data-kind="events"]').count() === 1
  if (process.env.ROCK_DRILL_WORKSPACE === '1') assert.ok(workspace, 'missing Events entry')
  assert.equal(await page.locator('.side-link[href="/runtime/headlamp"]').isVisible(), !!me.headlamp)
  const kinds = [...workloads, ...fixtures]
  if (process.env.ROCK_DRILL_REVOKED === '1') {
    if (workspace) await get(`/${ns}/events`, 403)
    for (const {kind} of kinds) {
      assert.equal((await get(`/${ns}/${kind}`, 403)).error.code, 'RESOURCE_READER_DENIED', kind)
    }
    const path = `/${ns}/pods/${process.env.ROCK_DRILL_POD_NAME}/${process.env.ROCK_DRILL_POD_UID}`
    for (const action of ['logs/demo','events','metrics','yaml','topology']) await get(`${path}/${action}`, 403)
    await page.getByRole('alert').filter({hasText:'读取权限'}).waitFor()
    assert.equal(await page.getByRole('table').count(), 0)
    console.log('Resources: revoked reader denied, no stale rows')
  } else {
    const lists = {}
    for (const {kind} of kinds) {
      const {items, observed_at} = (await get(`/${ns}/${kind}`)).data
      assert.ok(Array.isArray(items) && Date.parse(observed_at))
      lists[kind] = items
      if (kind === 'deployments') assert.ok(items.some(w => w.name === 'external-demo' && w.desired === 0))
      if (kind === 'pods') assert.ok(items.some(w => w.name.startsWith('rock-server-') && w.ready === 1))
    }
    await page.getByRole('button', {name:/^rock-server-/}).first().click()
    await page.getByText('实际镜像 ID', {exact:true}).first().waitFor()
    if (process.env.ROCK_DRILL_SCREENSHOT) await page.screenshot({path:process.env.ROCK_DRILL_SCREENSHOT, fullPage:true})
    const pod = lists.pods.find(p => p.uid === process.env.ROCK_DRILL_POD_UID)
    const deployment = lists.deployments.find(d => d.name === 'rock-fault')
    const replica = lists.replicasets.find(r => pod?.owner === `ReplicaSet/${r.name}`)
    assert.ok(pod && replica && deployment, 'Missing fault fixture')
    if (process.env.ROCK_DRILL_REQUIRE_METRICS === '1' && process.env.ROCK_DRILL_OLD_UID) {
      const db = lists.pods.find(p => p.name.startsWith('db-'))
      assert.ok(db)
      await page.getByRole('button', {name:db.name, exact:true}).click()
      const sample = page.locator('.workload-detail')
      await sample.getByRole('button', {name:'指标', exact:true}).click()
      await sample.locator('.resource-metrics').waitFor()
      const cells = await sample.locator('.resource-metrics span').allTextContents()
      assert.equal(cells[0], db.containers[0].name)
      assert.match(cells[1], /^\d/)
      assert.match(cells[2], /^\d/)
      console.log('Native: live database Pod CPU and memory visible in Chromium')
    }
    if (workspace) {
      const {items} = (await get(`/${ns}/events`)).data
      assert.ok(items.some(e => e.object.kind === 'pods' && e.object.uid === pod.uid))
      assert.ok(items.every(e => !('message' in e) && e.object.kind !== 'secrets'))
      await get(`/${ns}-denied/events`, 403)
      await get(`/${ns}/events?watch=true`, 400)
    }
    await diagnose(page, get, ns, pod, deployment, replica, workspace)
    await page.goto(`${origin}/runtime/resources?${new URLSearchParams({team, namespace:ns, pod_uid:pod.uid})}`)
    await page.locator('.workload-detail').getByText(pod.uid, {exact:true}).waitFor()
    await page.getByRole('button', {name:workspace ? 'Deployments' : 'Deployment', exact:true}).click()
    await page.getByRole('button', {name:'external-demo'}).click()
    await page.locator('.workload-detail').getByText('example.invalid/demo:v1').waitFor()
    await page.getByRole('searchbox', {name:'搜索资源'}).fill('no-such-deployment')
    await page.getByRole('button', {name:'清除筛选'}).click()
    await page.getByRole('button', {name:'刷新资源管理'}).click()
    await page.getByRole('button', {name:'external-demo'}).waitFor()
    for (const fixture of kinds) {
      const {kind, label, name = replica.name} = fixture
      const items = lists[kind]
      if (fixtures.includes(fixture)) checkFixture(fixture, items, ns)
      const item = items.find(i => i.name === name)
      assert.ok(item, `Missing ${name}`)
      const {yaml} = (await get(`/${ns}/${kind}/${name}/${item.uid}/yaml`)).data
      assert.ok(typeof yaml === 'string' && yaml.includes(name) && yaml.includes(item.uid) && yaml.includes(ns), `Invalid ${kind} YAML`)
      if (kind === 'configmaps' || kind === 'secrets') {
        assert.ok(!/^\s*(?:summary|data|stringData|binaryData|annotations|labels):/m.test(yaml), `Non-metadata YAML in ${kind}`)
      }
      if (workspace && kind === 'replicasets') continue
      if (workspace) await page.locator(`[data-kind="${kind}"]`).click()
      else await page.getByRole('button', {name:label, exact:true}).click()
      await page.getByRole('button', {name, exact:true}).click()
      await page.getByRole('button', {name, exact:true, expanded:true}).waitFor()
      checkRedaction(await page.content(), label)
      if (kind === 'ingresses') {
        await page.getByText(`${ns}.invalid`).first().waitFor()
        await page.getByText('drill-service').first().waitFor()
        if (process.env.ROCK_DRILL_NETWORK_SCREENSHOT) {
          await page.screenshot({path:process.env.ROCK_DRILL_NETWORK_SCREENSHOT, fullPage:true})
        }
      }
      await page.getByRole('button', {name:'YAML', exact:true}).click()
      await page.locator('.workload-detail pre').filter({hasText:name}).waitFor()
      checkRedaction(await page.content(), `${label} YAML`)
    }
    console.log('Resources: 12 collections and redacted YAML views, external Deployment, filtering and refresh OK')
  }
  assert.equal(await page.locator('iframe').count(), 0)
}
