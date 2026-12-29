'use strict';

(() => {
  const pages = [...document.querySelectorAll('[data-page]')];
  const paths = new Set(pages.map(page => page.dataset.page));
  const imageList = '/admin/registries/images', imageDetail = imageList+'/detail';
  const parents = {'/projects/detail':'/projects','/admin/users/detail':'/admin/users',[imageList]:'/admin/registries',[imageDetail]:'/admin/registries'};
  const queryPaths = new Set(['/projects/detail','/artifacts','/applications','/runtime','/releases','/workbench','/observability','/admin/users/detail','/admin/audit','/admin/teams',imageList,imageDetail]);
  const isPlatform = path => path === '/admin' || path.startsWith('/admin/');
  const platform = isPlatform(location.pathname);
  const links = [...document.querySelectorAll(platform ? '#platform-navigation .side-link' : '#business-navigation .side-link')];
  const byID = id => document.getElementById(id);
  const shell = document.querySelector('.app-shell');
  const sidebar = byID('sidebar');
  const nav = byID('main-nav');
  const collapse = byID('nav-collapse');
  const toggle = byID('sidebar-toggle');
  const narrow = matchMedia('(max-width: 760px)');
  const search = byID('search-dialog');
  const input = byID('search-input');
  const results = byID('search-results');
  const teamSelect = byID('team-select');
  byID('business-navigation').hidden = platform;
  byID('platform-label').hidden = !platform;
  document.querySelector('.team-switcher').hidden = platform;
  if (platform) {
    document.querySelector('.brand').href = '/admin';
    byID('global-search').disabled = true;
    input.placeholder = '搜索平台功能';
    input.setAttribute('aria-label', input.placeholder);
  }
  let currentPath = '';
  let identityReady = false;
  let navKey = '';

  for (const node of document.querySelectorAll('[data-icon]')) {
    node.insertAdjacentHTML('afterbegin', ROCK_ICONS[node.dataset.icon]);
  }
  function setCollapsed(collapsed) {
    sidebar.parentElement.classList.toggle('nav-collapsed', collapsed);
    collapse.setAttribute('aria-expanded', String(!collapsed));
    collapse.setAttribute('aria-label', collapsed ? '展开主导航' : '收起主导航');
    collapse.dataset.icon = collapsed ? 'PanelLeftOpen' : 'PanelLeftClose';
    collapse.innerHTML = ROCK_ICONS[collapse.dataset.icon];
    revealActiveLink();
  }
  document.addEventListener('rock-identity', () => {
    const key = state.user?.id ? 'rock.nav.collapsed.v1.' + state.user.id : '';
    if (key === navKey) return;
    navKey = key;
    collapse.disabled = !key;
    let collapsed = false;
    try { if (key) collapsed = localStorage.getItem(key) === 'true'; } catch { /* optional */ }
    setCollapsed(collapsed);
  });
  collapse.addEventListener('click', () => {
    if (!navKey || narrow.matches) return;
    const collapsed = collapse.getAttribute('aria-expanded') === 'true';
    setCollapsed(collapsed);
    try { localStorage.setItem(navKey, String(collapsed)); } catch { /* Keep the in-page choice. */ }
  });
  window.addEventListener('pageshow', event => { if (event.persisted) location.reload(); });
  function setSidebar(open) {
    sidebar.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
    if (open) revealActiveLink();
  }
  function revealActiveLink() {
    const active = sidebar.querySelector('.active');
    if (!active || !active.offsetHeight) return;
    const group = active.closest('.nav-group');
    const inset = 10;
    const bottom = active.offsetTop + active.offsetHeight + inset;
    const top = (group && bottom - group.offsetTop + inset <= nav.clientHeight
      ? group.offsetTop : active.offsetTop) - inset;
    if (top < nav.scrollTop) nav.scrollTop = top;
    else if (bottom > nav.scrollTop + nav.clientHeight) nav.scrollTop = bottom - nav.clientHeight;
  }
  window.addEventListener('resize', revealActiveLink);
  setSidebar(!narrow.matches);
  narrow.addEventListener('change', () => setSidebar(!narrow.matches));
  toggle.addEventListener('click', () => {
    setSidebar(sidebar.hidden);
    if (narrow.matches && !sidebar.hidden) links[0].focus();
  });
  sidebar.addEventListener('focusout', event => {
    if (narrow.matches && event.relatedTarget && !sidebar.contains(event.relatedTarget) && event.relatedTarget !== toggle) setSidebar(false);
  });
  document.addEventListener('pointerdown', event => {
    if (narrow.matches && !sidebar.contains(event.target) && !toggle.contains(event.target)) setSidebar(false);
  });
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && narrow.matches && !sidebar.hidden) {
      setSidebar(false);
      toggle.focus();
    }
  });

  function permitted(path) {
    if (isPlatform(path)) return state.user?.platform_admin;
    if (state.noTeams) return path.startsWith('/settings/');
    if (path.startsWith('/team/')) {
      return state.user && !selectedMembership()?.platform && RockRoles.has(selectedMembership(), 'admin');
    }
    return true;
  }

  function fallback() {
    return state.noTeams && state.user?.platform_admin ? '/admin' : '/workbench';
  }

  function linkedTeam() {
    if (!queryPaths.has(location.pathname)) return;
    const values = new URLSearchParams(location.search).getAll('team');
    return values.length > 1 ? null : values[0];
  }

  const returnParams = new Map([
    ['/runtime/resources', ['namespace','kind','resource_uid','pod_uid','owner_kind','owner_name','owner_uid']],
    ['/projects/detail', ['project','view','run','pipeline']],
    ['/artifacts', ['view','id','run_id','registry_key','source','digest','cursor']],
    ['/applications', ['project','releases']],
    ['/runtime', ['binding','review']],
    ['/releases', ['deployment']],
    ['/observability', ['binding']],
  ]);
  const businessPaths = new Set([...document.querySelectorAll('#business-navigation a, .workspace-tabs a')].map(link => link.pathname));
  businessPaths.add('/projects/detail');
  function rememberBusiness() {
    if (!state.user?.id) return;
    const key = 'rock.business-return.' + state.user.id;
    try {
      const member = selectedMembership();
      const params = new URLSearchParams(location.search);
      if (!member || member.platform || !businessPaths.has(currentPath) ||
          (params.has('team') && params.get('team') !== member.team_id)) {
        sessionStorage.removeItem(key);
        return;
      }
      const query = {};
      for (const name of returnParams.get(currentPath) || []) {
        if (params.has(name)) query[name] = params.get(name);
      }
      sessionStorage.setItem(key, JSON.stringify({path:currentPath, team:member.team_id, query}));
    } catch { /* Storage is optional. */ }
  }
  function businessDestination() {
    const key = 'rock.business-return.' + state.user.id;
    try {
      const saved = JSON.parse(sessionStorage.getItem(key));
      const member = state.teams.find(t => !t.platform && t.team_id === saved?.team);
      if (!member || !businessPaths.has(saved.path) || sessionStorage.getItem('rock.current-team.' + state.user.id) !== saved.team ||
          (saved.path.startsWith('/team/') && !RockRoles.has(member, 'admin'))) {
        sessionStorage.removeItem(key);
        return '/workbench';
      }
      const url = new URL(saved.path, location.origin);
      if (queryPaths.has(saved.path) || saved.path === '/team/environments' || saved.path === '/runtime/resources') url.searchParams.set('team', saved.team);
      for (const name of returnParams.get(saved.path) || []) {
        if (typeof saved.query?.[name] === 'string') url.searchParams.set(name, saved.query[name]);
      }
      return url.pathname + url.search;
    } catch { return '/workbench'; }
  }
  function showCurrentPage(allowed) {
    for (const page of pages) page.hidden = !allowed || page.dataset.page !== currentPath;
    const settings = byID('system-config-section');
    settings.hidden = !settings.querySelector('[data-page]:not([hidden])');
  }
  function syncAccess() {
    identityReady = true;
    shell.classList.toggle('account-only', !platform && !state.teams.length);
    byID('debug-link').hidden = !state.teams.length;
    if (platform) {
      const allowed = state.user?.platform_admin === true;
      byID('platform-navigation').hidden = !allowed;
      byID('global-search').disabled = !allowed;
      byID('admin-entry').hidden = true;
      byID('return-workbench').hidden = !allowed || !state.teams.some(t => !t.platform);
      byID('return-workbench').href = allowed && state.teams.length ? businessDestination() : '/workbench';
      showCurrentPage(allowed);
    }
    search.close();
    if (state.user && !permitted(currentPath)) return navigate(fallback(), {replace: true});
    byID('identity-pending').hidden = true;
    shell.hidden = false;
    requestAnimationFrame(revealActiveLink);
  }
  document.addEventListener('rock-identity', syncAccess);
  teamSelect.addEventListener('change', syncAccess);

  function groupName(link) {
    return link.dataset.group || link.closest('.nav-group')?.querySelector('.nav-group-title').textContent ||
      link.closest('.admin-tabs')?.getAttribute('aria-label') || (platform ? '平台管理' : 'Rock');
  }

  // Only show an ancestor link when it has a real destination in this workspace.
  function setGroup(link) {
    const group = byID('page-group');
    const home = link.closest('.workspace-tabs')?.querySelector('a');
    group.hidden = currentPath === '/admin';
    group.textContent = group.hidden ? '' : groupName(link);
    if (home && home.pathname !== currentPath) {
      const anchor = document.createElement('a');
      anchor.href = home.pathname;
      anchor.textContent = group.textContent;
      group.replaceChildren(anchor);
    }
  }

  function setTrail(title, parent, href = parent?.pathname, documentTitle = title, ancestors = []) {
    const container = byID('page-parent');
    container.hidden = !parent;
    if (parent) {
      const anchor = container.querySelector('a');
      anchor.textContent = parent.querySelector('.side-label').textContent;
      anchor.href = href;
    }
    const extra = byID('page-ancestors');
    extra.replaceChildren();
    for (const item of ancestors) {
      const link = document.createElement('a');
      link.href = item.href;
      link.title = link.textContent = item.name;
      extra.append(link, container.lastElementChild.cloneNode(true));
    }
    byID('page-title').textContent = title;
    byID('page-title').title = title;
    document.title = documentTitle + ' · ' + (document.querySelector('.brand strong').textContent || 'Rock');
  }

  function detailTitle(path, name, parentURL, ancestors = []) {
    if (path !== currentPath) return;
    const parent = links.find(link => link.pathname === (parents[path] || path));
    const fallback = parents[path] && pages.find(page => page.dataset.page === path)?.querySelector('h1')?.textContent;
    if (name || fallback) setTrail(name || fallback, parent, parentURL, name, ancestors);
    else setTrail(parent.querySelector('.side-label').textContent);
  }

  function updateResults() {
    const query = input.value.trim().toLowerCase();
    results.replaceChildren();
    function add(name, group, href, icon, keywords = '') {
      if (![name, group, keywords].some(value => value.toLowerCase().includes(query))) return;
      const entry = document.createElement('a');
      entry.href = href;
      entry.innerHTML = ROCK_ICONS[icon];
      const category = document.createElement('small');
      category.textContent = group;
      entry.append(name, category);
      results.append(entry);
    }
    for (const link of platform ? links : [...links, ...document.querySelectorAll('.workspace-tabs a')]) {
      if (!permitted(link.pathname)) continue;
      const title = link.getAttribute('aria-label') || link.textContent;
      add(title, groupName(link), link.href, link.dataset.icon || 'Settings2', link.pathname);
    }
    if (!platform && query && teamSelect.value) {
      for (const project of state.projects) {
        const params = new URLSearchParams({team: teamSelect.value, project: project.id});
        add(project.name, '工程项目', '/projects/detail?' + params, 'FolderGit2', [project.slug, project.project_number].join(' '));
      }
    }
    if (!results.childElementCount) results.textContent = '没有匹配项';
    results.scrollTop = 0;
  }
  byID('global-search').addEventListener('click', () => {
    input.value = '';
    updateResults();
    search.showModal();
  });
  search.querySelector('button').addEventListener('click', () => search.close());
  input.addEventListener('input', updateResults);
  search.addEventListener('keydown', event => {
    if (event.target === input && event.key === 'Enter' && !event.isComposing) results.querySelector('a')?.click();
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    event.preventDefault();
    const items = [input, ...results.querySelectorAll('a')];
    const offset = event.key === 'ArrowDown' ? 1 : -1;
    items[(items.indexOf(event.target) + offset + items.length) % items.length].focus();
  });

  function legacyPath(hash) {
    if (!hash) return '';
    const target = document.getElementById(hash.slice(1));
    return target?.closest('[data-page]')?.dataset.page || '';
  }

  function render(path, focus) {
    if (identityReady && !permitted(path)) return navigate(fallback(), {replace: true, focus});
    search.close();
    if (narrow.matches) setSidebar(false);
    if (currentPath && currentPath !== path) document.getElementById('auth-error').hidden = true;
    currentPath = path;
    const inAdmin = path === '/admin' || path.startsWith('/admin/');
    document.body.classList.toggle('in-admin', inAdmin);
    showCurrentPage(!platform || identityReady);
    const activePath = path.startsWith('/admin/settings/') ? '/admin/settings' : parents[path] || path;
    const settings = activePath === '/admin/settings';
    const activeLink = links.find(link => link.pathname === activePath);
    const tab = document.querySelector('.admin-tabs a[href="' + path + '"]');
    for (const nav of document.querySelectorAll('.workspace-tabs')) nav.hidden = !tab || !nav.contains(tab);
    for (const link of links) {
      link.classList.toggle('active', link === activeLink);
      if (link === activeLink) link.setAttribute('aria-current', link.pathname === path ? 'page' : 'location');
      else link.removeAttribute('aria-current');
    }
    revealActiveLink();
    for (const link of document.querySelectorAll('.admin-tabs a, .account-dropdown a')) {
      if (link.pathname === path) link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    }
    const page = pages.find(page => page.dataset.page === path);
    const title = settings ? tab.textContent : page?.querySelector('h1')?.textContent || 'Rock';
    setGroup(activeLink || tab || page);
    const registryTrail = path === imageList || path === imageDetail;
    const parent = !registryTrail && activePath !== path ? activeLink : null;
    const label = activeLink?.querySelector('.side-label').textContent || tab?.textContent;
    setTrail(parent || registryTrail ? title : label || title, parent, parent?.pathname, title);
    if (registryTrail) {
      const helm = new URLSearchParams(location.search).get('category')==='helm';
      const title = helm?'Helm Chart Registry':'Container Registry（镜像仓库）';
      byID('registry-list-title').textContent = byID('registry-list-link').textContent = title;
      byID('registry-list-link').href = imageList+(helm?'?category=helm':'');
      byID('image-registries').previousElementSibling.querySelector('h1').textContent = title;
    }
    byID('page-title').hidden = registryTrail;
    byID('registry-trail').hidden = !registryTrail;
    byID('registry-list-title').hidden = path !== imageList;
    byID('registry-list-link').hidden = path !== imageDetail;
    byID('registry-current').hidden = path !== imageDetail;
    document.dispatchEvent(new CustomEvent('rock-navigation', {detail: {path}}));
    if (focus) {
      document.getElementById('main').focus({preventScroll: true});
      window.scrollTo({top: 0, behavior: 'instant'});
    }
  }

  function navigate(path, {replace = false, focus = true, search = ''} = {}) {
    if (paths.has(path) && platform !== isPlatform(path)) {
      if (!platform && identityReady) rememberBusiness();
      const destination = path + (queryPaths.has(path) && search.startsWith('?') ? search : '');
      if (replace) location.replace(destination);
      else location.assign(destination);
      return;
    }
    if (path === '/login' || path === '/workbench' || path === '/team/environments' || path === '/runtime/resources') {
      if (search.startsWith('?')) path += search;
      if (replace) location.replace(path);
      else location.assign(path);
      return;
    }
    if (!paths.has(path)) return;
    const destination=path+(queryPaths.has(path)?search:'');
    if (location.pathname+location.search !== destination || location.hash) {
      history[replace ? 'replaceState' : 'pushState'](null, '', destination);
    }
    render(path, focus);
  }

  function restore(focus) {
    if (location.pathname===imageList && new URLSearchParams(location.search).has('registry_key')) {
      return navigate(imageDetail,{replace:true,focus,search:location.search});
    }
    const legacy = legacyPath(location.hash);
    if (legacy || location.pathname === '/') {
      navigate(legacy || '/login', {replace: true, focus});
    } else if (paths.has(location.pathname)) {
      render(location.pathname, focus);
    }
  }

  document.addEventListener('click', event => {
    const link = event.target.closest('a[href]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || link.target || link.hasAttribute('download')) return;
    const url = new URL(link.href, location.href);
    if (url.origin !== location.origin || (url.search && !queryPaths.has(url.pathname))) return;
    const path = legacyPath(url.hash) || (!url.hash && paths.has(url.pathname) ? url.pathname : '');
    if (!path) return;
    event.preventDefault();
    navigate(path,{search:url.search});
  });
  window.addEventListener('popstate', () => restore(true));
  window.addEventListener('hashchange', () => restore(true));
  window.RockNavigation = {navigate, platform, linkedTeam, detailTitle};
  restore(false);
})();
