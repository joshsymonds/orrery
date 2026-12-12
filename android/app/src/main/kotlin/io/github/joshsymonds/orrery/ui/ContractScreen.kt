package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.IOException
import java.time.ZoneId

/** The tag of a contract's screen, and of a contract's body on the phone sheet. */
internal const val CONTRACT_SCREEN_TAG = "contract-screen"

/**
 * A contract on a screen of its own, for the ways to it outside a conversation's sheet: the crumbs orrery, the contract's
 * short name and contract, then round 8's contract page ([ContractRecord]) with the design it belongs to, read from the
 * designs list and Designs.Get so its questions, band and start order are drawn. A contract Contracts.Get does not hold,
 * the contract of an epic made before contracts had records, is drawn from Epics.Get, frozen. The orrery crumb calls
 * [onHome]; back and the name crumb call [onBack]. [live] is whether the conversation that works it is live; [onAbout] and
 * [onTalk] go to that conversation, [onOpenEpic] to the epic, [onOpenContract] to another contract of its design and
 * [onOpenWriter] to the conversation that wrote it, which [writerOf] names off the main thread. [row] is the row the page
 * opens at, null for its top.
 */
@Composable
fun ContractScreen(
    client: OrreryClient,
    epicId: String,
    onBack: () -> Unit,
    onHome: () -> Unit,
    modifier: Modifier = Modifier,
    live: Boolean = false,
    onAbout: ((RowAbout) -> Unit)? = null,
    onTalk: (() -> Unit)? = null,
    onOpenEpic: ((String) -> Unit)? = null,
    onOpenContract: ((String) -> Unit)? = null,
    onOpenWriter: ((String) -> Unit)? = null,
    onOpenDesign: ((String) -> Unit)? = null,
    writerOf: (String) -> String? = { null },
    row: String? = null,
) {
    val scope = rememberCoroutineScope()
    val stages = remember(client) { DesignStages(client, scope) }
    var owner by remember(client, epicId) { mutableStateOf<DesignRow?>(null) }
    LaunchedEffect(client, epicId) {
        owner = try {
            withContext(Dispatchers.IO) { client.designs() }.firstOrNull { design -> design.contracts.any { it.id == epicId } }
        } catch (_: IOException) {
            null
        }
    }
    LaunchedEffect(owner?.id) { owner?.let { stages.start(it.id) } }
    val load = owner?.let { stages.loadOf(it.id) }
    val design = (load as? DesignLoad.Loaded)?.record
    Column(modifier = modifier.fillMaxSize().testTag(CONTRACT_SCREEN_TAG)) {
        TitleRow(
            crumbs = listOf(Crumb("orrery", onHome), Crumb(contractSlug(epicId), onBack), Crumb("contract")),
            onBack = onBack,
        )
        ContractRecord(
            client = client,
            id = epicId,
            design = design,
            listed = design?.design ?: owner,
            live = live,
            writerOf = writerOf,
            ways = RecordWays(
                onTalk = onTalk,
                onAbout = onAbout,
                onOpenEpic = onOpenEpic,
                onOpenWriter = onOpenWriter,
                onOpenContract = onOpenContract,
                openDesignById = onOpenDesign,
            ),
            // A question's thread, with its messages from the design's log; this screen is outside any conversation, so
            // the thread links to none.
            thread = { question ->
                design?.let { record -> DesignQuestionThread(stages, record, question, onOther = null, answerPlace = AnswerPlace.CONTRACT) }
            },
            modifier = Modifier.weight(1f),
            stamp = load,
            missing = { EpicContract(client, epicId, onOpenEpic, onOpenContract) },
            reveal = row,
        )
    }
}

/** What the read of an epic's own contract found: nothing yet, the epic, no epic, or a failure. */
private sealed interface EpicContractRead {
    data object Loading : EpicContractRead

    data class Read(val detail: EpicDetail) : EpicContractRead

    data object Missing : EpicContractRead

    data object Failed : EpicContractRead
}

/**
 * The contract of an epic Contracts.Get holds no record of, as Epics.Get serves it: round 8's page, frozen, with its one
 * version accepted when the epic was stored, and no bar, since nothing can be done to it.
 */
@Composable
private fun EpicContract(client: OrreryClient, epicId: String, onOpenEpic: ((String) -> Unit)?, onOpenContract: ((String) -> Unit)?) {
    var read by remember(epicId) { mutableStateOf<EpicContractRead>(EpicContractRead.Loading) }
    LaunchedEffect(epicId) {
        read = try {
            val parent = withContext(Dispatchers.IO) { client.delivery(DeliveryGetRequest.newBuilder().setChange(epicId).build()) }
            if (parent != null && parent.contract != epicId && onOpenContract != null) {
                onOpenContract(parent.contract)
                return@LaunchedEffect
            }
            withContext(Dispatchers.IO) { client.epic(epicId) }?.let { EpicContractRead.Read(it) } ?: EpicContractRead.Missing
        } catch (_: IOException) {
            EpicContractRead.Failed
        }
    }
    val note = Modifier.padding(OrreryTokens.Space.sixteen)
    when (val current = read) {
        EpicContractRead.Loading -> InlineNote(READING_CONTRACT, NoteTone.Quiet, note)
        EpicContractRead.Missing -> InlineNote("Change not found", NoteTone.Quiet, note)
        EpicContractRead.Failed -> InlineNote(CONTRACT_UNAVAILABLE, NoteTone.Error, note, icon = true)
        is EpicContractRead.Read -> {
            val record = epicRecordOf(current.detail)
            if (record == null) {
                InlineNote("this Change has no contract", NoteTone.Quiet, note)
            } else {
                val view = contractViewOf(ContractInput(record = record, live = false, hasEpic = true, epic = current.detail))
                val accepted = record.versions.single().time
                ContractPage(
                    view = view.copy(
                        line = view.line.copy(
                            record = if (accepted <= 0L) "" else "accepted ${contractClock(accepted, ZoneId.systemDefault())}",
                            versions = emptyList(),
                        ),
                    ),
                    parts = PageParts(ways = RecordWays(onOpenEpic = onOpenEpic)),
                )
            }
        }
    }
}

/** An epic's contract as a record of one accepted version, from its detail, or null when the epic has no contract. */
private fun epicRecordOf(detail: EpicDetail): ContractRecordRow? {
    val contract = detail.contract ?: return null
    val epic = detail.epic
    return ContractRecordRow(
        contract = ContractRow(
            id = epic.id,
            repository = detail.repository,
            title = contract.title,
            care = contract.care,
            state = "accepted",
            version = 1L,
            openDecisions = 0L,
            conversation = "",
            created = contract.accepted,
            changed = contract.accepted,
        ),
        versions = listOf(
            ContractVersionRow(
                version = 1L,
                contract = contract,
                requirements = detail.requirements,
                decisions = emptyList(),
                words = "",
                writer = "",
                time = contract.accepted,
                changedRows = emptyList(),
                changedSections = emptyList(),
            ),
        ),
        states = emptyList(),
    )
}
