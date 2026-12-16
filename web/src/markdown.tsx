import { createContext, type ComponentChildren } from "preact";
import { useContext, useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Lexer, type Token, type Tokens } from "marked";

import { pageDevice } from "./device";
import type { ConversationState } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { isWebURL, markedText, marksOf, type Marks } from "./text";

const headingTags = ["h1", "h2", "h3", "h4", "h5", "h6"] as const;

// maxDepth is the deepest token level Markdown descends into, counting block and inline levels together. A token past
// it draws its raw source as text, so the element tree and the renderer's stack stay bounded however the text nests.
const maxDepth = 32;

// newline is what drawnText puts between two parts it draws one to a line, and between a line break's two sides.
const newline = "\n";

// Walk is the walk of a reply's drawing through its drawn text, the text drawnText returns. at is the offset in drawn
// text of the next text drawn, and marks is what the query marks there, or undefined when nothing is marked.
interface Walk {
  at: number;
  marks: Marks | undefined;
  live: boolean;
  inLink?: boolean;
}

// Markdown draws marked's tokens as the fixed set of elements below. It never builds HTML: markup in the text draws
// as its source text, so the lexer's output is the only input to the element tree. Text the lexer throws on draws
// whole as one text node. With a query, each occurrence of it in the drawn text is a mark, and the one that starts at
// current carries class current. Markdown syntax is never drawn as text, so it is never marked.
export function Markdown({
  text,
  query = "",
  current = -1,
  live = false,
}: {
  text: string;
  query?: string;
  current?: number;
  live?: boolean;
}) {
  const tokens = useMemo(() => lex(text), [text]);
  const drawn = useMemo(() => (tokens === null ? text : drawnBlocks(tokens, 0)), [text, tokens]);
  const marks = useMemo(() => marksOf(drawn, query, current), [drawn, query, current]);
  const walk: Walk = { at: 0, marks, live };
  return <>{tokens === null ? markedText(text, 0, marks) : blocks(tokens, 0, walk)}</>;
}

// Match before Markdown consumes TeX escapes and subscripts. Marked consumes
// code fences and code spans itself, so their contents never reach these hooks.
const display = /^(?: {0,3})(?:\$\$([\s\S]*?)\$\$|\\\[([\s\S]*?)\\\]|\[[ \t]*\n([\s\S]*?)\n[ \t]*\])[ \t]*(?:\n|$)/;
const inline = /^(?:\\\((.+?)\\\)|\$(?![\s$])((?:\\.|[^$\\\n])+?)(?<!\s)\$(?![\d$]))/;

