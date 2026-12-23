// Personal choices belong to a tab. Conversation titles belong to the sample session.
const palette={None:'',Rose:'#fb8caa',Amber:'#ffbd72',Mint:'#64dcb6',Sky:'#79b9ff',Iris:'#bb98ff',Pink:'#ee8adc'}
const titles=new Map()
const conversation=p=>p.kind==='chat'
const sharedTitle=p=>(conversation(p)&&titles.get(p.key))||p.title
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
 const p=t.p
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
  titles.set(p.key,value)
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
}
