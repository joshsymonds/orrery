import type { Clients } from "../actions";
import { Icon } from "../glyphs";
import { harnesses } from "../harness";
import type { DraftEdit, FieldDraft } from "./starts";

export type ModelGroup = {
  harness: string;
  models: { id: string; name: string; preset: boolean }[];
  unavailable: boolean;
};

type Catalog = { host: string; loading: boolean; groups: ModelGroup[]; failed: boolean };
export type UseCatalog = (clients: Clients, host: string) => Catalog;

const label = (id: string) => harnesses.find(h => h.id === id)?.name ?? id;

function modelName(harness: string, model: ModelGroup["models"][number]) {
  if (model.name) return model.name;
  if (harness === "codex") {
    if (model.id === "gpt-6-sol+daybreak") return "GPT-6 Sol + Daybreak";
    if (model.id === "gpt-6-sol") return "GPT-6 Sol";
  }
  return model.id;
}

export function modelChoices(
  catalog: Catalog, draft: FieldDraft, edit: (patch: DraftEdit) => void,
) {
  const { host, model, harness, native } = draft;
  const current = catalog.host === host;
  const groups = current ? catalog.groups.filter(g => !harness || g.harness === harness) : [];
  const missing = !native && !!model && !groups.some(g =>
    g.harness === harness && g.models.some(m => m.id === model));
  const unavailable = groups.filter(g => g.unavailable).map(g => label(g.harness));
  const selection = native ? "other" : model;
  const needsHarness = native && !harness;
  const picker = <>
    <label class="form-row">
      <span class="t-label">Model</span>
      <span class="field">
        <select aria-label="Model" value={selection} onChange={event => {
          // Provider-local model IDs can occur in more than one group.
          const option = event.currentTarget.options[event.currentTarget.selectedIndex];
          const owner = option.dataset.harness;
          if (owner) edit({ native: false, harness: owner, model: option.value });
          else edit({ native: option.value === "other", model: "" });
        }}>
          <option value="">Default</option>
          {missing && <option disabled value={selection}>{model} (not listed)</option>}
          {groups.map(group => [false, true].map(preset => {
            const models = group.models.filter(m => m.preset === preset);
            return models.length > 0 && <optgroup key={group.harness + ":" + preset}
              label={label(group.harness) + (preset ? " · Presets (unverified)" : "")}>
              {models.map(m => <option key={m.id} value={m.id} data-harness={group.harness}>{modelName(group.harness,m)}</option>)}
            </optgroup>;
          }))}
          <option value="other">Other model…</option>
        </select>
        <Icon name="chevronDown" />
      </span>
    </label>
    {needsHarness && <span class="inote" role="status">Choose a harness to use a native model ID.</span>}
    {native && <label class="form-row native-id">
      <span class="t-label">Native model ID</span>
      <span class="field">
        <input aria-label="Native model ID" autoCapitalize="none" spellcheck={false} value={model}
          onInput={event => edit({ model: event.currentTarget.value })} />
      </span>
    </label>}
    {current && (catalog.failed || unavailable.length > 0) && <span class="inote" role="status">
      Could not check {unavailable.join(", ") || "models"} on {host}. Presets are unverified.
    </span>}
    {missing && <span class="inote" role="status">
      {current && catalog.loading ? "Checking models…" : `Choose a model on ${host} or enter a native ID.`}
    </span>}
  </>;
  return { picker, blocked: missing || needsHarness || (native && !model.trim()) };
}
