'use strict';
(() => {
  const form=$('#history-settings'), status=$('#history-status');
  const fields=[...form.querySelectorAll('input')];
  let generation=0;
  async function sync(save=false) {
    const id=++generation;
    if(location.pathname!=='/admin/settings/retention'||!state.user?.platform_admin)return;
    const body=save?Object.fromEntries(fields.map(f=>[f.name,f.valueAsNumber])):undefined;
    for(const field of form.elements)field.disabled=true;
    status.textContent=save?'正在保存…':'正在读取…';
    const result=await request('资源历史策略',save?'PUT':'GET','/v1/admin/settings/resource-history',{auth:true,background:true,body});
    if(id!==generation)return;
    status.textContent=result.ok?(save?'历史策略已保存。':''):result.payload?.error?.message||'历史策略暂不可用';
    if(result.ok)for(const field of fields)field.value=result.payload.data[field.name];
    for(const field of form.elements)field.disabled=!save&&!result.ok;
  }
  form.addEventListener('submit',event=>{event.preventDefault();sync(true);});
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,()=>sync());
  window.RockIdentityReady.then(()=>sync());
})();
