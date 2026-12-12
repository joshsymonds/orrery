package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Checkbox
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.EvidenceRunRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryPlan
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryProof
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException

internal fun DeliveryRecord.summary(): String =
    dotted("Agreement v$version", "Plan ${plan.revision}", deliveryStatus(state)?.pill?.text ?: state.replace('_', ' '))

@Composable
private fun Caption(words: String) {
    if (words.isNotBlank()) Text(words, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
}

@Composable
private fun Heading(words: String) {
    Text(words.inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.two)
}

@Composable
private fun Well(content: @Composable () -> Unit) {
    Column(
        Modifier.fillMaxWidth().background(OrreryTokens.Surface.well).padding(OrreryTokens.Space.twelve),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) { content() }
}

/** The same Plan on the full page and the conversation sheet. Only the current record can send decisions. */
@Composable
internal fun DeliveryPanel(
    client: OrreryClient,
    record: DeliveryRecord,
    versions: List<ContractVersionRow>,
    proposed: Boolean,
    selected: Set<String>,
    toggle: (String) -> Unit,
    ways: RecordWays,
    sending: Boolean,
    refresh: () -> Unit,
    answer: (action: String, reason: String, quote: String) -> Unit,
) {
    Column(Modifier.fillMaxWidth().testTag("delivery"), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
        Text(record.summary(), style = OrreryTokens.Type.title)
        if (record.ownerVersion > 0) Caption("Owner baseline · v${record.ownerVersion} · Plan ${record.acceptedPlan}")
        FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            if (record.design.isNotBlank() && (ways.onOpenDesign != null || ways.openDesignById != null)) {
                Btn("Design · ${contractSlug(record.design)}", {
                    ways.onOpenDesign?.invoke() ?: ways.openDesignById?.invoke(record.design)
                }, Modifier.testTag("delivery-design"))
            }
            Btn("Refresh", refresh, variant = BtnVariant.QUIET, enabled = !sending)
        }
        if (record.pendingSeq != 0L) Proposal(record, versions, sending, answer)
        if (record.acceptedPlan == 0L) BeginScope(record, proposed, selected, toggle, sending)
        Plan(record.plan, ways.onOpenEpic.takeIf { record.state != "proposed" })
        Progress(client, record, ways.onOpenEpic)
        if (record.decisionsCount > 0) {
            Heading("Agreement and Plan history")
            record.decisionsList.asReversed().forEach { decision ->
                Well {
                    Text(dotted(decision.actor, decision.action, "v${decision.version}", "Plan ${decision.plan}"), style = OrreryTokens.Type.body)
                    Caption(dotted(decision.session, if (decision.at == 0L) "" else contractClock(decision.at)))
                    Caption(decision.reason)
                    if (decision.quote.isNotBlank()) Caption("“${decision.quote}”")
                    if (decision.changedRowsCount > 0) Caption("Changed · ${decision.changedRowsList.joinToString()}")
                    if (decision.snapshot.isNotEmpty() || decision.plan > 0 && decision.plan != record.plan.revision) {
                        History(client, record.contract, decision, ways.onOpenEpic)
                    }
                }
            }
        }
    }
}

@Composable
private fun BeginScope(record: DeliveryRecord, proposed: Boolean, selected: Set<String>, toggle: (String) -> Unit, sending: Boolean) {
    val count = record.plan.changesCount
    val changes = if (count == 1) "1 Change" else "$count Changes in dependency order"
    val scope = if (proposed) {
        "Accept covers all of agreement v${record.version} and Plan ${record.plan.revision}. It starts $changes."
    } else {
        "Start applies Plan ${record.plan.revision} to the already accepted agreement v${record.version}. It starts $changes."
    }
    Text(scope, Modifier.testTag("delivery-begin-scope"), style = OrreryTokens.Type.body)
    if (record.openItemsCount == 0) return
    Well {
        Heading("Open items")
        Caption("Resolve each item or accept it open. Starting closes selected questions without an answer, accepts findings as risks and waives any selected missing discovery.")
        record.openItemsList.forEach { item ->
            val checked = item.ref in selected
            Row(
                Modifier.fillMaxWidth().testTag("delivery-open:${item.ref}")
                    .toggleable(value = checked, enabled = !sending, role = Role.Checkbox) { toggle(item.ref) },
            ) {
                Checkbox(checked = checked, onCheckedChange = null, enabled = !sending)
                Text("Accept ${item.ref} open · ${item.text}", style = OrreryTokens.Type.body)
            }
        }
    }
}

