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

function checkRedaction(text, source, detailKind, liveYAML=false) {
  if (liveYAML) text = text.replaceAll(/private-drill-marker|private-drill-config-(?:annotation|note)|envFrom|secretKeyRef/g,'')
  if (detailKind === 'configmaps') text = text.replaceAll(/private-drill-config-(?:key|value)/g,'')
  if (detailKind === 'secrets') text = text.replaceAll('private-drill-secret-key','')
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
      assert.ok(Object.keys(item).every(key => ['uid','name','created','terminating','wide'].includes(key)),
        `Non-metadata field in ${kind}`)
      if (item.wide) assert.deepEqual(item.wide.map(c=>c.column),kind==='secrets' ? ['NAME','TYPE','DATA','AGE'] : ['NAME','DATA','AGE'])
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
  if (await page.locator('.breadcrumb a').count()) {
    const {details} = (await get(`${path}/details`)).data
    assert.ok(details.containers.some(c => c.name === 'demo' && c.pull_policy))
    assert.ok(details.conditions.some(c => c.type === 'Ready'))
    const controller = (await get(`/${ns}/deployments/rock-fault/${deployment.uid}/details`)).data.details
    assert.ok(controller.strategy && controller.generation > 0)
  }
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
  await detail.waitFor()
  const standalone = await detail.locator('.resource-title').count()
  if (workspace) {
    if (standalone) {
      await detail.getByRole('table', {name:'关联 Pods'}).getByRole('button',{name:pod.name, exact:true}).click()
      await detail.getByText(pod.uid, {exact:true}).waitFor()
      await detail.getByRole('table',{name:'状态条件'}).getByText('PodScheduled',{exact:true}).waitFor()
      await detail.getByText('CPU 请求',{exact:true}).waitFor()
      const trail = page.getByRole('navigation', {name:'当前位置'})
      if (await trail.locator('a').count()) {
        await trail.getByRole('link', {name:'Deployments'}).waitFor()
        assert.deepEqual(await trail.locator('a,span').allTextContents(), ['资源管理','Deployments',deployment.name,'Pods',pod.name])
        await trail.getByRole('button',{name:/切换 Pod/}).click()
        await trail.getByRole('button',{name:pod.name, exact:true, pressed:true}).waitFor()
        assert.equal(await trail.locator('.resource-switch-options button').count(),1)
        await page.keyboard.press('Escape')
        await trail.getByRole('link', {name:'Pods'}).click()
        const scopedPod = page.locator('.list-pods').getByRole('button',{name:pod.name, exact:true})
        await scopedPod.waitFor()
        const podIP = page.locator('.list-pods [data-label="Pod IP"]')
        if (await podIP.count()) {
          assert.ok(pod.pod_ip)
          assert.equal(await podIP.textContent(),pod.pod_ip)
        }
        assert.equal(new URL(page.url()).searchParams.get('owner_uid'),deployment.uid)
        await page.reload()
        await scopedPod.waitFor()
        assert.equal(await page.locator('.list-pods tbody tr').count(),1)
        await trail.getByRole('button',{name:/切换 Deployment/}).click()
        await trail.getByRole('button',{name:'external-demo',exact:true}).click()
        await page.getByText('external-demo 中暂无 Pod。',{exact:true}).waitFor()
        assert.equal(await page.locator('.list-pods').count(),0)
        await page.goBack()
        await scopedPod.waitFor()
        await page.goBack()
        await detail.getByText(pod.uid, {exact:true}).waitFor()
        console.log(`Breadcrumbs: ${deployment.name} scoped Pods, reload, empty external-demo and history OK`)
      }
      await detail.getByLabel('查看 demo 日志').click()
      await detail.locator('pre').filter({hasText:marker}).waitFor()
      await page.goBack()
      await detail.locator('.resource-title').filter({hasText:'rock-fault'}).waitFor()
    } else await button('查看关联应用').click()
    await detail.locator('.resource-delivery').getByText(/暂无可确认/).waitFor()
  }
  await tab('拓扑')
  await detail.locator('.resource-topology').getByText(pod.name, {exact:true}).waitFor()
  if (workspace) {
    await detail.locator('.resource-topology').getByText(replica.name, {exact:true}).waitFor()
    await button('Events').click()
    if (process.env.ROCK_DRILL_WIDE==='1') {
      for (const field of ['MESSAGE','SOURCE']) await page.locator(`.list-events th[data-field="${field}"]`).waitFor()
      await page.getByLabel('搜索事件').fill('kubelet')
      await page.locator('.list-events td[data-field=SOURCE]').filter({hasText:'kubelet'}).first().waitFor()
    }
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
  if (await detail.getByLabel('跟随日志').count()) {
    assert.ok(await detail.getByLabel('跟随日志').isChecked())
    await detail.getByLabel('放大日志').click()
    const dialog = page.getByRole('dialog',{name:'Pod 日志'})
    await dialog.getByLabel('日志内容').filter({hasText:marker}).waitFor()
    const poll = await page.waitForResponse(r => new URL(r.url()).pathname.endsWith(path+'/logs/demo'),{timeout:12000})
    assert.equal(poll.status(),200)
    await page.keyboard.press('Escape')
    await dialog.waitFor({state:'hidden'})
    await detail.getByLabel('跟随日志').uncheck()
  }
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
  await tab(standalone ? '详情' : '概览')
  await detail.getByText(pod.uid, {exact:true}).waitFor()
  if (standalone && !old) {
    const podsLink=page.locator('.breadcrumb').getByRole('link',{name:'Pods',exact:true})
    if (await podsLink.count()) await podsLink.click()
    else await button('返回 Pods').click()
    await page.locator('.list-pods').waitFor()
    if (await page.locator('.breadcrumb a').count()) {
      assert.equal(new URL(page.url()).searchParams.get('owner_uid'),deployment.uid)
      assert.equal(await button('查看 drill-previous 日志').count(),0)
      await page.locator('.resource-nav [data-kind="pods"]').click()
    }
    const [current] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname.includes('/pods/drill-previous/') && new URL(r.url()).pathname.endsWith('/logs/demo')),
      button('查看 drill-previous 日志').click(),
    ])
    await detail.getByLabel('日志内容').filter({hasText:'drill-second-start'}).waitFor()
    if (await detail.getByLabel('容器实例',{exact:true}).count()) {
      const range = detail.getByLabel('日志时间范围')
      const untimed = await range.locator('option[value="0"]').count() > 0
      if (untimed) {
        assert.equal(await range.inputValue(),'0')
        assert.equal(await detail.getByLabel('日志行数').inputValue(),'200')
        assert.equal(current.headers()['content-type'],'text/event-stream')
        const rows = detail.locator('.log-row')
        const first = await rows.count()
        await rows.nth(first).waitFor({timeout:10000})
        assert.equal(await detail.getByLabel('跟随日志').count(),0)
        console.log('Native: received live SSE update after initial container logs')
      } else {
        await range.selectOption('3600')
        await detail.getByLabel('日志行数').selectOption({label:'末 500 行'})
      }
      const [prior] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname.endsWith('/logs/demo') && new URL(r.url()).searchParams.get('previous') === 'true'),
        detail.getByLabel('容器实例').selectOption({label:'上一次实例'}),
      ])
      const params = new URL(prior.url()).searchParams
      assert.equal(params.get('sinceSeconds'),untimed ? null : '3600')
      assert.equal(params.get('tailLines'),untimed ? '200' : '500')
      const payload = await prior.json()
      assert.equal(prior.status(),200,payload.error?.code)
      assert.ok(payload.data.logs.includes('drill-first-start') && !payload.data.logs.includes('drill-second-start'))
      await detail.getByLabel('搜索日志').fill('drill-first-start')
      await detail.locator('mark').filter({hasText:'drill-first-start'}).first().waitFor()
      assert.equal(await detail.getByLabel('跟随日志').count(),0)
      console.log(`Native: searched previous container log, ${untimed ? 'no time filter' : '1 hour'} / ${params.get('tailLines')} lines`)
    }
  }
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
    const detail = suffix.match(/\/(configmaps|secrets)\/drill-(?:config|secret)\/[^/]+\/(?:details|yaml)$/)
    checkRedaction(JSON.stringify(body), suffix, status===200 && detail?.[1], status===200 && suffix.endsWith('/yaml') && !suffix.includes('/secrets/'))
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
  await page.getByRole('navigation', {name:'主导航'}).getByRole('link', {name:'资源管理'}).waitFor()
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
    if (process.env.ROCK_DRILL_HISTORY==='1') await get(`${path}/history`,403)
    for (const action of ['logs/demo','events','metrics','yaml','topology']) await get(`${path}/${action}`, 403)
    await page.getByRole('alert').filter({hasText:'读取权限'}).waitFor()
    assert.equal(await page.getByRole('table').count(), 0)
    console.log('Resources: revoked reader denied, no stale rows')
  } else {
    if (process.env.ROCK_DRILL_HISTORY==='1') {
      await page.goto(`${origin}/admin/settings`)
      const retention = page.locator('.ps-links a[href="/admin/settings/retention"]')
      if (await retention.count()) await retention.click()
      const policy=page.locator('#history-settings')
      const save=policy.getByRole('button',{name:'保存历史策略'})
      await policy.locator('button:enabled').waitFor()
      assert.deepEqual(await policy.locator('input').evaluateAll(list=>list.map(el=>el.valueAsNumber)),[10,14,7])
      await save.click()
      await page.getByText('历史策略已保存。',{exact:true}).waitFor()
      await page.goto(`${origin}/runtime/resources?team=${team}`)
      await page.locator('.resource-nav').waitFor()
    }
    const lists = {}
    for (const {kind} of kinds) {
      const {items, observed_at} = (await get(`/${ns}/${kind}`)).data
      assert.ok(Array.isArray(items) && Date.parse(observed_at))
      lists[kind] = items
      if (process.env.ROCK_DRILL_WIDE==='1') {
        assert.ok(items.every(i=>i.wide?.[0].column==='NAME' && i.wide[0].value===i.name),kind)
        if (kind==='deployments') assert.deepEqual(items[0].wide.map(c=>c.column),['NAME','READY','UP-TO-DATE','AVAILABLE','AGE','CONTAINERS','IMAGES','SELECTOR'])
      }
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
    if (await page.locator('[data-kind="panorama"]').count()) {
      await get(`/${ns}-denied/panorama`,403)
      const graph = (await get(`/${ns}/panorama`)).data
      checkRedaction(JSON.stringify(graph),'namespace panorama')
      const parent = uid => graph.items.find(n => n.uid === uid)?.owner_uid
      assert.equal(parent(pod.uid),replica.uid)
      assert.equal(parent(replica.uid),deployment.uid)
      await page.locator('[data-kind="overview"]').click()
      await page.locator('.pod-summary').waitFor()
      await page.locator('[data-kind="panorama"]').click()
      await page.locator('.map-viewport').getByText(pod.name,{exact:true}).waitFor()
      if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${ns}-panorama.png`})
      await page.locator('[data-kind="pods"]').click()
      await page.getByRole('table',{name:'Pod 列表'}).waitFor()
    }
    if (process.env.ROCK_DRILL_REQUIRE_METRICS === '1' && process.env.ROCK_DRILL_OLD_UID) {
      const db = lists.pods.find(p => p.name.startsWith('db-'))
      assert.ok(db)
      await page.getByRole('button', {name:db.name, exact:true}).click()
      const sample = page.locator('.workload-detail')
      // A fresh Pod may need two metrics-server samples before a usage window is valid.
      for (let attempt=0; ; attempt++) {
        const [response] = await Promise.all([
          page.waitForResponse(r=>new URL(r.url()).pathname.endsWith(`/pods/${db.name}/${db.uid}/metrics`)),
          sample.getByRole('button', {name:attempt ? '刷新指标' : '指标', exact:true}).click(),
        ])
        if (response.status()===200) break
        assert.equal(response.status(),503)
        assert.equal((await response.json()).error?.code,'RESOURCE_METRICS_UNAVAILABLE')
        assert.ok(attempt<9,'No database Pod metrics after 45 seconds')
        await page.waitForTimeout(5000)
      }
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
      if (process.env.ROCK_DRILL_WIDE==='1') {
        for (const field of ['MESSAGE','SOURCE']) assert.ok(items.some(e=>e.wide?.some(c=>c.column===field && c.value)),field)
      }
      await get(`/${ns}-denied/events`, 403)
      await get(`/${ns}/events?watch=true`, 400)
    }
    await diagnose(page, get, ns, pod, deployment, replica, workspace)
    await page.goto(`${origin}/runtime/resources?${new URLSearchParams({team, namespace:ns, pod_uid:pod.uid})}`)
    await page.locator('.workload-detail').getByText(pod.uid, {exact:true}).waitFor()
    await page.getByRole('button', {name:workspace ? 'Deployments' : 'Deployment', exact:true}).click()
    await page.getByRole('button', {name:'external-demo'}).click()
    await page.locator('.workload-detail').getByText(/^example\.invalid\/demo(:v1)?$/).first().waitFor()
    const standalone = await page.locator('.workload-detail .resource-title').count()
    if (standalone) {
      const link=page.locator('.breadcrumb').getByRole('link',{name:'Deployments',exact:true})
      if (await link.count()) await link.click()
      else await page.getByRole('button',{name:'返回 Deployments'}).click()
    }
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
      if (process.env.ROCK_DRILL_WIDE==='1') assert.ok(!/^  managedFields:/m.test(yaml), `Unexpected metadata.managedFields in ${kind}`)
      const configData = (kind==='configmaps' || kind==='secrets') && /^data:/m.test(yaml)
      if (/^apiVersion:/m.test(yaml) && kind !== 'secrets') {
        assert.ok(!/^summary:/m.test(yaml),kind)
        if (kind === 'configmaps') assert.ok(yaml.includes('private-drill-config-annotation'))
        else assert.ok(/^spec:/m.test(yaml),kind)
        if (kind === 'deployments') assert.ok(yaml.includes('private-drill-marker'))
      }
      if (kind === 'configmaps' || kind === 'secrets') {
        if (kind==='secrets') assert.ok(!/^\s*(?:summary|stringData|annotations):/m.test(yaml), `Unexpected YAML in ${kind}`)
        if (configData) {
          const {data} = await get(`/${ns}/${kind}/${name}/${item.uid}/details`)
          if (kind==='configmaps') assert.ok(data.data['private-drill-config-key']==='private-drill-config-value')
          else assert.ok(data.data['private-drill-secret-key']==='[redacted]')
        }
      }
      if (workspace && kind === 'replicasets') continue
      if (workspace) await page.locator(`[data-kind="${kind}"]`).click()
      else await page.getByRole('button', {name:label, exact:true}).click()
      if (process.env.ROCK_DRILL_WIDE==='1') {
        const table = page.locator(`.workload-wide .list-${kind}`)
        await table.waitFor()
        const columns = item.wide.map(c=>c.column)
        if (kind==='pods') columns.push('LOGS')
        assert.deepEqual(await table.locator('th').allTextContents(),columns)
        if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${kind}-list.png`})
      }
      await page.getByRole('button', {name, exact:true}).click()
      if (standalone) await page.locator('.workload-detail .resource-title').filter({hasText:name}).waitFor()
      else await page.getByRole('button', {name, exact:true, expanded:true}).waitFor()
      if (configData && kind==='configmaps') await page.getByText('private-drill-config-value',{exact:true}).waitFor()
      if (configData && kind==='secrets') {
        await page.getByRole('button',{name:'查看 private-drill-secret-key 的值'}).click()
        const dialog=page.getByRole('dialog',{name:'验证身份'})
        await dialog.locator('img').waitFor()
        assert.ok(await dialog.locator('img').evaluate(img=>img.naturalWidth>0))
        await dialog.getByLabel('登录密码').fill('not-the-password')
        await dialog.getByLabel('图形验证码',{exact:true}).fill('00000')
        await dialog.getByRole('button',{name:'验证并查看'}).click()
        await dialog.getByRole('alert').waitFor()
        await dialog.getByRole('button',{name:'取消'}).click()
        console.log('Configuration: ConfigMap data, masked Secret keys, captcha and rejected reveal OK')
      }
      checkRedaction(await page.content(), label,kind)
      if (process.env.ROCK_DRILL_EDITS==='1' && process.env.ROCK_DRILL_HISTORY==='1' && ['deployments','services','ingresses'].includes(kind)) {
        await page.getByRole('button',{name:'修改配置'}).click()
        const dialog=page.getByRole('dialog',{name:'确认变更'})
        const input=key=>page.locator(`.edit-field input[data-field="${key}"]`)
        await page.getByRole('button',{name:'预检',exact:true}).waitFor()
        assert.equal(await page.getByRole('dialog').count(),0)
        const status=page.locator('.resource-section').filter({has:page.getByRole('button',{name:/^Status（状态）/})})
        assert.equal(await status.count(),1)
        assert.equal(await status.locator('input, select, textarea').count(),0)
        const run=async (key,value,expected=value)=>{
          await input(key).fill(value)
          if (process.env.ROCK_DRILL_SCREENSHOTS) {
            await page.evaluate(()=>window.scrollTo(0,0))
            await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${kind}-inline.png`,fullPage:true})
          }
          await page.getByRole('button',{name:'预检',exact:true}).click()
          await page.locator('.resource-title [role=alert],.edit-ok').waitFor()
          assert.deepEqual(await page.locator('.resource-title [role=alert]').allTextContents(),[])
          await dialog.locator('.changed').getByText(expected,{exact:true}).waitFor()
          checkRedaction(await dialog.innerText(),kind)
        }
        if (kind==='deployments') {
          assert.equal(await input('IMAGE_NAME').inputValue(),'example.invalid/demo')
          assert.equal(await input('IMAGE_TAG').inputValue(),'v1')
          await run('replicas','1')
          await dialog.getByRole('button',{name:'返回修改'}).click()
          await input('replicas').fill('0')
          const digest='sha256:'+'a'.repeat(64)
          await page.locator('.template-list .digest-toggle').click()
          await run('IMAGE_DIGEST',digest,'example.invalid/demo:v1@'+digest)
          await dialog.getByRole('button',{name:'返回修改'}).click()
          if (process.env.ROCK_DRILL_TAG_FIRST==='1') {
            await input('IMAGE_TAG').fill('v2')
            assert.equal(await input('IMAGE_DIGEST').inputValue(),'')
          } else await page.getByRole('button',{name:'清空摘要'}).click()
          await page.locator('.template-list .digest-toggle').click()
          const unit=key=>page.locator(`.quantity-field select[data-unit="${key}"]`)
          assert.equal(await unit('requests.cpu').inputValue(),'m')
          await input('requests.cpu').fill('100')
          await unit('requests.memory').selectOption('Gi')
          await input('requests.memory').fill('1')
          await run('IMAGE_TAG','v2','example.invalid/demo:v2')
          await dialog.getByText('100m',{exact:true}).waitFor()
          await dialog.getByText('1Gi',{exact:true}).waitFor()
        } else if (kind==='services') await run('targetPort','9081')
        else await run('path','/edited')
        if (kind==='services' && process.env.ROCK_DRILL_OVERWRITE==='1') {
          await dialog.locator('.edit-overwrite').filter({hasText:'Helm'}).waitFor()
          assert.ok(await dialog.getByRole('button',{name:'确认保存'}).isDisabled())
          await dialog.getByRole('checkbox',{name:/覆盖风险/}).check()
        }
        if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/${kind}-edit.png`})
        await dialog.getByRole('button',{name:'确认保存'}).click()
        await dialog.waitFor({state:'hidden'})
        await page.getByRole('button',{name:'修改配置'}).waitFor()
        await page.locator('.workload-detail .resource-title').filter({hasText:name}).waitFor()
        console.log(`Edit: ${kind} preflight, compare and apply OK`)
      }
      if (process.env.ROCK_DRILL_HISTORY==='1' && ['configmaps','secrets'].includes(kind)) {
        const history=`/${ns}/${kind}/${name}/${item.uid}/history`
        const {versions}= (await get(history)).data
        assert.equal(versions.length,kind==='secrets'?2:10)
        await page.getByRole('button',{name:'变更历史',exact:true}).click()
        const table=page.getByRole('table',{name:'历史版本'})
        await table.waitFor()
        if (kind==='secrets') {
          assert.equal(await table.getByRole('button').count(),0)
          await get(`${history}?version=${versions[0].id}`,409)
        } else {
          await table.getByRole('button',{name:/查看历史 YAML/}).first().click()
          await page.locator('.resource-history pre').filter({hasText:'change-11'}).waitFor()
          await page.getByRole('button',{name:'关闭预览'}).click()
          await table.getByRole('button',{name:'对比上一条'}).first().click()
          await page.locator('.resource-history .added').filter({hasText:'change-11'}).waitFor()
          await page.locator('.resource-history .removed').filter({hasText:'change-10'}).waitFor()
          if (process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/history.png`})
          await page.keyboard.press('Escape')
        }
        console.log(`History: ${kind} external watch, retention and preview OK`)
      }
      if (kind === 'ingresses') {
        await page.getByText(`${ns}.invalid`).first().waitFor()
        await page.getByText('drill-service').first().waitFor()
        if (process.env.ROCK_DRILL_NETWORK_SCREENSHOT) {
          await page.screenshot({path:process.env.ROCK_DRILL_NETWORK_SCREENSHOT, fullPage:true})
        }
      }
      await page.getByRole('button', {name:'YAML', exact:true}).click()
      await page.locator('.workload-detail pre').filter({hasText:name}).waitFor()
      assert.equal(await page.locator('.workload-detail').getByRole('button',{name:'修改配置'}).count(),0)
      checkRedaction(await page.content(), `${label} YAML`,kind,kind!=='secrets')
      if (kind==='ingresses' && process.env.ROCK_DRILL_SCREENSHOTS) await page.screenshot({path:`${process.env.ROCK_DRILL_SCREENSHOTS}/ingress-yaml.png`})
    }
    console.log('Resources: 12 collections, YAML views, masked Secret, external Deployment, filtering and refresh OK')
  }
  assert.equal(await page.locator('iframe').count(), 0)
}
