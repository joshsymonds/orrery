# First principles: the owner's reset (2026-12-01)

After round 10's map, cards and inbox, the owner stepped back. This brief overrides any earlier design direction that conflicts with it.

## His words

> Okay, I think there are a number of problems here, and we kind of just need to take a step back and bring this back to first principles.
>
> 1. Conversations on the left are good. The icons and epic view are both confusing and unnecessary -- I never look at epics in conversations in the inbox except to see epic status, which does not really have much to do with conversations. So, we need a better and new inbox view that is simpler and more beautiful that shows conversations.
>
> 2. What actually matters is difficult to see. What am I building? Why? Where? What is its status? What I wanted for this was a gamification layer that is simple to see and easy to understand. 3-5 sentences about what is being built, more details inside somehow in a way that makes sense (I like the idea of using diagrams rather than text to show things).
>
> 3. The table of "what will be true" is pure visual noise. No one is gonna read that. Even "a drawing" is visual noise since it is not sufficiently distinct from the things around it. Contracts must be bold and obvious and easy to read and understand.
>
> 4. The idea I had for a map or tech tree is totally unimplemented. What we have is kind of a weak-ass dag. I wasn't joking when I said we should gamify this -- I think it would improve it a lot. Geographical memory is totally a thing people use, and having nodes be geographically located will let me find where they are. SVG icons are a great start.
>
> I feel like there's actually a more radical idea about inbox and conversations that might be more map-based entirely. I want to see some creative and cool options here that are bold and stylish and not just trying to make a very confusing inbox work.

And earlier:
> it would be really convenient to, like, get some kind of generated icon for the work I'm doing as a big design, and then see little ... icons around it as work that are filling up and pumping back into the main icon … Then I could go to the top directory and see everything that's being worked on, and dismiss node groups that are done.

> The top level semantic for this is the project directory. [Work spanning directories is future work.]

## What every option must answer, at a glance

1. **What am I building?** Each piece of work has an identity: a name, a generated SVG icon, and 3–5 plain sentences.
2. **Why?** One sentence of purpose, in his terms.
3. **Where?** Its place in the project. Geography should mean something here: the part of the system it touches (web, engine, Android, hosts, nix…) and, where relevant, the machine it runs on. Positions are stable, so he learns where things are.
4. **What is its status?** Shown as a picture: progress that looks like progress. What waits on him is the one thing that calls out.
5. **What needs me?** Findable in one look, from anywhere.

## Principles

- **Conversations and work are separate concerns.** Conversations are how he talks. Work is what gets built. The inbox shows conversations, simply and beautifully, with no epic icons or epic trees inside it. Epic status lives in the work view. A conversation may link to the work it started, and the work to its conversation.
- **The gamification is real, not decoration.**
  - Geographic memory: stable positions in a space with meaning.
  - SVG icons.
  - Progress that fills, grows or builds.
  - Locked work that unlocks.
  - Landed work as an achievement.
  - Finished groups he can dismiss.

  It must stay simple to read; a game map is legible because its rules are few and consistent.
- **A contract is bold and obvious.**
  - Its face: a strong title, its icon, 3–5 sentences of what it builds and why, and one diagram.
  - Detail sits inside, as diagrams more than text.
  - No table of truths on the face.
  - A picture of the future must be unmistakably distinct from live UI and from its surroundings: a different ground, frame and treatment that no one could take for the real thing.
- **Bold and stylish is asked for.** The current design language (web/visual/system: tokens, Inter and Maple Mono) is the base, not a cage. Propose new tokens or treatments where the concept needs them, and say so.
- **Keep what the research settled, beneath the surface.**
  - Criteria are judged against what he accepted.
  - What waits on him is the one loud thing; building, retrying and fixing stay quiet.
  - Anything that takes something away is its own question.
  - An Ask shows the difference, then the choices as actions, then the recommendation last.

  The research corpus is in `contract-criteria/research/`, with `owner-and-contracts.md` and `recommendations.md`.

## What failed before (do not repeat)

- **Round 10's first attempt.** No one looked at it, a word count drove it, and its labels were cryptic shorthand.
- **Round 10's second attempt.** Readable, but it was a weak DAG of boxes, not a map. The truth table on the face is noise. "A drawing" in a dashed frame did not stand apart. It put epic trees in the conversation inbox.
- **Lists and boxes joined by lines** are not a map or a tech tree.

