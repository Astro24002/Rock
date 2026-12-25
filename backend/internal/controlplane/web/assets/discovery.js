'use strict';
(() => {
  const root = $('#discovery-content');
  const imports = '/discovery/imports';
  const managers = new Map([['manual', '手动管理'], ['argocd', 'Argo CD'], ['flux', 'Flux'], ['helm', 'Helm'], ['rock', 'Rock']]);
  const localTime = value => new Date(value).toLocaleString('zh-CN', {hour12: false});
  const onPage = () => location.pathname === '/team/discovery';
  function admin() {
    const member = selectedMembership();
    return state.user?.id && state.authKey && member?.team_id && (!member.status || member.status === 'active') &&
      RockRoles.has(member, 'admin');
  }
  let current;

  function text(tag, value = '', className = '') {
    const node = document.createElement(tag);
    node.className = className;
    node.textContent = value;
    return node;
  }

  function action(label, handler, style = '', icon = '') {
    const button = text('button', label, 'button ' + style);
    button.type = 'button';
    button.onclick = handler;
    if (icon) button.insertAdjacentHTML('afterbegin', ROCK_ICONS[icon]);
    return button;
  }

  function fieldFor(label, select) {
    const field = text('label', label, 'field');
    field.append(select);
    return field;
  }

  function notice(message, error = false) {
    const p = text('p', message, error ? 'discovery-error' : 'discovery-note');
    p.setAttribute('role', error ? 'alert' : 'status');
    return p;
  }

  function valid(view) {
    return current === view && onPage() && admin() && state.authKey === view.session &&
      state.user.id === view.user && selectedMembership().team_id === view.team &&
      selectedMembership().membership_id === view.membership;
  }

  async function api(view, path, method = 'GET', body) {
    if (!valid(view)) return;
    const result = await request('已有应用接入', method, '/v1/teams/' + encodeURIComponent(view.team) + path,
      {teamID: view.team, auth: true, background: true, command: method !== 'GET', body});
    if (!valid(view)) return;
    if (result.status === 401 || result.status === 403) {
      clearTimeout(view.expiry);
      view.dialog.close();
      current = null;
      root.replaceChildren(notice('没有权限访问，请刷新身份并确认团队管理员权限。', true));
      return;
    }
    return result;
  }

  function failure(result, fallback) {
    return notice(result.payload?.error?.message || fallback, true);
  }

  function load(message = '', error = false) {
    clearTimeout(current?.expiry);
    current?.dialog.close();
    current = null;
    root.replaceChildren();
    if (!onPage()) return;
    if (!admin()) {
      root.append(notice('请选择有团队管理员权限的团队。'));
      return;
    }
    const member = selectedMembership();
    const view = current = {
      team: member.team_id, membership: member.membership_id, session: state.authKey, user: state.user.id,
      targets: text('div'), preview: text('div'), history: text('div'), busy: false,
      dialog: text('dialog', '', 'admin-dialog'), applications: new Map()
    };
    const header = text('div', '', 'section-heading');
    const refresh = action('', () => load(), '', 'RefreshCw');
    refresh.title = '刷新目标和关联记录';
    refresh.setAttribute('aria-label', refresh.title);
    header.append(text('h2', '发现 Deployment'), refresh);
    root.append(header, text('p', '关联默认为只读。移交管理权须由另一位团队管理员审批，移交过程不写入集群。', 'discovery-note'));
    view.feedback = text('div');
    if (message) view.feedback.append(notice(message, error));
    root.append(view.feedback, view.targets, view.preview, text('h2', '关联历史'), view.history, view.dialog);
    view.targets.append(notice('正在读取部署目标…'));
    view.history.append(notice('正在读取关联记录…'));
    loadCatalogue(view);
  }

  async function loadApplications(view) {
    const seen = new Set();
    let cursor = '';
    do {
      const result = await api(view, '/applications' + (cursor ? '?cursor=' + encodeURIComponent(cursor) : ''));
      if (!result) return;
      const data = result.payload?.data;
      if (!result.ok || !Array.isArray(data?.items) || seen.has(data.next_cursor)) {
        return failure(result, '无法读取应用列表，请刷新重试。');
      }
      for (const app of data.items) {
        if (app?.id && (!app.team_id || app.team_id === view.team)) view.applications.set(app.id, app);
      }
      cursor = data.next_cursor;
      if (cursor) seen.add(cursor);
    } while (cursor);
  }

  async function loadCatalogue(view) {
    const [result, history, appError] = await Promise.all([api(view, '/delivery'), api(view, imports), loadApplications(view)]);
    if (!valid(view)) return;
    const data = result.payload?.data;
    const targets = Array.isArray(data?.targets) ? data.targets.filter(t =>
      t?.kind === 'kubernetes' && t.id && typeof t.namespace === 'string' && t.namespace && !t.namespace.startsWith('kube-')) : [];
    view.records = history.ok && Array.isArray(history.payload?.data) ? history.payload.data : null;
    if (view.records) renderHistory(view, targets, Array.isArray(data?.environments) ? data.environments : []);
    else view.history.replaceChildren(failure(history, '无法读取关联记录，请刷新重试。'));
    if (!result.ok || !Array.isArray(data?.targets)) {
      view.targets.replaceChildren(failure(result, '无法读取部署目标，请刷新重试。'));
      return;
    }
    if (!targets.length) {
      const link = text('a', '环境管理');
      link.href = '/team/environments';
      const empty = notice('暂无 Kubernetes 目标。');
      empty.append(link);
      view.targets.replaceChildren(empty);
      return;
    }
    const select = text('select');
    select.add(new Option('请选择目标', ''));
    for (const t of targets) {
      const env = Array.isArray(data.environments) && data.environments.find(e => e?.id === t.environment_id);
      select.add(new Option([...new Set([env?.name, t.name, t.namespace].filter(Boolean))].join(' / '), t.id));
    }
    const preview = action('只读预览', () => {
      const target = targets.find(t => t.id === select.value);
      if (!target || !valid(view) || view.busy || preview.disabled) return;
      preview.disabled = true;
      // A detached result cannot replace a newer preview, even for the same target.
      const panel = text('div');
      view.preview.replaceChildren(panel);
      showPreview(view, target, panel).finally(() => {
        if (panel.isConnected) preview.disabled = false;
      });
    }, 'primary', 'Eye');
    preview.disabled = true;
    select.onchange = () => {
      view.dialog.close();
      view.feedback.replaceChildren();
      view.preview.replaceChildren();
      preview.disabled = !select.value;
    };
    const row = text('div', '', 'discovery-picker');
    row.append(fieldFor('部署目标 / 命名空间', select), preview);
    view.targets.replaceChildren(row);
    view.available = appError ? [] : [...view.applications.values()].filter(app => !app.archived);
    if (appError) view.targets.append(appError);
    else if (!view.available.length) view.targets.append(notice('暂无可关联的未归档应用。'));
  }

  function table(title, columns, rows) {
    const grid = text('table');
    grid.setAttribute('aria-label', title);
    const head = grid.createTHead().insertRow();
    for (const column of columns) head.append(text('th', column));
    const body = grid.createTBody();
    for (const cells of rows) {
      const row = body.insertRow();
      cells.forEach((content, i) => {
        const cell = row.insertCell();
        cell.dataset.label = columns[i];
        const wrap = text('div');
        wrap.append(content);
        cell.append(wrap);
      });
    }
    return grid;
  }

  function identity(source) {
    const block = text('div', '', 'discovery-identity');
    block.append(text('span', '集群 UID：' + source.cluster_uid),
      text('span', '命名空间：' + source.namespace + ' / ' + source.namespace_uid));
    return block;
  }

  function resource(item) {
    const node = text('div');
    node.append(text('strong', item.name), text('small', 'UID：' + item.uid));
    return node;
  }

  function evidence(item) {
    const node = text('div');
    for (const image of item.images) node.append(!image || image === 'unknown' ? text('small', '未知镜像') : text('code', image));
    node.append(text('small', '配置摘要：' + (item.config_digest || '未知')));
    return node;
  }

  function isResource(item) {
    return item?.name && item.uid && Array.isArray(item.images) && item.images.every(i => typeof i === 'string');
  }

  async function showPreview(view, target, panel) {
    panel.append(notice('正在读取 Deployment…'));
    const result = await api(view, '/discovery/targets/' + encodeURIComponent(target.id) + '?read_only=true');
    if (!result || !panel.isConnected) return;
    if (result.status === 409) return load(result.payload?.error?.message || '目标已变更，请重新选择并预览。', true);
    if (!result.ok) {
      panel.replaceChildren(failure(result, '读取资源失败，请重试。'));
      return;
    }
    const data = result.payload?.data;
    if (data?.read_only !== true || data.target_id !== target.id || data.target_version !== target.version ||
        !Number.isInteger(data.target_version) || data.target_version < 1 || data.namespace !== target.namespace ||
        !data.cluster_uid || !data.namespace_uid || !Array.isArray(data.deployments) || data.deployments.length > 50 ||
        !data.deployments.every(d => isResource(d) && d.preview_hash)) {
      panel.replaceChildren(notice('无法核对只读预览或目标已变更，请刷新后重新预览。', true));
      return;
    }
    panel.replaceChildren(identity(data));
    if (data.truncated) panel.append(notice('结果已截断，仅预览首批资源（最多 50 项）。'));
    if (!data.deployments.length) {
      panel.append(notice('本次预览没有可用的 Deployment。'));
      return;
    }
    const rows = data.deployments.map(item => {
      const existing = view.records?.find(r => r.cluster_uid === data.cluster_uid &&
        (r.uid === item.uid || (r.namespace === data.namespace && r.name === item.name)));
      const link = action('关联应用', () => {
        if (panel.isConnected && !link.disabled) openImport(view, target, data, item);
      }, '', 'Link2');
      link.disabled = !view.records || !view.available.length;
      const status = existing?.uid === item.uid ? '已有关联' : '同名资源 UID 已变更';
      return [resource(item), managers.get(item.manager) || '未知', evidence(item), existing ? status : link];
    });
    const grid = table('只读资源预览', ['Deployment', '原管理方', '镜像与配置', '操作'], rows);
    grid.className = 'discovery-resources';
    panel.append(grid);
  }

  function openImport(view, target, source, item) {
    if (!valid(view) || view.busy) return;
    const dialog = view.dialog;
    dialog.classList.remove('discovery-handover');
    dialog.setAttribute('aria-label', '关联已有应用');
    const select = text('select');
    select.add(new Option('请选择应用', ''));
    for (const app of view.available) select.add(new Option(app.name + ' / ' + app.slug, app.id));
    const check = text('input');
    check.type = 'checkbox';
    const confirmation = text('label', '', 'discovery-confirm');
    confirmation.append(check, '确认仅建立只读关联，不修改集群资源。');
    const actions = text('div', '', 'dialog-actions');
    const submit = action('确认关联', () => {
      if (!dialog.open || !submit.isConnected || !check.checked || !view.available.some(app => app.id === select.value)) return;
      mutate(view, 'POST', imports, {
        application_id: select.value, target_id: source.target_id, target_version: source.target_version,
        read_only: true, name: item.name, uid: item.uid, preview_hash: item.preview_hash
      });
    }, 'primary');
    submit.disabled = true;
    check.onchange = () => { submit.disabled = !select.value || !check.checked; };
    select.onchange = () => { check.checked = false; submit.disabled = true; };
    actions.append(action('取消', () => dialog.close()), submit);
    dialog.replaceChildren(text('h2', '关联已有应用'), text('p', target.name + ' / ' + source.namespace + ' / ' + item.name),
      text('small', '集群 UID：' + source.cluster_uid), text('small', 'Deployment UID：' + item.uid),
      fieldFor('已有应用', select), confirmation, actions);
    dialog.showModal();
  }

  const present = value => typeof value === 'string' && !!value.trim();
  const pinned = image => typeof image === 'string' && /^[^\s@]+@sha256:[a-f0-9]{64}$/.test(image);
  const expired = plan => Date.parse(plan.expires_at) <= Date.now();

  function validPlan(plan, item) {
    const start = Date.parse(plan?.requested_at), end = Date.parse(plan?.expires_at);
    if (!present(plan?.id) || !present(plan.requested_by) || !present(plan.plan_hash) || !/^sha256:[a-f0-9]{64}$/.test(plan.plan_hash) ||
        !(start < end) || end - start > 15 * 60 * 1000 || !Array.isArray(plan.images) || !plan.images.length ||
        plan.images.length !== item.images.length || !plan.images.every((i, index) => pinned(i?.image) &&
          i.image === item.images[index] && present(i.registry_key) && Number.isInteger(i.registry_version) && i.registry_version > 0)) return false;
    if (plan.approved_by == null && plan.approved_at == null) return true;
    const approved = Date.parse(plan.approved_at);
    return present(plan.approved_by) && plan.approved_by !== plan.requested_by && start <= approved && approved <= end;
  }

  function handoverBlock(item, target, env, app) {
    if (item.manager !== 'manual') return '仅手动管理的资源可移交';
    if (!app || app.archived) return '应用已归档或不可用';
    if (!target || target.namespace !== item.namespace || target.version !== item.target_version) return '目标已变更或不可用';
    if (!target.environment_id || env?.access_level !== 'normal' || !['development', 'test', 'staging'].includes(env.protection)) {
      return '环境受保护或无法核对';
    }
    if (!item.images.length || !item.images.every(pinned)) return '镜像未固定摘要';
    return '';
  }

  function openHandover(view, item, title, mode) {
    if (!valid(view) || view.busy) return;
    const dialog = view.dialog, plan = item.handover;
    const prepare = mode === 'handover', approve = mode === 'approve';
    if (approve && (plan.requested_by === view.user || plan.approved_by || expired(plan))) return load('移交申请已失效，请重新核对。', true);
    const heading = prepare ? '申请移交' : approve ? '审核移交计划' : plan.approved_by ? '移交记录' : '移交计划';
    dialog.classList.add('discovery-handover');
    dialog.setAttribute('aria-label', heading);
    const info = text('dl');
    const row = (label, value) => info.append(text('dt', label), text('dd', value));
    row('Deployment UID', item.uid);
    row('集群 UID', item.cluster_uid);
    row('命名空间 UID', item.namespace_uid);
    dialog.replaceChildren(text('h2', heading), text('p', title), info);
    if (prepare) {
      row('原管理方', '手动管理（app.kubernetes.io/managed-by=manual）');
      dialog.append(text('h3', '原操作方须先释放管理权，并在 Deployment 上设置：'));
      const metadata = text('dl');
      metadata.append(text('dt', '标签'), text('dd', 'rock.dev/team-id=' + view.team),
        text('dt', '注解'), text('dd', 'rock.dev/handover=' + item.id));
      dialog.append(metadata, text('p', '仅限无控制器托管、非受保护环境的手动管理资源。Rock 将核验团队镜像的固定摘要并保存加密快照。申请有效期为 15 分钟，须由另一位团队管理员审批。'));
    } else {
      row('申请人', plan.requested_by);
      row('申请时间', localTime(plan.requested_at));
      if (plan.approved_by) {
        row('审批人', plan.approved_by);
        row('审批时间', localTime(plan.approved_at));
      } else row('到期时间', localTime(plan.expires_at));
      row('计划哈希', plan.plan_hash);
      dialog.append(text('h3', '已核验的团队镜像来源'));
      for (const image of plan.images) {
        const origin = text('div', '', 'discovery-origin');
        origin.append(text('code', image.image), text('small', '镜像仓库：' + image.registry_key + ' · 版本 ' + image.registry_version));
        dialog.append(origin);
      }
    }
    const change = text('div', '', 'discovery-change');
    change.append(text('strong', '手动管理 → Rock 独占管理'), text('div', '配置不变，不写入集群。审批通过后不可撤销，无法解除关联。'));
    dialog.append(change);
    const actions = text('div', '', 'dialog-actions');
    actions.append(action(mode ? '取消' : '关闭', () => dialog.close()));
    if (mode) {
      const check = text('input');
      check.type = 'checkbox';
      const confirmation = text('label', '', 'discovery-confirm');
      confirmation.append(check, prepare ? '确认原操作方已释放管理权并设置标签和注解。' : '已核对 UID、镜像来源与计划哈希，确认永久移交管理权。');
      const submit = action(prepare ? '确认申请' : '确认批准移交', () => {
        if (!valid(view) || !dialog.open || !submit.isConnected || !check.checked || submit.disabled) return;
        if (approve && expired(plan)) return load('移交申请已过期，请重新申请。', true);
        const body = prepare ? {confirm: true} : {confirm: true, plan_hash: plan.plan_hash};
        mutate(view, 'POST', imports + '/' + encodeURIComponent(item.id) + '/' + mode, body, item);
      }, 'primary');
      submit.disabled = true;
      check.onchange = () => { submit.disabled = !check.checked; };
      if (approve) {
        const timer = setTimeout(() => {
          if (!submit.isConnected) return;
          check.disabled = submit.disabled = true;
          confirmation.replaceWith(notice('移交申请已过期，请重新申请。', true));
        }, Date.parse(plan.expires_at) - Date.now());
        dialog.addEventListener('close', () => clearTimeout(timer), {once: true});
      }
      dialog.append(confirmation);
      actions.append(submit);
    }
    dialog.append(actions);
    dialog.showModal();
  }

  function renderHistory(view, targets, environments) {
    const rows = [];
    let nextExpiry = Infinity;
    for (const item of view.records) {
      const plan = item?.handover;
      if (!isResource(item) || !present(item.id) || (item.read_only !== true && !(item.read_only === false && plan?.approved_by)) ||
          !item.application_id || !item.target_id || !present(item.uid) || !present(item.cluster_uid) || !present(item.namespace_uid) ||
          !item.namespace || !Number.isFinite(Date.parse(item.created_at))) {
        view.records = null;
        view.history.replaceChildren(notice('关联记录无效，请刷新重试。', true));
        return;
      }
      const app = view.applications.get(item.application_id);
      const target = targets.find(t => t.id === item.target_id);
      const title = text('div');
      title.append(text('strong', app?.name || item.application_id), text('small', (target?.name || item.target_id) + ' / ' + item.namespace));
      const details = text('details');
      details.append(text('summary', item.name), text('small', 'UID：' + item.uid), identity(item),
        text('small', '原管理方：' + (managers.get(item.manager) || '未知')), evidence(item));
      const created = text('div', localTime(item.created_at));
      created.append(text('small', '操作人：' + item.created_by));
      const status = text('div'), actions = text('div', '', 'discovery-actions');
      rows.push([title, details, created, status, actions]);
      if (plan != null && !validPlan(plan, item)) {
        status.append(notice('移交记录无效，请刷新核对。', true));
        continue;
      }
      const description = [app?.name || item.application_id, target?.name || item.target_id, item.namespace, item.name].join(' / ');
      const review = mode => openHandover(view, item, description, mode);
      if (plan?.approved_by) {
        status.append(text('strong', 'Rock 独占管理', 'discovery-managed'), text('small', '不可解除关联'));
        actions.append(action('查看移交记录', () => review()));
        continue;
      }
      const env = environments.find(e => e?.id === target?.environment_id);
      const blocked = handoverBlock(item, target, env, app);
      if (plan && !expired(plan)) {
        nextExpiry = Math.min(nextExpiry, Date.parse(plan.expires_at));
        const canApprove = !blocked && plan.requested_by !== view.user;
        status.append(text('strong', '待审批', 'discovery-pending'), text('small', localTime(plan.expires_at) + ' 到期'));
        if (!canApprove) status.append(text('small', blocked || '等待另一位团队管理员审批'));
        actions.append(canApprove ? action('审核移交', () => review('approve')) : action('查看移交计划', () => review()));
      } else {
        status.append(text('strong', plan ? '移交已过期' : '只读关联'), text('small', blocked || '手动管理'));
        if (!blocked) actions.append(action(plan ? '重新申请' : '申请移交', () => review('handover')));
      }
      const remove = action('解除关联', () => {
        if (valid(view) && !view.busy && confirm('解除「' + (app?.name || item.application_id) + '」与 ' +
            (target?.name || item.target_id) + '/' + item.namespace + '/' + item.name + ' 的关联？仅移除 Rock 记录，不删除集群资源。')) {
          mutate(view, 'DELETE', imports + '/' + encodeURIComponent(item.id));
        }
      }, 'danger');
      actions.append(remove);
    }
    view.history.replaceChildren(rows.length ? table('当前有效关联', ['应用与目标', 'Deployment', '关联时间', '管理权', '操作'], rows) : notice('暂无有效关联。'));
    if (Number.isFinite(nextExpiry)) view.expiry = setTimeout(() => {
      if (valid(view) && !view.busy) renderHistory(view, targets, environments);
    }, nextExpiry - Date.now());
  }

  async function mutate(view, method, path, body, item) {
    if (!valid(view) || view.busy) return;
    view.busy = true;
    view.dialog.close();
    root.replaceChildren(notice(item ? '正在核验移交计划…' : method === 'POST' ? '正在关联…' : '正在解除关联…'));
    const result = await api(view, path, method, body);
    if (!result) return;
    if (result.status === 409) return load((result.payload?.error?.message || '关联冲突') + '。请核对最新记录并重新预览。', true);
    if (!result.ok) return load(result.payload?.error?.message || '操作未确认，请核对关联记录。', true);
    const data = result.payload?.data;
    if (item) {
      const plan = item.handover;
      const confirmed = validPlan(data, item) && (body.plan_hash ?
        data.id === plan.id && data.plan_hash === body.plan_hash && data.requested_by === plan.requested_by &&
        data.approved_by === view.user && data.images.every((i, index) => i.registry_key === plan.images[index].registry_key &&
          i.registry_version === plan.images[index].registry_version) :
        data.requested_by === view.user && !data.approved_by && !expired(data));
      if (!confirmed) return load('移交结果无法确认，请核对最新记录。', true);
      return load(body.plan_hash ? '已批准移交，Rock 独占管理。' : '已提交移交申请，等待另一位团队管理员审批。');
    }
    if (!data || typeof data !== 'object' || Array.isArray(data) || (body && (!data.id || data.read_only !== true ||
        data.application_id !== body.application_id || data.target_id !== body.target_id || data.target_version !== body.target_version ||
        data.uid !== body.uid || data.name !== body.name))) return load('操作结果无法确认，请核对关联记录。', true);
    load(method === 'POST' ? '已建立只读关联。' : '已解除关联，集群资源未删除。');
  }

  for (const event of ['rock-navigation', 'rock-identity']) document.addEventListener(event, () => load());
  $('#team-select').addEventListener('change', () => load());
  window.RockIdentityReady.then(() => { if (!root.childElementCount) load(); });
})();
