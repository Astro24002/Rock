'use strict';
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const assert = require('node:assert/strict');
const {randomUUID} = require('node:crypto');
const path = require('node:path');
const assets = path.resolve(__dirname, '../../backend/internal/controlplane/web/assets');
const origin = 'https://rock.test';
const user = {id: randomUUID(), display_name: '管理员', platform_admin: true};
const teams = [
  {team_id: randomUUID(), name: '研发团队', role: 'developer', roles: ['developer', 'admin']},
  {team_id: randomUUID(), name: '测试团队', role: 'admin'},
  {team_id: randomUUID(), name: '其他团队', role: 'release_manager'}
];
const [alpha, beta, other] = teams.map(t => t.team_id);
const environment = {id: randomUUID(), name: '测试', protection: 'test', access_level: 'normal'};
const target = {id: randomUUID(), name: 'east-01', kind: 'kubernetes', namespace: 'qa', version: 3, environment_id: environment.id};
const second = {...target, id: randomUUID(), name: 'west-02', namespace: 'staging'};
const app = {id: randomUUID(), name: '订单中心', slug: 'orders', team_id: alpha};
const cursor = randomUUID();
const source = {target_id: target.id, target_version: 3, read_only: true, namespace: target.namespace,
  cluster_uid: randomUUID(), namespace_uid: randomUUID()};
const hash = c => 'sha256:' + c.repeat(64);
const workload = {name: 'orders-api', uid: randomUUID(), manager: 'argocd',
  images: ['registry.example/qa/orders@' + hash('a'), 'unknown'], config_digest: hash('b')};
const snapshot = {...source, truncated: true, deployments: [
  {...workload, name: 'worker', uid: randomUUID(), manager: 'unknown', preview_hash: hash('c')},
  {...workload, preview_hash: hash('d')}
]};
const record = {...source, ...workload, id: randomUUID(), application_id: app.id,
  created_at: '2026-12-01T08:15:00Z', created_by: user.id};
const manual = {...record, manager: 'manual', images: [workload.images[0], 'registry.example/qa/sidecar@' + hash('e')]};
const reviewer = {...user, id: randomUUID(), display_name: '审批人', platform_admin: false};
function handover(start = Date.now(), planHash = hash('f')) {
  return {id: randomUUID(), requested_by: user.id, requested_at: new Date(start).toISOString(),
    expires_at: new Date(start + 900000).toISOString(), plan_hash: planHash,
    images: manual.images.map((image, i) => ({image, registry_key: 'team-registry-' + i, registry_version: 7 + i}))};
}