## Addendum (2026-12-01): conversations need a face

> Hm, interesting. 3 + 1 might be cool: that is, being able to "see" little panes of conversations in a 3D/2D way with something that anchors the conversation to something visual (the directed epics) while still making it obvious what it is. I find myself lost in the inbox on the left, and have been in tmux too, trying to find which of the faceless and fungible screens I was working on. I frequently relied on the SHAPE of text and my remembered geometry of the conversations to match them, if that makes sense?

"3 + 1" means the radical world (concept 3) combined with the orrery's bodies (concept 1). What this asks of every concept:

- **A conversation is never faceless.** It has an identity he can recognise without reading:
  - a visual anchor: the emblem of the work it directs, or its own mark when it directs none;
  - a stable place;
  - a glimpse of its actual shape: a live miniature of the pane, showing the silhouette of its text, code blocks, tool runs and recent turns. Think macOS Mission Control or Exposé, or a minimap.

  He matches conversations by the shape of their text and his memory of where they were. Design for that recognition.
- **Small panes of conversations, laid out in 2D or 3D space,** anchored to the visual of the work they direct, while it stays obvious what each one is.
- **Stable geometry.** A pane does not jump around when it updates. Order by place, not by recency.

## Correction (2026-12-01): identity through style, not screens

> I think we are taking the idea of showing the literal screens too far. My point was that visual iconography and style should make different epics and conversations obvious in terms of style differences.

A conversation's and an epic's face is its **icon and style**: a distinct generated glyph, colour and shape that make one obviously different from another, as in a game's tech tree, where every node is its own colourful icon. Live miniatures of transcript text are dropped.

## Direction (2026-12-01): star map + tech tree

> I hate the visual of Territory as a literal map. I like Orrery as a star map. Or... actually. A star map combined with a tech tree. Consider the tech tree from Space Rock Breaker [reference: /tmp/ref-srb/srb.png] Or other incremental games like that. … each project as a tech tree/dag. Diving into it you see nodes for various designs, with other bodies leading away. You can zoom in to see -- hmm. Maybe conversations are orbiting somewhere around this too? And we talk to a director to schedule epics and it loads them as dags, new trees that appear that we can work towards. I'm not sure...

From the reference:
- every node is a distinct colourful icon;
- state is the frame: done, available next, locked;
- edges run on a grid;
- detail appears on hover (title, one line, level x/y, progress bar);
- there is one obvious action.

## Direction (2026-12-01): alchemical, not high-tech

> Very interesting! I like console as well, but a couple things make no sense on it. The axis at the top or bottom make no sense. The star map makes no sense. This should be more gestural or symbolic, more alchemical almost. Think of the grid background of Opus Magnum.
>
> You can lay a design in the field around the center. When you do, it creates a conversation or your current conversation links to it so you can chat about it. (Not sure if directors are global here or ... what.) Epics grow out of the design and then pulse life back into it. So, instead of high tech orrery, think alchemical I guess.

- **Keep from the console:** its legibility, its top bar, its work card and its Ask.
- **Drop:** the sector axes and the star map.
- **The field:** an alchemical working surface around a centre, like Opus Magnum's hex grid.
- **Laying a design:** a design is laid in that field. Laying it creates a conversation about it, or links the current one.
- **Epics:** they grow out of the design, then pulse life back into it.
- **Identity:** symbolic and gestural, with sigils rather than tech icons.

> I think the center is the Orrery icon, and clicking it might do stuff in the future. Unsure. Sigil is still designed to look like something related to the contract or epic.

- **The centre** is the Orrery icon. Its action is undecided.
- **Sigils depict their subject** in the alchemical register. They are never abstract glyphs.

## Conversations in the field (2026-12-01)

> I feel sure they are somehow -- with the epics they are linked to descending from them, and some way for me to recognize which conversation in the field I want to return to. Color-coded, alchemical coding for an element or planet? Just like parking spaces in unrecognizable lots … Designs from director conversations, epics from them. We can have epics or designs in the field not attached to a conversation, or relink them if we need to. … a bunch of designs out there waiting to be plucked … Maybe they have a link to a conversation or maybe not. I can create a new conversation to chat about them or other designs/epics.

- **Conversations live in the field.** Each has a unique memorable code, an alchemical element or planet: a symbol plus a colour.
- **Lineage:** conversation → designs → epics.
- **Unattached work is fine,** and relinking is his gesture.
- **A new conversation** can be started about any design or epic.

