'use strict';
const $ = id => document.getElementById(id);
const incoming = new URLSearchParams(location.hash.slice(1)).get('token');
history.replaceState(null, '', location.pathname);
let token = incoming || sessionStorage.getItem('owner');
if (incoming) sessionStorage.setItem('owner', incoming);
let state, view='chat', root=0, pending=null, toastTimer, modalAction;
const retries=new Map();
let local={drafts:{},outbox:{},unread:{},thread:0};
const pages={room:[],replies:[],threads:[],tasks:[],detail:[]};
const before=k=>pages[k].at(-1)||0;
let generation='',navigation=0;
function remember(){
 if(!token||!generation)return;
 try{sessionStorage.setItem('workspace',JSON.stringify({generation,...local}))}
 catch{toast('Cannot save this draft on reload.')}
}
function clearSession(){sessionStorage.removeItem('owner');sessionStorage.removeItem('workspace')}
function currentPage(){
 const q=new URLSearchParams({room:1,before:before('room'),task_before:before('tasks')});
 if(view==='thread'){q.set('thread',root);q.set('reply_before',before('replies'));q.set('detail_before',before('detail'))}
 if(view==='threads'||view==='chat')q.set('threads_before',before('threads'));
 return 'state?'+q;
}
const esc = value => String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const button=(action,title,cls='',id=0)=>`<button type="button" class="${cls}" data-action="${action}" data-id="${id}">${esc(title)}</button>`;
const agent=id=>state.agents.find(a=>a.id===id);
const msg=id=>state.roots.find(m=>m.id===id)||state.detail?.messages.find(m=>m.id===id)||(state.detail?.root.id===id?state.detail.root:null);
const thread=id=>msg(id)?.parent||id;
const demo=()=>state.demo[0];
const active=()=>state.agents.filter(a=>a.role==='agent'&&!a.revoked);
const statuses={queued:'Awaiting claim',claimed:'Claimed',blocked:'Blocked',review:'Review pending',accepted:'Accepted'};
function toast(s){
 clearTimeout(toastTimer);$('toast').textContent=s;$('toast').hidden=false;
 toastTimer=setTimeout(()=>$('toast').hidden=true,3500);
}
function gate(s){
 $('shell').hidden=true;$('gate').hidden=false;$('gateText').textContent=s;
}
function lock(){clearSession();location.reload()}
function live(on){
 $('shell').classList.toggle('offline',!on);
 $('status').textContent=on?'Live':'Reconnecting';$('status').classList.toggle('live',on);
}
async function api(path,data,idempotencyKey){
 const headers={Authorization:'Bearer '+token};
 const opts={headers,cache:'no-store',signal:AbortSignal.timeout(path.startsWith('events')?30000:10000)};
 const body=JSON.stringify(data), fingerprint=path+':'+body;
 if(data){
  opts.method='POST';opts.body=body;headers['Content-Type']='application/json';
  if(!retries.has(fingerprint))retries.set(fingerprint,crypto.randomUUID());
  headers['Idempotency-Key']=idempotencyKey||retries.get(fingerprint);
 }
 const r=await fetch('/v1/'+path,opts);const payload=await r.json();
 if(r.status===401){token=null;clearSession();gate('Open the private link printed by the server to unlock this workspace.')}
 if(!r.ok){
  if(r.status<500)retries.delete(fingerprint);
  const error=new Error(payload.error.replaceAll('_',' '));error.status=r.status;throw error;
 }
 if(data&&pending)pending.saved=true;
 retries.delete(fingerprint);return payload;
}
async function refresh(){
 const ticket=navigation, path=currentPage();
 const next=await api(path);
 if(ticket!==navigation||path!==currentPage())return;
 if(next.me!==1){token=null;clearSession();gate('This page is for the owner. Agents use the headless API.');return}
 if(state&&state.generation!==next.generation){lock();return}
 if(state&&state.cursor>next.cursor)return;
 if(!generation){
  generation=next.generation;
  let prior;
  try{prior=JSON.parse(sessionStorage.getItem('workspace'))}catch{}
  if(prior?.generation===generation){
   local={...local,...prior};
   local.cursor??=next.cursor;
   if(local.thread){
    root=local.thread;view='thread';navigation++;
    try{await refresh();return}catch{root=0;view='chat';local.thread=0;navigation++}
   }
  }else{local.cursor=next.cursor;remember()}
 }
 state=next;
 $('shell').hidden=false;$('gate').hidden=true;live(true);render();
}
// A state snapshot can overtake the event stream. Track the last applied
// batch independently so navigating or sending cannot swallow another reply.
function applyBatch(batch){
 for(const m of batch.messages){
  if(m.parent&&m.author!==state.me)local.unread[m.parent]=m.id;
 }
 local.cursor=batch.cursor;
 remember();
}
function activity(){
 if(!state)return;
 const latest=(view==='threads'&&!before('threads'))||(view==='thread'&&!before('replies'));
 if(latest&&!document.hidden&&!$('dialog').open&&Object.keys(local.unread).length){
  const panel=$('details').getBoundingClientRect();
  let changed=false;
  for(const el of $('details').querySelectorAll('[data-read]')){
   const id=el.dataset.root;
   if(!local.unread[id]||Number(el.dataset.read)<local.unread[id])continue;
   const r=el.getBoundingClientRect();
   if(r.height&&r.bottom>panel.top&&r.top<panel.bottom){
    delete local.unread[id];changed=true;
   }
  }
  if(changed)remember();
 }
 $('threadDot').textContent=Object.keys(local.unread).length?'•':'';
}
document.addEventListener('visibilitychange',activity);
$('details').addEventListener('scroll',activity);
$('dialog').addEventListener('close',activity);
window.addEventListener('resize',activity);
async function follow(){
 if(!token){gate('Open the private link printed by the server to unlock this workspace.');return}
 let delay=0;
 while(token){
  try{
   if(!state||delay)await refresh();
   if(!token)return;
   if(!state)continue;
   const batch=await api('events?generation='+state.generation+'&after='+local.cursor+'&wait=20&include=messages');
   delay=0;live(true);
   if(batch.cursor>local.cursor)applyBatch(batch);
   // A foreground action already refreshes its own view. Recheck the
   // cursor afterwards in case another write landed during its read.
   if(pending)await pending.done;
   if(!token)return;
   if(batch.cursor>state.cursor||[...state.tasks,...(state.detail?.tasks||[])].some(t=>t.state==='claimed'&&t.expiry>state.now&&t.expiry<=batch.now))await refresh();
   else activity();
  }catch(err){
   if(!token)return;
   live(false);if(!state)gate('Waiting for the local server…');
   delay=Math.min(8000,delay*2||600);
   await new Promise(resolve=>setTimeout(resolve,delay+Math.random()*300));
  }
 }
}
function composer(id){
 const name=id?'Reply in thread':'Message this room';
 return `<form class="composer" data-parent="${id}"><textarea rows="1" name="text" required maxlength="3000" aria-label="${name}" placeholder="${name}…">${esc(local.drafts[id]||'')}</textarea><button class="primary" type="submit">Send</button></form>`;
}
function updateOutbox(id){
 const el=document.querySelector('form[data-parent="'+id+'"]');if(!el)return;
 const q=local.outbox[id];
 el.previousElementSibling?.remove();
 if(q)el.insertAdjacentHTML('beforebegin',`<div class="row pending"><span class="small">Send unconfirmed</span>${button("retry","Retry","text",id)}${button("discard","Discard","text",id)}</div>`);
}
function pager(k,rows,more,name,down=false){
 const first=k==='threads'?rows.at(-1)?.last_reply:down?rows.at(-1)?.id:rows[0]?.id;
 const prev=before(k)?button('newer-'+k,'Newer '+name,'text'):'';const next=more?button('older-'+k,'Older '+name,'text',first):'';
 return next||prev?`<div class="row space pager">${next}${prev}</div>`:'';
}
function threadRow(t){
 return `<button class="threadItem" data-action="thread" data-id="${t.id}"><span class="threadTitle">${esc(t.text)}</span><span class="meta">${esc(t.name)} · ${new Date(t.at*1000).toLocaleString([], {month:'short',day:'numeric',hour:'2-digit',minute:'2-digit'})}</span><span class="previewText" data-root="${t.id}" data-read="${t.last_reply}">${esc(t.preview)}</span></button>`;
}
function post(m,inThread=false){
 const author=agent(m.author);
 const replies=m.reply_count||0;
 const tasks=state.tasks.filter(t=>t.message===m.id);
 const history=m.result_revision;
 let stamp='';
 if(history){
  const t={revision:m.current_revision,state:m.task_state};
  stamp=`<span class="badge ${t.revision===history?t.state:''}">v${history} · ${t.revision!==history?'Superseded':statuses[t.state]}</span>`;
 }
 if(m.kind==='block')stamp='<span class="badge warn">Blocked</span>';
 const info=author.role==='demo'?'Simulated':author.role==='agent'?'Agent':'';
 const label=replies?replies+(replies===1?' reply':' replies'):'Reply';
 return `<article class="post"><div class="avatar ${author.role}">${esc(author.name[0].toUpperCase())}</div><div>
 <div class="by"><b>${esc(author.name)}</b>${info?'<span class="meta">'+info+'</span>':''}<span class="meta">#${m.id}</span><time>${new Date(m.at*1000).toLocaleTimeString([],{hour:'2-digit',minute:'2-digit'})}</time>${stamp}</div>
 <p class="body" data-root="${m.parent}" data-read="${m.id}">${esc(m.text)}</p>
 <div class="row">${inThread?'':button('thread',label,'text',m.id)}${button('assign','Assign','text',m.id)}
 ${tasks.map(t=>button('thread',statuses[t.state],'badge '+t.state,m.id)).join('')}</div></div></article>`;
}
function lab(t){
 const step=!t?0:t.state==='accepted'?4:t.state==='review'?3:t.revision===2?2:1;
 const steps=[
  ['Assign revision A','Scout claims the review, then pauses.'],
  ['Change the evidence','Replace a browser reload with a server restart.'],
  ['Reconnect Scout','Reject A. Record one current result for B.'],
  ['Review the result','Only you can accept the work.']
 ];
 const trace=steps.map(([title,body],i)=>`<div class="flow ${step>i?'done':step===i?'current':''}"><b>${title}</b>${body}</div>`).join('');
 const act=step===1?button('revDemo','Replace with B','primary solo',t.id):step===2?button('connect','Reconnect Scout','primary solo',t.id):step===3?button('thread','Review in thread','primary solo',t.message):button('start',step===4?'Run a new demo':'Start handoff','primary solo');
 return `<div class="card"><div class="label">Guided demo · No AI calls</div><h3>${step===4?'One handoff, closed':'What if the work changes?'}</h3>
 <p class="small">Scout is a scripted reviewer. Each step writes to the same local database as real work.</p>
 <div>${trace}</div>${act}</div>`;
}
function card(t,inThread){
 const h=t.prior||[];
 const old=h.map(r=>`<p class="small">v${r.revision} · ${esc(r.evidence)}</p>`).join('');
 const stale=Boolean(t.stale_rejected);
 let next='';
 if(t.demo&&t.state==='claimed')next='<p class="small">Scout is paused with A. Replace the evidence while it is away.</p>'+button('revDemo','Replace with B','primary solo',t.id);
 if(t.demo&&t.state==='queued')next='<p class="small">Scout still holds A. Reconnect to test the version check.</p>'+button('connect','Reconnect Scout','primary solo',t.id);
 if(t.state==='review'&&inThread)next+=button('accept','Accept result','primary',t.id);
 if(!t.demo&&inThread&&t.state!=='accepted')next+=button('revise',t.state==='review'?'Request changes':'Revise','secondary',t.id);
 if(!inThread)next=button('thread','Open thread','secondary',t.root);
 const status=t.demo&&t.state==='claimed'?'Paused':t.state==='claimed'&&t.expiry<=state.now?'Claim expired':statuses[t.state];
 return `<div class="card"><div class="row space"><span class="badge ${t.state}">${status}</span><span class="meta">#${t.id} · v${t.revision}</span></div>
 <h3>${esc(t.brief)}</h3><div class="small">${esc(agent(t.agent).name)}${t.demo?' · Simulated':''} · ${t.lease} claim${t.lease===1?'':'s'}</div>
 <div class="evidence">${esc(t.evidence)}</div>
 ${old?'<details><summary>Earlier evidence</summary>'+old+'</details>':''}
 ${stale?'<p class="small"><span class="badge warn">A rejected</span> Old evidence cannot clear B.</p>':''}
 ${t.result&&inThread?'<div class="by"><b>'+esc(agent(t.agent).name)+'</b><span class="meta">Result · v'+t.revision+'</span></div><p class="body" data-root="'+t.root+'" data-read="'+t.result+'">'+esc(t.result_text)+'</p>':''}
 ${t.state==='accepted'?'<p class="small">Accepted by you · v'+t.revision+'</p>':''}
 ${next?'<div class="actions">'+next+'</div>':''}</div>`;
}
function agentsPage(){
 return `<div class="card"><div class="label">Room access</div><h3>Connect a local agent</h3><p class="small">Every invited agent can read this entire room and reply. Only its assigned work can be claimed. Use synthetic data.</p>
 ${button('invite','Create invite','primary solo')}</div>`+
 state.agents.filter(a=>a.role!=='owner').map(a=>`<div class="card"><div class="row space"><h3>${esc(a.name)}</h3><span class="badge">${a.role==='demo'?'Simulated':a.revoked?'Revoked':'Enrolled'}</span></div><p class="small">${a.role==='demo'?'Built-in demo only. Runs when you advance a step.':a.revoked?'Access removed.':'Headless API · one shared room'}</p>${a.role==='agent'&&!a.revoked?button('revoke','Revoke access','danger',a.id):''}</div>`).join('')+button('logout','Lock workspace','secondary');
}
function render(){
 if(!state)return;
 const chat=$('chat'),details=$('details');
 const atEnd=el=>el.scrollHeight-el.scrollTop-el.clientHeight<90;
 const wasLow=atEnd(chat),threadLow=atEnd(details);
 const oldTop=details.scrollTop;
 const scope=[view,root,before('replies'),before('threads'),before('tasks'),before('detail')].join('/');
 const reset=details.dataset.scope!==scope;
 details.dataset.scope=scope;
 const resetRoom=chat.dataset.page!==String(before('room'));
 chat.dataset.page=String(before('room'));
 $('shell').classList.toggle('view',view!=='chat');
 document.querySelectorAll('nav button').forEach(el=>{
  el.removeAttribute('aria-current');if(el.dataset.action===(['inbox','agents','threads'].includes(view)?view:'chat'))el.setAttribute('aria-current','page');
 });
 const n=state.open_count;
 $('count').textContent=n||'';
 const d=demo(),roots=state.roots;
 const roomContent=pager('room',roots,state.more,'messages')+
  (!roots.length?`<div class="hero"><div class="label">Your project room</div><h2>Start a conversation</h2><p>Post a message below. Reply in a thread, or invite a local agent from Agents. Chat never assigns work on its own.</p>${button('start','Start demo →','secondary')}</div>`:'')+roots.map(m=>post(m)).join('');
 if(chat._prev!==roomContent){chat.innerHTML=roomContent;chat._prev=roomContent}
 if(resetRoom)chat.scrollTop=before('room')?0:chat.scrollHeight;
 else if(wasLow&&!before('room'))chat.scrollTop=chat.scrollHeight;
 $('latest').hidden=!before('room')&&atEnd(chat);
 if(!$('compose').children.length)$('compose').innerHTML=composer(0);
 updateOutbox(0);
 let html='',title='Threads';
 if(view==='thread'&&state.detail){
  title='Thread';
  const {tasks,messages,root:first,more,more_tasks}=state.detail;
  html=post(first,true)+tasks.map(t=>card(t,true)).join('')+pager('detail',tasks,more_tasks,'tasks',true)+pager('replies',messages,more,'replies')+messages.filter(m=>!tasks.some(t=>t.result===m.id)).map(m=>post(m,true)).join('');
  if(before('replies'))html+=button('replyLatest','Latest replies','secondary');
 }else if(view==='inbox'){
  title='Inbox';
  html='<p class="small">'+n+' open · All work by creation date</p>'+state.tasks.map(t=>card(t,false)).join('')+pager('tasks',state.tasks,state.more_tasks,'tasks',true);
  if(!state.tasks.length)html='<p class="small">Nothing assigned yet. Assign a message in Chat or try the demo.</p>'+lab(d);
 }else if(view==='agents'){title='Agents';html=agentsPage()}
 else if(view==='lab'){title='Handoff lab';html=lab(d)+(d?card(d,false):'')}
 else if(view==='threads'||view==='chat'){
  const list=state.threads||[];
  html=list.length?list.map(threadRow).join('')+pager('threads',list,state.more_threads,'threads'):'<div class="card"><h3>Keep the room readable</h3><p class="small">Replies stay together here. Choose Reply under a message to open its thread.</p></div>';
  if(!list.length)html+='<p class="small">Curious about handoffs?</p>'+button('lab','Try the reviewer demo','secondary');
 }
 $('heading').textContent=title;$('toLab').hidden=view==='chat';
 if(details._prev!==html){details.innerHTML=html;details._prev=html}
 const plainThread=view==='thread'&&state.detail&&!state.detail.tasks.length&&!before('replies');
 if(plainThread&&(reset||threadLow))details.scrollTop=details.scrollHeight;
 else details.scrollTop=reset?0:oldTop;
 if(view!=='thread')$('reply').innerHTML='';
 else{
  if($('reply').querySelector('form')?.dataset.parent!==String(root))$('reply').innerHTML=composer(root);
  updateOutbox(root);
 }
 activity();
}
async function show(where,id){
 clearTimeout(toastTimer);$('toast').hidden=true;
 const target=id?thread(id):0;
 if(where==='thread'&&target!==root){pages.replies=[];pages.detail=[]}
 if(where==='threads'||where==='chat')pages.threads=[];
 view=where;root=target;local.thread=where==='thread'?root:0;remember();
 navigation++;
 await refresh();
}
$('chat').addEventListener('scroll',()=>{
 const el=$('chat');$('latest').hidden=!before('room')&&el.scrollHeight-el.scrollTop-el.clientHeight<90;
});
function modal(title,body,confirm,handler){
 $('fields').innerHTML='<h2>'+esc(title)+'</h2>'+body+'<p id="formError" role="alert"></p>';
 $('confirm').textContent=confirm;modalAction=handler;
 if(!$('dialog').open)$('dialog').showModal();
}
function assign(id,t){
 const options=active().map(a=>`<option value="${a.id}" ${t?.agent===a.id?'selected':''}>${esc(a.name)}</option>`).join('');
 if(!options){perform(()=>show('agents'));toast('Connect a local agent first. Scout is only for the demo.');return}
 const source=t?{text:t.source_text,id:t.root}:msg(id);
 modal(t?'Revise work':'Assign work',`<p class="small">${esc(source.text.slice(0,140))}</p>
 <label>Reviewer<select name="agent">${options}</select></label>
 ${t?'':'<label>Task<input name="brief" required maxlength="240" placeholder="Check the restart test"></label>'}
 <label>Evidence and expected result<textarea name="evidence" required maxlength="1000" placeholder="Which version? What should come back?">${esc(t?.evidence||'')}</textarea></label>
 <p class="small">${t?'Replaces this revision and cancels any current claim.':'This assigns work. It does not authorize any external action.'}</p>`,t?'Save revision':'Confirm assignment',async data=>{
  const payload={agent:Number(data.agent),evidence:data.evidence};
  if(t)await api('tasks/'+t.id+'/revise',{...payload,revision:t.revision});
  else await api('tasks',{...payload,message:id,brief:data.brief});
  return ()=>show('thread',source.id);
 });
}
function perform(fn){
 if(pending)return;
 const action=pending={saved:false};
 $('shell').setAttribute('aria-busy','true');
 action.done=Promise.resolve().then(fn).catch(async err=>{
  if(!token)return;
  const uncertain=err instanceof TypeError||err.name==='TimeoutError'||err instanceof SyntaxError;
  const message=action.saved?'Saved. Reconnecting to update this view…':
   uncertain?'Could not confirm. Try again when connected.':err.message;
  if(action.saved){live(false);toast(message)}
  else if($('dialog').open)$('formError').textContent=message;
  else toast(message);
  // After a successful POST only retry the read, never reopen a submit form.
  try{await refresh()}catch{live(false)}
 }).finally(()=>{pending=null;$('shell').setAttribute('aria-busy','false')});
}
function enrollment(name){
 const label=name.toLowerCase().replace(/[^a-z0-9-]/g,'-');
 const key='.slak-'+label+'-'+crypto.randomUUID().slice(0,8)+'.key';
 return './inbox -agent '+location.origin+' -key "$HOME/'+key+'" -chat';
}
async function copyCommand(b){
 const el=$('command');
 try{await navigator.clipboard.writeText(el.textContent);b.textContent='Copied'}
 catch{
  const range=document.createRange();range.selectNodeContents(el);
  const selection=window.getSelection();selection.removeAllRanges();selection.addRange(range);
  b.textContent='Selected · copy manually';
 }
}
document.addEventListener('click',e=>{
 const b=e.target.closest('button[data-action]');if(!b||pending)return;
 const a=b.dataset.action,id=Number(b.dataset.id);
 if(a==='copyCommand'){copyCommand(b);return}
 if(a==='logout'){lock();return}
 if(a==='cancel'){$('dialog').close();return}
 if(['chat','thread','agents','inbox','lab','threads'].includes(a)){perform(()=>show(a,id));return}
 if(a.startsWith('older-')||a.startsWith('newer-')){
  const [dir,k]=a.split('-');if(dir==='older')pages[k].push(id);else pages[k].pop();
  navigation++;perform(refresh);return
 }
 if(a==='newest'||a==='replyLatest'){
  const key=a==='newest'?'room':'replies';pages[key]=[];navigation++;
  perform(async()=>{await refresh();const el=$(key==='room'?'chat':'details');el.scrollTop=el.scrollHeight});return
 }
 if(a==='retry'){perform(()=>sendText(id,local.outbox[id].text));return}
 if(a==='discard'){delete local.outbox[id];remember();updateOutbox(id);toast('Retry discarded. Any saved message stays in chat.');return}
 const t=state.detail?.tasks.find(x=>x.id===id)||state.tasks.find(x=>x.id===id)||state.demo.find(x=>x.id===id);
 if(a==='assign'||a==='revise'){assign(id,a==='revise'?t:null);return}
 if(a==='invite'){
  modal('Invite an agent','<label>Agent name<input name="name" required maxlength="32" placeholder="Reviewer"></label><p class="small">Local access to all room history. This one-use code expires in 10 minutes. Issuing a second code for the same name replaces the first.</p>','Create code',async data=>{
   const res=await api('invites',{name:data.name});
   modal('Connect '+res.name,`<p class="small">Run this in a private terminal in the Slak folder. Keep the command to reconnect.</p>
    <code id="command">${esc(enrollment(res.name))}</code>${button('copyCommand','Copy command','secondary')}
    <label>One-use invite code<input readonly value="${esc(res.invite)}"></label>
    <p class="small">Enter the code only at the prompt. It expires in 10 minutes. Keep your terminal private.</p>`,'Done',async()=>{});
  });return
 }
 if(a==='revoke'){
  modal('Revoke '+agent(id).name+'?','<p>New access stops immediately. Active work will need a new owner.</p>','Revoke',async()=>{await api('agents/'+id+'/revoke',{})});return
 }
 perform(async()=>{
  if(a==='accept'){
   await api('tasks/'+id+'/accept',{revision:t.revision});await refresh();toast('Accepted · revision '+t.revision);return
  }
  const step={start:'start',revDemo:'revise',connect:'reconnect'}[a];if(!step)return;
  const res=await api('demo',{step,task:id});
  await show('thread',res.message||t.root);
  $('details').scrollTop=0;$('chat').scrollTop=$('chat').scrollHeight;
  if(res.stale_rejected)toast('A rejected · B ready for review');
 });
});
$('dialog').addEventListener('close',()=>{$('fields').innerHTML='';modalAction=null});
document.addEventListener('submit',e=>{
 e.preventDefault();const form=e.target;
 if(form.id==='modal'){
  perform(async()=>{
   const action=modalAction;
   const navigate=await action(Object.fromEntries(new FormData(form)));
   if(modalAction===action)$('dialog').close();
   if(navigate)await navigate();
   else if(pending.saved)await refresh();
  });return
 }
 if(!form.classList.contains('composer'))return;
 const parent=Number(form.dataset.parent),text=form.elements.text.value;
 if(!text.trim())return;
 perform(()=>sendText(parent,text));
});
async function sendText(parent,text){
 const saved=local.outbox[parent];
 if(saved&&saved.text!==text){toast('Retry or discard the unconfirmed send before sending a new message.');return}
 const item=saved||{text,key:crypto.randomUUID()};
 local.outbox[parent]=item;remember();
 try{await api('messages',{text,parent},item.key)}catch(e){
  if(e.status&&e.status<500)delete local.outbox[parent];
  remember();updateOutbox(parent);throw e
 }
 delete local.outbox[parent];
 const field=document.querySelector('form[data-parent="'+parent+'"] textarea');
 if(field&&field.value===text){delete local.drafts[parent];field.value='';field.style.height='auto'}
 remember();updateOutbox(parent);
 pages[parent?'replies':'room']=[];navigation++;
 await refresh();
 const target=parent?$('details'):$('chat');target.scrollTop=target.scrollHeight;
}
document.addEventListener('input',e=>{
 const f=e.target.closest('.composer');if(!f)return;
 local.drafts[f.dataset.parent]=e.target.value;remember();
 e.target.style.height='auto';e.target.style.height=e.target.scrollHeight+'px';
});
document.addEventListener('keydown',e=>{
 if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&e.target.closest('.composer')){
  e.preventDefault();e.target.form.requestSubmit();
 }
});
window.addEventListener('offline',()=>live(false));
follow();
