# The owner and contracts: what we know (2026-11-30)

Read this before designing any contract or epic surface. It joins three sources:
- what he said in the conversation that started this work;
- what his record shows: 96 contracts and 12 transcripts, 20–30 Nov;
- why round 10's first attempts failed.

---

## In his words (2026-11-30)

**On contracts**
- "What I want instead of long, wordy contracts (which are helpful sometimes, but to be candid I do not read them as much as I could) is firm acceptance criteria. Like: 'this is what the result will look like and what will be true when it's done, and how you know.'"
- "I typically skip level of care and even what I don't want honestly, because most of the contract is very wordy and sometimes doesn't affect the overall outcome very much."
- "The epics themselves and their status updates are INCREDIBLY dense. It is difficult to read and understand a full epic and what it is purporting to do at times."
- "It might not just be drawings. What if I am working on a workflow scheduler for Orrery, where epics can go to other machines? There is no or almost no UI outcome for that. How do we determine what ships and what doesn't, and make it visually interesting instead of overwhelming?"
- "A lot of the contract language we did I took from army/military front-pages, whose design I think I copied directly."

**On the redesign**
- "a new view of Contracts and Epics that is both visually meaningful and useful, reduces cruft around the system in terms of random pauses and work, is legible to me in terms of what I read and what gets built — because I really don't read contracts, I mostly accept them based on our conversations up until that point — and then create a delightful new view of both Epics and Contracts."
- **On round 10's first draft:** "Epics and contracts should still be in the left and should be separate from the conversation. The problem was never that they weren't in the conversation, it was that they were too long and boring. And this does little to fix that."
- "I think we just need more visual and less text, and the text that is there REALLY needs to earn its place. Shorter is better for almost everything."
- **On round 10's three faces:** "This is extremely confusing. Why is 'as drawn' and 'four meters' interleaved with machine and account? What am I looking at here?" Then: "Yeah this is a disaster. None of these makes any sense at all."

**On decisions** (from his record)
- "The house rule is decisions are only handed to me when their obvious answer is, well, inobvious."
- "so I don't have to answer like: 1. Yes. 2. Yes."

---

## What his record shows

**He accepts from the conversation, fast.**
- 88 of 96 contracts were accepted:
  - 52 by the conversation on his words;
  - 24 by the Accept button, in 10 sittings;
  - 12 by the Director on one sentence.
- 58 of the 88 were accepted under 60 s after their text existed.
- Button sittings ran 7.5 s between contracts of about 11 kB each.
- His acceptance words: "Let's begin." (×6), "Accept them all and begin work." (×6), "Yes to your recommendations." (×5).

**He doesn't read the parts below the requirements.** He has never edited care, a failure row, a premise, an alternative or an exclusion.

**Disclosure inside text does not reach him.**
- The removal of the host meters was disclosed three times before he accepted:
  - once in passing;
  - once under "Adopting as-is";
  - once as a clause inside decision 22, "One contract or two", which he answered "22. Sure."
- He found out from the product two days later: "Why did machine load go away?"
- Round 9 removed the phone's machine band in an exclusion line, and he approved round 9 82 s after the link.

**He engages with pictures, and with the built product.**
- About 25 iterating messages on the round 8 wireframes, from "Hideous! Hah." to "Exactly this, don't forget this or let it escape!"
- Regressions surface when he uses the product, not when he reads.
- On the contract page he presses Accept. He mentions the epic page only to complain: "insanely huge summaries", "Building: 4 of 6 released is also unhelpful".

**He wants fewer questions.** Questions that are his get real engagement: what he will see or feel, and principle. Everything else gets assent. 113 of 127 recorded answers match the recommendation, and 37 of 40 keep/strike answers were "keep".

---

## What is settled

**Where things live.**
- Contracts and epics live in the inbox tree on the left, opened as round 8's held card beside the conversation, and separate from it.
- Acceptance is on the card.
- A design's card accepts its contracts together.

**What a contract carries.**
- What will exist and be true, and how each truth is seen, against a reference he accepted: drawings for an interface, a scenario and its timeline for behaviour.
- Care is gone.
- Approach, premises, alternatives and exclusions are for the planner, one press away or less.

**What becomes his question.** Anything that takes away, narrows or reverses what he decided or sees today is its own question, phrased as what he loses. It is never a clause, an exclusion or an item in a list.

**How a question is laid out.**
1. The difference first: drawn beside built, or his dated words beside the new text.
2. The choices, as the actions they start, each with what it costs and how it is undone.
3. The recommendation last.
4. After he answers, one line saying what happens now.

**What reaches him.** Notices are either "waits on you" or "yours to know". Building, retrying and fixing stay dark. An epic is one item, not a stream.

**The design language.**
- web/visual/system/SYSTEM.md, plus round 8's DECISIONS.md at the design-contract-stage worktree.
- Calm surfaces; one loud thing, which is the Ask; Inter for reading text and Maple Mono for machine text.
- His held card, with necks and Fold back; his rim.

---

## Why round 10 failed (do not repeat)

- **Nobody looked.** The designer was told "no screenshots, no browser", so it never saw its output. It trusted checks it could run (tags close, rules held, words under a ceiling, planted faults caught), and every check passed on drawings that made no sense. He expects wireframes to have been looked at before they are shown; he has had to ask "Did you look at these?" before.
- **A number to hit.** A 60/40 word ceiling turned claims into private shorthand ("no false zero", "pin, Undo"). Short is good. Cryptic is not short, it is broken. Text has to be both few and plain.
- **A picture that looked live.** The preview of the head was built from the real head's components and sat beside the real head, so he couldn't tell which was which. A picture of the future must read unmistakably as a picture.
- **Labels interleaved with the picture.** Criterion tags sat between UI bands in reading order and read as one jumbled line.
- **Breadth over depth.** 65 scenarios, 138 drawings and three concepts, where one card a person understands would have been worth more.
- **Vocabulary taken literally.** Research produced vocabulary (pins, rim, dial, strip, Chromatic, Figma compare). It was applied as parts, not judged as an experience.
