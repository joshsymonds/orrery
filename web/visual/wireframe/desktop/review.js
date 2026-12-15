const frames=[
 ['glass','See your desktop','Your wallpaper shows through both panes at 68% opacity. Text, host meters, and blueprint previews stay sharp.'],
 ['map','See the project field','The same work at the same opacity, with the field behind both panes. Its labels are hidden so they don’t compete with the transcript.'],
 ['mix','Choose each backdrop','Use Backdrop in the tab strip. Here the timeline sits over the field and the conversation over the desktop. Choose Solid on either side for a quiet surface.'],
 ['solo','Keep the field in reach','The exposed field stays interactive. Use Backdrop to change what shows through the conversation next to it.'],
 ['color','Color a tab','Right-click a tab and choose a color. These two Host fleet tabs share a conversation. Each has its own color, independent of the peach attention dot.'],
 ['title','Rename a conversation','Save a new title and watch both Host fleet tabs change. Choose “Label this tab only” if you only want to label one copy.'],
 ['today','Start in Inbox','Click a row to read it here. Ctrl-click or middle-click to open another tab behind it. Three Orrery conversations sit beside a Savecraft tab.'],
 ['new','Open another copy','Press + and search for Host fleet. “1 open” means another copy exists. A second copy gets a number. Choose “Label this tab only” to give it a local label.'],
 ['pin','Pin a favorite','Right-click Host fleet and choose Pin tab. Pinned tabs move to the left. Unpin a tab before closing it.'],
 ['closed','Recover a draft','Type a draft, close the tab with × or a middle-click, then choose Undo. The clock at the right also lists recently closed tabs. Closing a view leaves its session running.'],
 ['many','Find an open tab','Search for Release notes. Use the directory to distinguish Orrery from Savecraft. Picking a result takes you there without creating another copy.'],
 ['windows','Move between windows','Drag a tab onto the wallpaper or use Move to new window. Drag it back onto the other strip to combine the windows. Each window has its own pins.'],
 ['field','Pin the project field','The Magnum example starts with the Orrery field pinned. Ctrl-click a seal on the field to keep the map open while you investigate elsewhere.'],
 ['work','Keep a pair together','A design and its steering conversation share one tab. Close a pane to return to the field beside the other pane. Close the tab to put the whole pair away.']
]
for(const [i,[key,title,body]] of frames.entries()){
 const card=document.createElement('article')
 card.innerHTML='<a href="'+key+'.jpg"><img alt="'+title+' at desktop size" src="'+key+'.jpg"></a><h2><b>'+String(i+1).padStart(2,'0')+'</b>'+title+'<a href="index.html#'+key+'">Try it →</a></h2><p>'+body+'</p>'
 document.querySelector('section').append(card)
}