## On the alchemical field (2026-12-02): build the UI/UX and animation layer

> Damn I quite like this! There's quite a bit we have to decide behaviorially -- like, how do you move conversations around and what does it do when you do so? Ditto for moving designs/epics around. The colors should be more unique, with probably glows or pulses to indicate stage with a stage "overlay" over them or under them.
>
> Epics definitely are kind of incomprehensible here. Also I wonder what would happen if there are a lot of epics attached to one design.
>
> So, this is a great starting point, and what we need to do is develop the UI/UX and animation layer on top of this. Fable should read how conversations go right now and imagine how a user would use this to do software development -- clicking on epics to open their descriptions on the left and the conversation on the right, clicking on the conversation which should give a mini-inbox-list on the left of just contracts/epics associated with it. Pressing X or escape to get back to the field. We'll probably need a short list of designs and conversations on the left or right or something.
>
> Ah, also -- metrics are per-host which are per-epic. That is, epics/designs/conversations run on hosts. Projects might be cross-host. So the metrics at the top don't make sense. The conversation creator at the top is also a bit inscrutable. I think it would work like: you click on empty space and can create a new conversation there and select a color/icon or just leave it random or a new design. Though I'm not sure how you can create a design and not be in a conversation so maybe that interaction makes no sense.

- **Base:** the alchemical field (round11/alchemy). He likes it.
- **Behaviour to decide and draw:**
  - moving conversations, designs and epics, and what each move means;
  - creating from empty space.
- **Colour:**
  - more unique colours;
  - stage shown by glows and pulses, as an overlay above or beneath each piece.
- **Epics:**
  - make them comprehensible;
  - handle a design with many epics.
- **Flows:**
  - an epic opens with its description on the left and its conversation on the right;
  - a conversation opens with a mini inbox of its contracts and epics on the left;
  - X or Esc returns to the field;
  - a short list of designs and conversations sits at one side.
- **Hosts:**
  - host metrics belong to what runs on a host, not to the top bar;
  - projects can span hosts.
- **The top bar's row of conversation seals** is inscrutable.
- **Creation:**
  - clicking empty field starts a new conversation there, with a chosen or random code;
  - a design comes from within a conversation.

> For files it made no sense since most file browsers are obvious I feel like, they contain their own structure. This is different: I liked my earlier parking garage analogy. Conversations at scale become punishingly same-y.

**Why the field works:** files carry their own structure in their paths and names. Conversations have none, and at scale they all look alike. A place, a code and a lineage give them the identity they lack. Judge every choice by whether it keeps conversations easy to tell apart with 30 or more of them.

## Next round (2026-12-02): depth, the reviewers' points, and a real phone

> Interesting. Let's try it, yeah. I guess most humans don't think of things in 3D space... even planets are all on the ecliptic and most orbital mechanics stuff too.
> Oh, and let's do where they agree as well as part of this round. For the enthusiast stuff -- accept on the field is smart. Oh, I really like all its suggestions honestly. For the cynic's problems, let's address the obvious usability problems. And let's also have either this Fable or another one, engineer a mobile view for this that works.

**Depth.** Place things on a plane, the ecliptic. Draw the plane as an object in space, tilted like an orrery's brass plate. Depth carries meaning, not position: an opened lineage rises off the plate, and many epics stack in tiers. The camera stays simple, with no free rotation. Evidence: Cockburn and McKenzie (CHI 2002) found that freedom to place in depth worsens spatial memory; Cockburn (2004) found perspective effects neutral.

**Adopt:**
- every enthusiast push (/tmp/review-enthusiast/REPORT.md);
- everything both reviewers agree on;
- the cynic's obvious usability problems (/tmp/review-cynic/REPORT.md).

**The phone** is engineered as its own view that works.

## Clusters (2026-12-02)

> Ooh, this is really good. This is really getting there. The phone stuff actually suggests some great new functionality we should take further.
>
> I think when we bring epics or conversations close to each other, the field should get a new Haiku-fed background tint and name. So, like, epics nearby to each other influence each other and create named clusters, which are just borders on the field indicating shared concepts.
>
> And a button to reorganize that suggests new concepts and clusters. And touching a cluster name lets you rename/recolor it -- and maybe you can add epics to it directly for the people who are really type A, not sure.

