'use strict';
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const assert = require('node:assert/strict');
const path = require('node:path');
const assets = path.resolve(__dirname, '../../backend/internal/controlplane/web/assets');
const teams = [
  {team_id: 'alpha', name: '研发团队', role: 'developer'},
  {team_id: 'beta', name: '测试团队', role: 'viewer'},
  {team_id: 'empty', name: '新团队', role: 'admin'}
];
const id = n => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const binding = (n, application) => ({binding_id: id(n), application, environment_id: 'qa', environment: '测试环境',
  protection: 'test', access_level: 'normal', target: 'east-01', namespace: 'qa', runtime: {health: 'unknown'}});
const bindings = {alpha: [{environment: '未绑定'}, binding(1, '网关'), binding(2, '订单服务')], beta: [binding(3, '数据服务')], empty: []};
const url = 'https://rock.test/observability';
const end = '2026-12-20T08:10:00Z';
const ago = minutes => new Date(Date.parse(end) - minutes * 60000).toISOString();
const raw = '<img src=x onerror=alert(1)>isolated-log';
const trace = '3c456ed701ac47819fbb141072a962ac';
const api = id(21), db = id(22), worker = id(23), queue = id(24);

function snapshot(minutes, logs) {
  const step = minutes === 360 ? 180 : 60;
  const metric = (name, unit, base) => ({name, unit, source: 'prometheus', status: 'ok', truncated: false,
    samples: Array.from({length: minutes * 60 / step}, (_, i) => ({
      at: ago(minutes - (i + 1) * step / 60), value: i % 3 ? base * (0.92 + Math.sin(i) / 15) : base
    }))});
  return {
    start: ago(minutes), end: end.replace('Z', '.000456Z'), collected_at: ago(0), step_seconds: step,
    deployments: [{id: id(8), generation: 5, revision: 3, config_version: 2, status: 'succeeded', created_at: ago(12), finished_at: ago(8)}],
    deployments_truncated: false,
    topology: {status: 'ok', components: [
      {id: api, name: '订单 API', resources: [{kind: 'Deployment', name: 'orders-api', uid: ''},
        {kind: 'Pod', name: 'orders-api-k7jh2', uid: id(11)}], depends_on: [db]},
      {id: db, name: '订单库', resources: [{kind: 'Service', name: 'orders-db', uid: ''}], depends_on: []},
      {id: worker, name: '异步处理', resources: [{kind: 'Pod', name: 'worker-9kc2m', uid: id(13)}], depends_on: [queue]},
      {id: queue, name: '消息队列', resources: [], depends_on: []}
    ]},
    traces: {status: 'ok', calls: [
      {trace_id: trace, from: api, to: queue, at: ago(4), duration_ms: 18.25},
      {trace_id: 'ba8c33238ef34a8caf4fa122ce132411', from: queue, to: worker, at: ago(1), duration_ms: 6},
      {trace_id: trace, from: worker, to: api, at: ago(3), duration_ms: 142}
    ]},
    metrics: [metric('cpu', 'cores', 0.65), metric('memory', 'bytes', 512 * 1048576), metric('requests', 'count', 110),
      metric('success_rate', 'ratio', 0.99), metric('p95', 'seconds', 0.135)],
    alerts: {source: 'alertmanager', status: 'ok', truncated: false, items: [
      {source: 'alertmanager', fingerprint: 'a', name: 'HighLatency', severity: 'critical', state: 'active', starts_at: ago(2), ends_at: ago(-10)},
      {source: 'alertmanager', fingerprint: 'b', name: 'MemoryPressure', severity: 'warning', state: 'resolved', starts_at: ago(10), ends_at: ago(5)}
    ]},
    logs: {source: 'loki', status: logs ? 'ok' : 'not_requested', truncated: logs, lines: logs ? [{at: ago(2), text: raw}] : []}
  };
}

