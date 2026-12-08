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

## Contracts as blueprints (2026-12-03)

> Huh, ghosts is a FANTASTIC idea. Bonus points if the contract has a ghost of what was there, and then gradually fills in with what was accomplished color-coded by epic to the greatest extent we can do so. There can be multiple blueprints that gradually fill in. Sort of what shapez 2 does: when you create ghost structures, it still shows you the correct output at the end (that is the final shape that will be generated from the pipeline). This is kind of that idea almost in-opposite? Like, it shows you the final blueprint, shows you the current shape, and each epic shows what changes on the actual blueprint as it arrives.

Earlier, on contract formation: "I love how visual and game-y this is and that's what I want for contracts too. Four paragraphs of text or tables about what I want and what I don't want are unhelpful. I think I want visuals. Like, 'This is what it looks like now,' 'This is what it will look like when done…' With an ability for the model to attach its own wireframes like we're doing here for me to iterate on it with. And not just wireframes, but TUIs, code responses, diagrams with communication contracts… And examples of what won't be built…"

**A contract is a set of blueprints.** Each blueprint is a before ghost (what was there), the target blueprint (what will be), and the current shape, which fills in as epics land, coloured by the epic that changed it. The model attaches artifacts of any kind and iterates them with him: wireframes, TUI captures, CLI and API output, sequence diagrams. What won't be built is drawn as a red-hatched ghost. Criteria are pins on the artifacts.

**Layout:** an epic opens below its design, with the design condensed to a header.

## Preservation (2026-12-03)

> If it isn't on the contract or a behavior I didn't specify, it should be preserved. Contracts should be exclusive to what they produce, with side-effects well-enumerated as other blueprints and understood.