- **Clusters emerge from nearness.** Pieces placed near each other form a cluster: a soft tint and a border on the field, named by a model (Haiku) from what the pieces share. Clusters replace the hand-carved region words.
- **Reorganize suggests, it never moves.** A button asks a model to propose new concepts and clusters. The proposal shows as a preview (ghost places, new borders and names). He accepts it, or parts of it, with Undo. Places still never move on their own.
- **A cluster's name is his to change.** Touching it renames or recolours the cluster. Adding a piece directly to a cluster is an option for type-A use.
- **Take the phone's ideas further,** and bring the best of them to the desk:
  - the waits tray;
  - "since you last looked";
  - chips in the conversation header;
  - answering from the notification;
  - the peek sheet.

> The phone one was closer to what I'm imagining. Geometric borders and hex backgrounds changed.

- **Clusters follow the grid.** A cluster tints the hex cells its pieces reach, and its border runs along the hex grid's edges, as the phone draws it. The desk's smooth hulls are replaced.

## Words where they help (2026-12-02)

> Good, this is really getting there. Now, we need more space for titles in the inbox and the field -- and descriptions as well. Like, maybe 1-2 sentences of description and 5-7 words of titles. It's tough to just go by shapes after all.

- **Every conversation, design and epic has a title of 5–7 words and a description of 1–2 sentences.** They are written by a model from the piece's content, and kept current.
- **Titles are never truncated** in the list or on the field. Give them the room. The list widens, and the field gives each plate and seal a title block.
- **Descriptions show in the list, and on the field wherever zoom allows.** At whole-field zoom, titles stay and descriptions step aside.
- **Shapes and codes still matter,** but words carry identity alongside them.

## Answers (2026-12-03)

- **Acceptance starts everything.** "If I say we should execute the contracts we execute them. If I accept something I didn't intend that's a problem in contract presentation, not acceptance." No part waits behind its own notch after acceptance. Whatever takes something away is made unmistakable in the proposal, before he accepts.
- **A ready proposal belongs in the inbox,** as part of what he needs to see: a calm "ready to begin" row, never the emergency look.
- **Tying moves steering too,** with a confirmation and Undo.
- **The phone's notices screen goes.** The tray and "since you last looked" replace it.
- **A far-off tie splits the design from its old cluster.**
- **Left to the designers:**
  - no moving epics between designs;
  - cluster names survive membership changes;
  - "Add a piece" stays;
  - an edited title sticks;
  - no "yes to all";
  - the widget opens the Ask and doesn't answer it;
  - a "takes away" question isn't answered from the shade;
  - nearness is judged in use.

## Correction (2026-12-03): no "takes something away" category

> I feel like we're overindexing on "taking something away." It just isn't useful, if I asked for it I want it. The problem is in contract creation/specification being too wordy and too easy to miss important things.

- **Drop the category.** No notches, no red marks, no special questions for what takes something away. A proposal shows its parts as proposed, and accepting starts them.
- **The fix lives in the contract itself:** short, clear and picture-first, so nothing important is easy to miss. The proposal on the field and its card must make what will be built obvious at a glance: the picture of the future, a few plain criteria, and any real decision.

## Iteration (2026-12-03): help on demand, real words, creation, trails, pane widths

> 1. Copy is tightened but the legend persists for whatever reason. It is dead space as soon as someone knows what it is, so it should be invocable from a button or something like that. A question mark in the title bar or something that's context-sensitive per page maybe? Or I mean most IDEs don't have that and you just have to know keystrokes … though this is gamified, it is ultimately an IDE.
> 2. It is not possible to create a contract or epic, even gesturally, without a title and a description. And each conversation should have a description. These should be visible when clicked on or when zoomed in far enough. Or wait, is "Know before you start a big batch" supposed to be a description? If so yikes.
> 3. "Sulphur shapes it. It stays where you put it." What does verbiage like this add or signify to the user? When clicking on the field it should draw a dotted potential line to the nearest conversation and say something like, "Ask Sulfur for a design here" or "Start a new conversation here" with the option to select color and symbol at that moment.
> 4. There should be more obvious trails (a la the current Star Trek UI/UX) from designs or conversations to their panes, so the relationship is obvious. Some kind of translucent channel that animates in and out and makes the relationship very obvious.
> 5. If ONLY the conversation or ONLY the epic is open, they should take 2/3 of the field. If both are open, we get 1/3 epic/contract, 1/3 field, 1/3 conversation.
>
> We probably need a pass at what contracts and epics look like once we get the field UI/UX right.

