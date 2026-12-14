const $ = (s,root=document)=>root.querySelector(s)
const txt=s=>String(s).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;')
const paths={
  layers:'M3 7l9-5 9 5-9 5zM3 12l9 5 9-5M3 17l9 5 9-5',
  inbox:'M3 14l3-10h12l3 10v6H3z M3 14h5l2 3h4l2-3h5',
  chat:'M6 4h12q3 0 3 3v8q0 3-3 3h-8l-6 3v-4q-1-1-1-3V7q0-3 3-3z M7 9h10m-10 4h6',
  field:'M12 2l9 5v10l-9 5-9-5V7z M3 7l9 5 9-5m-9 5v10',
  design:'M5 3h14l2 2v14l-2 2H5l-2-2V5z M6 12a6 6 0 1 0 12 0 6 6 0 1 0-12 0m6 0 3-3',
  close:'M6 6l12 12M6 18L18 6', add:'M5 12h14M12 5v14', arrow:'M5 12h14m-6-6 6 6-6 6',
  pencil:'M4 16L16 4q2-2 4 0t0 4L8 20l-5 1zM14 6l4 4',
  pin:'M15 3l6 6-2 1-5 4-1 5-8-8 5-1 4-5zM9 15l-6 6',
  window:'M3 5h18v14H3zM3 9h18M7 7h.1m2 0h.1', search:'M3 10a7 7 0 1 0 14 0 7 7 0 1 0-14 0m12 5 6 6',
  undo:'M4 12a8 8 0 1 1 2 6M4 5v7h7M12 8v5l3 2', more:'M5 12h.2M12 12h.2M19 12h.2',
  down:'M6 9l6 6 6-6', check:'M4 12l5 5 11-11', duplicate:'M8 8h12v12H8zM4 15V4h11',
  folder:'M3 6q0-2 2-2h5l2 3h7q2 0 2 2v9q0 2-2 2H5q-2 0-2-2zM3 10h18',
  mark:'M7 13a5 5 0 1 0 10-2 5 5 0 1 0-10 2 M3 18C-2 10 16-2 21 6S6 26 3 18 M18 16h.2',
  grip:'M9 6h.1m6 0h.1M9 12h.1m6 0h.1M9 18h.1m6 0h.1', left:'M14 6l-6 6 6 6',
}
function icon(name){
  const seal=window.A?.CODE[name]
  return '<svg viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="'+(['more','grip'].includes(name)?3:1.7)+'">'+
    (seal?'<circle cx="12" cy="12" r="11.4" fill="'+seal.hue+'" stroke="none"/><g stroke="#fff">'+seal.g+'</g>':'<path d="'+paths[name]+'"/>')+'</svg>'
}
const btn=(act,label,glyph,extra='')=>'<button type="button" aria-label="'+txt(label)+'" title="'+txt(label)+'" data-act="'+act+'">'+icon(glyph)+extra+'</button>'
const info=key=>{const [title,project,kind,source,code,status]=cases[key]
 return {key,title,project,kind,source,status,glyph:kind==='chat'?'chat':code||kind}}