function equation(src: string) {
  const match = display.exec(src);
  if (!match) return;
  const text = (match[1] ?? match[2] ?? match[3]).trim();
  if (!text || /^(?: {0,3})(?:~{3,}|\x60{3,})/m.test(text)) return;
  if (match[3] && !/\\[a-zA-Z]+|\^|_\{/.test(text)) return;
  return {type:"code", lang:"math", raw:match[0], text};
}

function formula(src: string) {
  const match = inline.exec(src);
  if (!match) return;
  return {type:"formula", raw:match[0], text:match[1] ?? match[2]};
}

// lex returns marked's tokens for text, or null when the lexer throws on it. Only the lex call is guarded.
function lex(text: string): Token[] | null {
  try {
    return new Lexer({ gfm: true, breaks: true, extensions: {
      renderers:{}, childTokens:{}, block:[equation], inline:[formula],
      startBlock:[src => src.search(/\n {0,3}(?:\$\$|\\\[|\[[ \t]*\n)/)],
      startInline:[src => src.search(/\$|\\\(/)],
    } }).lex(text);
  } catch {
    return null;
  }
}

// The render walk below draws what drawnBlock and drawnPhrase return, in the same order and with the same separators,
// so the offset of each text it draws is its offset in drawnText. A block or cell that draws nothing takes no line, as
// lines drops it, and oneToALine moves the walk past the newline between two that draw something.

function blocks(tokens: Token[] = [], depth: number, walk: Walk): ComponentChildren {
  const line = oneToALine(walk);
  return tokens.map((token) => line(() => block(token, depth, walk)));
}

function block(token: Token, depth: number, walk: Walk): ComponentChildren {
  if (depth > maxDepth) {
    return leaf(token.raw, walk);
  }
  switch (token.type) {
    case "space":
      return null;
    case "paragraph":
      return <p>{phrases(token.tokens, depth + 1, walk)}</p>;
    case "text":
      return phrases(token.tokens, depth + 1, walk);
    case "heading": {
      const Tag = headingTags[token.depth - 1];
      return <Tag>{phrases(token.tokens, depth + 1, walk)}</Tag>;
    }
    case "code": {
      const language = token.lang?.split(/\s/, 1)[0].toLowerCase();
      const diagram = language === "mermaid";
      const math = ["math", "latex", "tex"].includes(language ?? "");
      const match = walk.marks?.ranges.some(([start, end]) => start < walk.at + token.text.length && end > walk.at);
      const source = (
        <pre>
          <code>{leaf(token.text, walk)}</code>
        </pre>
      );
      return (
        <div class="code-block">
          <CopyButton text={token.text} label={diagram ? "Copy diagram" : math ? "Copy equation" : "Copy code"} />
          {(diagram || math) && !walk.live && !match ? <Diagram math={math} key={language + token.text} text={token.text} source={source} /> : source}
        </div>
      );
    }
    case "blockquote":
      return <blockquote>{blocks(token.tokens, depth + 1, walk)}</blockquote>;
    case "hr":
      return <hr />;
    case "list": {
      const line = oneToALine(walk);
      const items = token.items.map((item: Tokens.ListItem) =>
        line(() => <li>{blocks(item.tokens, depth + 1, walk)}</li>),
      );
      return token.ordered ? <ol start={token.start}>{items}</ol> : <ul>{items}</ul>;
    }
    case "table": {
      const line = oneToALine(walk);
      return (
        <table>
          <thead>
            <tr>
              {token.header.map((cell: Tokens.TableCell) =>
                line(() => <th>{phrases(cell.tokens, depth + 1, walk)}</th>),
              )}
            </tr>
          </thead>
          <tbody>
            {token.rows.map((row: Tokens.TableCell[]) => (
              <tr>
                {row.map((cell) => line(() => <td>{phrases(cell.tokens, depth + 1, walk)}</td>))}
              </tr>
            ))}
          </tbody>
        </table>
      );
    }
    default:
      return leaf(token.raw, walk);
  }
}

function phrases(tokens: Token[] = [], depth: number, walk: Walk): ComponentChildren {
  return tokens.map((token) => phrase(token, depth, walk));
}

// Text draws its source as written. marked's text also decodes numeric character references, which would hide the
// source the reader typed.
function phrase(token: Token, depth: number, walk: Walk): ComponentChildren {
  if (depth > maxDepth) {
    return leaf(token.raw, walk);
  }
  switch (token.type) {
    case "text":
      return leaf(token.raw, walk);
    case "escape":
      return leaf(token.text, walk);
    case "formula": {
      const match = walk.marks?.ranges.some(([start, end]) => start < walk.at + token.raw.length && end > walk.at);
      const source = leaf(token.raw, walk);
      return walk.live || match ? source : <Diagram math inline key={token.raw} text={token.text} source={source} />;
    }
    case "codespan":
      return <code>{leaf(token.text, walk)}</code>;
    case "em":
      return <em>{phrases(token.tokens, depth + 1, walk)}</em>;
    case "strong":
      return <strong>{phrases(token.tokens, depth + 1, walk)}</strong>;
    case "del":
      return <del>{phrases(token.tokens, depth + 1, walk)}</del>;
    case "br":
      walk.at += newline.length;
      return <br />;
    case "link": {
      const web = isWebURL(token.href) || token.href.startsWith("#/");
      const outer = walk.inLink;
      walk.inLink = web || !!imagePath(token.href);
      const label = phrases(token.tokens, depth + 1, walk);
      walk.inLink = outer;
      if (!web && imagePath(token.href)) {
        return <Picture href={token.href} label={label} alt={token.text} caption />;
      }
      return web ? (
        <a href={token.href} rel="noopener noreferrer" target="_blank">{label}</a>
      ) : label;
    }
    case "image": {
      const match = walk.marks?.ranges.some(([start, end]) => start < walk.at + token.text.length && end > walk.at);
      const label = leaf(token.text, walk);
      return <Picture href={token.href} label={label} alt={token.text} caption={match} linked={walk.inLink} />;
    }
    default:
      return leaf(token.raw, walk);
  }
}

// leaf draws a run of drawn text where the walk is, and moves the walk past it.
function leaf(text: string, walk: Walk): ComponentChildren {
  const at = walk.at;
  walk.at += text.length;
  return markedText(text, at, walk.marks);
}

// oneToALine returns how a sequence draws its parts one to a line: each part is passed to the returned function, which
// draws it. A part that draws nothing takes no line, and a part after one that drew something starts after a newline.
function oneToALine(walk: Walk): (draw: () => ComponentChildren) => ComponentChildren {
  let drawn = false;
  return (draw) => {
    const start = walk.at;
    const separator = drawn ? newline.length : 0;
    walk.at = start + separator;
    const node = draw();
    if (walk.at === start + separator) {
      walk.at = start;
    } else {
      drawn = true;
    }
    return node;
  };
}

// drawnText returns the text Markdown draws for text: the walk above, keeping each element's text and dropping its
// markup, so a link draws its label and not its target. Each block is a line of its own, so two blocks never run
// together into one word. Text the lexer throws on draws whole, as Markdown draws it.
export function drawnText(text: string): string {
  const tokens = lex(text);
  return tokens === null ? text : drawnBlocks(tokens, 0);
}

function drawnBlocks(tokens: Token[] = [], depth: number): string {
  return lines(tokens.map((token) => drawnBlock(token, depth)));
}

function drawnBlock(token: Token, depth: number): string {
  if (depth > maxDepth) {
    return token.raw;
  }
  switch (token.type) {
    case "space":
    case "hr":
      return "";
    case "paragraph":
    case "text":
    case "heading":
      return drawnPhrases(token.tokens, depth + 1);
    case "code":
      return token.text;
    case "blockquote":
      return drawnBlocks(token.tokens, depth + 1);
    case "list":
      return lines(token.items.map((item: Tokens.ListItem) => drawnBlocks(item.tokens, depth + 1)));
    case "table":
      return lines(
        [...token.header, ...token.rows.flat()].map((cell: Tokens.TableCell) => drawnPhrases(cell.tokens, depth + 1)),
      );
    default:
      return token.raw;
  }
}

function drawnPhrases(tokens: Token[] = [], depth: number): string {
  return tokens.map((token) => drawnPhrase(token, depth)).join("");
}

function drawnPhrase(token: Token, depth: number): string {
  if (depth > maxDepth) {
    return token.raw;
  }
  switch (token.type) {
    case "text":
      return token.raw;
    case "escape":
    case "codespan":
    case "image":
      return token.text;
    case "em":
    case "strong":
    case "del":
    case "link":
      return drawnPhrases(token.tokens, depth + 1);
    case "br":
      return "\n";
    default:
      return token.raw;
  }
}

// lines joins the non-empty parts, one to a line.
function lines(parts: string[]): string {
  return parts.filter((part) => part !== "").join("\n");
}

// Source is also the fallback while loading, on a parse error, and when Find
// needs to reveal a match. Only the isolated frame ever handles generated SVG.
function Diagram({ text, source, math = false, inline = false }: {
  text: string; source: ComponentChildren; math?: boolean; inline?: boolean;
}) {
  const [width, setWidth] = useState(0);
  const [height, setHeight] = useState(0);
  const port = useRef<MessagePort | null>(null);
  useEffect(() => () => port.current?.close(), []);
  function draw(frame: HTMLIFrameElement) {
    port.current?.close();
    const { port1, port2 } = new MessageChannel();
    port.current = port1;
    port1.onmessage = ({ data }) => {
      const [size, measured] = String(data).split(",").map(Number);
      if (Number.isSafeInteger(size) && size > 0 && (!inline || (Number.isSafeInteger(measured) && measured > 0))) {
        if (inline) setWidth(measured);
        setHeight(size);
      } else {
        port1.close();
        setHeight(-1);
      }
    };
    // A sandbox without allow-same-origin has an opaque origin.
    frame.contentWindow?.postMessage(text, "*", [port2]);
  }
  return (
    <>
      {height >= 0 && (
        <iframe
          title={math ? "Math equation" : "Mermaid diagram"}
          class={inline ? "math-inline" : undefined}
          width={inline ? width : undefined}
          sandbox="allow-scripts"
          src={math ? (inline ? "math.html#inline" : "math.html") : "diagram.html"}
          height={height}
          onLoad={(event) => draw(event.currentTarget)}
        />
      )}
      {height <= 0 && source}
    </>
  );
}

// Electron denies the async clipboard permission. A user-initiated Copy command
// can still supply plain text through the synchronous copy event. No clipboard
// reads, hidden textareas, or changes to the user's selection are needed.
function copyCommand(text: string): boolean {
  let supplied = false;
  const supply = (event: ClipboardEvent) => {
    if (!event.clipboardData) return;
    event.clipboardData.setData("text/plain", text);
    event.preventDefault();
    supplied = true;
  };
  document.addEventListener("copy", supply, {once:true});
  try {
    return document.execCommand("copy") && supplied;
  } catch {
    return false;
  } finally {
    document.removeEventListener("copy", supply);
  }
}

export function CopyButton({ text, label }: { text: string; label: string }) {
  const [feedback, setFeedback] = useState("");
  useEffect(() => {
    if (!feedback) return;
    const timer = setTimeout(() => setFeedback(""), 1800);
    return () => clearTimeout(timer);
  }, [feedback]);
  async function copy() {
    try {
      await window.navigator.clipboard.writeText(text);
      setFeedback("Copied");
    } catch {
      setFeedback(copyCommand(text) ? "Copied" : "Copy failed");
    }
  }
  return (
    <button class="copy-source" type="button" title={feedback || label} aria-label={feedback || label} onClick={copy}>
      <Icon name={feedback === "Copied" ? "check" : feedback ? "warn" : "clipboard"} />
      {feedback === "Copy failed" && <span role="status">{feedback}</span>}
    </button>
  );
}

// The server resolves a workspace from its own records. The reader names only
// the conversation, never a filesystem root.
export const imageContext = createContext<ConversationState | undefined>(undefined);

function imagePath(href: string): string {
  try {
    const path = decodeURIComponent(href.split(/[?#]/, 1)[0]);
    if (/[:\\]/.test(path) || path.startsWith("//") || path.split("/").includes("..")) return "";
    return /\.(png|jpe?g|gif|webp)$/i.test(path) ? path : "";
  } catch {
    return "";
  }
}

function workspaceImage(state: ConversationState | undefined, href: string): string {
  const path = imagePath(href);
  if (!path || !state) return "";
  const query = new URLSearchParams({ path });
  if (state.session) query.set("session", state.session.id);
  else if (state.pane) {
    query.set("pane", state.pane.id);
    query.set("host", state.pane.host);
  } else return "";
  return "/conversation-image?" + query;
}

function Picture({ href, alt, label, caption, linked }: {
  href: string;
  alt: string;
  label: ComponentChildren;
  caption?: boolean;
  linked?: boolean;
}) {
  const local = workspaceImage(useContext(imageContext), href);
  const [file, setFile] = useState<{ path: string; url: string }>();
  const [failed, setFailed] = useState("");
  useEffect(() => {
    if (!local) return;
    const abort = new AbortController();
    let url = "";
    void window.fetch(local, {
      headers: { "X-Orrery-Client": "orrery web", "X-Orrery-Device": pageDevice().id },
      signal: abort.signal,
      redirect: "error",
    }).then(async (response) => {
      if (!response.ok) throw new Error("Image unavailable");
      const data = await response.blob();
      if (abort.signal.aborted) return;
      url = URL.createObjectURL(data);
      setFile({ path: local, url });
    }).catch(() => {
      if (!abort.signal.aborted) setFailed(local);
    });
    return () => {
      abort.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [local]);

  const src = isWebURL(href) ? href : file?.path === local ? file.url : "";
  if (!src) return <>{label || alt}{local && failed === local && " (image unavailable)"}</>;
  const picture = (
    <>
      {(caption || failed === src) && (label || alt || href)}
      {failed !== src && (
        <img class="markdown-image" src={src} alt={alt} loading="lazy" referrerPolicy="no-referrer"
          onError={() => setFailed(src)} />
      )}
    </>
  );
  return linked ? picture : <a href={src} target="_blank" rel="noopener noreferrer">{picture}</a>;
}
