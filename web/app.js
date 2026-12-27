'use strict';
const $=id=>document.getElementById(id);
let token=location.hash.slice(1);
try{
 if(token)sessionStorage.setItem('session',token);
 else token=sessionStorage.getItem('session')||'';
}catch{}
if(location.hash)history.replaceState(null,'',location.pathname);
let candidateUpload='',job='',next='start',lost='',cancelRequested=false,autoID='',revision=0;
let data=null, path='', personal=false, working=false, starting=false, checking=false, picking=false, closed=false, taskActive=false, lastTask='', pollID;
const active=()=>working||starting||checking||picking||taskActive||closed||!!lost;
const cfg=()=>({individual:personal,keyPath:$('keyPath').value.trim().replace(/^"|"$/g,''),keyId:$('keyId').value.trim(),issuer:personal?'':$('issuer').value.trim()});
const settings=['keyPath','keyId','issuer'];
const labels={existing:'已找到其他上传记录',lookup:'匹配应用',hash:'检查文件',reconcile:'核对原任务',reserve:'准备上传',send:'正在上传',commit:'确认上传',processing:'等待苹果处理',done:'上传完成',pending:'等待核对',failed:'操作未完成',cancelled:'上传已取消'};
const units=n=>n>=1073741824?(n/1073741824).toFixed(2)+' GB':n>=1048576?(n/1048576).toFixed(1)+' MB':n>=1024?(n/1024).toFixed(1)+' KB':n+' B';
function offline(message){
 if(closed)return;
 closed=true; clearTimeout(pollID);
 $('local').textContent='已断开';$('local').classList.add('off');
 summary('本机连接中断',message+' 请先恢复连接并确认任务状态。','warn');lock();
}
async function call(action,body={}){
 let r;
 const ctrl=new AbortController();
 const timer=action==='pick'?null:setTimeout(()=>ctrl.abort(),action==='status'?7500:90000);
 try{r=await fetch('/api/'+action,{method:'POST',signal:ctrl.signal,headers:{'X-Session':token||'','Content-Type':'application/json'},body:JSON.stringify(body),credentials:'omit',cache:'no-store'})}
 catch{throw new Error('无法连接本机工具。请确认程序仍在运行，必要时重新打开。')}finally{clearTimeout(timer)}
 if(!r.ok)throw new Error(r.status===403?'页面授权已失效，请从程序重新打开。':'本机请求失败，请检查输入。');
 const d=await r.json();if(d.error){const e=new Error(d.error);e.confirmed=true;throw e}
 return d;
}
function note(id,text='',kind=''){
 let el=$(id);el.hidden=!text;el.textContent=text;el.className='note';el.dataset.kind=kind
}
function summary(title,detail,kind=''){
 $('track').hidden=true;$('more').hidden=true;
 $('title').textContent=title;$('title').dataset.kind=kind;$('detail').textContent=detail
}
function lock(){
 const busy=active();
 for(const el of document.querySelectorAll('.columns input,.columns button'))el.disabled=busy;
 const noFile=!data||Boolean(data.problems?.length);
 const other=next==='other';
 $('lookup').hidden=closed||taskActive||other||noFile||next==='check'||next==='resume'||next==='adopt';
 $('lookup').disabled=busy;
 $('start').hidden=closed||taskActive||other;
 $('start').disabled=busy||Boolean(data?.problems?.length);
 $('start').querySelector('span').textContent=next==='adopt'?'确认接续空任务':next==='resume'?'继续原任务':next==='check'?'重新核对':lastTask==='failed'?'核对并重试':'一键上传';
 $('start').querySelector('svg').toggleAttribute('hidden',next==='check');
 $('nextFile').hidden=closed||taskActive||!other;$('nextFile').disabled=busy;
 $('stop').hidden=!taskActive||closed;$('stop').disabled=closed||cancelRequested;
 $('reconnect').hidden=!closed;
 $('exitApp').disabled=busy&&!closed;
}
function idle(){
 lastTask='';next='start';job='';
 if(!data)summary('等待选择安装包','上传到 App Store Connect 后，可在 TestFlight 中查看。');
 else if(data.problems.length)summary('安装包未通过预检','请更换为 App Store 发布版 IPA 后再上传。','error');
 else if(!cfg().keyPath||!cfg().keyId||(!personal&&!cfg().issuer))summary('请配置 API 密钥','选择 .p8 文件并填写 ID。本次运行可临时记住配置。');
 else summary('准备上传 '+data.name,'版本 '+data.version+'（'+data.build+'） · 将按包名自动匹配目标 App。');
 lock();
}
function toggle(flag){
 personal=flag;$('team').setAttribute('aria-pressed',String(!flag));$('personal').setAttribute('aria-pressed',String(flag));
 $('issuerGroup').hidden=flag;$('personalHint').hidden=!flag;
}
function changed(){
 if(cfg().keyPath||cfg().keyId||cfg().issuer)$('forget').hidden=false;
 note('authMsg');if(!taskActive&&!lastTask&&data)idle();
}
function inferID(){
 const m=cfg().keyPath.match(/(?:^|[\\/])(AuthKey|ApiKey)_([a-z0-9]{10}(?:[a-z0-9]{2})?)\.p8$/i)
 if(m){
  if(m[1].toLowerCase()==='apikey'||m[2].length===12)toggle(true);
  $('keyId').value=m[2];
 }else if(autoID===$('keyId').value)$('keyId').value='';
 autoID=m?m[2]:'';
}
function render(i){
 $('choose').hidden=true;$('fileArea').hidden=false;
 const icon=$('appIcon'), fallback=$('filemark');
 icon.hidden=true;fallback.hidden=false;icon.removeAttribute('src');
 if(typeof i.iconPng==='string' && i.iconPng.length<2800000 && /^[A-Za-z0-9+/]+={0,2}$/.test(i.iconPng)){
  icon.onload=()=>{icon.hidden=false;fallback.hidden=true};
  icon.onerror=()=>{icon.hidden=true;fallback.hidden=false};
  icon.src='data:image/png;base64,'+i.iconPng;
 }
 $('filename').textContent=path.split(/[\\/]/).pop();$('filename').title=path;
 $('size').textContent=units(i.size)+' · '+i.name;
 const facts=[['包名',i.bundleId],['版本（构建号）',i.version+' ('+i.build+')'],['签名类型',i.profile],['团队 ID',i.team||'未识别']];
 if(i.expires)facts.push(['描述文件到期日',new Date(i.expires).toLocaleDateString('zh-CN')]);
 $('facts').replaceChildren();
 for(const [key,val] of facts){
  const dt=document.createElement('dt'),dd=document.createElement('dd');dt.textContent=key;dd.textContent=val;$('facts').append(dt,dd)
 }
 const messages=[...i.problems,...i.warnings];
 note('fileMessage',messages.join(' ')||'安装包结构与发布描述文件已通过本地预检。',i.problems.length?'error':i.warnings.length?'warn':'ok')
}
async function select(file,restoring=false){
 file=file.trim().replace(/^"|"$/g,'');
 if(!file)return;
 revision++;checking=true;lastTask='';job='';next='start';lock();data=null;path=file;
 $('path').value=path;$('choose').hidden=false;$('fileArea').hidden=true;note('authMsg');
 summary('正在读取安装包','检查应用信息和描述文件…');
 try{
  data=await call(restoring?'inspect':'select',{path});render(data);
  $('pathForm').hidden=true;$('manual').textContent='粘贴路径';idle()
 }catch(e){summary('无法读取安装包',e.message,'error')}
 finally{checking=false;lock();queue()}
}
async function pick(kind){
 if(active())return;
 picking=true;lock();
 try{
  const chosen=await call('pick',{kind});if(!chosen.path)return;
  if(kind==='ipa')await select(chosen.path);
  else{$('keyPath').value=chosen.path;inferID();changed()}
 }catch(e){
  if(kind==='ipa')summary('无法打开文件选择窗口',e.message+' 可改用粘贴路径。','error');
  else note('authMsg',e.message,'error')
 }finally{picking=false;lock()}
}
function validate(){
 const c=cfg();
 const errors=[['keyPath',!c.keyPath.toLowerCase().endsWith('.p8'),'请选择 App Store Connect API 的 .p8 文件。'],
 ['keyId',!(personal?/^[a-z0-9]{10}(?:[a-z0-9]{2})?$/i:/^[a-z0-9]{10}$/i).test(c.keyId),personal?'请填写个人密钥的 12 位 Key ID（兼容 10 位）。':'请填写团队密钥的 10 位 Key ID；12 位个人密钥请选择个人模式。'],
 ['issuer',!personal&&!/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(c.issuer),'请填写包含连字符的 36 位 Issuer ID。']];
 for(const [field,error,text] of errors)if(error){note('authMsg',text,'error');$(field).focus();return false}
 return true;
}
async function auth(action){
 if(active()||(action!=='forget'&&!validate()))return;
 working=true;lock();note('authMsg',action==='test'?'正在验证 App Store Connect 连接…':'正在更新本机配置…');
 try{
  const r=await call(action,{config:cfg(),bundle:data?.bundleId||''});
  if(action==='forget'){
   settings.forEach(id=>$(id).value='');autoID='';$('keyPath').removeAttribute('title');$('forget').hidden=true;toggle(false);
   note('authMsg','已清除本次配置，原始私钥文件保留。','ok')
  }else if(action==='save'){
   $('forget').hidden=false;note('authMsg','本次已记住 ID 和文件路径，程序退出后清除。','ok')
  }else note('authMsg',r.message,'ok');
  if(!lastTask)idle()
 }catch(e){note('authMsg',e.message,'error')}
 finally{working=false;lock()}
}
function update(v){
 taskActive=v.active;lastTask=v.phase;job=v.job;next=v.next||'start';candidateUpload=v.uploadId||'';if(!v.active)cancelRequested=false;
 const p=v.phase;
 const kind=p==='done'?'ok':p==='failed'?'error':['pending','existing'].includes(p)?'warn':'';
 summary(next==='adopt'?'已核对空任务':next==='resume'?'可以接续原任务':labels[p]||'检查状态',v.message,kind);
 if((v.bytes>0||p==='send')&&!v.message.includes('没有发送文件')){
  const n=v.total?Math.min(100,v.bytes/v.total*100):0;
  $('track').hidden=false;$('bar').value=n;
  $('percent').textContent=n.toFixed(1)+'%';
  $('amount').textContent='已发送 '+units(v.bytes)+' / '+units(v.total)+' · 已确认 '+units(v.confirmed||0)
 }
 if(v.appId){
  $('more').hidden=false;$('identifier').textContent=(v.appName||v.bundle)+' · '+v.version+' ('+v.build+')';
  $('uploadID').hidden=!v.uploadId;$('uploadID').textContent=v.uploadId?'上传 ID '+v.uploadId:'';
  $('openApp').href='https://appstoreconnect.apple.com/apps/'+encodeURIComponent(v.appId)+'/testflight'
 }
 $('stop').textContent=cancelRequested?'正在停止…':['commit','processing','reconcile'].includes(p)?'停止等待':'取消上传';
 lock()
}
let failures=0, unknownPolls=0;
function queue(){clearTimeout(pollID);if(!closed)pollID=setTimeout(poll,lost||taskActive?500:20000)}
async function poll(){
 if(closed)return;
 const epoch=revision;
 try{
  const v=await call('status');failures=0;
  if(epoch!==revision||starting||closed)return;
  if(lost){
   if(v.job===lost||v.active){lost='';update(v)}
   else if(++unknownPolls>=5){
    lost='';taskActive=false;next='check';lastTask='pending';
    summary('未能确认启动结果','先核对本机任务和苹果记录，避免重复提交。','warn');lock()
   }
  }else if(v.active||(job&&job===v.job&&taskActive))update(v)
 }catch(e){
  if(epoch!==revision||closed)return;
  if(++failures>2){offline(e.message);return}
  pollID=setTimeout(poll,1200);return
 }
 queue()
}
async function start(intent){
 if(active())return;
 if(!data){if(!$('pathForm').hidden&&$('path').value.trim())await select($('path').value);else await pick('ipa');return}
 if(data.problems.length||!validate())return;
 if(intent==='adopt' && (!candidateUpload || !confirm('确认继续将当前 '+data.name+' '+data.version+' ('+data.build+') 的 IPA 上传到已核对的空任务？\n任务 ID: '+candidateUpload+'\n请确认没有其他电脑或上传器正在处理本任务。本操作不会删除任务或自动提审。')))return;
 if(intent!=='check'&&data.warnings.length&&!confirm('预检发现以下限制，请核实后再继续。\n'+data.warnings.join('\n')+'\n是否继续上传？'))return;
 const id=Array.from(crypto.getRandomValues(new Uint8Array(16)),v=>v.toString(16).padStart(2,'0')).join('');
 revision++;clearTimeout(pollID);starting=true;lock();note('authMsg');summary(intent==='check'?'正在核对状态':'正在准备上传','正在复查本地文件…');
 try{
  const v=await call('start',{path,job:id,intent,expectedUpload:intent==='adopt'?candidateUpload:'',config:cfg(),bundle:data.bundleId,version:data.version,build:data.build,acceptWarnings:intent!=='check'});update(v)
 }catch(e){
  if(e.confirmed)summary('无法执行本次操作',e.message,'error');
  else{lost=id;unknownPolls=0;summary('正在核对本机任务','尚未收到启动结果，将先查询状态。','warn')}
 }finally{starting=false;lock();queue()}
}
$('lookup').onclick=()=>start('check');
$('reconnect').onclick=()=>location.reload();
$('choose').onclick=$('replace').onclick=$('nextFile').onclick=()=>pick('ipa');
$('manual').onclick=()=>{
 const show=$('pathForm').hidden;$('pathForm').hidden=!show;$('manual').textContent=show?'收起路径':'粘贴路径';
 if(show){$('path').focus();$('path').select()}
};
$('pathForm').onsubmit=e=>{e.preventDefault();if(!active())select($('path').value)};
$('path').oninput=()=>{if(data){data=null;$('fileArea').hidden=true;$('choose').hidden=false;idle()}};
$('personal').onclick=()=>{toggle(true);changed()};$('team').onclick=()=>{toggle(false);changed()};
$('pickKey').onclick=()=>pick('p8');
settings.forEach(k=>$(k).oninput=()=>{if(k==='keyPath')inferID();changed()});
for(const id of ['save','test','forget'])$(id).onclick=()=>auth(id);
$('help').onclick=()=>$('guide').showModal();$('dismiss').onclick=()=>$('guide').close();
$('start').onclick=()=>start(next);
$('stop').onclick=async()=>{
 cancelRequested=true;lock();
 try{await call('cancel',{job});await poll()}catch(e){cancelRequested=false;summary('无法取消',e.message,'error');lock()}
};
$('exitApp').onclick=async()=>{
 if(active()&&!closed)return;
 if(!closed){try{await call('exit')}catch(e){summary('无法退出',e.message,'error');return}}
 closed=true;try{sessionStorage.removeItem('session')}catch{};clearTimeout(pollID);
 $('main').replaceChildren();const h=document.createElement('h1');h.className='hero';h.textContent='已退出，可关闭此页面。';$('main').append(h);
 $('exitApp').hidden=true;$('help').hidden=true;window.close()
};
document.addEventListener('dragover',e=>e.preventDefault());
document.addEventListener('drop',e=>{e.preventDefault();if(!active()&&!lastTask)summary('请通过文件选择窗口打开 IPA','也可以将 IPA 文件拖到 Windows 的工具图标上，或粘贴完整路径。')});
(async()=>{
 working=true;lock();
 try{
  const d=await call('init');toggle(d.config.individual);settings.forEach(k=>$(k).value=d.config[k]||'');
  $('forget').hidden=!d.saved;
  autoID=cfg().keyId; if(d.path)await select(d.path,true);
  if(d.task.phase)update(d.task);
  if(d.saved&&!d.task.phase)note('authMsg','已载入本次配置。','ok');
  queue()
 }catch(e){offline(e.message)}
 finally{working=false;lock()}
})();