(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 920}, serviceWorkers: 'block'});
    page.setDefaultTimeout(5000);
    const errors = [], writes = [], reads = [];
    let records = [], preview = snapshot, conflict = true, noApps = false, failedHistory = false;
    let hold, previewStatus = 200, invalidResult = false;
    let actor = user;
    page.on('pageerror', error => errors.push(error.message));
    await page.addInitScript(([id, team]) => {
      const key = 'rock.current-team.' + id;
      if (!sessionStorage.getItem(key)) sessionStorage.setItem(key, team);
    }, [user.id, alpha]);
    await page.route('**/*', async route => {
      const req = route.request(), url = new URL(req.url()), p = url.pathname, method = req.method();
      const ok = data => route.fulfill({json: {data}});
      const error = (status, message) => route.fulfill({status, json: {error: {message}}});
      try {
        assert.equal(url.origin, origin);
        const [, team, endpoint] = p.match(/^\/v1\/teams\/([^/]+)(\/.*)$/) || [];
        if (team) assert.equal(req.headers()['x-active-team-id'], team);
        if (method !== 'GET') {
          assert.equal(team, alpha);
          const key = req.headers()['idempotency-key'];
          assert.ok(key && !writes.includes(key));
          writes.push(key);
          if (method === 'POST') {
            if (endpoint === `/discovery/imports/${record.id}/handover`) {
              assert.equal(actor.id, user.id);
              assert.deepEqual(req.postDataJSON(), {confirm: true});
              if (invalidResult) return ok({});
              const plan = handover();
              records = [{...manual, handover: plan}];
              return ok(plan);
            }
            if (endpoint === `/discovery/imports/${record.id}/approve`) {
              const plan = records[0].handover;
              assert.equal(actor.id, reviewer.id);
              assert.notEqual(actor.id, plan.requested_by);
              assert.deepEqual(req.postDataJSON(), {confirm: true, plan_hash: plan.plan_hash});
              if (conflict) {
                records = [{...manual, handover: handover(Date.now(), hash('1'))}];
                return error(409, '移交计划已变化');
              }
              const approved = {...plan, approved_by: actor.id, approved_at: new Date().toISOString()};
              records = [{...manual, handover: approved}];
              return ok(approved);
            }
            assert.equal(endpoint, '/discovery/imports');
            assert.deepEqual(req.postDataJSON(), {application_id: app.id, target_id: target.id, target_version: 3,
              read_only: true, name: workload.name, uid: workload.uid, preview_hash: hash('d')});
            if (conflict) return error(409, '预览已变化');
            if (invalidResult) return ok({});
            if (hold) await hold;
            records = [record];
            return ok(record);
          }
          assert.equal(method, 'DELETE');
          assert.equal(endpoint, '/discovery/imports/' + record.id);
          assert.equal(req.postData(), null);
          records = [];
          return ok({});
        }
        if (req.resourceType() === 'document') return route.fulfill({path: path.join(assets, p === '/workbench' ? '../dist/console.html' : 'index.html')});
        if (/^\/assets\/[\w-]+\.js$/.test(p)) return route.fulfill({path:path.join(assets,'../dist',p)});
        if (/^\/[\w.-]+\.(js|css|woff2)$/.test(p)) return route.fulfill({path: path.join(assets, p)});
        if (p === '/v1/auth/session') return ok({session_id: 'browser-only'});
        if (p === '/v1/me') return ok(actor);
        if (p === '/v1/me/teams') return ok(teams);
        if (endpoint === '/delivery') {
          assert.notEqual(team, other);
          return ok({environments: [environment], targets: team === alpha ? [target, second, {...target, kind: 'compose'},
            {...target, namespace: 'kube-system'}] : []});
        }
        if (endpoint === '/applications') {
          if (team !== alpha || noApps) return ok({items: []});
          if (!url.search) return ok({items: [{...app, id: cursor, archived: true}], next_cursor: cursor});
          assert.equal(url.searchParams.get('cursor'), cursor);
          return ok({items: [app]});
        }
        if (endpoint?.startsWith('/discovery/')) {
          assert.notEqual(team, other);
          reads.push(endpoint);
          if (endpoint === '/discovery/imports') {
            if (failedHistory) return error(503, '关联记录暂不可用');
            return ok(team === alpha ? records : []);
          }
          assert.equal(team, alpha);
          assert.equal(endpoint, '/discovery/targets/' + target.id);
          assert.equal(url.search, '?read_only=true');
          if (hold) await hold;
          return previewStatus === 200 ? ok(preview) : error(previewStatus, '资源读取失败');
        }
        return ok([]);
      } catch (e) {
        errors.push(e.message);
        return error(500, '非预期请求');
      }
    });

    const root = page.locator('#discovery-content');
    const button = name => root.getByRole('button', {name, exact: true});
    const see = value => root.getByText(value).first().waitFor();
    const team = id => page.selectOption('#team-select', id, {force: true});
    const select = root.getByRole('combobox', {name: '部署目标 / 命名空间'});
    const refresh = () => button('刷新目标和关联记录').click();
    const observe = async () => {
      await select.selectOption(target.id);
      await button('只读预览').click();
    };
    const capture = async name => {
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      if (process.env.ROCK_DISCOVERY_SHOTS) await page.screenshot({path: path.join(process.env.ROCK_DISCOVERY_SHOTS, name + '.png'), fullPage: true});
    };
    const associate = async () => {
      await button('关联应用').last().click();
      const dialog = root.getByRole('dialog');
      await dialog.getByText('east-01 / qa / orders-api').waitFor();
      assert.equal(await dialog.locator('option').count(), 2);
      await dialog.getByRole('combobox').selectOption(app.id);
      assert.ok(await button('确认关联').isDisabled());
      await dialog.getByRole('checkbox').check();
      if (page.viewportSize().width === 375) await capture('confirm');
      await button('确认关联').click();
    };

    await page.clock.install();
    await page.goto(origin + '/team/discovery');
    await see('暂无有效关联');
    assert.deepEqual(reads, ['/discovery/imports']);
    assert.equal(await select.locator('option').count(), 3);
    assert.ok(await button('只读预览').isDisabled());
    await observe();
    await see('结果已截断');
    await see('未知镜像');
    for (const value of [source.cluster_uid, source.namespace_uid, workload.uid, workload.images[0], workload.config_digest, 'Argo CD', '未知']) await see(value);
    assert.doesNotMatch(await root.innerText(), /健康|运行正常|已部署|发布版本/);
    assert.equal(writes.length, 0);
    await capture('preview');
    await associate();
    await see('请核对最新记录');
    await select.waitFor();
    assert.equal(await select.inputValue(), '');
    assert.equal(await button('关联应用').count(), 0);
    conflict = false;
    await observe();
    await associate();
    await see('已建立只读关联');
    await see('订单中心');
    await root.locator('summary').click();
    await see(workload.uid);
    await observe();
    await see('已有关联');
    await page.setViewportSize({width: 375, height: 812});
    await capture('mobile');
    page.once('dialog', d => d.dismiss());
    await button('解除关联').click();
    assert.equal(writes.length, 2);
    page.once('dialog', d => d.accept());
    await button('解除关联').click();
    await see('已解除关联');
    await see('暂无有效关联');
    assert.equal(writes.length, 3);

    invalidResult = true;
    await observe();
    await associate();
    await see('操作结果无法确认');
    assert.doesNotMatch(await root.innerText(), /已建立只读关联/);
    invalidResult = false;

    preview = {...snapshot, truncated: false, deployments: []};
    await observe();
    await see('没有可用的 Deployment');
    preview = {...snapshot, read_only: false};
    await observe();
    await see('无法核对只读预览');
    assert.equal(await button('关联应用').count(), 0);
    previewStatus = 502;
    await observe();
    await see('资源读取失败');
    preview = snapshot;
    previewStatus = 200;
    failedHistory = true;
    await refresh();
    await see('关联记录暂不可用');
    await observe();
    assert.ok(await button('关联应用').first().isDisabled());
    failedHistory = false;
    noApps = true;
    await refresh();
    await see('暂无可关联');
    await observe();
    assert.ok(await button('关联应用').first().isDisabled());
    noApps = false;
    await refresh();

    for (const change of [() => select.selectOption(second.id), () => team(beta)]) {
      let release;
      hold = new Promise(resolve => { release = resolve; });
      const pending = page.waitForRequest('**/discovery/targets/*');
      await observe();
      await pending;
      await change();
      const response = page.waitForResponse('**/discovery/targets/*');
      release();
      await (await response).finished();
      hold = null;
      await page.waitForLoadState('networkidle');
      assert.doesNotMatch(await root.innerText(), /orders-api|关联应用/);
    }
    await see('暂无 Kubernetes 目标');
    await team(alpha);
    await observe();
    let resume;
    hold = new Promise(resolve => { resume = resolve; });
    const posted = page.waitForRequest(req => req.method() === 'POST');
    await associate();
    await posted;
    await team(beta);
    await see('暂无 Kubernetes 目标');
    const response = page.waitForResponse(res => res.request().method() === 'POST');
    resume();
    await (await response).finished();
    hold = null;
    await page.waitForLoadState('networkidle');
    assert.doesNotMatch(await root.innerText(), /已建立只读关联|订单中心|orders-api/);
    await team(alpha);
    await see('订单中心');
    assert.equal(writes.length, 5);
    assert.equal(await button('申请移交').count(), 0);
    const dialog = root.getByRole('dialog');
    const check = dialog.getByRole('checkbox');
    const confirm = async name => {
      assert.ok(await button(name).isDisabled());
      await check.check();
      await button(name).click();
    };
    records = [manual];
    environment.access_level = 'protected';
    await refresh();
    await see('环境受保护');
    assert.equal(await button('申请移交').count(), 0);
    environment.access_level = 'normal';
    records = [{...manual, images: ['registry.example/qa/orders:latest']}];
    await refresh();
    await see('镜像未固定摘要');
    assert.equal(await button('申请移交').count(), 0);
    records = [{...manual, handover: handover(Date.now() - 960000)}];
    await refresh();
    await see('移交已过期');
    assert.equal(await button('审核移交').count(), 0);
    await button('重新申请').click();
    await button('取消').click();
    records = [manual];
    await refresh();
    await button('申请移交').click();
    for (const value of ['rock.dev/team-id=' + alpha, 'rock.dev/handover=' + manual.id, '加密快照', '15 分钟']) {
      await dialog.getByText(value).waitFor();
    }
    assert.equal(writes.length, 5);
    invalidResult = true;
    await confirm('确认申请');
    await see('移交结果无法确认');
    invalidResult = false;
    await button('申请移交').click();
    await confirm('确认申请');
    await see('已提交移交申请');
    await see('待审批');
    assert.equal(await button('审核移交').count(), 0);
    await button('查看移交计划').click();
    await dialog.getByText(user.id).waitFor();
    assert.equal(await check.count(), 0);
    assert.equal(await button('确认批准移交').count(), 0);
    await button('关闭').click();
    actor = reviewer;
    await page.setViewportSize({width: 1440, height: 920});
    await page.evaluate(() => loadIdentity());
    await button('审核移交').click();
    const plan = records[0].handover;
    for (const value of [source.cluster_uid, source.namespace_uid, manual.uid, user.id, plan.plan_hash,
      '手动管理 → Rock 独占管理', '配置不变', '不写入集群', '不可撤销', ...manual.images, 'team-registry-0 · 版本 7', 'team-registry-1 · 版本 8']) {
      await dialog.getByText(value).waitFor();
    }
    assert.equal(await dialog.evaluate(d => d.scrollWidth <= d.clientWidth), true);
    assert.ok(await dialog.getByText(plan.plan_hash).evaluate(el => el.clientHeight <= Math.ceil(parseFloat(getComputedStyle(el).lineHeight))));
    await capture('discovery-handover');
    await check.check();
    await button('取消').click();
    assert.equal(writes.length, 7);
    conflict = true;
    await button('审核移交').click();
    await confirm('确认批准移交');
    await see('移交计划已变化');
    assert.equal(await dialog.count(), 0);
    conflict = false;
    await button('审核移交').click();
    await dialog.getByText(hash('1')).waitFor();
    await confirm('确认批准移交');
    await see('已批准移交');
    await see('不可解除关联');
    assert.equal(await button('解除关联').count(), 0);
    await button('查看移交记录').click();
    await dialog.getByText(reviewer.id).waitFor();
    assert.equal(await check.count(), 0);
    await button('关闭').click();
    records = [{...manual, handover: {...plan, images: plan.images.slice(1)}}];
    await refresh();
    await see('移交记录无效');
    assert.equal(await root.locator('tbody button').count(), 0);
    records = [{...manual, handover: handover()}];
    await refresh();
    await button('审核移交').click();
    await check.check();
    await page.clock.fastForward(16 * 60 * 1000);
    await dialog.getByText('移交申请已过期', {exact: false}).waitFor();
    assert.ok(await button('确认批准移交').isDisabled());
    await button('取消').click();
    await button('重新申请').waitFor();
    actor = user;
    records = [];
    await page.evaluate(() => loadIdentity());
    await observe();
    await button('关联应用').last().click();
    await team(other);
    await page.waitForURL('**/workbench');
    await page.locator('.wb-layout').waitFor();
    assert.equal(await root.count(), 0);
    assert.equal(await page.locator('.side-link[href="/team/discovery"]').count(), 0);
    await page.goto(origin + '/team/discovery');
    await page.waitForURL('**/workbench');
    await team(alpha);
    await page.click('.side-link[href="/team/discovery"]');
    previewStatus = 403;
    await observe();
    await see('没有权限访问');
    assert.equal(await root.locator('select,button').count(), 0);
    previewStatus = 200;
    await page.evaluate(() => loadIdentity());
    await observe();
    await see('orders-api');
    teams[0].roles = ['developer'];
    await page.evaluate(() => { void loadIdentity(); });
    await page.waitForURL('**/workbench');
    await page.locator('.wb-layout').waitFor();
    assert.equal(await root.count(), 0);
    assert.equal(writes.length, 9);
    assert.deepEqual(errors, []);
    console.log('Discovery mock browser checks passed.');
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