@Composable
private fun Plan(plan: DeliveryPlan, open: ((String) -> Unit)?) {
    Caption(plan.reason)
    plan.changesList.forEach { change ->
        Well {
            val title = dotted("Change ${change.id}", change.title)
            // A proposed Plan reserves authorization numbers before an execution exists.
            val activated = change.phase.isNotBlank()
            if (activated && open != null) {
                Btn(title, { open(change.id) }, Modifier.testTag("delivery-change:${change.id}"))
            } else {
                Text(title, style = OrreryTokens.Type.body)
            }
            Caption(dotted(change.phase, change.releasedRevision))
            Caption(dotted(change.host, change.repository, change.base, change.target))
            if (change.workflow.isNotBlank()) Caption("Workflow · ${change.workflow}")
            Caption(change.reason)
            if (change.ownsCount > 0) Caption("Owns ${change.ownsList.joinToString()}")
            if (change.contributesCount > 0) Caption("Contributes to ${change.contributesList.joinToString()}")
            change.afterList.forEach { Caption("After ${it.change} · ${it.reason}") }
            if (activated && change.authorizedPlan > 0) Caption("Authorized by v${change.authorizedVersion} · Plan ${change.authorizedPlan}")
            Document("Execution details", change.specification)
        }
    }
}

@Composable
private fun Progress(client: OrreryClient, record: DeliveryRecord, open: ((String) -> Unit)?) {
    if (record.requirementsCount == 0) return
    Heading("Requirements · combined evidence")
    Caption(record.judgment)
    record.requirementsList.forEach { requirement ->
        Well {
            Text(dotted(requirement.id, requirement.claim), style = OrreryTokens.Type.body)
            Caption(requirement.conclusion)
            Caption(dotted(requirement.owner, requirement.contributorsList.joinToString()))
            if (requirement.hasVerdict()) {
                Heading(requirement.verdict.verdict)
                Caption(requirement.verdict.reason)
            } else {
                Caption("Awaiting combined judgment")
            }
            requirement.evidenceList.forEach { proof ->
                val cited = proof.run in requirement.verdict.runsList
                Caption(dotted(if (cited) "Cited" else "", proof.run, proof.task, proof.phase, proof.verdict))
                Caption(dotted("v${proof.version}", "Plan ${proof.plan}", proof.target, proof.revision))
                Caption(proof.reason)
                if (!proof.applicable) Caption(dotted("Historical evidence", proof.inapplicableReason))
                if (open != null && proof.change.isNotBlank()) {
                    Btn("Open Change ${proof.change}", { open(proof.change) }, variant = BtnVariant.QUIET)
                }
                Document("Evidence specification", proof.specification)
                if (proof.run.isNotEmpty()) Run(client, proof)
            }
        }
    }
}

@Composable
private fun Run(client: OrreryClient, proof: DeliveryProof) {
    var expanded by remember(proof) { mutableStateOf(false) }
    Btn(if (expanded) "Hide evidence" else "Read evidence", { expanded = !expanded }, variant = BtnVariant.QUIET)
    if (!expanded) return
    var run by remember(proof) { mutableStateOf<EvidenceRunRow?>(null) }
    var note by remember(proof) { mutableStateOf("Reading evidence…") }
    LaunchedEffect(proof) {
        try {
            run = withContext(Dispatchers.IO) {
                client.epic(proof.change)?.requirements?.flatMap { it.runs }?.firstOrNull { it.id == proof.run }
            }
            if (run == null) {
                note = withContext(Dispatchers.IO) { client.artifact(proof.run, "")?.data?.decodeToString() } ?: "No log recorded."
            }
        } catch (failure: IOException) {
            note = failure.message ?: "Evidence unavailable"
        }
    }
    val found = run
    if (found == null) SelectionContainer { Caption(note) } else EvidenceRuns(0, listOf(found), client::artifact)
}

