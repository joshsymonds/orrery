import { type Client, Code, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import { IdChip } from "./contractline";
import { deliveryStage } from "./designwords";
import { type LoadArtifact, RunLog } from "./evidence";
import type { ContractVersion } from "./gen/orrery/v1/contracts_pb";
import type { Delivery, DeliveryChange, DeliveryDecision, DeliveryPlan, DeliveryRecord } from "./gen/orrery/v1/delivery_pb";
import { Icon } from "./glyphs";
import { clock } from "./reader";

type Calls = Client<typeof Delivery>;
type Open = (id: string) => void;

// The same read resolves a Change's actual parent, a contract's current graph, or a historical graph.
export function useDelivery(
  client: Calls | undefined,
  contract: string,
  change = "",
  stamp?: unknown,
  historical?: DeliveryDecision,
) {
  const { plan = 0n, version = 0n, snapshot = "" } = historical ?? {};
  const [refresh, setRefresh] = useState(0);
  const [view, setView] = useState<{ key: string; record?: DeliveryRecord; error?: string }>();
  const key = JSON.stringify([contract, change, String(plan), String(version), snapshot]);
  useEffect(() => {
    if (!client || (!contract && !change)) return;
    const controller = new AbortController();
    const { signal } = controller;
    void client.get({ contract, change, plan, version, snapshot }, { signal }).then(
      ({ record }) => {
        if (!signal.aborted) setView({ key, record });
      },
      (failure) => {
        if (signal.aborted) return;
        const error = ConnectError.from(failure);
        // Older Changes can have no parent. Never infer one from the Change's own ID.
        setView({ key, error: error.code === Code.NotFound && plan === 0n ? undefined : error.rawMessage });
      },
    );
    return () => controller.abort();
  }, [client, key, stamp, refresh]);
  return { ...(view?.key === key ? view : {}), reload: () => setRefresh((n) => n + 1) };
}

function progress(record: DeliveryRecord): string {
  const proven = record.requirements.filter((r) => r.verdict?.verdict === "holds").length;
  const state = deliveryStage(record.state)?.text ?? record.state.replaceAll("_", " ");
  return `${proven} of ${record.requirements.length} requirements proven · ${state}`;
}

function DesignLink({ record, open }: { record: DeliveryRecord; open?: Open }) {
  return record.design && open ? (
    <button type="button" class="link" onClick={() => open(record.design)}>Original design · {record.design}</button>
  ) : null;
}

export function DesignDelivery(props: {
  client: Calls;
  contract: string;
  onContract: Open;
  onChange?: Open;
  stamp?: unknown;
}): JSX.Element | null {
  const { record, error, reload } = useDelivery(props.client, props.contract, "", props.stamp);
  if (error) return <ReadError error={error} reload={reload} />;
  if (!record?.plan) return null;
  return (
    <section class="delivery" aria-label="Agreement progress">
      <div class="delivery-links">
        <button type="button" class="link" onClick={() => props.onContract(record.contract)}>
          {`Agreement v${record.version} · Plan ${record.plan.revision}`}
        </button>
        <span>{progress(record)}</span>
      </div>
      {record.state === "awaiting_owner" && <b>Waiting for you · {record.decisions.at(-1)?.reason}</b>}
      <div class="delivery-links">
        {record.plan.changes.map((change) => change.phase && props.onChange ? (
          <button key={change.id} type="button" class="link" onClick={() => props.onChange?.(change.id)}>
            {change.title || change.id} · {change.phase}
          </button>
        ) : <span key={change.id}>{change.title || change.id}</span>)}
      </div>
    </section>
  );
}

// A proposal reserves its version and Plan before Begin. Only a started Change has
// an execution phase or a delivered revision to bind those numbers to.
function authorization(change: DeliveryChange): string {
  if ((!change.phase && !change.releasedRevision) || change.authorizedVersion === 0n || change.authorizedPlan === 0n) {
    return "";
  }
  return `Authorized by v${change.authorizedVersion} · Plan ${change.authorizedPlan}`;
}

export function ChangeAgreement(props: {
  client: Calls;
  change: string;
  onContract: Open;
  onDesign: Open;
  stamp?: unknown;
}): JSX.Element | null {
  const { record, error, reload } = useDelivery(props.client, "", props.change, props.stamp);
  if (error) return <ReadError error={error} reload={reload} />;
  if (!record?.plan) return null;
  const origin = record.plan?.changes.find((change) => change.id === props.change);
  return (
    <section class="delivery" aria-label="Delivery agreement">
      <div class="delivery-links">
        <button type="button" class="link" onClick={() => props.onContract(record.contract)}>
          Agreement · {record.title || record.contract} · history and evidence
        </button>
        <DesignLink record={record} open={props.onDesign} />
      </div>
      <span>{progress(record)}</span>
      {origin?.workflow && <span>Workflow · {origin.workflow}</span>}
      {origin && record.state !== "proposed" && <span>{authorization(origin)}</span>}
    </section>
  );
}

export function ReadError({ error, reload }: { error: string; reload: () => void }) {
  return (
    <p class="inote error" role="alert">
      Delivery unavailable: {error} <button type="button" class="link" onClick={reload}>Read again</button>
    </p>
  );
}

function DocumentText({ title, text }: { title: string; text: string }) {
  if (!text) return null;
  let body = text;
  try {
    body = JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    // A historical decision may carry plain words rather than a JSON body.
  }
  return <details><summary>{title}</summary><pre>{body}</pre></details>;
}

// Compare the exact fields in the saved bodies. This is a display diff; the caller has already
// decided which proposal needs the owner. Keep every changed field, including removals.
function fields(text: string): Map<string, string> {
  const result = new Map<string, string>();
  if (!text) return result;
  const visit = (value: unknown, name: string): void => {
    if (Array.isArray(value)) {
      value.forEach((row: unknown, i) => {
        const id = typeof row === "object" && row && "id" in row && typeof row.id === "string" ? row.id : i + 1;
        visit(row, `${name} ${id}`);
      });
    } else if (value && typeof value === "object") {
      for (const [key, child] of Object.entries(value)) visit(child, name ? `${name} · ${key}` : key);
    } else {
      result.set(name, String(value));
    }
  };
  try {
    visit(JSON.parse(text), "");
  } catch {
    result.set("Agreement", text);
  }
  return result;
}

function Proposal({ record, versions }: { record: DeliveryRecord; versions: ContractVersion[] }) {
  const owner = fields(record.ownerBody);
  const current = fields(record.body);
  const next = fields(record.pendingBody || record.body);
  const names = new Set([...owner.keys(), ...current.keys(), ...next.keys()]);
  const decisions = record.decisions;
  let start = 0;
  decisions.forEach((decision, index) => {
    if (decision.actor !== "owner" || decision.version !== record.ownerVersion) return;
    if (decision.action === "begin" || decision.action === "revise" ||
      (decision.action === "accept" && decision.version !== decisions[index - 1]?.version)) {
      start = index + 1;
    }
  });
  return (
    <section class="delivery" aria-label="Changes since your acceptance">
      <b>{`Since you accepted agreement v${record.ownerVersion}`}</b>
      {decisions.slice(start).map((decision, index) => {
        const version = versions.find((item) => item.version === decision.version);
        const sections = version && decision.version > (decisions[start + index - 1]?.version ?? record.ownerVersion)
          ? version.changedSections : [];
        const changed = [...decision.changedRows, ...sections].join(", ");
        return (
          <div key={index} class="delivery-row">
            <b>{`${decision.actor} · ${decision.action} · v${decision.version} · Plan ${decision.plan}`}</b>
            {decision.session && <span>Session · {decision.session}</span>}
            {changed && <span>Changed {changed}</span>}
            <span>{decision.reason}</span>
          </div>
        );
      })}
      {!record.pendingBody && <span>The agreement stays at v{String(record.version)}.</span>}
      {[...names].map((key) => {
        const before = current.get(key);
        const after = next.get(key);
        const baseline = owner.get(key);
        if (before === after && baseline === after) return null;
        return (
          <div key={key} class="delivery-row">
            <b>{key}</b>
            <span>Owner baseline · {baseline ?? "absent"}</span>
            <span>Current · {before ?? "absent"}</span>
            <span>Proposed · {after ?? "removed"}</span>
          </div>
        );
      })}
    </section>
  );
}

function Graph({ graph, open, proposed }: { graph: DeliveryPlan; open?: Open; proposed: boolean }) {
  return (
    <>
      {graph.reason && <p>{graph.reason}</p>}
      {graph.changes.map((change) => (
        <div class="delivery-row" key={change.id}>
          <div class="delivery-links">
            {!proposed && open && change.phase ? (
              <button type="button" class="link" onClick={() => open(change.id)}>{change.title || change.id}</button>
            ) : <b>{change.title || change.id}</b>}
            <span>{change.id}</span>
            {change.phase && <span class="pill">{change.phase}</span>}
            {change.releasedRevision && <code>{change.releasedRevision}</code>}
          </div>
          <span>{[change.repository, change.host, change.base, change.target].filter(Boolean).join(" · ")}</span>
          {change.workflow && <span>Workflow · {change.workflow}</span>}
          {!proposed && <span>{authorization(change)}</span>}
          {change.reason && <span>{change.reason}</span>}
          <span>{[
            change.owns.length ? `Owns ${change.owns.join(", ")}` : "",
            change.contributes.length ? `Contributes to ${change.contributes.join(", ")}` : "",
          ].filter(Boolean).join(" · ")}</span>
          {change.after.map((edge) => <span key={edge.change}>After {edge.change} · {edge.reason}</span>)}
          <DocumentText title="Execution specification" text={change.specification} />
        </div>
      ))}
    </>
  );
}

function History({ client, record, open, load }: { client: Calls; record: DeliveryRecord; open?: Open; load?: LoadArtifact }) {
  const [selected, setSelected] = useState<DeliveryDecision>();
  const past = useDelivery(client, selected ? record.contract : "", "", undefined, selected);
  const showing = (decision: DeliveryDecision) => selected?.plan === decision.plan &&
    selected.version === decision.version && selected.snapshot === decision.snapshot;
  return (
    <details>
      <summary>Agreement and Plan history · {record.decisions.length} decisions</summary>
      {record.ownerVersion > 0n && (
        <DocumentText title={`Owner baseline · v${record.ownerVersion}`} text={record.ownerBody} />
      )}
      {record.decisions.slice().reverse().map((decision, index) => (
        <div class="delivery-row" key={index}>
          <div class="delivery-links">
            <b>{`${decision.actor} · ${decision.action} · v${decision.version}`}</b>
            {decision.plan > 0n && (
              <button type="button" class="link" aria-expanded={showing(decision)}
                onClick={() => setSelected(showing(decision) ? undefined : decision)}>
                {decision.snapshot ? `Judgment · ${decision.snapshot}` : `Plan ${decision.plan}`}
              </button>
            )}
            <span>{clock(decision.at)}</span>
          </div>
          {decision.session && <span>Session · {decision.session}</span>}
          {decision.changedRows.length > 0 && <span>Changed {decision.changedRows.join(", ")}</span>}
          {decision.quote && <span>“{decision.quote}”</span>}
          <span>{decision.reason}</span>
        </div>
      ))}
      {past.error && <ReadError error={past.error} reload={past.reload} />}
      {past.record?.plan && (
        <div class="delivery-row" aria-label={selected?.snapshot ? "Filed judgment" : "Historical Plan"}>
          <b>{`Plan ${past.record.plan.revision} · agreement v${past.record.version}`}</b>
          <Graph graph={past.record.plan} open={open} proposed={past.record.state === "proposed"} />
          <Proof record={past.record} open={open} load={load} />
          <DocumentText title="Agreement at this revision" text={past.record.body} />
        </div>
      )}
    </details>
  );
}

function Proof({ record, open, load }: { record: DeliveryRecord; open?: Open; load?: LoadArtifact }) {
  const [log, setLog] = useState("");
  return (
    <>
      {record.judgment && <p>{record.judgment}</p>}
      {record.requirements.map((req) => (
        <details key={req.id}>
          <summary><IdChip id={req.id} /> {req.claim} · {req.verdict?.verdict || "awaiting judgment"}</summary>
          <div class="delivery-row">
            <span>{req.verdict?.reason || req.conclusion}</span>
            <span>{[req.owner, ...req.contributors].filter(Boolean).join(" · ")}</span>
            {req.verdict?.runs.length ? <span>Judged on {req.verdict.runs.join(", ")}</span> : null}
            {req.evidence.map((proof) => (
              <div class="delivery-row" key={proof.run}>
                <div class="delivery-links">
                  {open && proof.change ? (
                    <button type="button" class="link" onClick={() => open(proof.change)}>{proof.change}</button>
                  ) : proof.change}
                  <span>{`${proof.task} · v${proof.version} · Plan ${proof.plan} · ${proof.revision}`}</span>
                </div>
                <span>{[proof.run, proof.target, proof.phase, proof.verdict, proof.reason].filter(Boolean).join(" · ")}</span>
                {!proof.applicable && <span>Historical evidence · {proof.inapplicableReason || "not applicable"}</span>}
                <DocumentText title="Evidence specification" text={proof.specification} />
                {load && proof.run && (
                  <>
                    <button class="link" type="button" aria-expanded={log === proof.run}
                      onClick={() => setLog(log === proof.run ? "" : proof.run)}>Run log · {proof.run}</button>
                    {log === proof.run && <RunLog run={proof.run} stderr={false} loadArtifact={load} />}
                  </>
                )}
              </div>
            ))}
          </div>
        </details>
      ))}
    </>
  );
}

// The owner may be asked about the agreement, about execution alone, or about a threat
// without a replacement proposal. The two baselines move independently.
export function proposalChoices(record: DeliveryRecord) {
  const keep = `leaves v${record.version} and Plan ${record.plan?.revision} in effect.`;
  if (record.pendingBody) {
    const plan = record.pendingPlan ? ` and Plan ${record.pendingPlan.revision}` : "";
    return {
      accept: "Accept revision",
      reject: "Reject revision",
      scope: `Accept revision adopts the full proposed agreement${plan}, including the changes above. Reject revision ${keep}`,
    };
  }
  if (record.pendingPlan) {
    const accept = `Accept Plan ${record.pendingPlan.revision}`;
    return {
      accept,
      reject: "Reject Plan",
      scope: `${accept} changes execution only. Your agreement baseline remains v${record.ownerVersion}. Reject Plan ${keep}`,
    };
  }
  return {
    accept: "Accept risk",
    reject: "Reject risk",
    scope: "Record whether you accept this risk. Neither answer changes the agreement or Plan.",
  };
}

export interface ExceptionChoice {
  checked: string[];
  reason: string;
}

export function DeliveryWork(props: {
  client: Calls;
  record: DeliveryRecord;
  versions: ContractVersion[];
  exceptions: ExceptionChoice;
  onExceptions: (checked: string[], reason: string) => void;
  ready: boolean;
  onChange?: Open;
  onDesign?: Open;
  load?: LoadArtifact;
  disabled: boolean;
  start?: () => void;
  error?: string;
  decide: (action: "accept" | "reject", reason: string) => void;
  reload: () => void;
}): JSX.Element {
  const { record, client, onChange, onDesign, disabled, decide, load } = props;
  const [words, setWords] = useState("");
  const ask = record.decisions.slice().reverse().find((decision) => decision.action === "ask");
  const proposed = record.state === "proposed";
  const choices = proposalChoices(record);
  const { checked, reason } = props.exceptions;
  return (
    <section class="contract-work delivery" aria-label="Delivery Plan">
      <div class="sec" data-hue="live">
        <Icon name="pools" />
        <span class="name">{`Plan ${record.plan?.revision} · agreement v${record.version}`}</span>
        {!proposed && <span class="n">{progress(record)}</span>}
      </div>
      <div class="delivery-links">
        <DesignLink record={record} open={onDesign} />
        {record.ownerVersion > 0n && <span>{`Owner baseline v${record.ownerVersion} · Plan ${record.acceptedPlan}`}</span>}
        <button type="button" class="link" onClick={props.reload}>Refresh delivery</button>
      </div>
      {proposed && (
        <p>{`Acceptance covers the full agreement v${record.version}, including all requirements and evidence criteria, and starts every Change in Plan ${record.plan?.revision} in dependency order.`}</p>
      )}
      {proposed && record.openItems.length > 0 && (
        <section class="delivery-row" aria-label="Accept open items">
          <b>Open items</b>
          <p>Resolve these first, or explicitly accept each risk. Starting closes the selected questions without answers and records your reason.</p>
          {record.openItems.map((item) => (
            <label key={item.ref}>
              <input type="checkbox" value={item.ref} checked={checked.includes(item.ref)} disabled={disabled}
                onChange={(event) => props.onExceptions(event.currentTarget.checked
                  ? [...checked, item.ref] : checked.filter((id) => id !== item.ref), reason)} />
              {` Accept ${item.ref} open · ${item.text}`}
            </label>
          ))}
          <textarea aria-label="Reason for accepting open items" placeholder="Why accept these risks?" value={reason}
            disabled={disabled} onInput={(event) => props.onExceptions(checked, event.currentTarget.value)} />
        </section>
      )}
      {props.error && !proposed && <p class="inote error" role="alert">{props.error}</p>}
      {record.state === "awaiting_owner" && (
        <section class="delivery-row" aria-label="Your decision">
          <b>Waiting for your decision · {ask?.actor}</b>
          <p>{ask?.reason}</p>
          {ask?.quote && <span>“{ask.quote}”</span>}
          <Proposal record={record} versions={props.versions} />
          <DocumentText title="Owner baseline" text={record.ownerBody} />
          <DocumentText title="Current agreement" text={record.body} />
          <DocumentText title="Proposed agreement" text={record.pendingBody} />
          {record.pendingPlan && <><b>Proposed Plan</b><Graph graph={record.pendingPlan} proposed /></>}
          <p>{choices.scope}</p>
          <textarea aria-label="Reason for your decision" placeholder="Reason for your decision (optional)" value={words}
            onInput={(event) => setWords(event.currentTarget.value)} />
          <div class="delivery-links">
            <button type="button" class="btn primary" disabled={disabled || !record.pendingSeq}
              onClick={() => decide("accept", words)}>{choices.accept}</button>
            <button type="button" class="btn" disabled={disabled || !record.pendingSeq}
              onClick={() => decide("reject", words)}>{choices.reject}</button>
          </div>
        </section>
      )}
      {record.pendingPlan && record.state === "awaiting_owner" && <b>Current Plan</b>}
      {record.plan && <Graph graph={record.plan} open={onChange} proposed={proposed} />}
      {!proposed && <Proof record={record} open={onChange} load={load} />}
      {props.start && <button class="btn primary" type="button" onClick={props.start} disabled={disabled || !props.ready}>
        {`Start Plan ${record.plan?.revision}`}
      </button>}
      <History client={client} record={record} open={onChange} load={load} />
    </section>
  );
}
