package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The tag of a design's own page. */
internal const val DESIGN_SCREEN_TAG = "design-screen"

private const val DESIGN_LOADING = "Loading..."
private const val DESIGN_NOT_FOUND = "design not found"
private const val DESIGN_NOT_READ = "design unavailable"

/**
 * A design's own page, for a design the inbox's tree or a project's page draws on its own row, with no conversation drawn
 * that works it (round 8, F1: a thing on its own row keeps its page). Its title row names it by its short name with
 * Back, which calls [onBack]; under it the design's page, read from Designs.Get, whose questions answer in place, whose
 * findings are decided in place, and whose contract rows call [onOpenContract] with the contract's id. A research report's
 * Became links call [onOpenRow] with the contract's id and the row's.
 */
@Composable
internal fun DesignScreen(
    client: OrreryClient,
    designId: String,
    onBack: () -> Unit,
    onOpenContract: (String) -> Unit,
    onOpenRow: (String, String) -> Unit,
    now: () -> Long = { System.currentTimeMillis() / 1000 },
) {
    val scope = rememberCoroutineScope()
    val stages = remember(client, designId) { DesignStages(client, scope) }
    LaunchedEffect(designId) { stages.start(designId) }
    Column(modifier = Modifier.fillMaxSize().testTag(DESIGN_SCREEN_TAG)) {
        TitleRow(crumbs = listOf(Crumb(contractSlug(designId))), onBack = onBack)
        val note = Modifier.padding(OrreryTokens.Space.sixteen)
        when (val load = stages.loadOf(designId)) {
            is DesignLoad.Loaded -> DesignPage(
                client = client,
                record = load.record,
                now = now(),
                thread = { question -> DesignQuestionThread(stages, load.record, question, onOther = null, answerPlace = AnswerPlace.DESIGN) },
                onOpenContract = onOpenContract,
                modifier = Modifier.weight(1f),
                onOpenRow = onOpenRow,
                decide = stages.decideOf(designId),
            )
            DesignLoad.Loading -> InlineNote(DESIGN_LOADING, NoteTone.Quiet, note)
            DesignLoad.Missing -> InlineNote(DESIGN_NOT_FOUND, NoteTone.Quiet, note)
            DesignLoad.Failed -> InlineNote(DESIGN_NOT_READ, NoteTone.Error, note)
        }
    }
}
