# Orrery desktop tabs

A browser wireframe for the Linux shell. Open `index.html` through a server rooted at `web/visual`.
The tab strip lives outside the page. The Inbox is a facsimile with example conversations.
The Magnum panels load the existing Round 11 Alchemy prototype and its fixtures in a frame.
Both stay independent of the live controller. The frames use the same origin for navigation.

From this directory, run `python3 -m http.server 8000 --bind 127.0.0.1 --directory ../..`.
Open [the prototype](http://127.0.0.1:8000/wireframe/desktop/index.html).
Optionally add a local `wallpaper.jpg` here before rendering. The review uses Gnomon's configured
Wallhaven dpo38l. The CSS has a gradient fallback. Run `node capture.mjs` with the web dependencies
available to generate the eight stills for [the gallery](http://127.0.0.1:8000/wireframe/desktop/review.html).
Set CHROMIUM to the executable path if needed. Generated stills and wallpaper stay local.

## Try it

- Select an inbox row to read it in place. Ctrl-click or middle-click to open it in the background.
  The + button opens a new copy. The number finds an existing tab. Copies get stable numbers.
- Right-click any tab or use the three dots. Pinning reserves a position at the left of this window.
  Naming a tab affects only its label. Unpin before closing. Drag to reorder.
- Type a sample draft, close the tab and choose Undo. The clock restores older closures.
  These drafts live in memory. Closing the last tab shows a way to reopen it.
- Drop on the wallpaper for another window. With two windows open, drop on the other strip to transfer a tab.
  These are simulated windows inside the browser. The opacity slider changes only the background.
- In Magnum, Ctrl-click a field seal or piece to leave the field in view. A paired view belongs to one tab.
  The panel close controls belong to Magnum. The tab close button closes the pair.

The controls at the bottom restart each example. A reload clears the study. Native keyboard handling, session
persistence after a restart and real compositor behavior would need testing in the desktop shell.


## Backdrops and titles

Start with `#mix` to compare the field and desktop in a single paired view, `#map` and `#glass`
to see each across the whole window, or `#solo` for a conversation beside the interactive field.
The comparison starts at 68% opacity. The other examples start at 80%. The opacity slider affects
the study as a whole. Each tab has independent settings for its conversation and timeline.
The paired field background uses a second, inert instance of the field example with its labels hidden.
A native implementation could reuse a cached rendering of the field.

Try `#color` and `#title` for two copies of one conversation. Rename conversation updates the sample
session, while Label this tab only overrides a single tab. Clear that override to follow the session again.
The paired Work tab keeps the design title. Its conversation can be renamed from the pane header.
Colors belong to tabs and travel with them when pinned, moved or reopened.
