import { contractSlug } from "./contracts";
import { designName } from "./convorow";

// A design's and a contract's tool calls in the transcript (round 8, section 4) are drawn compactly: the tool's short name,
// past orrery's MCP prefix, and the values of its input a reader needs, joined by middots, in place of the input's JSON:
// "design_steelman discovery", "design_research How is a table published?", "design_answer Q3 · Two days then.".

// The prefix of orrery's MCP tools, and the tools drawn compactly.
const orreryPrefix = "mcp__orrery__";
const compactTools = /^(design|contract)_/;
// The input fields a compact line leaves out: where a step runs, who made a decision and why, and the options a question
// offers, which its thread draws.
const leftOut: ReadonlySet<string> = new Set([
  "repository",
  "revision",
  "maker",
  "makerReason",
  "delegation",
  "options",
  "recommendation",
]);
// The fields that name a contract, a finding or a row by an id with a prefix, which a compact line shortens.
const idFields: ReadonlySet<string> = new Set(["id", "contract", "item"]);
// fieldPattern matches one field of an object's JSON text: its key, then a string, a number or a boolean. A string the
// input's clipping cut short has no closing quote.
const fieldPattern = /"([A-Za-z_]+)"\s*:\s*(?:"((?:[^"\\]|\\.)*)("?)|(-?\d+(?:\.\d+)?)|(true|false))/g;

// Field is one field of a tool's input: its key and its value as text, with whether the input's clipping cut it short.
interface Field {
  key: string;
  value: string;
  cut: boolean;
}

// fieldsOf reads the fields of a tool's input as the transcript holds it: a JSON object's text, which serve cuts at a fixed
// length, so a last string may have no end. A field whose value is an array or an object is not read.
function fieldsOf(input: string): Field[] {
  const fields: Field[] = [];
  for (const match of input.matchAll(fieldPattern)) {
    const [, key, text, close, number, flag] = match;
    if (text !== undefined) {
      fields.push({ key, value: unescapeJson(text), cut: close === "" });
    } else {
      fields.push({ key, value: number ?? flag ?? "", cut: false });
    }
  }
  return fields;
}

// unescapeJson reads a JSON string's escapes: a quote, a backslash and a line break.
function unescapeJson(text: string): string {
  return text.replace(/\\(["\\n])/g, (_, escaped: string) => (escaped === "n" ? " " : escaped));
}

// passOf is a steelman call's pass in words: closure skipped, closure when it names what changed, else discovery.
function passOf(fields: readonly Field[]): string {
  if (fields.some((field) => field.key === "skipClosure" && field.value === "true")) {
    return "closure skipped";
  }
  return fields.some((field) => field.key === "delta") ? "closure" : "discovery";
}

// valueWords is one field's value as a compact line says it: a design by its short name, a contract, a finding or a row by
// its id past its prefix, a question asked by its Q id (a research call's question is words, kept as they are), a flag
// that is set by its key in words, and any other value as it is, with an ellipsis where the input was cut.
function valueWords(field: Field): string {
  if (field.value === "false") {
    return "";
  }
  if (field.value === "true") {
    return field.key.replace(/[A-Z]/g, (letter) => ` ${letter.toLowerCase()}`);
  }
  const value = field.key === "design" ? designName(field.value) : idFields.has(field.key) ? contractSlug(field.value) : field.value;
  const text = field.key === "question" && /^\d+$/.test(value) ? `Q${value}` : value;
  return field.cut ? `${text}…` : text;
}

// startedStepPattern matches the step a stage call's result names first: serve answers design_research, design_reproduce
// and design_steelman with the step it started as JSON, {"step":{"step":"‹id›",…},…}.
const startedStepPattern = /"step"\s*:\s*\{\s*"step"\s*:\s*"([^"\\]+)"/;

// startedStepOf is the id of the step a design's tool call started, read from the call's result, or "" for a result that
// names none.
export function startedStepOf(result: string): string {
  return startedStepPattern.exec(result)?.[1] ?? "";
}

// designToolLine is the compact line of a design's or a contract's tool call, its short name and its words, or null for any
// other tool. A call whose input is not an object's JSON, as one serve gives by its command, keeps its input as its words.
// The design is named only when it is the one value the call has.
export function designToolLine(tool: string, input: string): { name: string; words: string } | null {
  if (!tool.startsWith(orreryPrefix)) {
    return null;
  }
  const name = tool.slice(orreryPrefix.length);
  if (!compactTools.test(name)) {
    return null;
  }
  const fields = fieldsOf(input);
  if (fields.length === 0) {
    return { name, words: input };
  }
  const shown = fields.filter((field) => !leftOut.has(field.key) && field.key !== "skipClosure");
  const values = shown
    .filter((field) => field.key !== "design")
    .map(valueWords)
    .filter((words) => words !== "");
  const lead = name === "design_steelman" ? [passOf(fields)] : [];
  const design = shown.find((field) => field.key === "design");
  const parts = [...lead, ...values];
  const words = parts.length === 0 && design !== undefined ? valueWords(design) : parts.join(" · ");
  return { name, words };
}
