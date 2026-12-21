'use strict';
(() => {
  const root = $('#telemetry-content'), teams = $('#team-select');
  const route = '/observability';
  const phases = {
    queued: ['已受理', 'neutral'], applying: ['部署中', 'warning'], observing: ['等待就绪', 'warning'],
    succeeded: ['成功', 'success'], failed: ['失败', 'error'], uncertain: ['待核对', 'warning']
  };
  let active, minutes = 15, team = '';

  function el(tag, value = '', cls = '') {
    const node = document.createElement(tag);
    node.textContent = value;
    if (cls) node.className = cls;
    return node;
  }
  function button(label, action, cls = 'button') {
    const node = el('button', label, cls);
    node.type = 'button';
    node.onclick = action;
    return node;
  }
  function link(label, path, params) {
    const a = el('a', label);
    a.href = path + '?' + new URLSearchParams({team, ...params});
    return a;
  }
  function section(label, source) {
    const block = el('section'), head = el('header');
    head.append(el('h2', label));
    if (source) head.append(el('small', source));
    block.append(head);
    return block;
  }
  const note = (value, warn = false) => el('p', value, warn ? 'tm-warn' : 'tm-note');
  const badge = ([value, kind] = ['未知', 'neutral']) => el('span', value, 'badge ' + kind);
  function utc(value) {
    return Number.isFinite(Date.parse(value)) ? new Date(value).toISOString().slice(0, 19).replace('T', ' ') : '时间未知';
  }

  const sourceName = name => ({prometheus: 'Prometheus', alertmanager: 'Alertmanager', loki: 'Loki'})[name] || name || '来源未知';
  function unavailable(status) {
    return ({disabled: '未启用', forbidden: '无权访问', no_samples: '暂无样本',
      not_requested: '未请求', invalid_request: '查询无效', unavailable: '数据源不可用'})[status] || '数据缺失';
  }
  const definitions = [
    ['cpu', 'CPU 用量', 'cores', 1, '核'], ['memory', '内存用量', 'bytes', 1 / 1048576, 'MiB'],
    ['requests', '请求量', 'count', 1, '次'], ['success_rate', '成功率', 'ratio', 100, '%'],
    ['p95', 'P95 延迟', 'seconds', 1000, 'ms']
  ];
  const number = new Intl.NumberFormat('zh-CN', {maximumFractionDigits: 3});

  function table(block, labels) {
    const wrap = el('div', '', 'tm-scroll'), grid = el('table');
    grid.setAttribute('aria-label', block.querySelector('h2').textContent);
    const head = grid.createTHead().insertRow(), body = grid.createTBody();
    for (const label of labels) head.append(el('th', label));
    wrap.append(grid);
    block.append(wrap);
    return (...values) => {
      const row = body.insertRow();
      values.forEach((value, i) => {
        const cell = row.insertCell();
        cell.dataset.label = labels[i];
        cell.append(value);
      });
    };
  }

  const text = value => typeof value === 'string' && value.trim().length > 0;
  const list = value => Array.isArray(value) ? value : [];
  const noSamples = '此时间窗内暂无调用采样，不能据此判断组件间没有依赖。';

  function relationships({topology, traces, start, end}, scope, drillDown) {
    const graph = section('应用拓扑'), calls = section('链路追踪', '采样调用 · UTC');
    graph.className = 'tm-topology';
    calls.className = 'tm-calls';
    const components = new Map();
    if (topology?.status === 'ok') {
      for (const item of list(topology.components)) {
        if (text(item?.id) && text(item.name)) components.set(item.id, item);
      }
    }
    function component(id) {
      const node = button(components.get(id).name, () => drillDown(id), 'tm-node');
      node.title = node.value = id;
      return node;
    }
    if (topology?.truncated) graph.append(note('应用拓扑已截断', true));
    if (components.size) {
      const add = table(graph, ['组件', '资源归属', '声明依赖']);
      for (const {id, name, resources, depends_on} of components.values()) {
        scope.add(new Option(`${name} · ${id}`, id));
        const owner = el('div'), owned = el('div'), deps = el('div');
        owner.append(component(id), el('small', id));
        for (const resource of list(resources)) {
          if (!text(resource?.kind) || !text(resource.name)) continue;
          const item = el('div', `${resource.kind} / ${resource.name}`);
          if (text(resource.uid)) item.append(el('small', 'UID ' + resource.uid));
          owned.append(item);
        }
        for (const target of list(depends_on)) {
          deps.append(components.has(target) ? component(target) : el('small', '组件未匹配'));
        }
        add(owner, owned.childElementCount ? owned : '暂无资源记录', deps.childElementCount ? deps : '未声明');
      }
    } else {
      graph.append(note(topology?.status === 'ok' ? '暂无组件记录' : unavailable(topology?.status), topology?.status === 'unavailable'));
    }
    scope.disabled = !components.size;

    if (traces?.truncated) calls.append(note('调用采样已截断', true));
    if (traces?.status !== 'ok') {
      calls.append(note(traces?.status === 'no_samples' ? noSamples : unavailable(traces?.status), traces?.status === 'unavailable'));
    } else {
      const raw = list(traces.calls), from = Date.parse(start), until = Date.parse(end);
      const samples = raw.filter(call => text(call?.trace_id) && components.has(call.from) && components.has(call.to) &&
        text(call.at) && Date.parse(call.at) >= from && Date.parse(call.at) <= until &&
        Number.isFinite(call.duration_ms) && call.duration_ms >= 0);
      if (samples.length < raw.length) calls.append(note('部分采样无效或未匹配到当前组件，已略过。', true));
      if (samples.length) {
        const add = table(calls, ['时间 (UTC)', '调用方', '被调用方', '耗时', 'Trace ID']);
        for (const call of samples.sort((a, b) => Date.parse(b.at) - Date.parse(a.at))) {
          add(el('time', utc(call.at)), component(call.from), component(call.to),
            number.format(call.duration_ms) + ' ms', el('code', call.trace_id));
        }
      } else if (!raw.length) calls.append(note(noSamples));
    }
    return [graph, calls];
  }

  // Search only rendered evidence. Never cache log bodies or put search terms in URLs.
  function filterRows(output) {
    const term = output.querySelector('input').value.trim().toLowerCase();
    const id = output.querySelector('select').value;
    let hits = 0;
    for (const block of output.querySelectorAll('section')) {
      const rows = block.querySelectorAll('tbody tr, .tm-metric, .tm-events li, .tm-lines > div');
      let scoped = 0, visible = 0;
      for (const row of rows) {
        const nodes = Array.from(row.querySelectorAll('.tm-node'));
        // In topology only the owner is in scope; a call belongs to both endpoints.
        const related = !id || !nodes.length || (block.classList.contains('tm-calls')
          ? nodes.some(node => node.value === id) : nodes[0].value === id);
        if (related) scoped++;
        const matches = !term || row.textContent.toLowerCase().includes(term) || nodes.some(node => node.value.toLowerCase().includes(term));
        row.hidden = !related || !matches;
        if (!row.hidden) visible++;
      }
      hits += visible;
      block.querySelector('.tm-empty')?.remove();
      const empty = rows.length && !visible;
      const container = block.querySelector('.tm-scroll, .tm-events, .tm-lines');
      if (container) container.hidden = !!empty;
      if (empty) {
        const message = note(!scoped ? noSamples : '没有匹配的记录');
        message.classList.add('tm-empty');
        block.append(message);
      }
    }
    output.querySelector('.tm-hits').textContent = term ? `${hits} 条匹配` : '';
  }

  function exploration(output, data, previous) {
    const bar = el('div', '', 'tm-search'), field = el('label'), input = el('input');
    field.innerHTML = ROCK_ICONS.Search;
    input.type = 'search';
    input.autocomplete = 'off';
    input.spellcheck = false;
    input.placeholder = '搜索组件、资源、Trace ID、指标、事件和已读日志';
    input.setAttribute('aria-label', '统一查询');
    input.value = previous?.querySelector('input').value || '';
    input.oninput = () => filterRows(output);
    field.append(input);
    const hits = el('small', '', 'tm-hits'), label = el('label', '拓扑与链路'), scope = el('select');
    hits.setAttribute('role', 'status');
    scope.add(new Option('全部组件', ''));
    const sections = relationships(data, scope, id => {
      input.value = '';
      scope.value = id;
      filterRows(output);
      scope.focus();
    });
    const selected = previous?.querySelector('select').value;
    if (selected && Array.from(scope.options).some(opt => opt.value === selected)) scope.value = selected;
    scope.onchange = () => filterRows(output);
    label.append(scope);
    bar.append(field, hits, label);
    return [bar, ...sections];
  }

  // Keep each bucket on the server's time axis. A missing sample leaves a gap.
  function plot(data, samples, markers, format, max) {
    const ns = 'http://www.w3.org/2000/svg', svg = document.createElementNS(ns, 'svg');
    const start = Date.parse(data.start), duration = Date.parse(data.end) - start;
    const x = at => (Date.parse(at) - start) / duration * 100;
    const width = 100 * data.step_seconds * 1000 / duration;
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('viewBox', '0 0 100 100');
    svg.setAttribute('preserveAspectRatio', 'none');
    const trace = document.createElementNS(ns, 'path');
    svg.append(trace);
    let path = '', previous;
    for (const s of samples) {
      const right = x(s.at), left = right - width, y = 96 - s.value / max * 88;
      path += previous === undefined || left - previous > width / 2 ? `M${left},${y}` : `V${y}`;
      path += `H${right}`;
      previous = right;
      const hit = document.createElementNS(ns, 'rect'), title = document.createElementNS(ns, 'title');
      hit.setAttribute('x', left);
      hit.setAttribute('width', width);
      hit.setAttribute('height', 100);
      title.textContent = utc(s.at) + ' UTC · ' + format(s.value);
      hit.append(title);
      svg.append(hit);
    }
    trace.setAttribute('d', path);
    for (const event of markers) {
      const line = document.createElementNS(ns, 'line');
      line.setAttribute('x1', x(event.at) + '%');
      line.setAttribute('x2', x(event.at) + '%');
      line.setAttribute('y2', '100%');
      line.setAttribute('class', event.marker);
      svg.append(line);
    }
    return svg;
  }

  function metrics(data, events) {
    const step = data.step_seconds;
    const block = section('运行指标', step ? `采样间隔 ${step} 秒` : '');
    const markers = events.filter(e => e.marker && Date.parse(e.at) >= Date.parse(data.start) && Date.parse(e.at) <= Date.parse(data.end));
    const head = block.firstChild;
    for (const [kind, label] of [['tm-release', '发布开始'], ['tm-alert', '告警触发']]) {
      if (markers.some(e => e.marker === kind)) head.append(el('small', label, kind));
    }
    const series = new Map((Array.isArray(data.metrics) ? data.metrics : []).map(m => [m.name, m]));
    const requests = series.get('requests');
    const traffic = new Map();
    if (requests?.status === 'ok' && requests.unit === 'count' && Array.isArray(requests.samples)) {
      for (const s of requests.samples) traffic.set(Date.parse(s.at), s.value);
    }
    const noTraffic = traffic.get(Date.parse(data.end)) === 0;
    for (const [key, label, unit, scale, suffix] of definitions) {
      const m = series.get(key), row = el('div', '', 'tm-metric');
      const format = v => number.format(v * scale) + ' ' + suffix;
      const relevant = key === 'success_rate' || key === 'p95';
      const valid = m?.status === 'ok' && m.unit === unit && Array.isArray(m.samples);
      const samples = valid ? m.samples.filter(s => Number.isFinite(s.value) && s.value >= 0 &&
        Date.parse(s.at) >= Date.parse(data.start) && Date.parse(s.at) <= Date.parse(data.end) &&
        (!relevant || traffic.get(Date.parse(s.at)) > 0)) : [];
      const last = samples.at(-1), latest = el('div');
      row.append(el('strong', label), latest);
      if (last && !(relevant && noTraffic)) {
        latest.append(el('b', format(last.value)), el('time', utc(last.at).slice(11)));
      } else {
        const idle = relevant && noTraffic && ['ok', 'no_samples'].includes(m?.status);
        latest.append(el('span', idle ? '无请求' : unavailable(m?.status), m?.status === 'unavailable' ? 'tm-error' : ''));
      }
      const max = key === 'success_rate' ? 1 : Math.max(Number.EPSILON, ...samples.map(s => s.value));
      row.append(samples.length && step > 0 ? plot(data, samples, markers, format, max) : el('div'));
      const info = el('small', m ? sourceName(m.source) : '');
      if (valid) info.append(el('span', `${samples.length} 个样本`));
      if (m?.truncated) info.append(el('span', '已截断', 'tm-error'));
      row.append(info);
      block.append(row);
    }
    return block;
  }

  function historyLogs(logs, binding, requested) {
    const block = section('历史日志', logs ? sourceName(logs.source) + ' · UTC' : '');
    block.className = 'tm-logs';
    if (!mayRead()) {
      block.append(note('无权读取历史日志。'));
      return block;
    }
    const status = logs?.status;
    if (logs && status !== 'disabled' && status !== 'forbidden') {
      block.firstChild.append(button(requested ? '重新读取' : '读取历史日志', () => query(binding, true)));
    }
    if (requested && logs?.truncated) block.append(note('历史日志已截断', true));
    if (requested && status === 'ok' && Array.isArray(logs.lines) && logs.lines.length) {
      const lines = el('div', '', 'tm-lines');
      lines.tabIndex = 0;
      for (const line of logs.lines) {
        const row = el('div');
        row.append(el('time', utc(line.at)), el('code', line.text));
        lines.append(row);
      }
      block.firstChild.append(button('清除日志', () => {
        const output = block.parentNode;
        block.replaceWith(historyLogs({source: logs.source, status: 'not_requested'}, binding, false));
        filterRows(output);
      }, 'button quiet'));
      block.append(lines);
    } else if (status !== 'not_requested' && (requested || status !== 'ok')) {
      block.append(note(status === 'no_samples' ? '此时间窗内暂无日志' : unavailable(status), status === 'unavailable'));
    }
    return block;
  }

  function deploymentEvents(data) {
    const events = [];
    if (!Array.isArray(data.deployments)) return events;
    for (const d of data.deployments) {
      const label = `部署 #${d.generation} · R${d.revision} / C${d.config_version}`;
      const entry = () => link(label, '/releases', {deployment: d.id});
      events.push({at: d.created_at, source: 'Rock', title: entry(), marker: 'tm-release',
        status: badge(d.finished_at ? ['开始', 'neutral'] : phases[d.status])});
      if (d.finished_at) events.push({at: d.finished_at, source: 'Rock', title: entry(), status: badge(phases[d.status])});
    }
    return events;
  }

  function addAlerts(block, events, alerts, end) {
    const source = alerts ? sourceName(alerts.source) : '';
    if (alerts?.truncated) block.append(note('告警快照已截断', true));
    if (alerts?.status !== 'ok' || !Array.isArray(alerts.items)) {
      const status = alerts?.status;
      block.append(note(['告警快照', source, unavailable(status)].filter(Boolean).join(' · '), status === 'unavailable'));
      return;
    }
    const states = {active: ['告警中', 'error'], suppressed: ['已抑制', 'warning'], unprocessed: ['待处理', 'warning']};
    for (const a of alerts.items) {
      const title = () => {
        const name = el('span', [a.name, a.severity].filter(Boolean).join(' · '));
        name.title = a.fingerprint;
        return name;
      };
      const origin = sourceName(a.source || alerts.source);
      events.push({at: a.starts_at, source: origin, marker: 'tm-alert', title: title(),
        status: badge(a.state === 'resolved' ? ['触发', 'error'] : states[a.state])});
      // Active Alertmanager entries can have a future expiry, not a recovery.
      if (a.state === 'resolved' && Date.parse(a.ends_at) <= Date.parse(end)) {
        events.push({at: a.ends_at, source: origin, title: title(), status: badge(['已恢复', 'success'])});
      }
    }
  }

  function timeline(data, events) {
    const block = section('发布与告警', '告警快照 · UTC');
    if (!Array.isArray(data.deployments)) block.append(note('发布记录不可用', true));
    if (data.deployments_truncated) block.append(note('发布记录已截断', true));
    addAlerts(block, events, data.alerts, data.end);
    const list = el('ol', '', 'tm-events');
    for (const event of events.sort((a, b) => Date.parse(b.at) - Date.parse(a.at))) {
      const row = el('li');
      row.append(el('time', utc(event.at)), el('small', event.source), event.status, event.title);
      list.append(row);
    }
    if (list.childElementCount) block.append(list);
    else if (Array.isArray(data.deployments)) block.append(note('此时间窗内暂无发布记录'));
    return block;
  }

  const mayRead = () => deliveryAccess.deliver(selectedMembership());
  function current(controller) {
    return active === controller && location.pathname === route && team === teams.value && state.user && selectedMembership();
  }
  function failure(status) {
    if (status === 401 || status === 403) return '无权读取当前团队的观测数据。';
    if (status === 404) return '应用绑定不存在或无权访问。';
    return '观测数据暂不可用，请稍后重试。';
  }

  async function query(binding, logs = false) {
    if (!current(active) || (logs && !mayRead())) return;
    active?.abort();
    const controller = active = new AbortController();
    const output = root.querySelector('.tm-output');
    if (logs) {
      output.querySelector('.tm-logs').replaceChildren(note('正在读取历史日志…'));
      filterRows(output);
    }
    else output.replaceChildren(note('正在读取观测数据…'));
    for (const option of root.querySelectorAll('[data-minutes]')) {
      option.setAttribute('aria-pressed', String(Number(option.dataset.minutes) === minutes));
    }
    const path = '/v1/teams/' + encodeURIComponent(team) + '/bindings/' + encodeURIComponent(binding) + '/telemetry';
    // Log bodies, including failed responses, must stay out of the API debug history.
    let response, data;
    try {
      response = await fetch(path + '?' + new URLSearchParams({minutes, logs}), {
        cache: 'no-store', signal: controller.signal,
        headers: {'X-Active-Team-Id': team, 'X-Rock-CSRF': '1', Accept: 'application/json'}
      });
      if (response.ok) data = (await response.json()).data;
    } catch {
      if (controller.signal.aborted) return;
    }
    if (!current(controller)) return;
    if (response?.status === 401) {
      document.dispatchEvent(new Event('rock-session-expired'));
      return;
    }
    if (!data || !(Date.parse(data.start) < Date.parse(data.end))) {
      const message = logs && response?.status === 403 ? '无权读取历史日志。' : failure(response?.status);
      output.replaceChildren(note(message, true));
      return;
    }
    const range = el('div', '', 'tm-window');
    range.append(el('span', `${utc(data.start)} 至 ${utc(data.end)} UTC`));
    if (data.collected_at) range.append(el('span', `采集于 ${utc(data.collected_at)} UTC`));
    const events = deploymentEvents(data), history = timeline(data, events);
    const logSection = historyLogs(data.logs, binding, logs);
    const panels = exploration(output, data, output.querySelector('.tm-search'));
    output.replaceChildren(range, ...panels, metrics(data, events), history, logSection);
    filterRows(output);
    if (logs) logSection.scrollIntoView({block: 'nearest', behavior: 'instant'});
  }

  function controls(items, binding) {
    const bar = el('div', '', 'tm-controls'), select = el('select');
    select.setAttribute('aria-label', '应用与环境');
    if (!binding) select.add(new Option('选择应用与环境', ''));
    for (const item of items) {
      const name = [item.application, item.environment, item.target, item.namespace].filter(Boolean).join(' / ');
      select.add(new Option(name, item.binding_id));
    }
    select.value = binding;
    select.onchange = () => {
      if (!select.value) return;
      history.replaceState(history.state, '', route + '?' + new URLSearchParams({team, binding: select.value}));
      controls(items, select.value);
      root.querySelector('select').focus();
    };
    bar.append(select);
    if (binding) {
      const range = el('div', '', 'tm-range');
      range.setAttribute('role', 'group');
      range.setAttribute('aria-label', '时间窗');
      for (const [value, label] of [[15, '15 分钟'], [60, '1 小时'], [360, '6 小时']]) {
        const choice = button(label, () => { minutes = value; query(binding); }, '');
        choice.dataset.minutes = value;
        range.append(choice);
      }
      bar.append(link('运行详情', '/runtime', {binding}), range);
    }
    const refresh = button('', () => load(binding), 'button tm-refresh');
    refresh.title = '刷新';
    refresh.setAttribute('aria-label', refresh.title);
    refresh.innerHTML = ROCK_ICONS.RefreshCw;
    bar.append(refresh);
    const output = el('div', '', 'tm-output');
    root.replaceChildren(bar, output);
    if (binding) query(binding);
    else output.append(note('应用绑定不存在或无权访问。', true));
  }

  async function load(binding) {
    active?.abort();
    const controller = active = new AbortController();
    root.replaceChildren();
    if (location.pathname !== route) return;
    team = teams.value;
    if (!state.user || !selectedMembership()) {
      root.append(note('请选择团队。'));
      return;
    }
    const params = new URLSearchParams(location.search);
    if (params.get('team') && params.get('team') !== team) {
      root.append(note('当前团队与链接不匹配。', true));
      return;
    }
    root.append(note('正在读取应用绑定…'));
    const result = await request('应用观测', 'GET', '/v1/teams/' + encodeURIComponent(team) + '/runtime',
      {teamID: team, background: true, auth: true});
    if (!current(controller)) return;
    const rows = result.payload?.data;
    if (!result.ok || !Array.isArray(rows)) {
      root.replaceChildren(note(failure(result.status), true), button('重试', () => load(binding)));
      return;
    }
    const items = rows.filter(item => item.binding_id);
    if (!items.length) {
      root.replaceChildren(note('当前团队暂无应用绑定。'), button('刷新', () => load()));
      return;
    }
    const id = binding || params.get('binding') || items[0].binding_id;
    controls(items, items.some(item => item.binding_id === id) ? id : '');
  }

  function reset() {
    minutes = 15;
    load();
  }
  for (const event of ['rock-identity', 'rock-navigation']) document.addEventListener(event, reset);
  teams.addEventListener('change', () => {
    if (location.pathname !== route) return;
    if (team && location.search) RockNavigation.navigate(route, {replace: true});
    else reset();
  });
  reset();
})();