- **Everything the contract doesn't target is preserved.** Every captured shape, measure and scenario outside the contract's targets must read the same at the tip as at the base. This is a frame condition (Dafny's `modifies`) checked over captures, and a characterization test (Feathers) applied to everything captured.
- **Side effects are their own blueprints.** Any change outside the main targets is enumerated as its own blueprint, with a before ghost and a target, so he sees and accepts it.
- **An unlisted change is a defect.** A diff outside every target is mechanical, needs no judge, and is reported as "changed outside the contract".
- **Preservation reaches only what is captured.** Uncaptured areas are drawn as "not preserved by any capture".
- **Blueprints replace the contract's face and its proof.** A thin record stays underneath: decisions, start order, and constraints on how the work is done that no capture shows.

## Layouts: field, one pane, matched work mode (2026-12-03)

> The 1/3 contract/epic look is not great. I wonder if the only way to see a contract/epic is at 2/3 … I actually wonder if it's just not worth seeing the field anyway… how does having two "disagreeing" panes open now work? I think maybe it just doesn't. → "Yes, let's do it."

Three layouts only:
1. **The field.**
2. **One pane plus the field:** a pane at two thirds and the field at one third.
3. **Work mode:** a piece and its own steering conversation, 60/40 with a draggable divider. No field. A corner minimap lights the lineage and returns to the field on click or Esc. The needs-you band stays across the top.

Rules:
- **No unmatched pair.** Opening a piece the open conversation doesn't steer switches the pair to that piece and its own conversation, or to the piece alone with the field if nothing steers it. Opening a conversation that doesn't steer the open piece closes the piece.
- **Every switch leaves a toast with Undo.**
- **Gone:** the matching state, "Open X instead", the beams and the bridge in work mode.
- **A piece named in another conversation's transcript** gets a peek card from its chip.

## Blueprints as a timeline (2026-12-03)

> This is looking really good. … I think we need to change how blueprints appear. The blue elements are very close together in hue and tough to see. I also want to see what contracts would look like for: Designing a new planet in Common Frame, ~/Personal/commonframe; Improve FPS of flying in Common Frame; Fixing a security flaw that allows ATO in Savecraft (fictional, don't worry); A purely backend contract change. In general I think we need to liven up the blueprint area itself, make it more obvious what it shows and how we're trying to get there. I envision a timeline actually: Now at the start, Goal at the end, with each epic or time moment adding something to it that we can pan through almost.

- **A blueprint is a timeline.** Now sits at the start and the Goal at the end. Each landing in between adds its piece, and he can pan or scrub through it.
- **Colour:** the ghost, the blueprint and the current layers must be far apart in hue and value, not three nearby blues.
- **Four more cases to draw:**
  - a new planet in Common Frame (creative and content work);
  - flight FPS in Common Frame (a measure);
  - an account-takeover flaw in Savecraft (a scenario; fictional);
  - a purely backend change.

> I don't see the new contracts on the field, where are they?

- **Each project's work lives in that project's field.** Common Frame's and Savecraft's designs go in their own fields, reached through the project switcher. Switching projects must be drawn and working.

## Blueprint rules (2026-12-04)

Questions he asked of the design: the squares inside the steps; epics listed apart from the blueprint steps; "Landed · nothing here" everywhere; when each step landed and what it did; pin "1" sitting rightmost; the parts list underneath; "held as it is".

> I would invert rule 3. All epics should appear in the blueprint, even purely structural epics. Every epic creates or adds something, and interface-only epics, scaling epics, and so on need ways to appear on the blueprint and be legible to the human. Remember that we can and maybe should create multiple blueprints per compact.
> Also it seems like "held as it is" applies to literally everything else? … The implication of the contract is that nothing not specified in the contract changes.

- **Every epic appears on the blueprint.** Every epic adds something visible, including structural, interface-only and scaling epics. If an epic's contribution isn't visible on any sheet, the contract is missing a sheet. Add one; contracts may have many.
- **Epics are the steps of the blueprint timeline.** There's no separate parts list. Each step says when it landed and what it did. Turning a diff into that account is a new role (the orchestrator, or a step after each landing).
- **No capture pips.**
- **Strict drawing rules.**
  - Pins in reading order.
  - Fixed places for title, legend and timeline.
  - A cap on pins per sheet, with more meaning a new sheet.
  - A minimum text size.
  - Colour rules.
  - What a model may draw.
- **No standing "held as it is" list.** Nothing outside the contract changes; that's the default. Show only a "changed outside the contract" alert when it happens. What no capture checks is detail, one press down.

> These limits seem arbitrary or hard to understand, and difficult to enforce. And sometimes meaningless. Do we have any guarantee these numbers correlate with readability? Or that enforcing something like "no screenshots" would actually help us? The contract is being designed by an LLM, right? It should have "straightforward readability" and "good contrasting color use in-theme with Orrery" as rules it judges against, with an easy way to screenshot and view the epic visually. I don't care what is shown as long as it can turn into a blueprint ghost and be advanced epic-by-epic.

- **No numeric caps and no bans on kinds of content.**
- **Two judged criteria:** straightforward readability, and good contrasting colour in Orrery's theme. The drafting model renders the sheet, screenshots it, looks at it, and revises until it passes.
- **One hard requirement:** whatever is drawn can become a ghost that is advanced epic by epic. Regions have stable keys a capture can name, and every epic changes something visible on some sheet.

> The legend is once again duplicative since all of this is mostly labeled anyway. … do we need a permanent legend? If so it should be under `?` and we should provide the design language to keep epic diagrams consistent. The relationship between different blueprints and the blueprint window is entirely unclear. Also this is probably the wrong UX for it. Blueprints are INCREDIBLY important: they record both how the epic has gone and what we plan to do. We have to somehow show more about what blueprints are done and which are upcoming, and a timeline of work through the design. Also using the arrow keys on individual blueprints, each step is two clicks long.

- **No legend on the sheets.** The blueprint design language lives under `?`. It's the same reference the drafting model follows.
- **Blueprints are the design's record and its plan.** Show across all sheets what is done and what is upcoming, on one timeline through the whole design. Option A is a master timeline with storyboard rows per blueprint; option B is the designer's alternative.
- **One key press is one step.**

## The blueprint overview, settled direction (2026-12-04)

Option A, the grid, chosen and reworked. Option B is dropped.

> something both designs imply is sequential epics: but we know that we want to design interfaces first and then land epics as they can, and that epics might arrive out of sequence. → "Makes sense." [to: past = time order, now = everything in flight, future = dependency layers]
> the fact that all blueprints seem to move together is confusing -- they don't, yet paging left and right shows them all together. Also the individual blueprints don't seem to change all that much so it's tough to get a feeling of what they're showing or why. Finally, clicking into one, the screen is totally different -- it doesn't feel like a highlight or a deep dive, it feels like a complete redraw or redesign.

- **Time:**
  - The past is landings in time order, and out-of-plan order is fine.
  - "Now" is one column holding every epic in flight.
  - The future is dependency layers (next, then after) joined by "starts after" lines.
  - An epic's number and colour are fixed at acceptance.
  - The interface epic is drawn as a skeleton: outlines go solid, unfilled.
- **Rows are tracks.** A station appears only where an epic changes that sheet; elsewhere the line passes through. Paging lights only that column's stations.
- **A station shows the change itself:** a close-up of the changed region, with its sentence.
- **Opening a blueprint grows its row in place.** The track becomes the sheet's timeline, other rows fold to thin lines, and the drawing opens beneath. Esc folds it back.

> 1. … "4 epics * 5 blueprints" -- who asked and who cares. "each station's sentence..." ditto. 2. Not started, drawn only -- these are bad too. Are these intended to be progress bars? If so why not use the row itself as a progress bar -- or wait, isn't it one already basically? 3. How would this look with 20 steps? … 4. How would this look with 10 blueprints? How do we keep it legible?

- **No meta-verbiage,** ever: nothing that describes the UI or the system instead of the work.
- **The track is the progress bar.** No separate bar or status words.
- **Twenty steps:** past and far-future columns fold into dated groups by distance from now.
- **Ten blueprints:** only the selected column shows close-ups, other stations are dots, idle tracks fold thin, and tracks are ordered moving, then upcoming, then done.

## Overview polish (2026-12-04)

> "The goal — not yet reached" is stupid. Both the beginning and end need to be called out better and be more obviously clickable. All steps should have shadows on the way, with the goal obvious, so we know what is currently building, what is built, and where we are going.
> This still has "named: The conversation's..." on the bottom. Who is that for and why does it deserve to be on every screen?
> Drilling into an epic gives a disjoint left-golden-glow indentation. We should have a better way of showing this.
> "Not judged yet" is a super unhelpful status for epics. … each and every line we add to this is A) not repetitive, B) reveals the maximum amount of information possible (especially relative to other events or sequences), and C) is not repetitive.
> "Landed" "Landed" "Landed (HERE)" are not useful status messages and not a good indication of what has been accomplished or why.
> I like the collapsing behavior but it should also just turn into a longer window that the user can mousewheel or arrow through, and it should be obvious what waits on either side with maybe little bubbles indicating stuff that's further down.