@Composable
private fun Proposal(
    record: DeliveryRecord,
    versions: List<ContractVersionRow>,
    sending: Boolean,
    answer: (String, String, String) -> Unit,
) {
    var words by remember(record.contract, record.pendingSeq) { mutableStateOf("") }
    Well {
        Heading("Waiting on your decision")
        val ask = record.decisionsList.lastOrNull { it.action == "ask" }
        Text(ask?.reason.orEmpty(), Modifier.testTag("delivery-question"), style = OrreryTokens.Type.body, color = OrreryTokens.Role.attention)
        if (ask != null) Caption(dotted("Proposed by ${ask.actor}", ask.session))
        val delta = remember(record) { proposalChanges(record) }
        Heading("Changes since your last acceptance")
        delta.forEach { change ->
            Heading(change.label)
            Caption("Owner baseline · ${change.baseline}")
            if (change.current != change.baseline) Caption("Current · ${change.current}")
            Text("Proposed · ${change.proposed}", style = OrreryTokens.Type.body)
        }
        val decisions = record.decisionsList
        // A plan-only answer or an endorsement without edits does not advance the owner agreement baseline.
        val baseline = decisions.indices.lastOrNull { index ->
            val decision = decisions[index]
            decision.actor == "owner" && decision.version == record.ownerVersion &&
                (decision.action == "begin" || decision.action == "revise" ||
                    decision.action == "accept" && decisions.getOrNull(index - 1)?.version != decision.version)
        } ?: -1
        decisions.drop(baseline + 1).filterNot { it === ask }.forEachIndexed { index, decision ->
            val revision = versions.firstOrNull { it.version == decision.version && decision.action == "revise" }
            val changed = (decision.changedRowsList + revision?.changedSections.orEmpty()).distinct().joinToString()
            Column(Modifier.testTag("delivery-since:$index").semantics(mergeDescendants = true) {}) {
                Text(dotted(decision.actor, decision.session, decision.action, "v${decision.version}", "Plan ${decision.plan}", changed), style = OrreryTokens.Type.body)
                Caption(decision.reason)
            }
        }
        Document("Owner baseline · v${record.ownerVersion}", record.ownerBody)
        Document("Current agreement · v${record.version}", record.body)
        Document("Proposed agreement", record.pendingBody, initial = delta.isEmpty())
        if (record.hasPendingPlan()) {
            Heading("Proposed Plan ${record.pendingPlan.revision}")
            Plan(record.pendingPlan, null)
        }
        val baselineWords = if (record.ownerVersion > 0) ", including changes since your v${record.ownerVersion} baseline" else ""
        val threat = record.pendingBody.isBlank() && !record.hasPendingPlan()
        val scope = when {
            threat -> "Your answer addresses only this risk. Neither answer changes the agreement or Plan."
            record.pendingBody.isBlank() -> "Accept applies only the proposed Plan. It does not accept intervening agreement edits. Reject leaves Plan ${record.plan.revision} in effect."
            else -> "Accept applies the entire proposed agreement and Plan$baselineWords. Reject leaves v${record.version} and Plan ${record.plan.revision} in effect."
        }
        Text(scope, Modifier.testTag("delivery-proposal-scope"), style = OrreryTokens.Type.body)
        OutlinedTextField(
            words, { words = it }, Modifier.fillMaxWidth().testTag("delivery-words"),
            enabled = !sending, label = { Text("Your reason (optional)") },
        )
        val acceptLabel = if (threat) "Accept the stated risk" else "Accept and apply proposal"
        val rejectLabel = if (threat) "Reject the stated risk" else "Reject proposal"
        Btn(acceptLabel, {
            answer("accept", words.trim().ifEmpty { acceptLabel }, words.trim())
        }, Modifier.testTag("delivery-accept"), variant = BtnVariant.PRIMARY, enabled = !sending)
        Btn(rejectLabel, {
            answer("reject", words.trim().ifEmpty { rejectLabel }, words.trim())
        }, Modifier.testTag("delivery-reject"), enabled = !sending)
    }
}

