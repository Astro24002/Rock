'use strict';
(() => {
  const root = $('#system-config-content');
  const mark = $('.topbar .brand');
  const title = () => { document.title = `${$('#page-title').textContent || '工作台'} · ${mark.querySelector('strong').textContent}`; };
  let brandGeneration = 0;
  async function branding() {
    const generation = ++brandGeneration;
    const result = await request('品牌', 'GET', '/v1/branding', {background:true});
    if (!result.ok || generation !== brandGeneration) return;
    const data = result.payload.data;
    mark.title = mark.querySelector('strong').textContent = data.name;
    $('.app-footer span').textContent = `${data.name} Control Plane`;
    title();
    mark.querySelector('img')?.remove();
    if (data.logo_url?.startsWith('/v1/branding/logo?')) {
      const img = new Image();
      img.alt = '';
      img.onerror = () => img.remove();
      img.src = data.logo_url;
      mark.prepend(img);
    }
    $('#platform-icon')?.remove();
    if (data.favicon_url?.startsWith('/v1/branding/favicon?')) {
      const icon = document.createElement('link');
      icon.id = 'platform-icon'; icon.rel = 'icon'; icon.href = data.favicon_url;
      document.head.append(icon);
    }
  }

  const notice = document.createElement('div');
  notice.setAttribute('role','status');
  notice.hidden = true;
  $('#main').prepend(notice);
  let noticeTimer, expiry, dismissed, noticeGeneration = 0;
  function clearNotice() {
    clearTimeout(noticeTimer); clearTimeout(expiry);
    notice.hidden = true;
    notice.replaceChildren();
    noticeGeneration++;
  }
  async function announcement() {
    const generation = ++noticeGeneration;
    clearTimeout(noticeTimer);
    const user = state.user?.id;
    if (!user) return clearNotice();
    const result = await request('平台公告','GET','/v1/me/announcement',{auth:true,background:true});
    if (generation !== noticeGeneration || user !== state.user?.id) return;
    clearNotice();
    if (!result.ok) {
      if (result.status !== 401 && result.status !== 403) noticeTimer = setTimeout(announcement,60000);
      return;
    }
    const data = result.payload.data;
    if (data.user_id !== user) return;
    const a = data.announcement;
    const next = a?.ends_at || data.next_start;
    const remaining = next ? Math.max(0, Date.parse(next) - Date.parse(data.server_time)) : Infinity;
    noticeTimer = setTimeout(announcement, Math.min(60000,remaining + 50));
    if (!a) return;
    const key = `rock.announcement.${user}.${data.version}`;
    try { if (localStorage.getItem(key) === '1') dismissed = key; } catch { /* optional */ }
    if (a.dismissible && dismissed === key) return;
    if (remaining < 2147483647) expiry = setTimeout(() => { notice.hidden = true; notice.replaceChildren(); },remaining);
    notice.className = `platform-notice ${a.level}`;
    const text = document.createElement('span');
    text.textContent = a.text;
    notice.append(text);
    if (a.dismissible) {
      const close = document.createElement('button');
      close.type = 'button'; close.title = '关闭公告'; close.setAttribute('aria-label',close.title);
      close.innerHTML = ROCK_ICONS.X;
      close.onclick = () => {
        dismissed = key; notice.hidden = true;
        try { localStorage.setItem(key,'1'); } catch { /* in-page preference */ }
      };
      notice.append(close);
    }
    notice.hidden = false;
  }

  const numeric = (name,label,min,max) => `<label class="field">${label}<input type="number" name="${name}" min="${min}" max="${max}" required></label>`;
  const upload = (kind,label,limit) => `<div class="ps-image"><img alt="" hidden><label class="field">${label}<input name="${kind}" type="file" accept="image/png,image/webp"><small>PNG / WebP · ${limit}</small></label></div>`;
  const panels = {
    general: ['基本设置', `
      <div class="ps-grid triple">
        <label class="field">平台名称<input name="name" required maxlength="48"></label>
        <label class="field">时区<select name="timezone" required></select></label>
        <label class="field">语言<select name="language"><option value="zh-CN">简体中文</option></select></label>
      </div>
      <div class="ps-grid">
        ${upload('logo','平台 Logo','512 KiB · 1024 × 1024 以内')}
        ${upload('favicon','浏览器图标','128 KiB · 256 × 256 以内')}
      </div>
      <button type="button" class="button" data-restore>恢复默认品牌</button>
      <h3>项目默认限制</h3>
      <div class="ps-grid triple">
        ${numeric('total_limit','项目总数上限',0,2147483647)}
        ${numeric('daily_limit','每日创建上限（UTC）',0,2147483647)}
        ${numeric('monthly_limit','每月创建上限（UTC）',0,2147483647)}
      </div>
      <h3>平台公告</h3>
      <div class="ps-flags">
        <label class="checkbox-field"><input type="checkbox" name="enabled">启用公告</label>
        <label class="checkbox-field"><input type="checkbox" name="dismissible">允许用户关闭</label>
      </div>
      <label class="field">公告内容<textarea name="text" maxlength="1000" rows="3"></textarea></label>
      <div class="ps-grid triple">
        <label class="field">级别<select name="level"><option value="info">通知</option><option value="warning">提醒</option><option value="error">紧急</option></select></label>
        <label class="field">生效时间<input type="datetime-local" name="starts_at" step="1"></label>
        <label class="field">过期时间<input type="datetime-local" name="ends_at" step="1"></label>
      </div>`],
    security: ['安全设置', `<div class="ps-grid">
      ${numeric('session_hours','会话有效期（小时）',1,24)}
      ${numeric('min_password_length','密码最少字符数（含字母和数字）',8,64)}
      ${numeric('max_failed_attempts','连续登录失败上限（次）',1,5)}
      ${numeric('lockout_minutes','锁定时间（分钟）',15,1440)}
    </div>`],
    retention: ['数据保留', `<div class="ps-grid">
      ${numeric('login_days','登录记录（天）',1,3650)}
      ${numeric('audit_days','操作审计（天）',1,3650)}
    </div><small>缩短期限后，已清理的记录无法恢复。</small>`],
  };
  // Keep the legacy forms mounted, including their event handlers and deep selectors.
  const quota = $('#project-quota-form').closest('section');
  const history = $('#history-settings').closest('section');
  const integrations = $('#system-argo-form').closest('section');
  const links = document.createElement('nav');
  links.className = 'ps-links'; links.setAttribute('aria-label','系统配置分区');
  root.prepend(links);
  function shortcut(label,target) {
    const button = document.createElement('button');
    button.type = 'button'; button.textContent = label;
    button.onclick = () => {
      const heading = target.querySelector('h2');
      heading.tabIndex = -1;
      heading.focus({preventScroll:true});
      target.scrollIntoView({block:'start'});
    };
    links.append(button);
  }

  // datetime-local is a wall clock in the selected platform zone, not the browser zone.
  function wallTime(iso,zone) {
    if (!iso) return '';
    const format = new Intl.DateTimeFormat('sv-SE',{timeZone:zone,dateStyle:'short',timeStyle:'medium'});
    return format.format(new Date(iso)).replace(' ','T');
  }
  function instant(wall,zone) {
    if (!wall) return null;
    const target = Date.parse(wall+'Z');
    let ms = target;
    for (let i=0; i<3; i++) {
      const delta = target - Date.parse(wallTime(ms,zone)+'Z');
      if (!delta) return new Date(ms).toISOString();
      ms += delta;
    }
    throw new Error('所选时区不存在该时间，请检查夏令时。');
  }
  async function fileContent(file,max) {
    if (file.size === 0 || file.size > max*1024) throw new Error(`图片不能为空或超过 ${max} KiB。`);
    const bytes = new Uint8Array(await file.arrayBuffer());
    let raw = '';
    for (let i=0;i<bytes.length;i+=8192) raw += String.fromCharCode(...bytes.subarray(i,i+8192));
    return btoa(raw);
  }

  let generation = 0;
  function createPanel(section,[heading,html]) {
    const panel = document.createElement('section');
    panel.className = 'ps-section system-argo-section';
    panel.innerHTML = `<div class="section-heading"><h2>${heading}</h2><button type="button" class="button" data-refresh>重新读取</button></div>
      <form id="platform-${section}" autocomplete="off"><fieldset disabled>${html}
        <button type="submit" class="button primary">保存${heading}</button>
      </fieldset><p role="status" aria-live="polite"></p></form>`;
    (section==='general' ? quota : history).before(panel);
    shortcut(heading,panel);
    const form = panel.querySelector('form'), fields = form.elements;
    const field = name => fields.namedItem(name);
    const status = panel.querySelector('[role=status]'), refresh = panel.querySelector('[data-refresh]');
    const controls = panel.querySelector('fieldset');
    let current, restore = false, retryKey;
    if (section === 'general') {
      const zones = new Set(['Asia/Shanghai','UTC',...(Intl.supportedValuesOf?.('timeZone') || [])]);
      for (const zone of zones) field('timezone').add(new Option(zone,zone));
      panel.querySelector('[data-restore]').onclick = () => {
        restore = true; retryKey = '';
        field('name').value = 'Rock';
        for (const kind of ['logo','favicon']) {
          field(kind).value = '';
          field(kind).closest('.ps-image').querySelector('img').hidden = true;
        }
        message('保存基本设置后将恢复默认名称和图标。');
      };
    }
    function message(text,error=false) {
      status.textContent = text; status.classList.toggle('error',error);
    }
    function reset() {
      form.reset(); current = null; restore = false; retryKey = '';
      controls.disabled = true; refresh.disabled = false; message('');
      for (const img of form.querySelectorAll('img')) {img.hidden = true; img.removeAttribute('src');}
    }
    async function read(saved=false) {
      const token = generation;
      reset(); refresh.disabled = true;
      message('正在读取…');
      const result = await request(heading,'GET','/v1/admin/settings/'+section,{auth:true,background:true});
      if (token !== generation) return;
      refresh.disabled = false;
      if (!result.ok) return message(result.payload?.error?.message || '配置读取失败。',true);
      current = result.payload.data;
      const values = {...current,...current.project_defaults,...current.announcement};
      if (section === 'general' && !Array.from(field('timezone').options).some(o=>o.value===current.timezone)) {
        field('timezone').add(new Option(current.timezone,current.timezone));
      }
      for (const el of fields) {
        const name = el.name;
        if (!name) continue;
        if (el.type === 'file') {
          if (!values[name]) continue;
          const img = el.closest('.ps-image').querySelector('img');
          img.src = `/v1/branding/${name}?v=${current.version}`; img.hidden = false;
        } else if (el.type === 'checkbox') el.checked = values[name];
        else if (el.type === 'datetime-local') el.value = wallTime(values[name],current.timezone);
        else el.value = values[name];
      }
      controls.disabled = false;
      message(saved ? `${heading}已保存。` : '');
    }
    async function payload() {
      const body = {expected_version:current.version};
      const numbers = Object.fromEntries([...form.querySelectorAll('input[type=number]')].map(el=>[el.name,el.valueAsNumber]));
      if (section !== 'general') return {...body,...numbers};
      body.name = field('name').value.trim(); body.language = 'zh-CN';
      body.timezone = field('timezone').value;
      body.project_defaults = numbers;
      const a = body.announcement = {text:field('text').value,enabled:field('enabled').checked,
        dismissible:field('dismissible').checked,level:field('level').value};
      if (a.enabled && !a.text.trim()) throw new Error('请输入公告内容。');
      for (const name of ['starts_at','ends_at']) {
        const original = current.announcement[name];
        const value = field(name).value;
        a[name] = value && value === wallTime(original,body.timezone) ? original : instant(value,body.timezone);
      }
      if (a.starts_at && a.ends_at && Date.parse(a.ends_at)<=Date.parse(a.starts_at)) throw new Error('过期时间必须晚于生效时间。');
      for (const kind of ['logo','favicon']) {
        const file = field(kind).files[0];
        if (file) body[kind+'_upload'] = await fileContent(file,kind==='logo'?512:128);
        else if (restore) body[kind+'_upload'] = '';
      }
      return body;
    }
    refresh.onclick = () => read();
    form.oninput = () => {retryKey = ''; message('');};
    form.onsubmit = async event => {
      event.preventDefault();
      if (!current || controls.disabled) return;
      const token = generation;
      refresh.disabled = controls.disabled = true;
      message('正在保存…');
      try {
        const body = await payload();
        if (token !== generation) return;
        retryKey ||= idempotencyKey();
        const result = await request(heading,'PUT','/v1/admin/settings/'+section,{auth:true,background:true,command:true,key:retryKey,body});
        if (token !== generation) return;
        if (!result.ok) throw new Error(result.payload?.error?.message || '配置保存失败。');
        if (section === 'general') {
          branding(); announcement();
          $('#quota-team').dispatchEvent(new Event('change'));
        }
        await read(true);
      } catch (error) {
        if (token !== generation) return;
        message(error.message,true);
        controls.disabled = refresh.disabled = false;
      }
    };
    return {read,reset};
  }
  const forms = Object.entries(panels).map(([key,value])=>createPanel(key,value));
  shortcut('服务集成',integrations);
  let owner;
  function sync() {
    const user = location.pathname === '/admin/settings' && state.user?.platform_admin && state.user.id;
    if (user === owner) return;
    owner = user; generation++;
    for (const form of forms) user ? form.read() : form.reset();
  }
  function leave() {
    clearNotice(); owner = null; generation++;
    for (const form of forms) form.reset();
  }
  branding();
  document.addEventListener('rock-navigation',()=>{title();sync();});
  document.addEventListener('rock-identity',()=>{clearNotice();announcement();sync();});
  document.addEventListener('rock-session-expired',leave);
  window.addEventListener('pagehide',leave);
  window.RockIdentityReady.then(()=>{sync();if (!noticeGeneration) announcement();});
})();
