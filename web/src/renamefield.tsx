import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

// RenameField is the small field Rename opens over the inbox: the conversation's current title in an input, with Save and
// Cancel. Enter in the input saves and Escape cancels, wherever focus is in the field. A blank title cannot be saved, and
// Save takes the title trimmed. onSave receives the title to save; the caller makes the call. note is what the caller's
// last call left, a refusal's reason, drawn under the field while the field stays open. saving holds Save off while a
// call is in flight.
export function RenameField({
  title,
  note,
  saving,
  onSave,
  onCancel,
}: {
  title: string;
  note: string;
  saving: boolean;
  onSave: (title: string) => void;
  onCancel: () => void;
}): JSX.Element {
  const [text, setText] = useState(title);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, []);
  const blank = text.trim() === "";
  const save = () => {
    if (!blank && !saving) {
      onSave(text.trim());
    }
  };
  return (
    <section
      class="rename-field"
      role="dialog"
      aria-label="Rename"
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onCancel();
        }
      }}
    >
      <div class="rename-row">
        <div class="field">
          <input
            ref={input}
            type="text"
            aria-label="Title"
            value={text}
            onInput={(event) => setText(event.currentTarget.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.stopPropagation();
                save();
              }
            }}
          />
        </div>
        <button type="button" class="btn primary" disabled={blank || saving} onClick={save}>
          Save
        </button>
        <button type="button" class="btn quiet" onClick={onCancel}>
          Cancel
        </button>
      </div>
      {note !== "" && (
        <p class="rename-note" role="alert">
          {note}
        </p>
      )}
    </section>
  );
}