- **It's an IDE.** No persistent legend or key bar. Help comes from a "?" (key and title-bar button) that is context-sensitive to the screen.
- **Every contract, epic and conversation has a real title and description.** Creation can't complete without them. A description is a plain sentence saying what it is and why, never a tagline.
- **No narration.** Cut copy that tells him what he already sees.
- **Clicking empty field offers two things:** a dotted line to the nearest conversation with "Ask Sulphur for a design here", or "Start a new conversation here" with colour and symbol chosen on the spot.
- **Trails:** a translucent, animated channel joins a piece on the field to its open pane.
- **Panes:** one pane open takes 2/3 of the width; both open split it into thirds.
- **Next:** a pass on how contracts and epics look, once the field's interaction is right.

## Iteration (2026-12-03): beams, highlighting, the linked pane, 2/3 layout

> 1. When a design or conversation is selected, the beam should always be visible even when it's moved offscreen, with the icon staying visible even then as an arrow indicating where it is on the field.
> 2. When a conversation or design is selected, all connected epics and conversations should highlight. Right now it's not necessarily clear what conversation is driving what design and vice versa, which are among the most important things to know for this.
> 3. Similarly, the attached conversation for a design and vice versa should appear either more prominently at the top or as a button you can hit on the side that opens it in the opposing pane.
> 4. The 2/3 view is wrong. The header is on the left and the conversation on the right, when the header should be at the top and the conversation underneath it.

- **The beam never disappears.** When its piece is off screen, the beam runs to the field's edge, and the piece's icon sits there as an arrow pointing toward it.
- **Selecting highlights the lineage.** All connected conversations, designs and epics light up, and everything else recedes.
- **The linked counterpart is prominent.** A design's conversation (or a conversation's designs) sits at the top of the pane, with one press opening it in the other pane.
- **A 2/3 pane stacks vertically.** Header on top, content underneath, never side by side.

## The conversation pane (2026-12-03)

> This is still on the right track. A+.
> So, now, header conversation stuff. Needs a focused redesign to make it look more lively. Also the header is missing components from the current header: it uses load, which is wrong, and doesn't include all elements properly. Coloring is wrong and boring.
> Usage underneath should look like a better and more focused usage header. It should look similar to the usage header we had on a previous design, another line under the machine usage that looks similar but different.
> The summary and title don't appear sufficiently different from the conversation.
> I don't understand why in the conversation box at the bottom it has the epic name.
> Let's actually fill in the conversations with conversation, including code blocks and results, as current conversations appear. I want to make sure they look good in the new flow and look like-to-like with what I have right now, just moved into the new design language seamlessly.

- **The conversation header is redesigned:** lively, with every element of today's head. The machine band shows cpu, memory, disk and net, never "load", coloured as the current client colours its meters.
- **Under the machine band sits the account band,** round 9's sibling line: similar, but different.
- **Header and transcript look clearly different.**
- **No stray work chip in the composer.**
- **Real transcripts** (prose, code blocks, tool runs and results), like for like with today's client, in the new language.

## No top bar; a corner HUD; header collapse (2026-12-03)

> I think usage/spend is just wrong to track in the upper bar. And agreed about scrolling, it collapses automatically and you can touch it to unfurl it. Or click. … So what goes in the upper bar? Or does most of it disappear into transparency …? → "Agreed, let's try it."

- **There is no top bar.** Controls float in the field's own corners, which stay visible whatever panes are open, on a translucent backing.
- **Top-left: the project card,** which is also the switcher. It shows the minimap, the directory name and a one-line description, with "Building now" folding out beneath. Opened, it shows one card per project (minimap, name, path, description, counts) and the directory's account.
- **Top-right: Reorganize.**
- **Bottom-left: Find** (a small button with `/`) **and "?"**.
- **Needs you** has no permanent slot. It appears as a peach band across the top of the field only while it's real.
- **Usage and spend leave the top level.** Each conversation's account band carries them.
- **The conversation header collapses on scroll or typing,** and stays collapsed until he clicks or taps it to unfurl. It never re-expands by itself. The row keeps the seal, code, state, title, context %, a "steers N" chip with the match mark, Find, More and close, plus a chip when a meter or the context goes red. The phone opens collapsed; a tap pulls the full header down as a sheet.
