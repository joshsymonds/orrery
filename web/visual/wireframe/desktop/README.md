# Orrery desktop tabs

A browser wireframe for the Linux shell. Open `index.html` through a server rooted at `web/visual`.
The tab strip lives outside the page. The Inbox is a facsimile with example conversations.
It stays independent of the live controller.

From this directory, run `python3 -m http.server 8000 --bind 127.0.0.1 --directory ../..`.
Open [the prototype](http://127.0.0.1:8000/wireframe/desktop/index.html).
Optionally add a local `wallpaper.jpg` here. The CSS has a gradient fallback.

## Try it

- Select an inbox row to read it in place. Ctrl-click or middle-click to open it in the background.
  The + button opens a new copy. The number finds an existing tab. Copies get stable numbers.
- Right-click any tab or use the three dots. Pinning reserves a position at the left of this window.
  Naming a tab affects only its label. Unpin before closing. Drag to reorder.
- Type a sample draft, close the tab and choose Undo. The clock restores older closures.
  These drafts live in memory. Closing the last tab shows a way to reopen it.
- Drop on the wallpaper for another window. With two windows open, drop on the other strip to transfer a tab.
  These are simulated windows inside the browser. The opacity slider changes only the background.

The controls at the bottom restart each example. A reload clears the study. Native keyboard handling, session
persistence after a restart and real compositor behavior would need testing in the desktop shell.

## Colors and titles

Try `#color` and `#title` for two copies of one conversation. Rename conversation updates the sample
session, while Label this tab only overrides a single tab. Clear that override to follow the session again.
Colors belong to tabs and travel with them when pinned, moved or reopened.