(async () => {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({viewport: {width: 1440, height: 960}, timezoneId: 'America/Los_Angeles'});
    page.setDefaultTimeout(6000);
    const errors = [], calls = [];
    page.on('pageerror', error => errors.push(error.message));
    let mode = '', resume;
    await page.route('**/*', async route => {
      const req = route.request(), {pathname: p, searchParams: params} = new URL(req.url());
      if (req.resourceType() === 'document') return route.fulfill({path: path.join(assets, 'index.html'),
        headers: {'Content-Security-Policy': "default-src 'self'; script-src 'self'; style-src 'self'"}});
      if (/^\/[\w.-]+\.(js|css|woff2)$/.test(p)) return route.fulfill({path: path.join(assets, p)});
      let data = [];
      if (p === '/v1/auth/session') data = {session_id: 'session'};
      if (p === '/v1/me') data = {id: 'me', display_name: '测试用户', platform_admin: true};
      if (p === '/v1/me/teams') data = teams;
      if (p.endsWith('/runtime') || p.endsWith('/telemetry')) {
        const team = p.split('/')[3];
        assert.equal(req.method(), 'GET');
        assert.equal(req.headers()['x-active-team-id'], team);
        data = bindings[team];
        if (p.endsWith('/telemetry')) {
          const binding = p.split('/')[5], minutes = Number(params.get('minutes')), logs = params.get('logs') === 'true';
          assert.ok(data.some(item => item.binding_id === binding));
          assert.equal(p, `/v1/teams/${team}/bindings/${binding}/telemetry`);
          assert.ok([15, 60, 360].includes(minutes));
          assert.equal(params.toString(), `minutes=${minutes}&logs=${logs}`);
          assert.equal(req.headers()['x-rock-csrf'], '1');
          calls.push({team, binding, minutes, logs});
          data = snapshot(minutes, logs);
          if (mode === 'outage') {
            data.metrics[0].status = 'unavailable';
            data.metrics[1].status = 'disabled';
            data.metrics[2].samples = [{at: ago(0), value: 0}];
            data.metrics[3].samples = [{at: ago(0), value: 1}];
            data.alerts.status = 'unavailable';
            data.logs.status = 'disabled';
            data.topology.status = 'forbidden';
            data.traces.status = 'unavailable';
            data.deployments_truncated = true;
          }
          if (mode === 'partial') {
            data.metrics[0].samples.splice(5, 2);
            data.metrics[0].truncated = true;
            data.metrics[1].status = 'no_samples';
            data.alerts.truncated = true;
            data.logs.status = logs ? 'unavailable' : 'not_requested';
            data.traces.status = 'no_samples';
          }
          if (mode === 'unsampled') data.traces.calls = [];
          if (mode === 'unsafe') {
            data.traces.truncated = true;
            const component = data.topology.components[0], sample = data.traces.calls[0];
            component.name = '<img src=x onerror=alert(1)>api';
            component.resources[0].name = '<a href="/unexpected">resource</a>';
            component.depends_on.push('unknown-id');
            sample.trace_id = '<script>alert(1)</script>';
            data.traces.calls.push(...[{from: 'unknown-id'}, {to: 'unknown-id'}, {at: ago(-1)},
              {at: ago(minutes + 1)}, {at: 'invalid'}, {duration_ms: -1}].map(fields => ({...sample, trace_id: 'invalid-call', ...fields})));
          }
          if (mode === 'missing') data = {start: ago(minutes), end, deployments: []};
          if (mode === 'denied') return route.fulfill({status: 403, json: {error: {message: raw}}});
          if (mode === 'delay' && logs) await new Promise(resolve => { resume = resolve; });
          if (team === 'beta') {
            data.logs = snapshot(minutes, true).logs;
            data.topology = {status: 'disabled'};
            data.traces.status = 'forbidden';
          }
        }
      }
      return route.fulfill({json: {data}});
    });

    const root = page.locator('#telemetry-content');
    const action = name => root.getByRole('button', {name, exact: true});
    const select = root.getByRole('combobox', {name: '应用与环境'});
    const scope = root.getByRole('combobox', {name: '拓扑与链路'});
    const search = root.getByRole('searchbox', {name: '统一查询'});
    const graph = root.locator('.tm-topology'), samples = root.locator('.tm-calls');
    const components = graph.locator('tbody tr:visible'), sampled = samples.locator('tbody tr:visible');
    const read = action('读取历史日志');
    const changeTeam = name => page.selectOption('#team-select', name, {force: true});
    const capture = async name => {
      const overflow = await root.evaluate(node => node.scrollWidth - node.clientWidth);
      assert.ok(overflow <= 1, `overflow: ${overflow}`);
      if (process.env.ROCK_TELEMETRY_SHOTS) await page.screenshot({path: path.join(process.env.ROCK_TELEMETRY_SHOTS, name + '.png'), fullPage: true});
    };
    await page.goto(`${url}?team=alpha&binding=${id(2)}&logs=true`);
    await read.waitFor();
    assert.equal(await select.inputValue(), id(2));
    assert.equal(await select.locator('option').count(), 2);
    assert.deepEqual(calls, [{team: 'alpha', binding: id(2), minutes: 15, logs: false}]);
    assert.equal(await root.locator('svg rect').count(), 75);
    assert.match(await root.innerText(), /15 个样本/);
    assert.deepEqual(await root.locator('.tm-metric b').allTextContents(), ['0.641 核', '504.853 MiB', '108.464 次', '97.618 %', '133.115 ms']);
    assert.deepEqual(await root.locator('li time').allTextContents(), [2, 5, 8, 10, 12].map(m => ago(m).slice(0, 19).replace('T', ' ')));
    assert.equal(await root.getByText('已恢复').count(), 1);
    assert.equal(await root.locator('li a').first().getAttribute('href'), `/releases?team=alpha&deployment=${id(8)}`);
    assert.equal(await root.getByText('运行详情').getAttribute('href'), `/runtime?team=alpha&binding=${id(2)}`);
    await capture('desktop');
    assert.equal(await components.count(), 4);
    assert.deepEqual(await graph.locator('th').allTextContents(), ['组件', '资源归属', '声明依赖']);
    assert.match(await components.first().innerText(), /Deployment \/ orders-api/);
    assert.deepEqual(await sampled.locator('time').allTextContents(), [1, 3, 4].map(m => ago(m).slice(0, 19).replace('T', ' ')));
    await components.first().getByRole('button', {name: '订单 API'}).click();
    assert.equal(await scope.inputValue(), api);
    assert.equal(await components.count(), 1);
    assert.equal(await components.locator('td').last().innerText(), '订单库');
    assert.deepEqual(await sampled.locator('button').allTextContents(), ['异步处理', '订单 API', '订单 API', '消息队列']);
    assert.match(await samples.innerText(), /18\.25 ms/);
    assert.doesNotMatch(await samples.innerText(), /订单库/);
    await capture('component');
    await components.getByRole('button', {name: '订单库'}).click();
    assert.equal(await scope.inputValue(), db);
    assert.equal(await sampled.count(), 0);
    assert.match(await samples.innerText(), /暂无调用采样，不能据此判断组件间没有依赖/);
    await scope.selectOption('');
    await sampled.first().getByRole('button', {name: '消息队列'}).click();
    assert.equal(await scope.inputValue(), queue);
    assert.equal(await sampled.count(), 2);
    await search.fill(trace.toUpperCase());
    assert.equal(await sampled.count(), 1);
    await scope.selectOption('');
    assert.equal(await sampled.count(), 2);
    await sampled.first().getByRole('button', {name: '订单 API'}).click();
    assert.equal(await search.inputValue(), '');
    assert.match(await components.innerText(), /orders-api-k7jh2/);
    await scope.selectOption('');
    await search.fill(id(11));
    assert.equal(await components.count(), 1);
    assert.match(await components.innerText(), /orders-api-k7jh2/);
    assert.match(await samples.innerText(), /没有匹配的记录/);
    assert.doesNotMatch(await samples.innerText(), /暂无调用采样/);
    await search.fill('highlatency');
    assert.equal(await root.locator('.tm-events li:visible').count(), 1);
    await search.fill('cpu');
    assert.equal(await root.locator('.tm-metric:visible').count(), 1);
    await search.fill('isolated-log');
    assert.equal(await root.locator('.tm-hits').innerText(), '0 条匹配');
    assert.equal(calls.length, 1);
    assert.equal(page.url(), `${url}?team=alpha&binding=${id(2)}&logs=true`);
    await read.click();
    await root.getByText(raw).waitFor();
    assert.equal(await root.locator('.tm-hits').innerText(), '1 条匹配');
    await search.fill('');
    await capture('logs');
    await root.getByText('历史日志已截断').waitFor();
    assert.equal(await root.locator('img').count(), 0);
    assert.doesNotMatch(await page.evaluate(() => JSON.stringify(state.history)), new RegExp(`isolated-log|${trace}|orders-api`));
    await search.fill('isolated-log');
    await action('清除日志').click();
    assert.ok(!(await root.textContent()).includes(raw));
    assert.equal(await root.locator('.tm-hits').innerText(), '0 条匹配');
    await action('1 小时').click();
    await read.waitFor();
    assert.equal(await search.inputValue(), '');
    assert.equal(calls.at(-1).minutes, 60);
    await action('6 小时').click();
    await read.waitFor();
    assert.equal(calls.at(-1).minutes, 360);
    await select.selectOption(id(1));
    await read.waitFor();
    assert.ok(page.url().endsWith(`?team=alpha&binding=${id(1)}`));
    assert.equal(calls.at(-1).binding, id(1));
    await page.setViewportSize({width: 375, height: 812});
    await capture('mobile');
    await page.setViewportSize({width: 1440, height: 960});
    mode = 'outage';
    await action('刷新').click();
    await root.getByText('发布记录已截断').waitFor();
    assert.match(await root.innerText(), /告警快照 · Alertmanager · 数据源不可用/);
    assert.match(await root.innerText(), /未启用/);
    assert.equal(await root.getByText('无请求').count(), 2);
    assert.doesNotMatch(await root.innerText(), /100 %|已恢复|HighLatency/);
    assert.equal(await read.count(), 0);
    assert.match(await graph.innerText(), /无权访问/);
    assert.match(await samples.innerText(), /数据源不可用/);
    assert.doesNotMatch(await root.textContent(), new RegExp(`orders-api|${trace}`));
    await capture('outage');
    mode = 'unsampled';
    await action('刷新').click();
    await read.waitFor();
    assert.match(await samples.innerText(), /暂无调用采样，不能据此判断组件间没有依赖/);
    assert.equal(await components.count(), 4);
    await capture('unsampled');
    mode = 'unsafe';
    await action('刷新').click();
    await read.waitFor();
    assert.equal(await sampled.count(), 3);
    assert.match(await graph.innerText(), /<img src=x/);
    assert.match(await samples.innerText(), /<script>alert/);
    assert.match(await samples.innerText(), /调用采样已截断/);
    assert.equal(await root.locator('.tm-topology, .tm-calls').locator('img, a, script').count(), 0);
    assert.doesNotMatch(await root.textContent(), /unknown-id|invalid-call/);
    mode = 'missing';
    await action('刷新').click();
    await root.getByText('此时间窗内暂无发布记录').waitFor();
    assert.match(await graph.innerText(), /数据缺失/);
    assert.match(await samples.innerText(), /数据缺失/);
    assert.match(await root.innerText(), /数据缺失/);
    mode = 'denied';
    await action('刷新').click();
    await root.getByText('无权读取当前团队的观测数据。').waitFor();
    assert.ok(!(await page.locator('body').textContent()).includes('isolated-log'));
    mode = '';
    const before = calls.length;
    await page.goto(`${url}?binding=${id(3)}`);
    await root.getByText('应用绑定不存在或无权访问。').waitFor();
    assert.equal(calls.length, before);
    await page.goto(`${url}?binding=${id(2)}`);
    await read.waitFor();
    await read.click();
    await root.getByText(raw).waitFor();
    await page.locator('.side-link[href="/runtime"]').click();
    assert.equal(await root.textContent(), '');
    await page.goBack();
    await read.waitFor();
    assert.equal(calls.at(-1).logs, false);
    mode = 'partial';
    await read.click();
    await root.getByText('告警快照已截断').waitFor();
    assert.equal(await root.locator('.tm-metric').first().getByText('已截断').count(), 1);
    assert.equal((await root.locator('.tm-metric path').first().getAttribute('d')).split('M').length, 3);
    assert.match(await root.innerText(), /暂无样本/);
    assert.match(await samples.innerText(), /暂无调用采样/);
    assert.equal(await sampled.count(), 0);
    assert.match(await root.locator('.tm-logs').innerText(), /数据源不可用/);
    assert.ok(!(await root.textContent()).includes(raw));
    mode = 'denied';
    await action('重新读取').click();
    await root.getByText('无权读取历史日志。').waitFor();
    assert.equal(await page.evaluate(() => JSON.stringify(state.history).includes('isolated-log')), false);
    mode = 'delay';
    await action('刷新').click();
    await read.waitFor();
    await scope.selectOption(worker);
    await search.fill(trace);
    const pending = page.waitForRequest('**/telemetry?minutes=15&logs=true');
    await read.click();
    await pending;
    await changeTeam('beta');
    await root.getByText('无权读取历史日志。').waitFor();
    resume();
    assert.equal(await select.inputValue(), id(3));
    assert.equal(await search.inputValue(), '');
    assert.equal(await scope.inputValue(), '');
    assert.match(await samples.innerText(), /无权访问/);
    assert.doesNotMatch(await root.textContent(), new RegExp(`orders-api|${trace}|isolated-log`));
    assert.equal(await read.count(), 0);
    assert.equal(page.url(), url);
    await action('刷新').click();
    await root.getByText('无权读取历史日志。').waitFor();
    assert.doesNotMatch(await root.textContent(), /isolated-log|订单服务/);
    assert.deepEqual(calls.filter(c => c.logs), Array(5).fill({team: 'alpha', binding: id(2), minutes: 15, logs: true}));
    await changeTeam('empty');
    await root.getByText('当前团队暂无应用绑定。').waitFor();
    assert.deepEqual(errors, []);
    console.log('Telemetry windows, topology, sampled calls, unified search, UTC events, outages, explicit logs and team isolation passed');
  } finally { await browser.close(); }
})().catch(error => { console.error(error); process.exitCode = 1; });
