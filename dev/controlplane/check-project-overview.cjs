'use strict';
const assert = require('node:assert/strict');
const path = require('node:path');
const {chromium} = require(process.env.ROCK_PLAYWRIGHT_MODULE || 'playwright');
const assets = path.resolve(__dirname, '../../backend/internal/controlplane/web/assets');
const project = {team_id:'team-a', id:'project-a', repository_url:'https://git.example.test/platform/payments-service.git', default_branch:'main'};
const base = '/v1/teams/team-a/projects/project-a';
const detail = '/projects/detail?team=team-a&project=project-a&view=integration';
const feature = 'feature/rates+tax';
const created = '2026-03-15T08:40:00Z';
const plans = [
  {id:'plan-1', name:'支付服务镜像', enabled:true},
  {id:'plan-2', name:'集成测试', enabled:false},
  {id:'plan-3', name:'预发布', enabled:true}
];
function run(id, plan_id, status, plan_name) {
  return {id, branch:'main', status, created_at:created, configuration:{dockerfile:{plan_id, plan_name}}};
}
const runs = [
  run('adhoc000', '', 'failed', '预发布'),
  run('latest01', 'plan-1', 'running', '旧名称'),
  run('latest02', 'plan-2', 'failed', '支付服务镜像'),
  run('earlier1', 'plan-1', 'succeeded', '支付服务镜像')
];
const html = `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="stylesheet" href="/styles.css"><link rel="stylesheet" href="/project-overview.css">
  <body style="padding:16px;background:white"><section id="project-overview-view" data-project-panel="overview"></section>
  <script src="/rock-icons.js"></script><script>
    function detailProject(){ return ${JSON.stringify(project)}; }
    async function request(label,method,path,options){
      if (!options.auth || !options.background) throw Error('Missing read options');
      const res=await fetch(path,{method,headers:{'X-Active-Team-Id':options.teamID}});
      return {ok:res.ok,status:res.status,payload:await res.json()};
    }
  </script><script src="/project-overview.js"></script></body></html>`;

async function check(browser, width) {
  const page = await browser.newPage({viewport:{width,height:900}, permissions:['clipboard-read','clipboard-write']});
  page.setDefaultTimeout(4000);
  const issues = [];
  page.on('pageerror', err => issues.push(err.message));
  let failRuns = false, failApps = false, release, releaseApps, holdApps = false;
  const blocked = new Promise(resolve => { release = resolve; });
  const blockedApps = new Promise(resolve => { releaseApps = resolve; });
  await page.route('**/*', async route => {
    const req = route.request(), url = new URL(req.url()), p = url.pathname;
    if (p === '/projects/detail') return route.fulfill({contentType:'text/html', body:html});
    if (/\.(js|css|woff2)$/.test(p)) return route.fulfill({path:path.join(assets, path.basename(p))});
    if (req.method() !== 'GET' || req.headers()['x-active-team-id'] !== project.team_id) issues.push(req.url());
    const ok = data => route.fulfill({json:{data}});
    const fail = () => route.fulfill({status:503, json:{error:{code:'UNAVAILABLE'}}});
    if (p === base + '/build-plans') return ok({items:plans});
    if (p === base + '/ci/runs') return failRuns ? fail() : ok(runs);
    if (p === '/v1/teams/team-a/applications' && url.search === '?project_id=project-a') {
      if (holdApps) await blockedApps;
      return failApps ? fail() : ok({items:[{name:'支付网关',slug:'gateway',version:4,archived:false}]});
    }
    if (p === base + '/repository') {
      const branch = url.searchParams.get('branch') || 'main';
      if (branch === 'slow') await blocked;
      return ok({branch,main_branch:'main',branches:['main',feature,'slow'].map(name => ({name})),
        commits:[{message:branch + ' <fix>',author:'张明',sha:'a'.repeat(40),committed_at:created}]});
    }
    if (p.startsWith('/v1/teams/team-a/projects/project-b/')) {
      if (p.endsWith('/repository')) return ok({branches:[], commits:[]});
      if (p.endsWith('/build-plans')) return ok({items:[]});
      if (p.endsWith('/ci/runs')) return ok([]);
    }
    if (url.pathname + url.search === '/v1/teams/team-a/applications?project_id=project-b') return ok({items:[]});
    issues.push(req.url());
    return route.abort();
  });
  const context = value => page.evaluate(detail => {
    document.dispatchEvent(new CustomEvent('rock-overview-context',{detail}));
  }, value);
  const root = page.locator('#project-overview-view');
  const loaded = text => root.getByText(text,{exact:true}).waitFor();
  const noOverflow = async () => {
    await page.evaluate(() => document.fonts.ready);
    assert.equal(await root.evaluate(el => el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= innerWidth), true);
  };
  await page.goto('https://overview.test/projects/detail?team=team-a&project=project-a');
  await Promise.all(['main <fix>', '支付网关', '执行中', '失败', '近期无记录'].map(loaded));
  await noOverflow();
  await root.getByRole('button',{name:'复制 Git 地址'}).click();
  await loaded('已复制');
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), project.repository_url);
  assert.equal(await root.getByText('查看全部').getAttribute('href'), '/applications?team=team-a&project=project-a');
  for (const [i,plan] of plans.entries()) {
    const link = root.getByRole('link',{name:plan.name});
    assert.equal(await link.getAttribute('href'), detail + '&pipeline=' + plan.id);
    const row = link.locator('..');
    assert.ok((await row.innerText()).includes(plan.enabled ? '已启用' : '已停用'));
    if (i < 2) assert.equal(await row.getByRole('link',{name:/^#/}).getAttribute('href'), detail + '&run=latest0' + (i+1));
    else assert.equal(await row.getByRole('link').count(), 1);
  }
  const picker = root.getByRole('combobox',{name:'分支'});
  const delayed = page.waitForRequest('**/repository?branch=slow');
  await picker.selectOption('slow');
  await delayed;
  await picker.selectOption(feature);
  await loaded(feature + ' <fix>');
  const finished = page.waitForResponse(res => res.url().endsWith('?branch=slow'));
  release();
  await (await finished).finished();
  await noOverflow();
  assert.equal(await picker.inputValue(), feature);
  assert.equal(await root.getByText('slow <fix>').count(), 0);
  failApps = failRuns = true;
  await context(project);
  await Promise.all(['无法读取关联应用','无法读取运行记录','支付服务镜像','main <fix>'].map(loaded));
  assert.equal(await root.getByText('近期无记录').count(), 0);
  failApps = failRuns = false;
  await root.getByRole('button',{name:'重试'}).last().click();
  await loaded('支付网关');
  holdApps = true;
  const started = page.waitForRequest('**/applications?project_id=project-a');
  await context(project);
  await started;
  await context({...project,id:'project-b',repository_url:'https://git.example.test/' + 'a'.repeat(200) + '.git'});
  await Promise.all(['暂无关联应用','暂无流水线','暂无提交记录'].map(loaded));
  const oldResponse = page.waitForResponse('**/applications?project_id=project-a');
  releaseApps();
  await (await oldResponse).finished();
  await noOverflow();
  assert.equal(await root.getByText('支付网关').count(), 0);
  await context(null);
  assert.equal(await root.textContent(), '');
  assert.deepEqual(issues, []);
  await page.close();
  console.log('Project overview OK:', width);
}
(async () => {
  const browser = await chromium.launch({headless:true});
  try {
    for (const width of [1440, 390]) await check(browser, width);
  } finally {
    await browser.close();
  }
})().catch(error => {console.error(error); process.exitCode = 1;});
