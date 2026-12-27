// Run with a local Playwright installation. The Go test process contains a
// synthetic archive and an in-memory Apple substitute. Never pass real keys.
const { chromium }=require('playwright');
const os=require('node:os'), fs=require('node:fs'), path=require('node:path'), {spawn}=require('node:child_process');
const assert=require('node:assert/strict');
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'shipipa-qa-'));
const ready=path.join(temp,'local.json');
const fixture=spawn('go',['test','-mod=vendor','-buildvcs=false','-count=1','-timeout=180s','-run','^TestPreview$','.'],{
 cwd:path.join(__dirname,'..'),env:{...process.env,GOTOOLCHAIN:'local',GOPROXY:'off',SHIPIPA_PREVIEW:'1',SHIPIPA_READY:ready},stdio:'inherit'});
const finished=new Promise(resolve=>fixture.on('exit',c=>resolve(c)));
const delay=n=>new Promise(resolve=>setTimeout(resolve,n));
const evidence=process.env.QA_CAPTURE;
let browser,page,current;
(async()=>{
 for(let i=0;i<600;i++){
  try{current=JSON.parse(fs.readFileSync(ready,'utf8'));break}catch{}
  if(fixture.exitCode!==null)throw Error('preview startup failed');
  await delay(100);
 }
 assert(current);
 const base=new URL(current.url).origin;
 browser=await chromium.launch({headless:true,executablePath:process.env.QA_CHROME||undefined,args:['--disable-background-networking','--disable-sync','--no-first-run']});
 const context=await browser.newContext({viewport:{width:1366,height:680},locale:'zh-CN',serviceWorkers:'block'});
 const errors=[],external=[];
 let discard=false, starts=0,simulateFailure=false;
 await context.route('**/*',async r=>{
  const u=new URL(r.request().url());
  if(u.origin!==base){external.push(u.hostname);return r.abort()}
  if(u.pathname==='/api/pick')return r.fulfill({json:{path:r.request().postDataJSON().kind==='ipa'?current.ipa:current.keyPath}});
  if(u.pathname==='/api/start'){
   starts++;
   if(discard){discard=false;await r.fetch();return r.abort('failed')}
  }
  if(simulateFailure&&u.pathname==='/api/status')return r.abort();
  return r.continue();
 });
 page=await context.newPage();
 page.on('pageerror',e=>errors.push(e.name));
 const get=id=>page.locator('#'+id), click=id=>get(id).click({timeout:4500});
 const text=(id,t)=>get(id).filter({hasText:t}).waitFor({state:'visible',timeout:9000});
 const capture=async name=>{
  await delay(165);const sizes=await page.evaluate(()=>({sw:document.documentElement.scrollWidth,w:innerWidth,h:innerHeight,b:document.querySelector('.action').getBoundingClientRect().bottom}));
  assert(sizes.sw<=sizes.w);if(sizes.w>=1200)assert(sizes.b<=sizes.h+1,'action outside viewport '+JSON.stringify(sizes));
  if(evidence)await page.screenshot({path:path.join(evidence,name+'.png'),scale:'css'});
  console.log(name,JSON.stringify(sizes))
 };
 await page.goto(current.url);await get('choose').waitFor();assert(!page.url().includes('#'));
 await capture('welcome');await click('help');await get('guide').waitFor();await click('dismiss');
 await click('manual');await get('path').fill(current.invalid);await get('path').press('Enter');await text('title','无法读取');
 await click('choose');await text('fileMessage','预检');await get('appIcon').waitFor({state:'visible'});assert.equal(await get('appIcon').evaluate(img=>img.naturalWidth),120);assert(!(await get('filemark').isVisible()));await click('pickKey');await page.waitForFunction(()=>document.querySelector('#keyId').value.length===10);
 await get('keyPath').fill(current.keyPath.replace('AuthKey_QA12345678','custom'));assert.equal(await get('keyId').inputValue(),'');
 await get('keyPath').fill(current.keyPath.replace('AuthKey_QA12345678','ApiKey_QA12345678AB'));
 assert.equal(await get('keyId').inputValue(),'QA12345678AB');assert.equal(await get('personal').getAttribute('aria-pressed'),'true');
 await click('test');await text('authMsg','已连接');
 await get('keyId').fill('QA12345678ABC');await click('test');await text('authMsg','12 位');
 await get('keyId').fill('QA12345678AB');await click('team');await click('test');await text('authMsg','10 位');
 await click('pickKey');await click('test');await text('authMsg','Issuer ID');
 await get('issuer').fill(current.issuer);await click('test');await text('authMsg','已连接');await click('save');await text('authMsg','本次已记住');
 await page.reload();await text('authMsg','已载入');
 if(process.env.QA_EXISTING_EMPTY==='1'){
  await click('start');await text('title','等待核对');await text('detail','等待上传');assert.equal(starts,1);
  await click('start');await text('title','已核对空任务');assert.equal(starts,2);
  page.once('dialog',async d=>{assert(d.message().includes('qa-upload'));await d.dismiss()});
  await click('start');assert.equal(starts,2,'dismissed confirmation transmitted');
  page.once('dialog',async d=>{assert(d.message().includes('qa-upload'));await d.accept()});
  await click('start');await text('title','上传完成');await text('detail','VALID');
  assert.equal(starts,3);assert.deepEqual(errors,[]);assert.deepEqual(external,[]);
  await capture('adopt-complete');console.log('PASS browser: empty task read-only check, explicit ID confirmation, cancel, adoption, no duplicate build creation, VALID.');
  await click('exitApp');assert.equal(await finished,0);return
 }
 await click('lookup');await text('title','等待核对');assert.equal(starts,1);
 discard=true;await get('start').dblclick({timeout:3000});await text('title','正在上传');assert.equal(starts,2,'duplicate request');
 await text('detail','2 / 2');await capture('upload');await click('stop');await text('title','已取消');await text('start','重新核对');
 await click('start');await text('title','可以接续原任务');await capture('resume');
 await click('start');await text('title','正在上传');
 simulateFailure=true;await text('title','本机连接中断');simulateFailure=false;await click('reconnect');await text('title','上传完成');await text('detail','VALID');
 await capture('complete');assert((await get('openApp').getAttribute('href')).endsWith('/1234567890/testflight'));
 await click('nextFile');await text('title','准备上传');await click('start');await text('detail','本次没有发送文件');
 await click('forget');await text('authMsg','已清除');assert.equal(await get('keyPath').inputValue(),'');
 assert(!await get('keyPath').getAttribute('title'));await click('personal');assert(!await get('issuer').isVisible());
 await page.setViewportSize({width:390,height:844});await capture('narrow');
 await page.setViewportSize({width:1280,height:800});await page.reload();await get('choose').waitFor({state:'hidden'});await text('title','上传完成');assert.equal(await get('keyId').inputValue(),'');
 assert.deepEqual(await page.evaluate(()=>Object.keys(sessionStorage)),['session']);
 await page.addInitScript(()=>{Object.defineProperty(window,'sessionStorage',{get(){throw new Error('disabled')}})});
 await page.goto('about:blank');await page.goto(current.url);await text('title','上传完成');await click('nextFile');await text('fileMessage','预检');
 assert.deepEqual(errors,[]);assert.deepEqual(external,[]);
 console.log('PASS browser: startup, guide, invalid IPA, picker stub, key type + stale ID, session cache, GET-only check, lost start response, double click, cancel, resume, local disconnect + reconnect, refresh, VALID, duplicate version, clear, storage blocked. No external page requests.');
 await click('exitApp');assert.equal(await finished,0);
})().catch(async e=>{
 console.error(e.name, String(e.message).split('\n')[0].replace(/https?:\/\/\S+/g,'[url]'));
 if(page&&!page.isClosed()){
  console.log('page labels',await page.evaluate(()=>['title','detail','authMsg','start','stop','fileMessage'].map(id=>document.getElementById(id)?.textContent)).catch(()=>[]));
  await page.locator('#stop:visible').click({timeout:500}).catch(()=>{});
  await page.locator('#exitApp').click({timeout:2000}).catch(()=>{});
 }
 process.exitCode=1;
}).finally(async()=>{
 if(browser)await browser.close();
 if(fixture.exitCode===null)await Promise.race([finished,delay(1500)]);
 if(fixture.exitCode===null)fixture.kill();
 fs.rmSync(temp,{recursive:true,force:true});
});
