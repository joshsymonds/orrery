import type { JSX } from "preact";

import { designName } from "./convorow";
import { contractSlug } from "./contracts";
import { verdictWord } from "./designwords";
import type { DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";
import { Icon, type IconName } from "./glyphs";

// A design's records in the transcript (round 8, section 4): each record a design's stage stores reaches its conversation
// as a design item, and is drawn as one line, a DesignBlock: a rail and a mark in its kind's tone, a label, what was done in
// a sentence, more after a middot, and the design's short name, a contract's or a question's id as a link with a chevron.

// RecordTone is the tone a record's line draws in, as a transcript Block's: the owner's, the engine's, a step that went well
// or badly, something that asks, or a quiet one.
export type RecordTone = "you" | "engine" | "ok" | "bad" | "attention" | "quiet";

// RecordLink is what a record's link opens: the design, with the anchor of a question on its page when it names one, or a
// contract by its id.
export type RecordLink = { kind: "design"; design: string; anchor: string } | { kind: "contract"; id: string };

// RecordLook is how a record's line reads: its tone, its mark, its label, its sentence, what follows it after a middot ("" for
// nothing), and its link's words and what it opens.
export interface RecordLook {
  tone: RecordTone;
  mark: IconName;
  label: string;
  text: string;
  more: string;
  ref: string;
  link: RecordLink;
}

// wordsOf is the words a design item's record was stored with: serve writes the item's text as its what, then its words
// after a line break.
export function wordsOf(item: ConversationItem): string {
  const breakAt = item.text.indexOf("\n");
  return breakAt === -1 ? "" : item.text.slice(breakAt + 1);
}

// quoted is the owner's words in quotes, or "" for none.
function quoted(words: string): string {
  return words === "" ? "" : `“${words}”`;
}

// sentence ends free words with a full stop, unless they already end a sentence: "Keep the pin." from "Keep the pin", and
// "Office and the pilots." as it is.
function sentence(words: string): string {
  return /[.!?…]$/.test(words) ? words : `${words}.`;
}

// questionNumber is the number a Q<n> id names, or null for an id of any other form.
function questionNumber(id: string): bigint | null {
  const digits = /^Q(\d+)$/.exec(id)?.[1];
  return digits === undefined ? null : BigInt(digits);
}

// answeredHow says how a question was settled, from its record: the recommendation accepted, the owner's words in the design
// or in the conversation, or the Director deciding for him. With no record held, or a record read before the answer reached
// it, it says nothing.
function answeredHow(record: DesignsGetResponse | undefined, id: string): { how: string; you: boolean } {
  const number = questionNumber(id);
  const question = number === null ? undefined : record?.stage?.questions.find((candidate) => candidate.id === number);
  if (question === undefined || question.answered === 0n) {
    return { how: "", you: true };
  }
  const maker = question.maker;
  if (maker?.kind === "conversation") {
    return { how: maker.reason === "" ? "the Director settled it for you" : `the Director settled it: ${maker.reason}`, you: false };
  }
  if (question.accepted) {
    return { how: "you accepted the recommendation", you: true };
  }
  if (maker?.kind === "owner_conversation") {
    return { how: `from your answer: ${quoted(maker.quote || question.answer)}`, you: true };
  }
  return { how: "from your answer in the design", you: true };
}

// sameIds is whether two lists of ids name the same ids in the same order.
function sameIds(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((id, index) => id === b[index]);
}

// verdictToneOf is the tone a steelman pass's return draws in, by its verdict: attention when it needs the owner's decision,
// bad when it is blocked, and the engine's otherwise.
function verdictToneOf(verdict: string): RecordTone {
  return verdict === "NEEDS_DECISION" ? "attention" : verdict === "BLOCKED" ? "bad" : "engine";
}

// recordLook is how a design item that is not a question's asking reads, from its what, the ids it touched, its words, and
// its design's record where that says more (how a question was settled, an approach's name, a pass's kind, a finding's
// disposition, a pass's verdict, the contracts an ordering split the design into). A record of a what it does not know
// reads its what and ids, with its words after them.
export function recordLook(item: ConversationItem, record: DesignsGetResponse | undefined): RecordLook {
  const design = item.design?.design ?? "";
  const what = item.design?.what ?? "";
  const ids = item.design?.ids ?? [];
  const [id = ""] = ids;
  const words = wordsOf(item);
  const toDesign: RecordLink = { kind: "design", design, anchor: "" };
  const look = (
    tone: RecordTone,
    mark: IconName,
    label: string,
    text: string,
    more = "",
    link: RecordLink = toDesign,
  ): RecordLook => ({
    tone,
    mark,
    label,
    text,
    more,
    ref: link.kind === "contract" ? contractSlug(link.id) : link.anchor !== "" ? link.anchor : designName(design),
    link,
  });
  const contract: RecordLink = { kind: "contract", id };
  const slug = contractSlug(id);
  switch (what) {
    case "answered": {
      const settled = answeredHow(record, id);
      const text = sentence(`${id} settled: ${words}`);
      const link: RecordLink = { kind: "design", design, anchor: id };
      return settled.you
        ? look("you", "person", "Answered", text, settled.how, link)
        : look("engine", "agent", "Answered", text, settled.how, link);
    }
    case "approach recorded":
      return look("engine", "design", "Design", sentence(`Weighed an approach: ${words}`));
    case "approach chosen": {
      const seq = /^(\d+)$/.exec(id)?.[1];
      const name = seq === undefined ? "" : (record?.approaches.find((approach) => approach.seq === BigInt(seq))?.name ?? "");
      return look("you", "person", "Recorded", name === "" ? "The approach is chosen." : sentence(`The approach is yours: ${name}`), quoted(words));
    }
    case "research started":
      return look("engine", "design", "Design", "A scout is out.", words);
    case "reproduce started":
      return look("engine", "design", "Design", "A reproduction is running.", words);
    case "steelman started": {
      const kind = record?.stage?.steps.find((step) => step.step === id)?.kind ?? "";
      const pass = kind === "closure" ? "Closure" : kind === "discovery" ? "Discovery" : "A pass";
      return look("engine", "steel", "Steelman", `${pass} started.`, words);
    }
    case "closure skipped":
      return look("engine", "steel", "Steelman", "Closure skipped.", words);
    case "disposed": {
      const disposition = record?.stage?.ledger.find((finding) => finding.id === id)?.disposition ?? "";
      return look("engine", "steel", "Steelman", disposition === "" ? `${id} disposed.` : `${id} ${disposition}.`, words);
    }
    case "delegated":
      return look("engine", "agent", "Delegated", "You handed this design’s decisions to the Director.", quoted(words));
    case "kept":
      return look("you", "person", "Recorded", `Kept ${id}.`, quoted(words));
    case "struck":
      return look("you", "person", "Recorded", `Struck ${[id, ...ids.slice(1)].join(", ")}.`, quoted(words));
    case "drafted":
      return look("engine", "doc", "Design", `Drafted ${slug}.`, words, contract);
    case "proposed":
      return look("attention", "doc", "Design", `Proposed ${slug}.`, words, contract);
    case "refused":
      return look("bad", "cross", "Design", `${slug} was refused by the checks.`, words, contract);
    case "accepted":
      return look("ok", "check", "Design", `Accepted ${slug}.`, quoted(words), contract);
    case "set aside":
      return look("quiet", "archive", "Design", `Set ${slug} aside.`, quoted(words), contract);
    case "reopened":
      return look("engine", "doc", "Design", `Reopened ${slug}.`, quoted(words), contract);
    case "row written":
      return look("engine", "doc", "Recorded", `Wrote ${id}.`, words);
    case "row removed":
      return look("engine", "doc", "Recorded", `Removed ${id}.`, words);
    case "continued":
      return look("engine", "design", "Design", "This conversation works the design now.");
    case "created":
      return look("engine", "design", "Design", "Started a design from this conversation.");
    case "idea written":
      return look("quiet", "design", "Design", "The Director rewrote what you asked for.", words);
    case "ordered": {
      const first = record?.log.find((line) => line.what === "ordered");
      if (record !== undefined && first !== undefined && first.time === item.time && sameIds(first.ids, ids)) {
        const names = (record.design?.contracts ?? []).map((contract) => contractSlug(contract.id));
        return look("engine", "design", "Design", `Split into ${names.length} contracts.`, names.join(" · "));
      }
      const afters = ids.slice(1).map((after) => contractSlug(after));
      const text = afters.length === 0 ? `Ordered ${slug}.` : `Ordered ${slug} after ${afters.join(" and ")}.`;
      return look("engine", "design", "Design", text, "", contract);
    }
    case "unordered": {
      const afters = ids.slice(1).map((after) => contractSlug(after));
      return look("engine", "design", "Design", `${slug} no longer starts after ${afters.join(" and ")}.`, "", contract);
    }
    case "research returned":
      return look("quiet", "design", "Design", "The scout came back.", words);
    case "reproduce returned":
      return look("quiet", "design", "Design", "The reproduction came back.", words);
    case "discovery returned":
    case "closure returned": {
      const pass = what === "closure returned" ? "Closure" : "Discovery";
      const verdict = record?.stage?.steps.find((step) => step.step === id)?.verdict ?? "";
      const text = verdict === "" ? `${pass} returned.` : `${pass} returned: ${verdictWord(verdict)}.`;
      return look(verdictToneOf(verdict), "steel", "Steelman", text, words);
    }
    case "research ended":
      return look("bad", "cross", "Design", "The scout ended without a return.", words);
    case "reproduce ended":
      return look("bad", "cross", "Design", "The reproduction ended without a return.", words);
    case "discovery ended":
      return look("bad", "cross", "Steelman", "Discovery ended without a return.", words);
    case "closure ended":
      return look("bad", "cross", "Steelman", "Closure ended without a return.", words);
    default: {
      const revised = /^revised to version (\d+)$/.exec(what);
      if (revised !== null) {
        return look("engine", "doc", "Recorded", `${slug} is now v${revised[1]}.`, words, contract);
      }
      return look("engine", "design", "Design", [what, ...ids].filter((part) => part !== "").join(" · "), words);
    }
  }
}

// refusedPattern matches the stage's refusal of a write to a design from a conversation that does not work it, as a tool's
// result carries it: "…, not the working conversation <session> of design <id>".
const refusedPattern = /not the working conversation \S+ of design (\S+?)[.,;:]?(?:\s|$)/;

// refusedDesignOf is the id of the design a tool's failed result says another conversation works, or "" when the result
// says no such thing.
export function refusedDesignOf(result: ConversationItem | undefined): string {
  if (result === undefined || !result.error) {
    return "";
  }
  return refusedPattern.exec(result.text)?.[1] ?? "";
}

// refusedLook is the line a refused write to a design draws after its call: the bad tone and its cross, and the sentence
// that this conversation cannot change the design, with the design's name as its link.
export function refusedLook(design: string): RecordLook {
  return {
    tone: "bad",
    mark: "cross",
    label: "Design",
    text: `This conversation cannot change ${designName(design)}: another conversation works it.`,
    more: "",
    ref: designName(design),
    link: { kind: "design", design, anchor: "" },
  };
}

// DesignBlock draws a record's line: a one-line Block with the rail and the mark of its tone, its label, its sentence with
// more after a middot in quiet ink, and at its end the link's words and a chevron, a button that calls onOpen with what the
// link opens. With no onOpen the link draws as words, and opens nothing.
export function DesignBlock({ look, onOpen }: { look: RecordLook; onOpen?: (link: RecordLink) => void }): JSX.Element {
  return (
    <div class={`block oneline design-record ${look.tone}`} data-shape="block" data-tone={look.tone} data-mark={look.mark}>
      <div class="head">
        <Icon name={look.mark} />
        <span class="label">{look.label}</span>
      </div>
      <span class="body">
        {look.text}
        {look.more !== "" && <span class="more">{` · ${look.more}`}</span>}
      </span>
      <span class="end">
        {onOpen === undefined ? (
          <span class="design-ref">{look.ref}</span>
        ) : (
          <button type="button" class="design-ref" onClick={() => onOpen(look.link)}>
            <span>{look.ref}</span>
            <Icon name="chevronRight" />
          </button>
        )}
      </span>
    </div>
  );
}