const sub=p=>p.kind==='work'?p.project+'  /  work':p.project
const badge=p=>'<i class="badge '+p.kind+'" data-team="'+txt(p.project)+'">'+icon(p.glyph)+'</i>'
const nameplate=p=>'<span class="words"><b>'+txt(p.title)+'</b><small>'+txt(sub(p))+'</small></span>'
const attention=p=>p.status==='Needs you'?'<span class="dot" title="Needs you" aria-label="Needs you"></span>':''
const desk=$('#desk'), dialog=$('dialog'), popup=$('#popup')
let wins=[],closed=[],focused,drag,scene,seq=0,toastTimer
function tab(key,pin=false){return {p:info(key),pin,id:++seq,preview:'android',color:'',timeline:'Field',conversation:'Desktop'}}
function display(t){
 const p=t.p
 return {...p,title:t.alias||(t.copy>1?sharedTitle(p)+' · '+t.copy:sharedTitle(p))}
}
function numberCopy(t){
 const used=wins.flatMap(w=>w.tabs).filter(s=>s!==t&&s.p.key===t.p.key).map(s=>s.copy||1)
 t.copy=used.length?Math.max(...used)+1:1
}
function createWindow(tabs,at=0){
 const el=document.createElement('article')
 el.className='window'
 el.innerHTML='<div class="bar"></div><div class="views"></div>'
 const win={el,tabs,active:tabs[at]}
 wins.push(win);desk.append(el)
 el.addEventListener('pointerdown',()=>focusWin(win),true)
 el.ondragover=e=>{if(drag)e.preventDefault()}
 el.ondrop=e=>{if(drag){e.preventDefault();move(drag.win,drag.t,win);drag=null}}
 fill(win);return win
}
function focusWin(w){focused=w;for(const x of wins)x.el.classList.toggle('focused',x===w)}
function strip(w){
 const bar=$('.bar',w.el),offset=$('.flow',bar)?.scrollLeft||0
 bar.innerHTML='<div class="pins"></div><div class="flow" role="tablist" aria-label="Open tabs"></div>'+
 btn('new','New tab','add')+'<div class="stretch"></div>'+(hasPanes(w.active.p)?btn('backdrop','Choose pane backdrops','layers','<span>Backdrop</span>'):'')+btn('recent','Recently closed','undo')+
 '<button data-act="all" aria-label="Search open tabs" title="Search open tabs">'+w.tabs.length+icon('down')+'</button>'+btn('more','Window menu','more')
 const flow=$('.flow',bar),pins=$('.pins',bar)
 for(const t of w.tabs){
  const p=display(t),active=t===w.active,node=document.createElement('div')
  node.className='tab'+(active?' selected':'')+(t.pin?' pinned':'')
  recolor(t,node)
  node.draggable=true
  const name=p.title+' · '+sub(p)+(t.pin?' · Pinned':'')
  node.innerHTML='<button class="select" role="tab" aria-selected="'+active+'" title="'+txt(name)+'" aria-label="'+txt(name)+'">'+badge(p)+(t.pin?'<i class="tack">'+icon('pin')+'</i>':nameplate(p))+'</button>'+attention(p)+(t.pin?'':btn('close','Close '+p.title,'close'))
  if(t.pin&&p.kind==='chat'){
    const letters=p.title.split(/\s+/).map(word=>word[0]).join('').slice(0,2).toUpperCase()
    $('.badge',node).textContent=letters
  }
  const actions=$('.select',node)
  actions.onclick=()=>activate(w,t)
  actions.onkeydown=e=>{
    if(e.key==='ArrowLeft'||e.key==='ArrowRight'){e.preventDefault();cycle(w,e.key==='ArrowLeft'?-1:1)}
    if(e.key==='F10'&&e.shiftKey){e.preventDefault();tabMenu(w,t,node)}
  }
  if(!t.pin)$('[data-act=close]',node).onclick=()=>closeTab(w,t)
  node.oncontextmenu=e=>{e.preventDefault();tabMenu(w,t,node)}
  node.onmousedown=e=>{if(e.button===1)e.preventDefault()}
  node.onauxclick=e=>{if(e.button===1)closeTab(w,t)}
  node.ondragstart=e=>{drag={win:w,t};e.dataTransfer.setData('text/plain',t.id);e.dataTransfer.effectAllowed='move'}
  node.ondragend=()=>{drag=null;desk.classList.remove('detach')}
  node.ondragover=e=>{if(!drag)return;e.preventDefault();node.classList.add('target')}
  node.ondragleave=()=>node.classList.remove('target')
  node.ondrop=e=>{if(!drag)return;e.stopPropagation();e.preventDefault();node.classList.remove('target');move(drag.win,drag.t,w,t);drag=null}
  ;(t.pin?pins:flow).append(node)
 }
 flow.scrollLeft=offset
 flow.onwheel=e=>{if(flow.scrollWidth>flow.clientWidth){e.preventDefault();flow.scrollLeft+=e.deltaY+e.deltaX}}
 requestAnimationFrame(()=>$('.selected',bar)?.scrollIntoView({inline:'nearest',block:'nearest'}))
 $('[data-act=new]',bar).onclick=()=>picker(w,'new')
 const layers=$('[data-act=backdrop]',bar)
 if(layers)layers.onclick=()=>backdropMenu(w,w.active,layers)
 $('[data-act=recent]',bar).onclick=()=>picker(w,'recent')
 $('[data-act=all]',bar).onclick=()=>picker(w,'all')
 $('[data-act=more]',bar).onclick=e=>tabMenu(w,w.active,e.currentTarget)
}
function fill(w){
 strip(w)
 const box=$('.views',w.el)
 for(const t of w.tabs){
  if(t===w.active&&!t.view){
   t.view=document.createElement('div');t.view.className='view';box.append(t.view)
   t.paint=null;t.updateHeading=null
   if(t.p.kind==='inbox'||t.p.kind==='chat')reader(w,t)
   else magnum(w,t)
  }
  if(t.view){t.view.hidden=t!==w.active;if(t===w.active)t.paint?.()}
 }
}
function activate(w,t){focusWin(w);w.active=t;fill(w)}
function open(w,key,background=false,copy){
 const t=tab(key)
 numberCopy(t)
 if(copy){t.timeline=copy.timeline;t.conversation=copy.conversation;t.preview=copy.preview;t.drafts={...copy.drafts}}
 const at=Math.max(w.tabs.indexOf(w.active)+1,w.tabs.filter(t=>t.pin).length)
 w.tabs.splice(at,0,t)
 if(background){strip(w);notice('Opened '+display(t).title,'Switch',()=>{if(w.tabs.includes(t))activate(w,t)})}
 else activate(w,t)
 return t
}
function take(w,t){
 const i=w.tabs.indexOf(t)
 w.tabs.splice(i,1)
 if(w.active===t)w.active=w.tabs[i]||w.tabs.at(-1)
 if(!w.tabs.length){w.el.remove();wins.splice(wins.indexOf(w),1)}
 else fill(w)
}
function closeTab(w,t){
 if(t.pin){notice('Pinned tabs stay open','Unpin',()=>pin(w,t));return}
 const idx=w.tabs.indexOf(t)
 const record={w,idx,t};closed.unshift(record)
 // Retain local state so Undo also restores the draft and reading position.
 t.view?.remove();take(w,t)
 if(!wins.length){w.el.replaceChildren();emptyDesktop()}
 else focusWin(wins.includes(w)?w:wins.at(-1))
 notice('Closed '+display(t).title,'Undo',()=>restore(record))
}
function restore(record){
 if(!record||!closed.includes(record))return
 const {t,idx,w}=record;closed.splice(closed.indexOf(record),1)
 $('#toast').hidden=true
 if(!wins.includes(w)){
  $('.empty',desk)?.remove();t.view=null;focusWin(createWindow([t]));return
 }
 w.tabs.splice(Math.max(idx,w.tabs.filter(t=>t.pin).length),0,t)
 if(t.view){
  if($('iframe',t.view))t.view=null
  else $('.views',w.el).append(t.view)
 }
 activate(w,t);refreshTitle(t)
}
function pin(w,t){
 if(!w.tabs.includes(t))return
 w.tabs.splice(w.tabs.indexOf(t),1)
 t.pin=!t.pin
 w.tabs.splice(w.tabs.filter(t=>t.pin).length,0,t)
 strip(w)
 notice((t.pin?'Pinned ':'Unpinned ')+display(t).title)
}
function move(from,t,to,before){
 if(t===before)return
 if(!to&&wins.length>1)to=wins.find(w=>w!==from)
 if(!to&&from.tabs.length===1)return
 if(to===from){
   const i=from.tabs.indexOf(before)
   from.tabs.splice(from.tabs.indexOf(t),1)
   from.tabs.splice(i<0?from.tabs.length:i,0,t)
   from.tabs.sort((a,b)=>Number(b.pin)-Number(a.pin));strip(from);return
 }
 t.view?.remove();t.view=null;take(from,t)
 if(!to){focusWin(createWindow([t]));return}
 to.tabs.splice(before?to.tabs.indexOf(before):to.tabs.length,0,t)
 to.tabs.sort((a,b)=>Number(b.pin)-Number(a.pin))
 activate(to,t)
}
function emptyDesktop(){
 desk.innerHTML='<div class="empty"><h2>Window closed</h2><button>Reopen last tab</button></div>'
 $('.empty button').onclick=()=>restore(closed[0])
}
function cycle(w,dir){activate(w,w.tabs[(w.tabs.indexOf(w.active)+dir+w.tabs.length)%w.tabs.length]);$('.selected .select',w.el).focus()}
function notice(label,action,fn){
 clearTimeout(toastTimer)
 const el=$('#toast');el.textContent=label;el.hidden=false
 if(action){const b=document.createElement('button');b.textContent=action;b.onclick=()=>{el.hidden=true;fn()};el.append(b)}
 toastTimer=setTimeout(()=>el.hidden=true,3300)
}
desk.ondragover=e=>{if(drag&&e.target===desk){e.preventDefault();desk.classList.add('detach')}else desk.classList.remove('detach')}
desk.ondrop=e=>{e.preventDefault();desk.classList.remove('detach');if(drag&&e.target===desk)move(drag.win,drag.t,null);drag=null}