- **Today and the Goal are big, clickable endpoints.** The Goal is the largest and most obvious. Every step casts a shadow of what it will add, so built, building and to-come all show along the way.
- **"Named: …" goes** into the rename tooltip.
- **Drilling into an epic grows its column in place,** with the same move as opening a track. No gold left-glow indentation.
- **State lives in the marks; words carry only what the marks can't.**
  - No "Landed".
  - Each step says what it accomplished, relative to its neighbours.
  - "Not judged yet" becomes when it will be judged, or what blocks it.
  - Every line is non-repetitive and maximally informative.
- **The timeline scrolls as a long window** (mousewheel and arrows). Bubbles at each edge show what waits beyond. Collapsing groups stays.

> "2 of 9 pins" — where did this come from and why and what does it mean? More label cruft. … I agree this is too small. Why are we constraining it to the size it is? Let's keep the current design which looks good but imagine giving it more space.

- **No counts as labels.** The marks carry it, and a failure names itself.
- **The epics-and-blueprints overview takes the whole window when opened.** In work mode the conversation is a narrow strip. Esc returns.

> "Full" view is good, but this window still has a ton of dead space … if the most important thing on this pane is the blueprint, why isn't it 100% of the space, with the title and conversation on the blueprint itself, and maybe a separate button to show the contract as a modal?

- **The full view is a canvas: the blueprint at 100%.** Rows stretch to fill the window.
- **The title and the conversation float on it** as HUD elements. The conversation is a collapsible panel.
- **"The contract"** (the written record) opens as a modal.

> No, not the full view canvas. The 2/3 view too.

- **The design and epic pane is a blueprint canvas in every layout** (2/3 beside the field, work mode and full). The title floats, the contract opens as a modal, and nothing stacks above the blueprint.

## Containment, title, colour; shortcuts (2026-12-05)

> I'm fine keeping the full view, but the default should be the 2/3 view. I also think the color/styles here are not as good as they could be and there's too little differentiation now that shows that this is a thing on the field. So the containing item should be more obvious. I think the title in the upper left should move or be more obvious too … I want to get rid of most keyboard shortcuts, they are kind of surprising … I find myself trying to type in chat boxes and instead triggering annoying keyboard shortcuts. → "Yeah, let's try it."

- **The 2/3 view is the default;** the full view stays.
- **Try this:**
  - The pane is a different material (blueprint paper).
  - The design's segmented epic ring is the pane's frame.
  - The pane unfolds from the plate.
  - The title is a tab on the field-facing edge, where the beam lands.
  - Three colour directions, compared side by side.
- **Keyboard:** Esc everywhere, plus arrows only while the timeline has focus. No key fires while a text field is focused. Everything else is a click.

## The field's pieces, settled (2026-12-05)

> 1. … Epics should always be drawn, with their symbol and color noticeable. If they grow too small their hexes can grow artificially bigger. 2. Good, the computation is right. And yes about ordering around epics. 3. When zoomed out or zoomed in, the "area" for each design should still appear and be labeled for geographic memory. 4. I'm still fine with designs being circles that sit among raised hexes. Those hexes can have a "pop" color compared to the area background color, but otherwise should be identical. Similarly, the pipes connecting designs and epics should be adjacent to the area color. (Or maybe not, that might be confusing…) Individual epics and designs should both indicate their progress on the field in a standardized way, maybe a closing circle? And indicate when they are being worked on, perhaps a pulse effect of some sort? … let's just do this all on dark slate refined.