private data class Difference(val label: String, val baseline: String, val current: String, val proposed: String)

/** Show differences by canonical id, including removals. The full texts stay available for every field. */
private fun proposalChanges(record: DeliveryRecord): List<Difference> {
    fun terms(body: String): Map<String, String> {
        if (body.isBlank()) return emptyMap()
        val values = linkedMapOf<String, String>()
        fun visit(label: String, value: Any) {
            when (value) {
                is JSONObject -> {
                    if (value.length() == 0) values[label] = "{}"
                    for (key in value.keys()) visit(dotted(label, key), value.get(key))
                }
                is JSONArray -> {
                    if (value.length() == 0) values[label] = "[]"
                    val ids = (0 until value.length()).map { value.optJSONObject(it)?.optString("id").orEmpty() }
                    val keyed = ids.isNotEmpty() && ids.none { it.isBlank() } && ids.distinct().size == ids.size
                    if (keyed) values[dotted(label, "order")] = ids.joinToString()
                    for (index in ids.indices) {
                        visit(dotted(label, if (keyed) ids[index] else "${index + 1}"), value.get(index))
                    }
                }
                else -> values[label] = value.toString().ifEmpty { "(empty)" }
            }
        }
        visit("", JSONObject(body))
        return values
    }
    val proposedBody = record.pendingBody.ifBlank { record.body }
    return try {
        val baseline = terms(record.ownerBody)
        val current = terms(record.body)
        val proposal = terms(proposedBody)
        (baseline.keys + current.keys + proposal.keys).mapNotNull { key ->
            if (baseline[key] == proposal[key] && current[key] == proposal[key]) return@mapNotNull null
            Difference(key, baseline[key] ?: "Not present", current[key] ?: "Not present", proposal[key] ?: "Removed")
        }
    } catch (_: JSONException) {
        listOf(Difference("Agreement", record.ownerBody, record.body, proposedBody))
    }
}

@Composable
private fun Document(label: String, body: String, initial: Boolean = false) {
    if (body.isBlank()) return
    var expanded by remember(body) { mutableStateOf(initial) }
    Btn(if (expanded) "Hide · $label" else label, { expanded = !expanded }, variant = BtnVariant.QUIET)
    if (expanded) {
        val text = remember(body) {
            try {
                JSONObject(body).toString(2)
            } catch (_: JSONException) {
                body
            }
        }
        SelectionContainer { Caption(text) }
    }
}

@Composable
private fun History(client: OrreryClient, contract: String, decision: DeliveryDecision, open: ((String) -> Unit)?) {
    val request = remember(contract, decision) {
        DeliveryGetRequest.newBuilder().setContract(contract).setPlan(decision.plan)
            .setVersion(decision.version).setSnapshot(decision.snapshot).build()
    }
    var expanded by remember(request) { mutableStateOf(false) }
    val judgment = decision.snapshot.isNotEmpty()
    val title = if (judgment) "judgment · ${decision.snapshot}" else "Plan ${decision.plan}"
    Btn(
        if (expanded) "Hide $title" else "Read $title", { expanded = !expanded },
        if (judgment) Modifier.testTag("delivery-judgment:${decision.snapshot}") else Modifier, variant = BtnVariant.QUIET,
    )
    if (!expanded) return
    var historical by remember(request) { mutableStateOf<DeliveryRecord?>(null) }
    var message by remember(request) { mutableStateOf("Reading $title…") }
    LaunchedEffect(request) {
        try {
            historical = withContext(Dispatchers.IO) { client.delivery(request) }
            if (historical == null) message = "$title not found"
        } catch (failure: IOException) {
            message = failure.message ?: "$title unavailable"
        }
    }
    val read = historical
    if (read == null) {
        Caption(message)
    } else {
        Document("Agreement v${read.version}", read.body)
        Plan(read.plan, open)
        Progress(client, read, open)
    }
}