function openDialog(type,markup,anchor){
 $('#toast').hidden=true
 popup.onkeydown=null
 dialog.className=type;popup.innerHTML=markup
 dialog.removeAttribute('style')
 dialog.showModal()
 if(anchor){
  const r=anchor.getBoundingClientRect()
  dialog.style.cssText='left:'+Math.min(innerWidth-dialog.offsetWidth-12,r.x)+'px;top:'+(r.bottom+7)+'px'
 }
}
dialog.onclick=e=>{if(e.target===dialog)dialog.close()}
function tabMenu(w,t,anchor){
 const group=[
  [t.pin?'Unpin tab':'Pin tab','pin',()=>pin(w,t)],
  ...(conversation(t.p)?[['Rename conversation…','pencil',()=>rename(w,t,true)]]:[]),
  ['Label this tab only…','pencil',()=>rename(w,t)],
  ['Duplicate tab','duplicate',()=>open(w,t.p.key,false,t)],
  ...(wins.length>1||w.tabs.length>1?[[wins.length>1?'Move to other window':'Move to new window','window',()=>move(w,t,null)]]:[]),
  ['Reopen closed tab','undo',()=>restore(closed[0]),!closed.length],
  ...(!t.pin?[['Close tab','close',()=>closeTab(w,t)]]:[])
 ]
 openDialog('context',group.map(([name,glyph,,off])=>'<button '+(off?'disabled':'')+'>'+icon(glyph)+name+'</button>').join(''),anchor)
 popup.querySelectorAll('button').forEach((b,i)=>b.onclick=()=>{dialog.close();group[i][2]()})
 colorChoices(w,t)
}
function picker(w,mode){
 const isNew=mode==='new', recent=mode==='recent'
 const title=isNew?'Open a new tab':recent?'Recently closed':'Switch tabs'
 const placeholder=isNew?'Find a project, conversation or design…':'Search titles and directories…'
 openDialog('picker','<div class="dialoghead"><h2>'+title+'</h2>'+btn('dismiss','Dismiss','close')+'</div>'+
   '<label class="query">'+icon('search')+'<input autofocus type="search" placeholder="'+placeholder+'"></label><section></section>'+
   '<div class="hint">'+(isNew?'Opening a second copy keeps your place in the first.':recent?'Restore a tab to its previous position.':'Drag tabs to reorder them. Right-click a tab to pin it.')+'</div>')
 $('[data-act=dismiss]',popup).onclick=()=>dialog.close()
 const input=$('input',popup),list=$('section',popup)
 function results(){
  list.replaceChildren()
  const matches=p=>[p.title,p.project,p.kind,p.glyph,p.status].join(' ').toLowerCase().includes(input.value.trim().toLowerCase())
  function group(label,items){
   const hits=items.filter(({t})=>matches(display(t))||matches(t.p))
   if(!hits.length)return
   const h=document.createElement('h3');h.textContent=label;list.append(h)
   for(const {t,win,record} of hits){
    const p=display(t)
    const copies=wins.flatMap(x=>x.tabs).filter(x=>x.p.key===p.key).length
    const right=isNew?(copies?copies+' open':''):recent?'Reopen':t===win.active?icon('check'):t.pin?icon('pin'):attention(p)
    const b=document.createElement('button')
    recolor(t,b)
    b.innerHTML=badge(p)+'<span>'+txt(p.title)+'</span><small>'+txt(sub(p))+'</small><em>'+right+'</em>'
    b.title=p.title+' · '+p.project
    b.onclick=()=>{dialog.close();if(record)restore(record);else if(isNew)open(w,p.key);else activate(win,t)}
    list.append(b)
   }
  }
  if(isNew){
   const useField=!['inbox','chat'].includes(w.active.p.kind)||['field','work'].includes(scene)
   const keys=useField?future:['inbox',...current]
   const pool=keys.map(k=>({t:tab(k)}))
   group(useField?'Project fields':'Home',pool.filter(x=>['inbox','field'].includes(x.t.p.kind)))
   for(const pr of projects)group(pr,pool.filter(x=>x.t.p.project===pr&&x.t.p.kind!=='field'))
  }else if(recent){
   group('Last closed first',closed.map(record=>({t:record.t,record})))
  }else wins.forEach((win,i)=>group(wins.length>1?'Window '+(i+1):win.tabs.length+' open',win.tabs.map(t=>({t,win}))))
  if(!list.children.length)list.innerHTML='<p>'+(!closed.length&&recent?'No closed tabs yet.':'No matches. Try a directory name.')+'</p>'
 }
 input.oninput=results
 input.onkeydown=e=>{if(e.key==='Enter')$('button',list)?.click()}
 popup.onkeydown=e=>{if(dialog.className==='picker'&&['ArrowDown','ArrowUp'].includes(e.key)){
  e.preventDefault();const a=[input,...list.querySelectorAll('button')];a[(a.indexOf(document.activeElement)+(e.key==='ArrowUp'?-1:1)+a.length)%a.length].focus()
 }}
 results();input.focus()
}
function reader(w,t){
 const home=t.p.kind==='inbox', key=home?t.preview:t.p.key, p=info(key),v=t.view
 const preview=k=>{
  const c=info(k),title=sharedTitle(c)
  return '<div class="row '+(key===k?'here':'')+'"><button class="readrow" data-key="'+k+'"><span class="state '+c.status.split(' ')[0]+'"></span><span><b data-title="'+k+'">'+txt(title)+'</b><small>'+cases[k][4]+'</small></span></button>'+btn('another','Open '+title+' in a new tab','add')+'</div>'
 }
 const side='<aside><div class="mast">'+icon('mark')+'Inbox'+btn('find','Find a conversation','search')+'</div>'+
 projects.map(pr=>'<h3>'+icon('folder')+pr+'<small>'+current.filter(k=>info(k).project===pr).length+'</small></h3>'+current.filter(k=>info(k).project===pr).map(preview).join('')).join('')+'</aside>'
 const msgs=examples[key]||[['You','How’s it going with '+p.title.toLowerCase()+'?'],['Orrery',cases[key][4]]]
 v.innerHTML='<div class="reader">'+(home?side:'')+'<section class="convo"><header>'+
 (!home?btn('home','Go to Inbox','inbox'):'')+'<div><h1 data-title="'+key+'">'+txt(sharedTitle(p))+'</h1><div class="meta"><span class="state '+p.status.split(' ')[0]+'"></span>'+p.status+'<span>~/Personal/'+p.project+'</span><span>'+p.source+'</span></div></div>'+
 '<div class="meters"><small>CPU <b>24%</b></small><small>RAM <b>18 GB</b></small></div>'+btn('copy','Open this conversation in a new tab','duplicate')+'</header>'+
 '<div class="scroll"><div class="thread">'+msgs.map(([who,body],i)=>who==='check'?'<div class="evidence">'+icon('check')+body+'</div>':
 '<div class="msg '+who+'"><div class="by">'+(who==='You'?'<span class="self">J</span>':icon('mark'))+who+'<time>10:'+(14+i*2)+'</time></div><p>'+body+'</p></div>').join('')+'</div></div>'+
 '<div class="dock"><div class="compose"><textarea rows="2" aria-label="Try a local draft" placeholder="Message '+p.project+'…"></textarea><div><small>Local draft · wireframe</small><span>'+icon('arrow')+'</span></div></div></div></section></div>'
 v.querySelectorAll('.readrow').forEach(b=>{
  const k=b.dataset.key
  b.onclick=e=>{if(w.el.clientWidth<=600)open(w,k);else if(e.ctrlKey||e.metaKey)open(w,k,!e.shiftKey);else {const side=$('aside',t.view).scrollTop;t.preview=k;reader(w,t);$('aside',t.view).scrollTop=side}}
  b.onmousedown=e=>{if(e.button===1)e.preventDefault()}
  b.onauxclick=e=>{if(e.button===1)open(w,k,true)}
  b.nextElementSibling.onclick=()=>open(w,k)
 })
 const a=$('textarea',v);t.drafts??={};a.value=t.drafts[key]||'';a.oninput=()=>t.drafts[key]=a.value
 $('[data-act=copy]',v).onclick=()=>open(w,key)
 if(home)$('[data-act=find]',v).onclick=()=>picker(w,'new')
 else $('[data-act=home]',v).onclick=()=>{const inbox=w.tabs.find(x=>x.p.key==='inbox');if(inbox)activate(w,inbox);else open(w,'inbox')}
}
function magnum(w,t){
 const f=document.createElement('iframe')
 f.title=t.p.title
 f.src='../round11/alchemy/index.html?still#'+t.p.source
 t.view.append(f)
 f.onload=()=>{
  const child=f.contentWindow, doc=child.document
  mountBackdrop(t,doc)
  // Route the conversation header's own edit button through the same sample title store.
  t.updateHeading=()=>{
   if(!titles.size)return
   for(const node of doc.querySelectorAll('.nm.cn[data-lk] b')){
    const title=titles.get(node.parentElement.dataset.lk)
    if(title&&node.textContent!==title)node.textContent=title
   }
   const heading=$('.talk:not(.out) .tt h3',doc)
   const id=heading?.querySelector('.ren')?.dataset.do.split(':')[1]
   const name=titles.get(id)
   if(name&&heading.firstChild.nodeValue!==name){
    heading.firstChild.nodeValue=name
    $('.ren',heading).title='Rename conversation'
   }
  }
  const headings=new MutationObserver(t.updateHeading)
  headings.observe($('.right',doc),{childList:true,subtree:true})
  headings.observe($('.stage',doc),{childList:true,subtree:true})
  child.addEventListener('pagehide',()=>headings.disconnect())
  t.updateHeading()
  doc.addEventListener('click',e=>{
   const button=e.target.closest('.talk .tt .ren')
   if(!button)return
   e.preventDefault();e.stopImmediatePropagation()
   const title=button.parentNode.firstChild.nodeValue
   const source='conv:'+button.dataset.do.split(':')[1]
   rename(w,{p:{title,kind:'conversation',source}},true)
  },true)
  function identify(source){
    const match=future.find(k=>cases[k][3]===source)
    if(match)return match
    const id=tag=>source.split('/').at(-1).split('+').find(s=>s.startsWith(tag+':'))?.slice(tag.length+1)
    const project=source.startsWith('p:')?source.slice(2).split('/')[0]:'orrery'
    const world=child.W, d=id('design'),ep=id('epic'),c=world.CONVOS.find(v=>v.id===id('conv'))
    const design=world.DRAWN[d]?.nm||world.LOOSE.find(x=>x.id===d)?.nm||d
    const kind=ep||d?(id('conv')?'work':'design'):id('conv')?'conversation':'field'
    const k='route-'+source
    cases[k]=[String(design||world.TITLES[ep]||ep||c?.title||id('conv')||'Project field'),project,kind,source,c?.code]
    return k
  }
  child.addEventListener('hashchange',()=>{t.p=info(identify(child.location.hash.slice(1)));numberCopy(t);strip(w);t.paint()})
  child.addEventListener('pointerdown',e=>{
   focusWin(w)
   const n=e.target.closest('.pc')
   if(!n||!['seal','design','part'].includes(n.dataset.kind))return
   if(e.button===1||((e.ctrlKey||e.metaKey)&&e.button===0)){
     e.preventDefault();e.stopImmediatePropagation()
     const prefix=t.p.source.match(/^p:[^/]+\//)?.[0]||''
     const src=prefix+({seal:'conv',part:'epic',design:'design'}[n.dataset.kind])+':'+n.dataset.id
     open(w,identify(src),!e.shiftKey)
   }
  },true)
  child.addEventListener('keydown',shortcuts,true)
 }
}


function shortcuts(e){
 if(dialog.open||!focused||!wins.length||(!e.ctrlKey&&!e.metaKey)||e.altKey||e.isComposing)return
 const w=focused,k=e.key.toLowerCase()
 if(k==='t'&&e.shiftKey)restore(closed[0])
 else if(k==='t')picker(w,'new')
 else if(k==='w')closeTab(w,w.active)
 else if(k==='l')picker(w,'all')
 else if(k==='tab')cycle(w,e.shiftKey?-1:1)
 else if(/^[1-9]$/.test(k)&&w.tabs[+k-1])activate(w,w.tabs[+k-1])
 else return
 e.preventDefault();e.stopImmediatePropagation()
}
function setup(){
 scene=location.hash.slice(1)
 const sample=scene
 if(!scenarios.some(s=>s[0]===scene))scene='today'
 if(dialog.open)dialog.close()
 $('#toast').hidden=true
 titles.clear();wins=[];closed=[];drag=null;desk.replaceChildren()
 for(const b of document.querySelectorAll('nav button'))b.setAttribute('aria-pressed',b.dataset.scene===scene)
 const group=(keys,start,pinned=1)=>createWindow(keys.split(' ').map((k,i)=>tab(k,i<pinned)),start)
 const compare=['glass','map','mix','solo'].includes(scene)
 $('.glass input').value=compare?68:80
 setOpacity($('.glass input').value)
 if(compare){
  const tabs=(scene==='solo'?'field work spend budget sfield':'field work tweaks budget sfield').split(' ').map((key,i)=>tab(key,i===0))
  tabs[1].color=palette.Iris;tabs[2].color=palette.Mint;tabs[3].color=palette.Amber
  if(scene==='map')tabs[1].conversation='Field'
  if(scene==='glass')tabs[1].timeline='Desktop'
  focusWin(createWindow(tabs,scene==='solo'?2:1))
  if(scene==='mix')backdropMenu(focused,tabs[1],$('[data-act=backdrop]'))
 }else if(scene==='color'||scene==='title'){
  focusWin(group('inbox android fleet fleet tabs hud',2))
  const tabs=focused.tabs
  tabs[3].copy=2
  tabs[1].color=palette.Sky;tabs[2].color=palette.Iris;tabs[3].color=palette.Mint;tabs[4].color=palette.Rose
  strip(focused)
  if(scene==='color')tabMenu(focused,tabs[2],$('.selected'))
  else rename(focused,tabs[2],true)
 }else if(scene==='field'||scene==='work'){
  focusWin(group('field work tweaks budget sfield',scene==='field'?0:1))
 }else if(scene==='windows'){
  const left=group('inbox fleet android',1)
  group('hud tabs gates',1,0);focusWin(left)
 }else if(scene==='many'){
  focusWin(group('inbox android fleet notes tabs hud usage imports ship map gates deck',3))
  picker(focused,'all')
 }else{
  focusWin(group('inbox android fleet tabs hud',scene==='new'?1:0))
  if(scene==='new')picker(focused,'new')
  if(sample==='pin')tabMenu(focused,focused.tabs[2],document.querySelectorAll('.tab')[2])
  if(sample==='closed')closeTab(focused,focused.tabs[1])
 }
}
$('.brand').innerHTML=icon('mark')+'<span>Tab study</span>'
for(const [key,title,help] of scenarios){
 const b=document.createElement('button');b.dataset.scene=key;b.title=help;b.textContent=title
 b.onclick=()=>{if(location.hash==='#'+key)setup();else location.hash=key};$('nav').append(b)
}
$('.glass input').oninput=e=>setOpacity(e.target.value)
function setOpacity(value){
 document.documentElement.style.setProperty('--alpha',value/100)
 for(const w of wins)w.active.paint?.()
 $('output').textContent=value+'%'
}
$('#help').onclick=()=>{
 openDialog('picker','<div class="dialoghead"><h2>Try the tab strip</h2>'+btn('dismiss','Dismiss','close')+'</div>'+
 '<div class="instructions"><p><b>Open another copy.</b> Use + to find a place, or Ctrl-click a row or seal to open it in the background. The number at the right searches tabs already open.</p>'+
 '<p><b>Make it yours.</b> Right-click for a color. Rename a conversation across copies, or choose Label this tab only for a private label. In Magnum, use Backdrop to change what shows through each pane.</p>'+
 '<p><b>Pin a favorite.</b> Right-click any tab or use the three dots. Pinned tabs stay at the left of this window until you unpin them.</p>'+
 '<p><b>Move a tab.</b> Drag it to reorder, onto the wallpaper to split the window, or into the other window. The sketch shows up to two windows.</p>'+
 '<p><b>Recover a tab.</b> Middle-click to close, then choose Undo or use the clock. Try typing a draft before you close.</p>'+
 '<p>The bottom controls restart each example. These are local samples. No messages are sent. Your browser may reserve desktop shortcuts.</p><a href="review.html">See all frames</a></div>')
 $('[data-act=dismiss]',popup).onclick=()=>dialog.close()
}
window.addEventListener('keydown',shortcuts,true)
window.addEventListener('hashchange',setup)
setup()

