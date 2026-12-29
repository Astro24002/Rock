'use strict';
(() => {
  const adminRoot = $('#platform-registries'), teamRoot = $('#team-platform-registries');
  const listRoot = $('#image-registries'), listPath = '/admin/registries/images';
  const inventoryRoot = $('#registry-inventory'), inventoryPath = listPath+'/detail';
  const categoryOf = r=>r.category || 'image';
  const categoryTitle = kind=>kind==='helm'?'Helm Chart Registry':'Container Registry（镜像仓库）';
  const inventorySearch = (key,category)=>'?'+new URLSearchParams({registry_key:key,...(category==='helm'?{category}:{})});
  function browseLink(r,label='浏览') {
    const link = node('a',label,'oci-link');
    link.href = inventoryPath+inventorySearch(r.key,r.category);
    return link;
  }
  const path = key => '/' + encodeURIComponent(key);
  const date = value => value ? new Date(value).toLocaleString('zh-CN',{hour12:false}) : '';
  const host = registry => registry.identifier || registry.endpoint.replace(/^https?:\/\//i,'').replace(/\/$/,'');
  const running = task => ['queued','running','cancelling'].includes(task.status);
  function describeOCIEndpoint(endpoint) {
    const hint = node('small','Helm Charts 仅支持 OCI 仓库，不支持传统 index.yaml 仓库。请填写仓库根地址，例如 https://harbor.example.com。','oci-endpoint-hint');
    hint.id = endpoint.id+'-hint';
    endpoint.setAttribute('aria-describedby',hint.id);
    endpoint.closest('.field').append(hint);
    const category = endpoint.form.querySelector('select');
    const toggleHint = ()=>{hint.hidden=category.value!=='helm';};
    category.addEventListener('change',toggleHint);
    endpoint.form.addEventListener('reset',()=>queueMicrotask(toggleHint));
    toggleHint();
    function validate() {
      const value = endpoint.value.trim();
      const message = /\/index\.ya?ml(?:[?#]|$)/i.test(value)
        ? '不支持传统 Helm 仓库，请使用 OCI 仓库根地址。'
        : /^oci:\/\//i.test(value)?'请填写仓库根地址，例如 https://harbor.example.com，不要填写 oci:// 开头的 Chart 引用。':'';
      endpoint.setCustomValidity(message);
    }
    endpoint.addEventListener('input',validate);
    endpoint.form.addEventListener('reset',()=>endpoint.setCustomValidity(''));
  }
  describeOCIEndpoint($('#artifact-endpoint'));
  const statuses = {
    healthy:'健康', unhealthy:'异常', unknown:'—',
    queued:'排队中', running:'复制中', succeeded:'已完成', failed:'失败',
    cancelled:'已取消', cancelling:'取消中'
  };
  function node(tag, text = '', style = '') {
    const el = document.createElement(tag);
    el.className = style;
    el.textContent = text;
    return el;
  }
  function action(label, click, style = 'button', icon = '') {
    const button = node('button',label,style);
    button.type = 'button';
    if (icon) button.insertAdjacentHTML('afterbegin',ROCK_ICONS[icon]);
    button.onclick = click;
    return button;
  }
  function tool(label, icon, click) {
    const button = action('',click,'oci-tool',icon);
    button.title = label;
    button.setAttribute('aria-label',label);
    return button;
  }
  function badge(value) {
    const tone = ['healthy','succeeded'].includes(value) ? 'success'
      : ['unhealthy','failed'].includes(value) ? 'error'
      : running({status:value}) ? 'warning' : '';
    return node('span',statuses[value] || value || '—','badge '+tone);
  }
  function healthBadge(r) {
    const status = badge(['healthy','unhealthy'].includes(r.health) ? r.health : 'unknown');
    const since = Date.parse(r.unhealthy_since);
    if (r.health==='unhealthy' && Number.isFinite(since)) {
      function describe() {
        let seconds = Math.max(0,Math.floor((Date.now()-since)/1000));
        const elapsed = [];
        for (const [unit,label] of [[86400,'天'],[3600,'小时'],[60,'分钟'],[1,'秒']]) {
          const count = Math.floor(seconds/unit);
          if (count) elapsed.push(count+label);
          seconds %= unit;
        }
        status.title = '异常已持续 '+(elapsed.join(' ') || '0秒')+'，开始时间：'+date(r.unhealthy_since);
      }
      describe();
      status.onmouseenter = describe;
      status.onfocus = describe;
      status.tabIndex = 0;
    }
    return status;
  }
  function grid(root, headers, rows, empty) {
    if (!rows.length) return root.replaceChildren(node('p',empty,'empty-content'));
    const table = node('table');
    table.createTHead().insertRow().append(...headers.map(title=>node('th',title)));
    const body = table.createTBody();
    for (const values of rows) {
      const row = body.insertRow();
      values.forEach((value,i)=>{
        const cell = row.insertCell();
        cell.dataset.label = headers[i];
        cell.append(value);
      });
    }
    root.replaceChildren(table);
  }
  function field(form, name, label, options = {}) {
    const wrapper = node('div','','field');
    const input = node(options.type === 'select' ? 'select' : 'input');
    if (input.tagName === 'SELECT') delete options.type;
    Object.assign(input,{name,id:'oci-'+name,required:true,...options});
    const title = node('label',label);
    title.htmlFor = input.id;
    wrapper.append(title,input);
    form.append(wrapper);
    return input;
  }
  function search(label,placeholder) {
    const box = node('div','','oci-search');
    box.innerHTML = ROCK_ICONS.Search;
    const input = node('input');
    input.type = 'search';
    input.setAttribute('aria-label',label);
    input.placeholder = placeholder;
    input.spellcheck = false;
    box.append(input);
    return {box,input};
  }

  // Team registries read live packages; platform registries supply a scoped snapshot.
  const kinds = {image:'Container Images',helm:'Helm Charts'};
  function browse({registry:r,header,directory,read,synchronize,teamView=false}) {
    const aggregate = !r;
    const consumer = aggregate || teamView;
    const helm = r?.category==='helm';
    const noun = aggregate?'制品':helm?'Chart':'镜像';
    const form = node('form','','oci-inventory');
    const overview = node('div','','oci-overview'), controls = node('div','','oci-inventory-bar');
    const list = node('div','',consumer?'oci-list oci-consumer':'oci-list');
    const usage = node('dialog','','admin-dialog oci-helm-usage');
    usage.setAttribute('aria-labelledby','helm-usage-title');
    const {box,input} = search('搜索'+noun,aggregate?'仓库、制品或 Tag':'搜索'+noun+'或 Tag');
    const status = node('small','正在读取目录…'), error = node('div','','oci-notice');
    const sync = action(synchronize?'手动同步':'刷新',synchronize?startSync:load,'button','RefreshCw');
    const retry = action('重试',load,'oci-link');
    status.setAttribute('role','status');
    error.setAttribute('role','alert');
    const kindFilter = node('select','','oci-inventory-filter');
    const sourceFilter = node('select','','oci-inventory-filter');
    if (aggregate) {
      kindFilter.setAttribute('aria-label','筛选制品种类');
      sourceFilter.setAttribute('aria-label','筛选来源地址');
      kindFilter.add(new Option('全部制品种类',''));
      sourceFilter.add(new Option('全部来源地址',''));
      controls.append(kindFilter,sourceFilter);
    }
    const nameLabel = noun+'名称';
    let namespaceFilter, subpathFilter, nameFilter;
    const syncGroup = node('div','','oci-inventory-sync');
    syncGroup.append(status);
    if (consumer) {
      controls.append(box);
    } else {
      namespaceFilter = node('select','','oci-inventory-filter');
      namespaceFilter.setAttribute('aria-label','筛选'+noun+'命名空间');
      namespaceFilter.add(new Option('全部命名空间',''));
      subpathFilter = node('select','','oci-inventory-filter');
      subpathFilter.setAttribute('aria-label','筛选'+noun+'子路径');
      subpathFilter.hidden = true;
      nameFilter = node('select','','oci-inventory-filter');
      nameFilter.setAttribute('aria-label','筛选'+nameLabel);
      nameFilter.add(new Option('全部'+nameLabel,''));
      controls.append(namespaceFilter,subpathFilter,nameFilter);
      syncGroup.append(box);
    }
    syncGroup.append(sync);
    header.append(syncGroup);
    const pager = aggregate ? null : tablePager(()=>{list.scrollTop=0;render();});
    let limit = 100;
    form.append(overview,controls,error,list);
    if (pager) form.append(pager.bar);
    form.onsubmit = event=>event.preventDefault();
    function applyFilters() {
      limit = 100;
      list.scrollTop = 0;
      render();
    }
    input.oninput = applyFilters;
    controls.onchange = event=>{
      if (event.target.tagName!=='SELECT') return;
      if (event.target===namespaceFilter) subpathFilter.value = '';
      event.target.title = event.target.selectedOptions[0]?.title || '';
      if (event.target!==nameFilter) updateFilters();
      applyFilters();
    };
    const active = ()=>form.isConnected;
    let snapshotTimer;
    let items = [], scopedItems = [], syncedAt, syncing = false, pendingCount = 0;
    const number = value=>value.toLocaleString('zh-CN');

    const namespaceOf = item=>item.namespace || '/';
    function updateOptions(select,label,rows,value,available = []) {
      const selected = select.value;
      const counts = new Map();
      for (const key of available) counts.set(key,{tags:0,pending:false});
      for (const item of rows) {
        const key = value(item);
        if (!key) continue;
        const count = counts.get(key) ?? {tags:0,pending:false};
        count.tags += item.tags.length;
        count.pending ||= item.pending;
        counts.set(key,count);
      }
      select.hidden = select===subpathFilter && !counts.size;
      const options = document.createDocumentFragment();
      const richOptions = CSS.supports('appearance','base-select');
      if (richOptions) {
        const button = node('button');
        button.type = 'button';
        button.append(node('selectedcontent'));
        options.append(button);
      }
      options.append(new Option('全部'+label,''));
      let longest = 0;
      const keys = select===kindFilter?Object.keys(kinds).filter(key=>counts.has(key)):[...counts.keys()].sort();
      for (const key of keys) {
        const {tags,pending} = counts.get(key);
        const text = select===kindFilter?kinds[key]:key==='/'?'无命名空间':key;
        // OCI path segments use monospace ASCII. The root label spans five full-width characters.
        longest = Math.max(longest,key==='/'?10:text.length);
        const count = String(Math.min(tags,999));
        const option = new Option('',key);
        if (richOptions) {
          option.append(node('span',count,'oci-filter-count'),' · ',node('span',text,'oci-filter-value'));
        } else option.textContent = count.padStart(3,'\u2007')+' · '+text;
        option.title = number(tags)+' · '+text+(pending?'（部分标签待同步）':'');
        options.append(option);
      }
      select.style.setProperty('--oci-label-width',longest+'ch');
      select.replaceChildren(options);
      if (!select.hidden && counts.has(selected)) select.value = selected;
      select.title = select.selectedOptions[0]?.title || '';
    }
    function updateFilters() {
      let matching = items;
      if (aggregate) {
        if (kindFilter.value) matching = items.filter(item=>item.kind===kindFilter.value);
        updateOptions(sourceFilter,'来源地址',matching,item=>item.address);
        if (sourceFilter.value) matching = matching.filter(item=>item.address===sourceFilter.value);
      }
      if (consumer) {
        scopedItems = matching;
        return;
      }
      updateOptions(namespaceFilter,'命名空间',matching,namespaceOf);
      scopedItems = namespaceFilter.value?matching.filter(item=>namespaceOf(item)===namespaceFilter.value):matching;
      updateOptions(subpathFilter,'子路径',scopedItems,item=>item.subpath);
      const subpath = subpathFilter.value;
      if (subpath) scopedItems = scopedItems.filter(item=>item.subpath===subpath);
      updateOptions(nameFilter,nameLabel,scopedItems,item=>item.imageName);
    }

    function summarize(available) {
      overview.replaceChildren();
      const namespaces = new Set();
      let tags = 0;
      for (const item of items) {
        if (item.namespace) namespaces.add(item.namespace);
        tags += item.tags.length;
      }
      if (aggregate) updateOptions(kindFilter,'制品种类',items,item=>item.kind,available);
      updateFilters();
      if (!available && !syncedAt && !items.length) return;
      if (aggregate) {
        for (const [kind,label] of Object.entries({'':'制品总数',...kinds})) {
          if (kind && !available.has(kind)) continue;
          const count = kind?items.reduce((n,item)=>n+(item.kind===kind?item.tags.length:0),0):tags;
          const stat = node('div','','oci-stat');
          stat.append(node('small',label),node('strong',number(count)));
          overview.append(stat);
        }
        return;
      }
      function metric(label,value,hint) {
        const stat = node('div');
        stat.title = hint;
        stat.append(node('small',label),node('strong',number(value)));
        overview.append(stat);
      }
      metric(nameLabel,items.length,'按完整路径统计');
      metric(noun+'版本 (Name:Tag)',tags,'按名称与标签组合统计，不按摘要去重');
      metric('命名空间',namespaces.size,'按路径首段统计，不含根目录');
    }
    function copyButton(label,getText) {
      const result = node('span');
      result.setAttribute('role','status');
      let reset;
      const button = tool(label,'Copy',async()=>{
        const ref = getText();
        if (!ref) return;
        let copied = false;
        try {
          await navigator.clipboard.writeText(ref);
          copied = true;
        } catch {
          // Non-HTTPS installations may not expose the Clipboard API.
          if (!button.isConnected || !active()) return;
          const source = node('textarea','','oci-clipboard');
          source.readOnly = true;
          source.value = ref;
          (button.closest('dialog') || form).append(source);
          try {
            source.select();
            copied = document.execCommand?.('copy');
          } catch { copied = false; }
          finally {
            source.remove();
            button.focus({preventScroll:true});
          }
        }
        if (!button.isConnected || !active() || getText()!==ref) return;
        clearTimeout(reset);
        button.dataset.result = copied?'success':'error';
        button.title = result.textContent = copied?'已复制':'复制失败';
        reset = setTimeout(()=>{
          delete button.dataset.result;
          result.textContent = '';
          button.title = label;
        },1800);
      });
      button.classList.add('oci-copy-ref');
      button.append(result);
      return button;
    }
    function showChart(item,tag,registry) {
      const heading = node('header');
      const title = node('h2',item.imageName);
      title.id = 'helm-usage-title';
      heading.append(title,node('code',tag,'oci-kind'),tool('关闭','X',()=>usage.close()));
      const uri = 'oci://'+item.address+'/'+item.repository;
      usage.replaceChildren(heading,node('code',uri,'oci-chart-uri'));
      // Helm stores SemVer build metadata with "_" in place of "+" in OCI tags.
      const version = tag.replace('_','+');
      const plainHTTP = /^http:\/\//i.test(registry.endpoint);
      const flags = ' --version '+version+(plainHTTP?' --plain-http':'');
      function command(verb,subject,text) {
        const group = node('section');
        const line = node('div','','oci-command');
        const code = node('code',text);
        const button = copyButton('复制'+verb+'命令',()=>code.textContent);
        line.append(code,button);
        group.append(node('h3',verb+subject),line);
        usage.append(group);
      }
      if (!/^[a-zA-Z0-9.:[\]-]+$/.test(item.address) || !/^[a-z0-9._/-]+$/.test(item.repository)
        || !/^\d+\.\d+\.\d+(?:-[\w.-]+)?(?:\+[\w.-]+)?$/.test(version)) {
        usage.append(node('p','此 Chart 的地址或版本格式无效，无法生成 Helm 命令。','oci-notice'));
        usage.showModal();
        return;
      }
      if (!plainHTTP) {
        command('登录','仓库','helm registry login '+item.address);
        usage.append(node('small','仅私有仓库需要登录，请使用自己的仓库凭证。'));
      }
      command('下载',' Chart','helm pull '+uri+flags);
      usage.showModal();
    }
    function render() {
      const query = input.value.trim().toLowerCase();
      const selectedName = nameFilter?.value;
      const matches = [];
      repositories: for (const item of scopedItems) {
        if (selectedName && item.imageName!==selectedName) continue;
        const {repository,tags} = item;
        const registry = aggregate?item.registry:r;
        const prefix = item.address+'/'+repository;
        const sourceName = registry.name || registry.registry_key;
        for (const tag of tags) {
          const ref = prefix+':'+tag;
          if (query && !ref.toLowerCase().includes(query) && !(aggregate && sourceName.toLowerCase().includes(query))) continue;
          matches.push({item,tag});
          if (aggregate && matches.length>limit) break repositories;
        }
      }
      const filterKey=JSON.stringify([query,selectedName,namespaceFilter?.value,subpathFilter?.value,kindFilter.value,sourceFilter.value]);
      const rows = [];
      const visible = pager ? pager.slice(matches,filterKey) : matches.slice(0,limit);
      for (const {item,tag} of visible) {
          const {repository,namespace,name,pending} = item;
          const registry = aggregate?item.registry:r;
          const prefix = item.address+'/'+repository;
          const ref = prefix+':'+tag;
          const sourceName = registry.name || registry.registry_key;
          const version = node('div','','oci-tags');
          const tagLabel = node(consumer?'span':'code',tag,'oci-image-tag');
          tagLabel.title = tag;
          if (consumer) {
            const path = node('code','','oci-artifact-path');
            path.title = (item.platform || teamView?'平台':'团队')+' · '+sourceName;
            path.append(prefix.slice(0,-item.imageName.length),node('strong',item.imageName),':',tagLabel);
            version.append(path);
          } else version.append(tagLabel);
          if (pending) version.append(node('small','标签待同步','oci-pending'));
          const kind = item.kind || r?.category;
          const operation = kind==='helm'
            ? action('使用方式',()=>showChart(item,tag,registry),'oci-link')
            : copyButton('复制镜像地址',()=>ref);
          if (consumer) {
            const type = kind==='helm'?node('span','Helm Chart','oci-team'):node('span','Container Image','oci-kind');
            rows.push([type,version,operation]);
          } else {
            const ns = namespace?node('code',namespace,'oci-image-ns'):'—';
            rows.push([ns,node('code',name,'oci-image-name'),version,operation]);
          }
      }
      const headers = consumer?['制品种类','制品','操作']:[noun+'命名空间',nameLabel,noun+' Tag',helm?'操作':noun];
      grid(list,headers,rows,items.length?'没有匹配的'+noun+'。':syncing?'正在同步'+noun+'目录…':pendingCount?noun+'标签待同步。':'暂无带 Tag 的'+noun+'。');
      if (aggregate && matches.length>limit) list.append(action('加载更多制品',()=>{limit+=100;render();},'oci-link oci-more'));
    }
    function showStatus() {
      sync.disabled = syncing;
      status.textContent = (syncing?'同步中… · ':'')+(syncedAt?'上次同步：'+date(syncedAt):'尚未同步');
      if (pendingCount) status.textContent += ' · '+number(pendingCount)+' 项标签待同步';
      if (syncing) snapshotTimer = setTimeout(load,2000);
    }
    function update(rows,available) {
      pendingCount = 0;
      items = [];
      for (const item of rows) {
        if (item.pending) pendingCount++;
        const tags = [...new Set((item.tags || []).filter(tag=>typeof tag==='string' && tag.trim()))];
        if (!tags.length) continue;
        const parts = item.repository.split('/');
        const namespace = parts.length>1?parts.shift():'';
        items.push({...item,address:host(item.registry || r),tags,namespace,subpath:parts.slice(0,-1).join('/'),imageName:parts.at(-1),name:parts.join('/')});
      }
      summarize(available);
      render();
    }
    async function load() {
      clearTimeout(snapshotTimer);
      sync.disabled = true;
      error.replaceChildren();
      try {
        // During refresh, wait for all sources before dropping unavailable selections.
        const data = await read(status,active,items.length ? ()=>{} : update);
        if (!active()) return;
        syncing = data.syncing;
        syncedAt = data.synced_at;
        error.textContent = data.sync_error==='OCI_READ_FAILED'
          ? '目录同步失败，请检查仓库连接和读取权限。'+(syncedAt?'当前显示上次成功同步的'+noun+'。':'')
          : data.sync_error || '';
        update(data.items || [],data.available);
        if (data.live) {
          status.textContent = data.status || '';
          sync.disabled = false;
        } else showStatus();
      } catch (err) {
        if (!active()) return;
        sync.disabled = false;
        items = [];
        syncedAt = null;
        summarize();
        list.replaceChildren();
        if (pager) pager.bar.hidden = true;
        status.textContent = '目录读取失败';
        error.replaceChildren(err.message,retry);
      }
    }
    async function startSync() {
      if (sync.disabled) return;
      sync.disabled = true;
      error.replaceChildren();
      try {
        await synchronize();
        if (!active()) return;
        syncing = true;
        error.replaceChildren();
        showStatus();
      } catch (err) {
        sync.disabled = false;
        error.textContent = err.message;
      }
    }
    directory.replaceChildren(form,usage);
    load();
    return ()=>{
      clearTimeout(snapshotTimer);
      usage.close();
      usage.remove();
      form.remove();
      syncGroup.remove();
    };
  }

  let context, dispose;
  function activate() {
    const admin = location.pathname === '/admin/registries' && state.user?.platform_admin;
    const listing = location.pathname===listPath && state.user?.platform_admin;
    const inventory = location.pathname===inventoryPath && state.user?.platform_admin;
    const view = new URLSearchParams(location.search).get('view');
    const teamView = location.pathname === '/artifacts' && (view==='registries' || view==='platform');
    const allArtifacts = location.pathname === '/artifacts' && !teamView && view!=='catalog';
    const member = (teamView || allArtifacts) && selectedMembership();
    const teamID = member?.team_id || '';
    const next = [admin,listing,inventory,(inventory || listing || teamView) && location.search,teamView,allArtifacts,teamID,state.user?.id,state.authKey].join('|');
    if (context === next) return;
    context = next;
    dispose?.();
    dispose = null;
    teamRoot.hidden = !teamView;
    if (teamView && !teamID) teamRoot.textContent = '请选择团队。';
    if (allArtifacts && !teamID) $('#artifact-live').textContent = '请选择团队。';
    if (listing) dispose = mount(listRoot,'');
    else if (inventory) dispose = mount(inventoryRoot,'');
    else if (admin || (teamID && state.user)) dispose = mount(admin ? adminRoot : allArtifacts?$('#artifact-live'):teamRoot,teamID);
  }

  function mount(root, teamID) {
    const admin = !teamID;
    const listing = root===listRoot;
    const aggregate = root.id==='artifact-live';
    const inventory = aggregate || root===inventoryRoot || (!admin && new URLSearchParams(location.search).has('registry_key'));
    const teamOwned = !admin && inventory && !aggregate && new URLSearchParams(location.search).get('source')==='team';
    const teamSearch = (key,owned=teamOwned)=>'?'+new URLSearchParams({team:teamID,view:'registries',
      ...(key?{registry_key:key,source:owned?'team':'platform'}:{})});
    const management = root===adminRoot;
    const category = new URLSearchParams(location.search).get('category')==='helm'?'helm':'image';
    const overview = node('div','','oci-categories');
    const base = (admin ? '/v1/admin' : '/v1/teams'+path(teamID))+'/platform-registries';
    const toolbar = node('div','','oci-toolbar'), notice = node('p','','oci-notice');
    const directory = node('div'), tasks = node('div'), taskTitle = node('h2','复制任务');
    const ownedTitle = node('h2','团队仓库'), ownedDirectory = node('div');
    const dialog = node('dialog','','admin-dialog');
    dialog.setAttribute('aria-labelledby','oci-title');
    notice.setAttribute('role','status');
    if (management) root.replaceChildren(overview,toolbar,notice,directory,dialog);
    else if (listing && category==='image') root.replaceChildren(notice,directory,taskTitle,tasks);
    else if (admin) root.replaceChildren(notice,directory);
    else if (inventory) root.replaceChildren(toolbar,notice,directory);
    else {
      directory.className = ownedDirectory.className = 'oci-registry-directory';
      tasks.className = 'oci-team-tasks';
      root.replaceChildren(toolbar,notice,directory,ownedTitle,ownedDirectory,taskTitle,tasks);
    }
    let registries = [], grants = [], copies = [], teams = [];
    let closed = false, revision = 0, pollTimer, disposeInventory, writing = false;

    async function api(suffix, method = 'GET', body) {
      const result = await request('平台制品仓库',method,base+suffix,{
        teamID,auth:true,background:true,command:method!=='GET',body
      });
      if (!result.ok) throw new Error(result.payload?.error?.message || '操作失败，请刷新重试。');
      return result.payload?.data;
    }
    const teamName = id => teams.find(t=>t.id===id)?.name || grants.find(g=>g.team_id===id)?.team_name || id;
    const teamBadge = name => node('span',name,'oci-team');
    const registryGrants = r => grants.filter(g=>g.registry_key===r.key);

    function open(title) {
      const heading = node('h2',title);
      heading.id = 'oci-title';
      const form = node('form','','project-form');
      form.autocomplete = 'off';
      dialog.replaceChildren(heading,form);
      return form;
    }
    function submit(form, label, command, danger = false) {
      const error = node('p','','oci-notice');
      error.setAttribute('role','alert');
      const footer = node('div','','dialog-actions');
      const cancel = action('取消',()=>dialog.close());
      const save = node('button',label,danger ? 'button danger' : 'button primary');
      save.type = 'submit';
      footer.append(cancel,save);
      form.append(error,footer);
      form.onsubmit = async event=>{
        event.preventDefault();
        if (writing) return;
        writing = save.disabled = cancel.disabled = true;
        error.textContent = '';
        ++revision;
        try {
          await command();
          if (closed) return;
          dialog.close();
          await refresh();
        } catch (err) {
          error.textContent = err.message;
          schedule();
        } finally {
          writing = save.disabled = cancel.disabled = false;
        }
      };
      if (!dialog.open) dialog.showModal();
      else form.querySelector('input,select,button')?.focus();
    }
    dialog.oncancel = event=>{if (writing) event.preventDefault();};
    dialog.onclose = ()=>{
      if (dialog.open) return;
      dialog.replaceChildren();
    };
    function confirm(title, description, label, command, danger = true) {
      const form = open(title);
      form.append(node('p',description));
      submit(form,label,command,danger);
    }
    function syncScope(form, namespaces) {
      const input = field(form,'sync_namespaces','Namespace',{required:false,spellcheck:false,placeholder:'输入 Namespace'});
      const box = node('div','','oci-scope');
      input.replaceWith(box);
      const names = new Set();
      const editor = node('div','','oci-scope-editor');
      const heading = node('div','','oci-scope-heading');
      const label = box.parentElement.querySelector('label');
      const plus = tool('添加 Namespace','Plus',()=>toggle(true));
      plus.classList.add('oci-add');
      box.before(heading);
      heading.append(label,node('small','（留空就同步全部命名空间）'));
      const confirm = tool('确认添加','Check',()=>accept(true));
      editor.append(input,confirm);
      const all = node('code','ALL','oci-scope-all');
      box.append(all,plus,editor);
      function updateAll() {
        const inactive = names.size > 0;
        all.classList.toggle('inactive',inactive);
        all.title = inactive ? '已停用，仅同步指定的命名空间' : '已启用，同步全部命名空间';
        all.setAttribute('aria-label','ALL，'+all.title);
      }
      updateAll();
      function toggle(editing,focus=true) {
        editor.hidden = !editing;
        plus.hidden = editing;
        if (focus) (editing ? input : plus).focus();
      }
      toggle(false,false);
      function add(name) {
        if (names.has(name)) return;
        names.add(name);
        updateAll();
        const chip = node('span','','oci-chip');
        chip.append(node('code',name),tool('移除 '+name,'X',()=>{
          names.delete(name);
          chip.remove();
          updateAll();
          (editor.hidden ? plus : input).focus();
        }));
        box.insertBefore(chip,plus);
      }
      for (const name of namespaces || []) add(name);
      function commit() {
        const pending = input.value.split(/[\s,，]+/).filter(Boolean);
        const component = /^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$/;
        if (pending.some(name=>name.length>200)) return '每个 Namespace 最多 200 个字符。';
        if (pending.some(name=>!component.test(name)))
          return 'Namespace 仅支持单段小写字母或数字，可用 .、-、_ 连接。';
        if (new Set([...names,...pending]).size>128) return '最多添加 128 个 Namespace。';
        pending.forEach(add);
        input.value = '';
        if (pending.length) box.scrollTop = box.scrollHeight;
        return '';
      }
      function accept(close=false,focus=true) {
        const error = commit();
        form.querySelector('[role=alert]').textContent = error;
        if (close && !error) toggle(false,focus);
        else if (error && focus) input.focus();
      }
      input.onkeydown = event=>{
        if (event.isComposing || !['Enter','Escape'].includes(event.key)) return;
        event.preventDefault();
        if (event.key==='Escape') input.value='';
        accept(true);
      };
      input.oninput = event=>{
        if (!event.isComposing && /[\s,，]$/.test(input.value)) accept();
      };
      input.onpaste = event=>{
        event.preventDefault();
        input.setRangeText(event.clipboardData.getData('text/plain').replace(/\s+/g,' '));
        accept();
      };
      input.onblur = event=>{
        // Avoid moving the action buttons between pointer down and click.
        if (event.relatedTarget===confirm || event.relatedTarget?.closest('.dialog-actions')) return;
        accept(true,false);
      };
      return ()=>{
        const error = commit();
        if (error) throw new Error(error);
        return [...names];
      };
    }
    function edit(r) {
      const form = open(r ? '编辑仓库' : '新增仓库');
      form.classList.add('oci-editor');
      const category = field(form,'category','仓库分类',{type:'select'});
      for (const kind of Object.keys(kinds)) category.add(new Option(categoryTitle(kind)+' · OCI',kind));
      category.value = r?.category || 'image';
      category.disabled = !!r;
      const name = field(form,'name','仓库名称',{value:r?.name || '',maxLength:128});
      const endpoint = field(form,'endpoint','仓库地址',{type:'url',placeholder:'https://registry.example.com',value:r?.endpoint || '',readOnly:!!r,maxLength:253});
      describeOCIEndpoint(endpoint);
      const identifier = field(form,'identifier','仓库标识',{readOnly:true,placeholder:'由仓库地址生成'});
      const user = field(form,'username','访问账号',{value:r?.username || '',required:false,maxLength:128});
      const password = field(form,'password','仓库密码',{type:'password',autocomplete:'new-password',required:false,placeholder:r?'留空保留当前密码':''});
      const hint = node('small','HTTP 仅支持匿名访问，使用账号密码请改用 HTTPS。');
      form.append(hint);
      const readScope = syncScope(form,r?.sync_namespaces);
      function preview() {
        const origin = endpoint.value.trim().toLowerCase();
        const match = /^https?:\/\/([^\s/@?#\\]+)\/?$/.exec(origin);
        identifier.value = match?.[1] || '';
        const anonymous = origin.startsWith('http://');
        user.disabled = password.disabled = anonymous;
        hint.hidden = !anonymous;
        if (anonymous) user.value = password.value = '';
      }
      endpoint.oninput = preview;
      preview();
      submit(form,'保存配置',()=>{
        if (!identifier.value) throw new Error('请输入 HTTP 或 HTTPS 仓库地址，不含路径、凭据和查询参数。');
        const body = {category:category.value,name:name.value.trim(),endpoint:endpoint.value.trim(),
          username:user.value.trim(),password:password.value,sync_namespaces:readScope(),expected_version:r?.version || 0};
        password.value = '';
        return r ? api(path(r.key),'PUT',body) : api('','POST',body);
      });
      if (r) {
        const remove = action('删除仓库',()=>{
          if (writing) return;
          confirm('删除仓库','确认删除仓库 '+r.name+'（'+r.endpoint+'）？仅移除平台配置和本地快照，不删除远端制品。',
            '确认删除',()=>api(path(r.key),'DELETE',{expected_version:r.version}));
        },'oci-link oci-remove');
        if (registryGrants(r).length) {
          remove.disabled = true;
          remove.title = '请先撤销此仓库的全部团队授权';
        }
        const header = node('header','','oci-edit-header');
        header.append(dialog.querySelector('#oci-title'),remove);
        form.before(header);
      }
    }
    function inventoryForm(r,title,style) {
      const form = open(title);
      form.className = style;
      const header = node('div','','oci-grant-header');
      const repository = node('div','','oci-grant-repo');
      repository.innerHTML = ROCK_ICONS.Box;
      repository.append(node('strong',r.name),node('span',host(r)));
      header.append(dialog.querySelector('#oci-title'),repository,tool('关闭','X',()=>dialog.close()));
      form.before(header);
      return form;
    }
    function authorize(r) {
      const form = inventoryForm(r,'授权团队','oci-authorize');
      const header = form.previousElementSibling;
      const activeTeams = teams.filter(t=>t.status==='active');
      const access = registryGrants(r);
      const sidebar = node('div','','oci-team-picker');
      const teamHeading = node('h3','团队');
      teamHeading.append(node('span',activeTeams.length,'oci-total'));
      const filter = search('搜索团队','搜索团队');
      const teamList = node('div','','oci-team-list');
      sidebar.append(teamHeading,filter.box,teamList);

      const scope = node('div','','oci-access');
      const title = node('h3','命名空间');
      const {box,input} = search('搜索命名空间','搜索或输入自定义命名空间');
      input.maxLength = 200;
      const add = action('添加',()=>select(input.value.trim()),'oci-link','Plus');
      box.append(add);
      const grantedTitle = node('h4','已授权'), availableTitle = node('h4','未授权');
      const grantedCount = node('span','','oci-total'), availableCount = node('span','','oci-total');
      grantedTitle.append(grantedCount);
      availableTitle.append(availableCount);
      const granted = node('div','','oci-granted'), available = node('div','','oci-options');
      scope.append(title,box,grantedTitle,granted,availableTitle,available);

      const error = node('p','','oci-notice'), footer = node('div','','oci-grant-footer');
      const changes = node('div','','oci-changes');
      changes.setAttribute('aria-live','polite');
      error.setAttribute('role','alert');
      const review = node('button','确认授权','button primary');
      review.type = 'submit';
      footer.append(changes,error,action('取消',()=>dialog.close()),review);
      form.append(sidebar,scope,footer);

      const names = new Set(r.sync_namespaces || []);
      let orderedNames = [...names].sort();
      const selected = new Set(), custom = new Set();
      let teamID = '', existing = new Map(), notice = '正在读取本地目录…';
      const additions = ()=>[...selected].filter(name=>!existing.has(name));
      const removals = ()=>[...existing.values()].filter(g=>!selected.has(g.namespace));

      function renderTeams() {
        const query = filter.input.value.trim().toLowerCase();
        teamList.replaceChildren();
        for (const t of activeTeams) {
          if (!t.name.toLowerCase().includes(query) && !t.slug?.includes(query)) continue;
          const item = action('',()=>chooseTeam(t.id),'oci-team-row','Users');
          item.setAttribute('aria-label',t.name);
          item.setAttribute('aria-pressed',String(t.id===teamID));
          const count = access.filter(g=>g.team_id===t.id).length;
          item.append(node('span',t.name),node('small',count));
          item.title = t.name+' · 已授权 '+count+' 个命名空间';
          teamList.append(item);
        }
        if (!teamList.childElementCount) teamList.append(node('small',activeTeams.length?'没有匹配的团队':'暂无可用团队'));
      }
      function renderChanges() {
        const added = additions().length, revoked = removals().length;
        changes.replaceChildren();
        if (teamID) {
          changes.append(node('strong',teamName(teamID)));
          if (added) changes.append(node('span','新增 '+added,'oci-adding'));
          if (revoked) changes.append(node('span','撤销 '+revoked,'oci-revoking'));
        }
        review.disabled = !added && !revoked;
      }
      function renderGrants() {
        renderChanges();
        const query = input.value.trim().toLowerCase();
        add.disabled = !teamID || !query || selected.has(input.value.trim());
        granted.replaceChildren();
        available.replaceChildren();
        const choices = new Set([...existing.keys(),...custom,...orderedNames]);
        grantedCount.textContent = selected.size;
        availableCount.textContent = choices.size-selected.size;
        for (const name of selected) {
          if (!name.includes(query)) continue;
          const active = existing.has(name);
          const tag = node('span','',active?'oci-chip oci-active':'oci-chip');
          tag.append(node('code',name));
          if (!active) tag.append(node('small','待新增'));
          tag.append(tool('移除 '+name,'Minus',()=>{
            selected.delete(name);
            input.value = error.textContent = '';
            renderGrants();
            available.scrollTop = 0;
          }));
          granted.append(tag);
        }
        for (const name of choices) {
          if (selected.has(name) || !name.includes(query)) continue;
          const option = action('',()=>select(name),'oci-option');
          option.append(node('code',name));
          if (existing.has(name)) {
            option.classList.add('oci-revoking');
            option.append(node('small','待撤销'));
          }
          option.insertAdjacentHTML('beforeend',ROCK_ICONS.Plus);
          option.setAttribute('aria-label','添加 '+name);
          option.disabled = !teamID;
          available.append(option);
        }
        if (!granted.childElementCount) granted.append(query ? node('small','无匹配项') : node('code','NULL','oci-null'));
        if (!available.childElementCount) available.append(node('small',query?'无匹配项':!names.size?notice:'暂无未授权命名空间'));
      }
      function select(name) {
        if (!teamID || !name || selected.has(name)) return;
        if (!existing.has(name) && additions().length>=128) {
          error.textContent = '单次最多新增 128 个命名空间。';
          return;
        }
        if (!existing.has(name) && !names.has(name)) custom.add(name);
        selected.add(name);
        input.value = error.textContent = '';
        renderGrants();
        granted.scrollTop = granted.scrollHeight;
      }
      function chooseTeam(id) {
        if (id && teamID===id) return;
        teamID = id;
        existing = new Map(access.filter(g=>g.team_id===id).map(g=>[g.namespace,g]));
        selected.clear();
        custom.clear();
        for (const name of existing.keys()) selected.add(name);
        input.disabled = !id;
        input.value = error.textContent = '';
        renderTeams();
        renderGrants();
      }
      filter.input.oninput = renderTeams;
      filter.input.onkeydown = event=>{
        if (event.key==='Enter' && !event.isComposing) {
          event.preventDefault();
          teamList.querySelector('button')?.click();
        }
      };
      input.oninput = renderGrants;
      input.onkeydown = event=>{
        if (event.isComposing || event.key!=='Enter') return;
        event.preventDefault();
        select(input.value.trim());
      };
      chooseTeam(activeTeams[0]?.id || '');

      form.onsubmit = event=>{
        event.preventDefault();
        const namespaces = additions(), revoked = removals();
        if (!namespaces.length && !revoked.length) return;
        if (revoked.length>128) {
          error.textContent = '单次最多撤销 128 个命名空间。';
          return;
        }
        const change = {team_id:teamID,namespaces,revoke_ids:revoked.map(g=>g.id)};
        const summary = open('确认授权变更');
        summary.classList.add('oci-review');
        const target = node('div','','oci-target');
        target.append(node('strong',teamName(teamID)),node('span',r.name+' · '+host(r)));
        const rows = node('div','','oci-review-list');
        function row(name,label,tone) {
          const line = node('div','',tone);
          line.append(node('span',label),node('code',name));
          rows.append(line);
        }
        for (const name of namespaces) row(name,'新增','oci-adding');
        for (const g of revoked) row(g.namespace,'撤销','oci-revoking');
        summary.append(target,rows);
        submit(summary,'确认生效',()=>api(path(r.key)+'/grants','PATCH',change),revoked.length>0);
        const back = summary.querySelector('.dialog-actions button');
        back.textContent = '返回修改';
        back.onclick = ()=>{
          dialog.replaceChildren(header,form);
          review.focus();
        };
      };
      filter.input.autofocus = true;
      dialog.showModal();
      if (!names.size) {
        api(path(r.key)+'/content').then(data=>{
          if (closed) return;
          for (const repository of data.items || []) {
            const slash = repository.indexOf('/');
            if (slash>0 && slash<=input.maxLength) names.add(repository.slice(0,slash));
          }
          orderedNames = [...names].sort();
          notice = '暂无候选，请输入命名空间。';
          renderGrants();
        }).catch(()=>{
          notice = '本地目录读取失败，可手动输入命名空间。';
          renderGrants();
        });
      }
    }
    async function loadImageDetail() {
      notice.textContent = '正在读取 '+categoryTitle(category)+'…';
      try {
        const data = await api('');
        if (closed) return;
        notice.textContent = '';
        renderImageDetail((data.registries || []).filter(r=>categoryOf(r)===category));
      } catch (err) {
        if (!closed) notice.replaceChildren(err.message,action('重试',loadImageDetail,'oci-link'));
      }
    }
    function renderImageList(images) {
      grid(directory,['仓库名称','仓库标识','健康状态','操作'],images.map(r=>[
        browseLink(r,r.name),node('code',host(r)),healthBadge(r),browseLink(r)
      ]),'暂无 '+categoryTitle(category)+'。');
    }
    function setRegistries(data) {
      registries = (data.registries || []).filter(r=>Object.hasOwn(kinds,categoryOf(r)));
      grants = (data.grants || []).filter(g=>(admin || g.team_id===teamID) && registries.some(r=>r.key===g.registry_key));
      if (!admin) registries = registries.filter(r=>registryGrants(r).length);
    }
    async function snapshot(r) {
      const data = await api(path(r.key)+'/snapshot');
      if (admin) return data;
      const access = registryGrants(r);
      return {...data,items:(data.items || []).filter(item=>access.some(g=>item.repository.startsWith(g.namespace+'/')))};
    }
    async function teamRead(suffix) {
      const result = await request('团队制品仓库','GET','/v1/teams'+path(teamID)+'/artifact-registry'+suffix,
        {teamID,auth:true,background:true});
      if (!result.ok) throw new Error(result.payload?.error?.message || '读取团队仓库失败');
      return result.payload.data || [];
    }
    async function teamConfigs() {
      return (await teamRead('?view=list')).filter(r=>Object.hasOwn(kinds,categoryOf(r)))
        .map(r=>({...r,key:r.registry_key,name:r.registry_key}));
    }
    const teamContents = registry=>teamRead('/content?'+new URLSearchParams({registry_key:registry.key,view:'inventory'}));
    async function readArtifacts(status,active,update) {
      const items = [], failed = [], available = new Set();
      let pending = 0;
      status.textContent = '正在读取制品…';
      async function readPlatform() {
        setRegistries(await api(''));
        for (const registry of registries) available.add(categoryOf(registry));
        for (const registry of registries) {
          if (!active()) return;
          try {
            const data = await snapshot(registry);
            if (!active()) return;
            if (data.sync_error) failed.push(registry.name);
            if (data.syncing || data.items.some(item=>item.pending)) pending++;
            for (const item of data.items) items.push({...item,kind:categoryOf(registry),platform:true,registry});
          } catch { failed.push(registry.name); }
        }
        if (active() && items.length) update(items,available);
      }
      async function readTeam() {
        const configs = await teamConfigs();
        for (const registry of configs) available.add(categoryOf(registry));
        for (const registry of configs) {
          if (!active()) return;
          try {
            const rows = await teamContents(registry);
            if (!active()) return;
            for (const row of rows) items.push({...row,registry,kind:categoryOf(registry)});
            update(items,available);
          } catch { failed.push(registry.registry_key); }
        }
      }
      await Promise.all([
        readPlatform().catch(()=>failed.push('平台仓库')),
        readTeam().catch(()=>failed.push('团队仓库'))
      ]);
      return {items,available,live:true,status:pending?pending+' 个仓库同步中':'读取时间：'+new Date().toLocaleTimeString('zh-CN',{hour12:false}),
        sync_error:failed.length?'以下来源读取或同步异常，统计可能不完整：'+failed.slice(0,3).join('、')+(failed.length>3?' 等':''):''};
    }
    function renderImageDetail(images) {
      const key = new URLSearchParams(location.search).get('registry_key');
      const r = images.find(item=>item.key===key);
      if (!r) {
        notice.textContent = key?categoryTitle(category)+' 不存在或已移除。':'未指定 '+categoryTitle(category)+'。';
        return;
      }
      const title = categoryTitle(categoryOf(r));
      images = images.filter(item=>categoryOf(item)===categoryOf(r));
      const current = admin?$('#registry-current'):node('div','','oci-current');
      const header = admin?$('#registry-detail-meta'):node('div','','oci-browser-heading');
      if (!admin) {
        const back = node('a',title,'oci-link');
        back.href = '/artifacts'+teamSearch();
        RockNavigation.detailTitle('/artifacts',r.name,back.href);
        toolbar.replaceChildren(back,current,header);
      }
      current.innerHTML = ROCK_ICONS.ChevronRight;
      if (images.length>1) {
        const picker = node('select');
        picker.setAttribute('aria-label','切换 '+title);
        for (const image of images) {
          const option = new Option(image.name,image.key);
          option.title = host(image);
          picker.add(option);
        }
        picker.value = key;
        picker.onchange = ()=>RockNavigation.navigate(admin?inventoryPath:'/artifacts',{
          search:admin?inventorySearch(picker.value,category):teamSearch(picker.value)
        });
        current.append(picker);
      } else current.append(node('strong',r.name));
      if (admin) $('#registry-detail-name').textContent = r.name;
      header.replaceChildren(node('code',host(r)),teamOwned?node('span','团队仓库','oci-team'):healthBadge(r));
      document.title = r.name+' · '+title+' · Rock';
      disposeInventory = browse({registry:r,header,directory,teamView:!admin,
        synchronize:admin?()=>api(path(r.key)+'/sync','POST',{}):null,
        read:teamOwned?async()=>({items:await teamContents(r),live:true,status:'读取时间：'+new Date().toLocaleTimeString('zh-CN',{hour12:false})}):()=>snapshot(r)
      });
    }

    function grantList(r) {
      const group = node('div','','oci-grants');
      const byTeam = new Map();
      for (const g of registryGrants(r)) {
        const namespace = node('code',g.namespace);
        if (!admin) {
          group.append(namespace);
          continue;
        }
        let namespaces = byTeam.get(g.team_id);
        if (!namespaces) {
          namespaces = node('div','','oci-grant-namespaces');
          byTeam.set(g.team_id,namespaces);
          group.append(teamBadge(g.team_name || teamName(g.team_id)),namespaces);
        }
        namespaces.append(namespace);
      }
      if (!group.childElementCount) group.append(node('small','未授权'));
      return group;
    }
    function renderCategoryOverview() {
      overview.replaceChildren(...Object.keys(kinds).map(kind=>categorySummary(kind,registries.filter(r=>categoryOf(r)===kind))));
    }
    function categorySummary(kind,entries) {
      const link = node('a','','oci-category');
      link.href = listPath+(kind==='helm'?'?category=helm':'');
      link.setAttribute('aria-label',categoryTitle(kind));
      const icon = node('span','','oci-category-icon');
      icon.innerHTML = ROCK_ICONS.Box;
      link.append(icon,node('strong',categoryTitle(kind)),node('span','OCI','oci-kind'));
      link.insertAdjacentHTML('beforeend',ROCK_ICONS.ChevronRight);
      const summary = node('div','','oci-category-summary');
      summary.append(link);
      summary.dataset.category = kind;
      const healthy = entries.filter(r=>r.health==='healthy').length;
      const unhealthy = entries.filter(r=>r.health==='unhealthy').length;
      for (const [label,total,tone] of [
        ['仓库总数',entries.length],['健康',healthy,'oci-good'],['异常',unhealthy,'oci-bad'],
        ['待检测',entries.length-healthy-unhealthy],['已授权团队',new Set(entries.flatMap(registryGrants).map(g=>g.team_id)).size]
      ]) {
        const metric = node('div');
        metric.append(node('small',label),node('strong',total,total && tone || ''));
        summary.append(metric);
      }
      return summary;
    }
    const registryPager = tablePager(renderDirectory);
    if (management) directory.after(registryPager.bar);
    function renderDirectory() {
      const title = node('h2',admin?'仓库配置':'平台仓库');
      if (admin) renderCategoryOverview();
      else title.append(node('span',registries.length,'count-badge'));
      toolbar.replaceChildren(title);
      if (admin) toolbar.append(tool('刷新','RefreshCw',refresh),action('新增仓库',()=>edit(),'button primary','Plus'));
      registryTable(directory,management ? registryPager.slice(registries,category) : registries,false);
    }
    function registryTable(container,entries,owned) {
      const columns = admin ? ['同步范围','团队 / 命名空间'] : ['命名空间'];
      grid(container,['仓库名称','仓库标识',owned?'配置版本':'健康状态',...columns,'操作'],entries.map(r=>{
        const identity = node('div');
        identity.append(node('strong',r.name),node('small',categoryTitle(categoryOf(r))));
        const identifier = node('div');
        identifier.append(node('code',host(r)),node('small',r.endpoint.split(':')[0].toUpperCase()));
        identifier.title = r.endpoint;
        if (admin && r.username) identity.append(node('small',r.username));
        const actions = node('div','','oci-actions');
        const link = browseLink(r);
        if (!admin) link.href = '/artifacts'+teamSearch(r.key,owned);
        actions.append(link);
        if (admin) actions.append(action('授权',()=>authorize(r),'oci-link'),action('编辑',()=>edit(r),'oci-link'));
        const cells = [identity,identifier,owned?node('code',r.version?'v'+r.version:'—'):healthBadge(r)];
        if (admin) {
          const names = r.sync_namespaces;
          const scope = node('div','','oci-projects');
          for (const name of names?.length ? names : ['ALL']) scope.append(node('code',name));
          cells.push(scope);
        }
        return [...cells,owned?node('code',r.namespace || 'ALL'):grantList(r),actions];
      }),admin ? '暂无平台仓库。' : owned?'当前团队尚未配置仓库。':'当前团队暂无已授权的平台仓库。');
    }
    function renderTasks(data) {
      copies = (data.copies || []).filter(t=>admin || t.team_id===teamID);
      taskTitle.replaceChildren('复制任务',node('span',copies.length,'count-badge'));
      if (admin) taskTitle.append(tool('刷新复制任务','RefreshCw',refresh));
      const expanded = new Set([...tasks.querySelectorAll('details[open]')].map(d=>d.dataset.task));
      const headers = ['源镜像','目标镜像','状态 / 结果','创建时间'];
      if (admin) headers.unshift('团队');
      grid(tasks,headers,copies.map(t=>{
        const progress = node('div');
        progress.append(badge(t.status));
        if (t.error_code) progress.append(node('small',t.error_code==='TARGET_EXISTS'?'目标标签已存在':t.error_code));
        if (t.size) progress.append(node('small',t.size.toLocaleString()+' B'));
        const details = node('details','','oci-task');
        details.dataset.task = t.id;
        details.open = expanded.has(t.id);
        details.append(node('summary',t.retry_of?'重试详情':'任务详情'));
        const fields = node('dl');
        for (const [label,value] of [
          ['任务 ID',t.id],['原任务 ID',t.retry_of],['源摘要',t.source_digest],
          ['覆盖策略',t.overwrite?'允许覆盖':'拒绝覆盖'],['覆盖前摘要',t.previous_digest],
          ['目标摘要',t.digest],['开始时间',date(t.started_at)],['结束时间',date(t.finished_at)]
        ]) {
          if (value) fields.append(node('dt',label),node('dd',value));
        }
        details.append(fields);
        progress.append(details);
        const cells = [node('code',t.source),node('code',t.target),progress,date(t.created_at)];
        if (admin) cells.unshift(teamBadge(teamName(t.team_id)));
        return cells;
      }),'暂无复制任务。');
      schedule();
    }
    function schedule() {
      clearTimeout(pollTimer);
      if (!closed && copies.some(running)) pollTimer = setTimeout(poll,3000);
    }
    async function poll() {
      if (writing || document.hidden) return schedule();
      const current = revision;
      try {
        const data = await api('');
        if (closed || current!==revision) return;
        renderTasks(data);
      } catch (err) {
        if (!closed && current===revision) {notice.textContent = err.message;schedule();}
      }
    }
    async function loadDirectories(current) {
      const [platform,owned] = await Promise.allSettled([api(''),teamConfigs()]);
      if (closed || current!==revision) return;
      notice.textContent = '';
      if (platform.status==='fulfilled') {
        setRegistries(platform.value);
        renderDirectory();
        renderTasks(platform.value);
      } else {
        copies = [];
        toolbar.replaceChildren(node('h2','平台仓库'));
        directory.replaceChildren(node('p','平台仓库读取失败。','oci-notice'));
        taskTitle.textContent = '复制任务';
        tasks.replaceChildren(node('p','复制任务读取失败。','oci-notice'));
      }
      ownedTitle.textContent = '团队仓库';
      if (owned.status==='fulfilled') {
        ownedTitle.append(node('span',owned.value.length,'count-badge'));
        registryTable(ownedDirectory,owned.value,true);
      } else ownedDirectory.replaceChildren(node('p','团队仓库读取失败。','oci-notice'));
    }
    async function refresh() {
      if (inventory && disposeInventory) return;
      const current = ++revision;
      clearTimeout(pollTimer);
      notice.textContent = '正在读取仓库…';
      if (!admin && !inventory) return loadDirectories(current);
      try {
        if (teamOwned) {
          const configs = await teamConfigs();
          if (closed || current!==revision) return;
          notice.textContent = '';
          return renderImageDetail(configs);
        }
        const [data,directory] = await Promise.all([api(''),admin && request('平台团队','GET','/v1/admin/teams',{auth:true,background:true})]);
        if (closed || current!==revision) return;
        teams = directory?.payload?.data || [];
        notice.textContent = admin && !directory.ok ? '团队列表读取失败，请刷新重试。' : '';
        setRegistries(data);
        if (inventory) return renderImageDetail(registries);
        if (listing) renderImageList(registries.filter(r=>categoryOf(r)===category));
        else renderDirectory();
        if (listing && category==='image') renderTasks(data);
      } catch (err) {
        if (!closed && current===revision) {notice.textContent = err.message;schedule();}
      }
    }
    const health = inventory?null:setInterval(()=>{
      if (!writing && !document.hidden && !dialog.open) refresh();
    },60000);
    if (aggregate) {
      directory.id = 'artifact-list';
      disposeInventory = browse({header:$('#artifact-refresh').parentElement,directory,read:readArtifacts});
    } else if (inventory && admin) loadImageDetail();
    else {
      if (!admin) $('#artifact-refresh').addEventListener('click',refresh);
      refresh();
    }
    return ()=>{
      closed = true;
      clearTimeout(pollTimer);
      disposeInventory?.();
      clearInterval(health);
      if (inventory && admin) {
        $('#registry-current').replaceChildren();
        $('#registry-detail-name').textContent = 'Container Registry（镜像仓库）';
        $('#registry-detail-meta').replaceChildren();
      }
      $('#artifact-refresh').removeEventListener('click',refresh);
      dialog.close();
      root.replaceChildren();
    };
  }
  $('#team-select').addEventListener('change',activate);
  for (const event of ['rock-navigation','rock-identity']) document.addEventListener(event,activate);
  activate();
})();
