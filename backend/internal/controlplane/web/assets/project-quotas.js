'use strict';
(() => {
  const form=$('#project-quota-form'), picker=$('#quota-team'), status=$('#quota-status');
  const save=form.querySelector('button[type="submit"]'), fields=[...form.querySelectorAll('input')];
  let revision=0;
  const route=()=>'/v1/admin/settings/project-quotas/'+encodeURIComponent(picker.value);
  function lock(locked){
    save.disabled=locked;
    for(const field of fields)field.disabled=locked;
  }
  async function read(){
    const serial=++revision;
    lock(true);
    for(const field of fields)field.value='';
    if(!picker.value)return;
    status.textContent='正在读取配额…';
    const result=await request('读取团队配额','GET',route(),{auth:true,background:true});
    if(serial!==revision)return;
    status.textContent=result.ok?'':result.payload?.error?.message||'读取失败';
    if(!result.ok)return;
    for(const field of fields)field.value=result.payload.data[field.name];
    lock(false);
  }
  async function enter(){
    const serial=++revision;
    if(location.pathname!=='/admin/settings'||!state.user?.platform_admin)return;
    const selected=picker.value;
    picker.replaceChildren();status.textContent='';lock(true);
    const result=await request('读取团队','GET','/v1/admin/teams',{auth:true,background:true});
    if(serial!==revision)return;
    if(!result.ok){status.textContent='读取团队失败';return;}
    for(const team of result.payload.data)picker.add(new Option(team.name,team.id));
    if(result.payload.data.some(t=>t.id===selected))picker.value=selected;
    await read();
  }
  picker.addEventListener('change',read);
  form.addEventListener('submit',async event=>{
    event.preventDefault();
    const serial=revision;
    const body=Object.fromEntries(fields.map(f=>[f.name,f.valueAsNumber]));
    lock(true);
    const result=await request('保存项目配额','PUT',route(),{auth:true,command:true,body});
    if(serial!==revision)return;
    lock(false);
    status.textContent=result.ok?'配额已保存。':result.payload?.error?.message||'保存失败';
  });
  for(const event of ['rock-navigation','rock-identity'])document.addEventListener(event,enter);
  window.RockIdentityReady.then(enter);
})();