- **Epics are always drawn,** with symbol and colour noticeable. They have a minimum on-screen size and scale up when small.
- **Independent epics are arrayed around the plate;** dependents extend outward from what they start after.
- **Each design has a labelled area,** visible at every zoom.
- **Designs are circles among raised hexes.** The hexes take a "pop" colour against the area's ground. Pipes are neutral (not area-coloured, to avoid a fourth colour meaning).
- **Progress:** one standard closing circle on both designs and epics. Being worked on is shown by a pulse tied to real activity, so a stall goes still.
- **The pane's paper is dark slate, refined;** the other two papers are dropped.

> dragging conversations should work. It shouldn't drag the whole field-area, which should be possible only from the title of the field-area. (Accounts & Spend, for example, should appear draggable so you can pick up and drag everything in it.)

- **Dragging a seal moves that conversation and its lineage.**
- **A cluster or area moves only by dragging its title,** which looks grabbable.
- **Dragging empty space pans the field.**

## Near-final round (2026-12-05/06)

Agreed: "Agreed, let's do it."
- **Areas keep a constant colour and opacity** when something is selected. Only pieces and labels outside the lineage dim.
- **One title block, moving with the layout.**
  - Beside the field, it's the tab on the field-facing edge, level with the plate, with the beam landing on it. It carries the sigil with its closing circle, the state, the title, the steering chip, "Whole window" and close.
  - In work mode and the full view it docks in the corner, carrying a live crop of the field around its plate (drawn by the field's own code). The crop is the way back to the field. The track-names column widens to fit.
  - Play, the step arrows and the old controls corner go.
- **"Today" becomes "Start · ‹date›",** fixed at the capture before the first epic. No magnifier; the column is clickable.
- **The Goal** is in the same type as the other column heads, at normal size. The dashed pillar carries the emphasis. No magnifier; the column is clickable.
- **The Machines and Spend lenses apply to every piece.** An epic shows where it runs or ran, and its own cost (tokens or dollars). A design shows the split or sum. A conversation shows its host. The overview nodes take the same labels.
- **Progress traces each shape's own outline** (a hexagon for epics, a circle for designs), in the epic's own colour over a dim track.
- **The knot sits on its cord,** where the plate's rendered rim crosses the curve, recomputed each frame. The cord runs into the plate. Untying moves to the menu. The machine letter shows only with the Machines lens.

> 1. It still seems like I cannot move a conversation by itself, it moves all its designs/epics too. That's wrong. 2. The cord from a conversation to a design still passes underneath the hex on Firefox. … it should pass over the top. 3. Yeah, don't love the empty space. Not sure what to put there though. 4. The epic ring being multicolored is confusing. Progress across epics and designs should be a consistent color.

- **Dragging a seal moves the conversation alone.** Its designs and epics stay put, and its cords stretch to follow. (This overrides the earlier "carries its lineage" rule.)
- **Cords draw over the plate's hexes** in every browser, Firefox included.
- **The overview's empty top-left corner** holds where the design stands: now, next, and what would bring it to him. To be judged by eye.
- **Progress is one consistent colour** on every epic and design.

## Build plan: the owner's calls (2026-12-07)

1. **Unfreeze `docs/designs.md` and `docs/contract.md`.** Agreed.
2. **Undo** applies to arrangement only: moves, ties, renames, cluster changes, pane switches. There is no undo for engine actions ("this makes no sense"). Those preview what they will start before the press, and are final.
3. **Today's acceptance refusals** become reasons shown at the foot of "Let's begin". Agreed.
4. > Held is a bad idea for a name, and this sequencing of work is overall wrong. The epic should be accomplished after it has been released and verified. So, we verify after release automatically and then log evidence it is working properly.

   An epic is accomplished only once it is released **and verified**. Verification runs automatically after release, against the running system, and logs its evidence. There is no "held" state and no separate live tier: post-release verification is the epic's own last step.
5. **Round 8 is done; round 9's client epics were never created.** The client-inbox epics change client-server communication and Magnum builds on them: "Yes, we let them run. The epics have no overlap with Magnum, they simply change backend behavior of the engine."
6. **Calibration loops until the judge works.** "We calibrate until it works."
7. **Fewer, larger epics.** "Wow, this is a lot of contracts." The engine has no file ownership between epics, so the build is cut into one epic per part he would recognise rather than one per directory.
8. **Phone notifications keep both.** The phone pushes for what needs him, and also, as today, when a conversation waits on him or finishes, with a reply from the notification. "Both is fine."
