'use strict';

window.renderWorkflowManifest = function(host, {read, write, sourceVisible}) {
  const Y = window.RockYAML;
  const make = (tag, text) => {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    return node;
  };
  function button(text, label, action) {
    const control = make('button', text);
    control.type = 'button';
    control.className = 'button';
    control.title = label;
    control.setAttribute('aria-label', label);
    control.addEventListener('click', action);
    return control;
  }
  const title = make('h3','MANIFEST');
  const nav = make('div');
  nav.className = 'workflow-section-switch';
  nav.setAttribute('role','group');
  nav.setAttribute('aria-label','工作流视图');
  const body = make('div');
  body.className = 'workflow-manifest-body';
  host.replaceChildren(title,nav,body);
  let view = 'JSON/YAML', format = 'YAML', doc;

  function changed() {
    write(doc.toString({lineWidth:0}));
  }
  function addControl(parent, path, container) {
    const map = Y.isMap(parent);
    const add = button('+','添加 '+path,() => {
      add.hidden = true;
      const line = make('div');
      line.className = 'workflow-tree-line';
      const key = make('input');
      key.placeholder = '字段名';
      key.setAttribute('aria-label','字段名');
      const type = make('select');
      type.setAttribute('aria-label','值类型');
      const types = [['字符串',''],['对象',{}],['数组',[]],['数字',0],['布尔值',false],['null',null]];
      types.forEach(([label],index)=>type.add(new Option(label,String(index))));
      const submit = button('添加','确认添加',() => {
        const name = key.value.trim();
        if (map && (!name || parent.has(name))) {
          key.setCustomValidity(name ? '字段已存在' : '请输入字段名');
          key.reportValidity();
          return;
        }
        const value = doc.createNode(types[type.selectedIndex][1]);
        if (map) parent.set(name,value);
        else parent.add(value);
        changed();
        render();
      });
      key.addEventListener('input',()=>key.setCustomValidity(''));
      if (map) line.append(key);
      line.append(type,submit,button('取消','取消添加',()=>{line.remove();add.hidden=false;}));
      container.append(line);
      (map ? key : type).focus();
    });
    container.append(add);
  }
  function tree(parent,path) {
    const container = make('div');
    container.className = 'workflow-tree';
    const map = Y.isMap(parent);
    parent.items.forEach((item,index) => {
      const key = map ? item.key.value : index;
      const node = map ? item.value : item;
      const full = path+'.'+key;
      const row = make('div');
      row.className = 'workflow-tree-line';
      row.append(make('code',String(key)));
      const nested = Y.isMap(node) || Y.isSeq(node);
      if (nested) row.append(make('small',Y.isMap(node)?'对象':'数组'));
      else if (Y.isScalar(node) && ['string','boolean','number','bigint'].includes(typeof node.value)) {
        const kind = typeof node.value;
        const control = make(kind==='boolean'?'select':'textarea');
        if (kind==='boolean') ['true','false'].forEach(v=>control.add(new Option(v,v)));
        else control.rows = String(node.value).includes('\n') ? 3 : 1;
        control.value = String(node.value);
        control.setAttribute('aria-label',full);
        control.addEventListener('input',() => {
          let value = control.value;
          if (kind==='number' || kind==='bigint') {
            try {
              if (!value.trim()) throw Error();
              value = kind==='bigint' ? BigInt(value) : Number(value);
              if (kind==='number' && !Number.isFinite(value)) throw Error();
            } catch { control.setCustomValidity('请输入有效数字');control.reportValidity();return; }
          }
          control.setCustomValidity('');
          node.value = kind==='boolean' ? value==='true' : value;
          changed();
        });
        row.append(control);
      } else row.append(make('code',Y.isAlias(node)?'*'+node.source:'null'));
      row.append(button('−','删除 '+full,()=>{parent.delete(key);changed();render();}));
      container.append(row);
      if (nested) container.append(tree(node,full));
    });
    addControl(parent,path,container);
    return container;
  }
  function render() {
    body.replaceChildren();
    for (const control of nav.children) control.setAttribute('aria-pressed',String(control.textContent===view));
    const raw = read();
    sourceVisible?.(view==='JSON/YAML' && format==='YAML');
    try {
      doc = Y.parseDocument(raw,{intAsBigInt:true});
      if (view==='JSON/YAML') {
        const select = make('select');
        select.setAttribute('aria-label','清单格式');
        ['YAML','JSON'].forEach(value=>select.add(new Option(value,value)));
        select.value = format;
        select.addEventListener('change',()=>{format=select.value;render();});
        body.append(select);
        if (format==='YAML') {
          if (!sourceVisible) body.append(make('pre',raw));
          return;
        }
        if (doc.errors.length) throw doc.errors[0];
        body.append(make('pre',JSON.stringify(doc.toJS(),(_,v)=>typeof v==='bigint'?Number(v):v,2)));
      } else {
        if (doc.errors.length) throw doc.errors[0];
        const field = view.toLowerCase(), node = doc.get(field,true);
        if (!Y.isMap(node)) throw new Error(field+' 需要为对象');
        body.append(tree(node,field));
      }
    } catch (error) { body.append(make('p',error.message)); }
  }
  for (const name of ['JSON/YAML','METADATA','SPEC']) nav.append(button(name,name,()=>{view=name;render();}));
  render();
};
