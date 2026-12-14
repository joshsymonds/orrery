// Personal choices belong to a tab. Conversation titles belong to the sample session.
const palette={None:'',Rose:'#fb8caa',Amber:'#ffbd72',Mint:'#64dcb6',Sky:'#79b9ff',Iris:'#bb98ff',Pink:'#ee8adc'}
const titles=new Map()
const modes=['Field','Desktop','Solid']
const session=p=>p.kind==='chat'?p.key:p.source?.match(/(?:^|[+/])conv:([^+]+)/)?.[1]
const conversation=p=>['conversation','chat'].includes(p.kind)
const sharedTitle=p=>(conversation(p)&&titles.get(session(p)))||p.title
const hasPanes=p=>['conversation','work','design'].includes(p.kind)
function recolor(t,el){
 if(!t.color)return
 el.style.setProperty('--accent',t.color)
 el.classList.add('tinted')
}
function colorChoices(w,t){
 const colors=document.createElement('div')
 colors.className='colors'
 colors.innerHTML='<small>Tab color</small><div>'+Object.entries(palette).map(([name,color])=>
   '<button aria-label="'+name+'" title="'+name+'" aria-pressed="'+(color===t.color)+'" style="--swatch:'+(color||'transparent')+'">'+
   (color===t.color?icon('check'):color?'':icon('close'))+'</button>').join('')+'</div>'
 popup.prepend(colors)
 for(const b of colors.querySelectorAll('button'))b.onclick=()=>{
  t.color=palette[b.title];strip(w);dialog.close()
 }
}
function rename(w,t,shared=false){
 const p=t.p, key=session(p)
 const heading=shared?'Rename conversation':'Label this tab only'
 const hint=shared?'Updates the conversation and every tab that follows its title.':
 'Only this tab changes. Clear the label to follow the original title.'
 openDialog('picker','<div class="dialoghead"><h2>'+heading+'</h2>'+btn('dismiss','Dismiss','close')+'</div>'+
  '<form><label class="query">'+icon('pencil')+'<input aria-label="'+(shared?'Conversation title':'Tab name')+'" autofocus placeholder="'+txt(sharedTitle(p))+'"></label>'+
  '<div class="hint">'+hint+'</div><div class="confirm"><button type="button">Cancel</button><button>Save name</button></div></form>')
 $('[data-act=dismiss]',popup).onclick=$('.confirm button',popup).onclick=()=>dialog.close()
 const input=$('input',popup)
 input.value=shared?sharedTitle(p):t.alias||'';input.focus();input.select()
 input.oninput=()=>input.setCustomValidity('')
 $('form',popup).onsubmit=e=>{
  e.preventDefault()
  const value=input.value.trim()
  if(shared&&!value){input.setCustomValidity('Enter a conversation title.');input.reportValidity();return}
  dialog.close()
  if(!shared){t.alias=value;strip(w);return}
  titles.set(key,value)
  for(const win of wins){
   for(const tab of win.tabs)refreshTitle(tab)
   strip(win)
  }
 }
}
function refreshTitle(t){
 if(!t.view)return
 for(const el of t.view.querySelectorAll('[data-title]')){
  const title=sharedTitle(info(el.dataset.title))
  el.textContent=title
  if(el.closest('.row')){
   const add=$('[data-act=another]',el.closest('.row'))
   add.title='Open '+title+' in a new tab';add.setAttribute('aria-label',add.title)
  }
 }
 t.updateHeading?.()
}
function backdropMenu(w,t,anchor){
 const panes=t.p.kind==='work'?['timeline','conversation']:[t.p.kind==='conversation'?'conversation':'timeline']
 const controls=panes.map(key=>
  '<section><b>'+key[0].toUpperCase()+key.slice(1)+'</b><div>'+modes.map(mode=>
  '<button data-pane="'+key+'" aria-pressed="'+(t[key]===mode)+'">'+mode+'</button>').join('')+'</div></section>').join('')
 openDialog('context surfaces','<div><strong>Tab backdrop</strong>'+btn('dismiss','Done','close')+'</div>'+controls+
  '<p>Applies to this tab. Adjust transparency with the opacity slider below.</p>',anchor)
 $('[data-act=dismiss]',popup).onclick=()=>dialog.close()
 for(const b of popup.querySelectorAll('[data-pane]'))b.onclick=()=>{
  t[b.dataset.pane]=b.textContent
  for(const item of b.parentElement.children)item.setAttribute('aria-pressed',item===b)
  t.paint?.()
 }
}
// The reference moves its one live field into a thumbnail in paired Work.
// Draw a quiet copy behind the pair. The exposed field in a single-pane view stays interactive.
function mountBackdrop(t,doc){
 const app=$('#app',doc), left=$('.left',app),right=$('.right',app)
 const skin=doc.createElement('style')
 skin.textContent=`
 :root{color-scheme:dark}
 html,body,.app,.right,.talk,.pane.work>.bps>.bov{background:transparent}
 .app>.stage{background:var(--a-void);clip-path:inset(0 var(--r) 0 var(--l))}
 .app.work>.stage{display:none}
 .underlay{position:absolute;inset:0;width:100%;height:100%;pointer-events:none;border:0;
  clip-path:inset(0 var(--cut-r) 0 var(--cut-l));filter:blur(1.6px) saturate(1.4)}
 .pane.work{background-color:var(--slate);background-image:none}
 .talk{background:var(--paper)}
 .chead{background:linear-gradient(color-mix(in srgb,var(--h) 10%,#0c0e1685),#0c0e162e 100px)}
 .talk .tt h3{overflow-wrap:anywhere}
 .app:not(.work)>.right,.app:not(.work)>.left>.pane.work{backdrop-filter:blur(3px)}
 .app.full>.left{clip-path:inset(0 var(--cover) 0 0)}
 `
 doc.head.append(skin)
 let field
 const set=(name,value)=>app.style.setProperty('--'+name,value)
 function paint(){
  const r=right.classList.contains('shut')?0:right.offsetWidth
  const cover=app.classList.contains('full')?r:0
  set('cover',cover+'px')
  const l=left.classList.contains('shut')?0:left.offsetWidth-cover
  const paired=app.classList.contains('work')
  const onLeft=l&&t.timeline==='Field',onRight=r&&t.conversation==='Field'
  const solid=key=>t[key]==='Solid'
  const alpha=Number($('.glass input').value)/100
  set('l',onLeft?'0px':l+'px');set('r',onRight?'0px':r+'px')
  set('cut-l',onLeft?'0px':l+'px');set('cut-r',onRight?'0px':r+'px')
  // The desktop already has the window tint. Apply it once to the field, too.
  set('slate','rgb(11 13 21 / '+(solid('timeline')?1:onLeft?alpha:0.08)+')')
  set('paper','rgb(13 14 26 / '+(solid('conversation')?1:onRight?alpha:0)+')')
  if(!paired||(!onLeft&&!onRight)){
   field?.remove();field=null;return
  }
  if(field)return
  field=doc.createElement('iframe')
  field.className='underlay';field.inert=true;field.setAttribute('aria-hidden','true')
  field.src='index.html?still#'+(t.p.source.match(/^p:[^/]+\//)?.[0]||'')+'field'
  field.onload=()=>{
   const sheet=doc.createElement('style')
   sheet.textContent='.over,.names,.trails{display:none}'
   field?.contentDocument?.head.append(sheet)
  }
  app.prepend(field)
 }
 t.paint=paint
 const resize=new ResizeObserver(paint)
 for(const el of [left,right])resize.observe(el)
 const observer=new MutationObserver(paint)
 for(const el of [app,left,right])observer.observe(el,{attributes:true,attributeFilter:['class']})
 doc.defaultView.addEventListener('pagehide',()=>{observer.disconnect();resize.disconnect()})
 paint()
}
