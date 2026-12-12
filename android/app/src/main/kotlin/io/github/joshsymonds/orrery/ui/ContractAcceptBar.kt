package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase

/** The tag of the accept bar's root node, the bar at a contract's foot (O.acceptBar in contract.js). */
internal const val ACCEPT_BAR_TAG = "accept-bar"

/** The tag of the bar's note: what is left, that nothing is, or what was done (O.acceptBar's note in contract.js). */
internal const val ACCEPT_BAR_NOTE_TAG = "accept-bar-note"

/** The tag of the bar's error, the reason a press was refused or did not land, drawn in place of its note. */
internal const val ACCEPT_BAR_ERROR_TAG = "accept-bar-error"

/** The tag of the bar's by-mark, who accepted or set the contract aside, which carries the maker as [MakerKey]. */
internal const val ACCEPT_BAR_BY_TAG = "accept-bar-by"

/** The tag of the bar's Accept control, which accepts the contract at its version (the Accept of O.acceptBar in contract.js). */
internal const val ACCEPT_TAG = "accept-bar-accept"

/** The tag of the bar's Set aside control, which opens the sheet that sets the contract aside (O.acceptBar in contract.js). */
internal const val SET_ASIDE_TAG = "accept-bar-set-aside"

/** The tag of the bar's Reopen control, which proposes a set-aside contract again (O.acceptBar in contract.js). */
internal const val REOPEN_TAG = "accept-bar-reopen"

/** The tag of the bar's Talk about it control, which opens the conversation about the contract (O.acceptBar in contract.js). */
internal const val TALK_TAG = "accept-bar-talk"

/** The tag of the bar's Open its epic control, which opens the epic an accepted contract became (O.acceptBar in contract.js). */
internal const val OPEN_EPIC_TAG = "accept-bar-open-epic"

/** The tag of the bar's Read vN control, which draws the newer version Accept found (the newer state of O.acceptBar). */
internal const val READ_NEWER_TAG = "accept-bar-read-newer"

/** The tag of the set-aside sheet's words box, where the owner says why in his own words (O.asideSheet in contract.js). */
internal const val SET_ASIDE_WORDS_TAG = "accept-bar-set-aside-words"

/** The tag of the set-aside sheet's Set aside control, enabled once words are typed (O.asideSheet in contract.js). */
internal const val SET_ASIDE_CONFIRM_TAG = "accept-bar-set-aside-confirm"

/** The tag of the set-aside sheet's Keep it proposed control, which closes the sheet (O.asideSheet in contract.js). */
internal const val SET_ASIDE_KEEP_TAG = "accept-bar-set-aside-keep"

/** The tag of the set-aside sheet's sentence, what setting the contract aside does (O.asideSheet in contract.js). */
internal const val SET_ASIDE_SENTENCE_TAG = "accept-bar-set-aside-sentence"

/**
 * What the accept bar draws (O.acceptBar in contract.js). [Drafting]: no version is proposed yet. [Revising]: the
 * Director writes the version after [Revising.version]. [Closed]: things are [Closed.left] to settle, or an older version
 * is drawn when none are named. [Ready]: nothing is left. [Ended]: the contract's conversation has ended, and Accept is
 * offered when it is [Ended.ready]. [Sending]: Accept was pressed and has not answered. [Newer]: Accept found a newer
 * version than the one read. [Accepted] and [Aside]: what was done, by whom.
 */
internal sealed interface FootState {
    data object Drafting : FootState

    data class Revising(val version: Long) : FootState

    data class Closed(val left: List<String>) : FootState

    data class Ready(val version: Long) : FootState

    data class Ended(val version: Long, val ready: Boolean) : FootState

    data class Sending(val version: Long) : FootState

    data class Newer(val read: Long, val newest: Long) : FootState

    data class Accepted(val version: Long, val by: MadeBy?, val epic: Boolean) : FootState

    data class Aside(val at: String, val by: MadeBy?) : FootState
}

/** The set-aside sheet while it is open: the contract's [name], what setting it aside does, the [words] typed, and [sending]. */
internal data class AsideForm(val name: String, val sentence: String, val words: String, val sending: Boolean)

/**
 * The bar's controls. Each is offered only when it is given: Talk about it, Set aside…, Accept, Read the newer version,
 * Open its epic, Reopen; then the set-aside sheet's own: its words changed, Keep it proposed, and Set aside with the words.
 */
internal class FootActions(
    val onTalk: (() -> Unit)? = null,
    val onSetAside: (() -> Unit)? = null,
    val onAccept: (() -> Unit)? = null,
    val planRevision: Long? = null,
    val sending: Boolean = false,
    val deliveryStatus: String? = null,
    val onRefreshPlan: (() -> Unit)? = null,
    val outstanding: List<String> = emptyList(),
    val acceptedOpen: List<String> = emptyList(),
    val onReadNewer: (() -> Unit)? = null,
    val onOpenEpic: (() -> Unit)? = null,
    val onReopen: (() -> Unit)? = null,
    val onAsideWords: (String) -> Unit = {},
    val onAsideCancel: () -> Unit = {},
    val onAsideSend: () -> Unit = {},
)

private const val ACCEPTING = "accepting…"
private const val DRAFTING_NOTE = "Still being drafted. It can be accepted once it is proposed."
private const val READY_NOTE = "Nothing is left to settle. Accept here, or say so in the conversation."
private const val ENDED_NOTE =
    "Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes " +
        "the design up."
private const val OLDER_NOTE = "This is not the newest version. Read the newest to accept it."
private const val ASIDE_TOUCH_NOTE = "Set aside: nothing is built from it, and it keeps its versions."
private const val ASIDE_WORDS_LABEL = "Why, in your words"

/**
 * The bar at a contract's foot (O.acceptBar in contract.js and web/src/contractfoot.tsx): its note, then its controls in
 * the order Talk about it, Set aside…, Accept. Accept reads "Accept vN" while it can be pressed and "Accept" while it
 * cannot. An [error], a refusal or a note the last press drew, replaces the note in the bar with the warn mark, or shows
 * in the set-aside sheet while the sheet is open. On the phone setting aside is a sheet over the page, [aside] while it is
 * open. The root node carries [ACCEPT_BAR_TAG].
 */
@Composable
internal fun ContractAcceptBar(
    state: FootState,
    actions: FootActions,
    modifier: Modifier = Modifier,
    error: String = "",
    aside: AsideForm? = null,
) {
    val barError = if (aside == null) error else ""
    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(OrreryTokens.Surface.raised, RoundedCornerShape(OrreryTokens.Radius.two))
            .padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.eight)
            .testTag(ACCEPT_BAR_TAG),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        if (barError.isNotEmpty()) {
            InlineNote(barError, NoteTone.Error, Modifier.testTag(ACCEPT_BAR_ERROR_TAG), icon = true)
        } else {
            val waiting = actions.planRevision == 0L && (state is FootState.Ready || state is FootState.Ended && state.ready)
            when {
                actions.outstanding.isNotEmpty() -> InlineNote(
                    "Resolve or explicitly accept open: ${actions.outstanding.joinToString()}.",
                    NoteTone.Quiet, Modifier.testTag(ACCEPT_BAR_NOTE_TAG),
                )
                actions.acceptedOpen.isNotEmpty() && (state is FootState.Ready || state is FootState.Accepted || state is FootState.Ended && state.ready) ->
                    InlineNote("Accepting open: ${actions.acceptedOpen.joinToString()}.", NoteTone.Quiet, Modifier.testTag(ACCEPT_BAR_NOTE_TAG))
                actions.deliveryStatus != null -> InlineNote(actions.deliveryStatus, NoteTone.Quiet, Modifier.testTag(ACCEPT_BAR_NOTE_TAG))
                waiting && actions.onRefreshPlan != null -> {
                    val ended = if (state is FootState.Ended) "Its conversation has ended. " else ""
                    InlineNote(
                        "${ended}Waiting for a Plan. Tap to refresh.",
                        NoteTone.Quiet,
                        Modifier.testTag(ACCEPT_BAR_NOTE_TAG)
                            .clickable(enabled = !actions.sending, role = Role.Button, onClick = actions.onRefreshPlan),
                    )
                }
                else -> BarNote(state, aside != null)
            }
        }
        BarBy(state)
        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight, Alignment.End),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            BarControls(state, actions)
        }
    }
    if (aside != null) AsideSheet(aside, actions, error)
}

/** The bar's note for [state]; while the set-aside sheet is open over a closed or ready bar, what setting aside does. */
@Composable
private fun BarNote(state: FootState, asideOpen: Boolean) {
    val tag = Modifier.testTag(ACCEPT_BAR_NOTE_TAG)
    if (asideOpen && (state is FootState.Closed || state is FootState.Ready)) {
        InlineNote(ASIDE_TOUCH_NOTE, NoteTone.Quiet, tag)
        return
    }
    when (state) {
        FootState.Drafting -> InlineNote(DRAFTING_NOTE, NoteTone.Quiet, tag)
        is FootState.Revising -> InlineNote(
            "The Director is revising v${state.version}. Accept opens again when v${state.version + 1} is proposed.",
            NoteTone.Quiet,
            tag,
        )
        is FootState.Closed -> InlineNote(
            if (state.left.isEmpty()) OLDER_NOTE else leftSentence(state.left),
            NoteTone.Quiet,
            tag,
        )
        is FootState.Ready -> InlineNote(READY_NOTE, NoteTone.Ok, tag, icon = true)
        is FootState.Ended -> InlineNote(ENDED_NOTE, NoteTone.Quiet, tag)
        is FootState.Sending -> InlineNote(ACCEPTING, NoteTone.Quiet, tag)
        is FootState.Newer -> InlineNote(
            "v${state.newest} arrived while you were reading v${state.read}. Nothing was accepted. Read what changed, " +
                "then accept.",
            NoteTone.Error,
            tag,
            icon = true,
        )
        is FootState.Accepted -> {
            val via = state.by?.via.orEmpty()
            InlineNote(
                "Accepted, and frozen at v${state.version}${if (via.isEmpty()) "" else ", in $via"}.",
                NoteTone.Ok,
                tag,
                icon = true,
            )
        }
        is FootState.Aside -> {
            // The bar names where it was set aside only when it was the conversation: in the app is what the bar is.
            val via = state.by?.via?.takeIf { it == "the conversation" }.orEmpty()
            InlineNote(
                "Set aside ${state.at}${if (via.isEmpty()) "" else ", in $via"}. Nothing was built.",
                NoteTone.Quiet,
                tag,
            )
        }
    }
}

/** Who accepted or set the contract aside, under the note: the mark without where, and for a set-aside without when. */
@Composable
private fun BarBy(state: FootState) {
    val mark = when (state) {
        is FootState.Accepted -> state.by?.copy(where = "")
        is FootState.Aside -> state.by?.copy(at = "", where = "")
        else -> null
    } ?: return
    ByMark(mark.who, mark.verb, Modifier.testTag(ACCEPT_BAR_BY_TAG), at = mark.at, where = mark.where, words = mark.words)
}

/** The bar's controls for [state], each drawn only when its call is given. */
@Composable
private fun BarControls(state: FootState, actions: FootActions) {
    val talk: @Composable () -> Unit = {
        actions.onTalk?.let { Btn("Talk about it", it, Modifier.testTag(TALK_TAG), glyph = Glyph.CHAT) }
    }
    val setAside: @Composable () -> Unit = {
        actions.onSetAside?.let { Btn("Set aside…", it, Modifier.testTag(SET_ASIDE_TAG), variant = BtnVariant.QUIET) }
    }
    // Accept at [version], or closed with no version; drawn only on a contract Accept can reach.
    val accept: @Composable (Long?) -> Unit = { version ->
        actions.onAccept?.let { press ->
            Btn(
                label = when {
                    version == null || actions.planRevision == 0L -> "Accept"
                    actions.planRevision != null -> "Accept v$version and start Plan ${actions.planRevision}"
                    else -> "Accept v$version"
                },
                onClick = press,
                modifier = Modifier.testTag(ACCEPT_TAG),
                variant = BtnVariant.PRIMARY,
                enabled = version != null && actions.planRevision != 0L && actions.outstanding.isEmpty(),
            )
        }
    }
    when (state) {
        FootState.Drafting -> {
            talk()
            accept(null)
        }
        is FootState.Revising, is FootState.Closed -> {
            talk()
            setAside()
            accept(null)
        }
        is FootState.Ready -> {
            talk()
            setAside()
            accept(state.version)
        }
        is FootState.Ended -> {
            setAside()
            accept(if (state.ready) state.version else null)
        }
        is FootState.Sending -> {
            talk()
            if (actions.onAccept != null) {
                Btn("Accept v${state.version}", {}, Modifier.testTag(ACCEPT_TAG), variant = BtnVariant.PRIMARY, enabled = false)
            }
        }
        is FootState.Newer -> {
            talk()
            actions.onReadNewer?.let { Btn("Read v${state.newest}", it, Modifier.testTag(READ_NEWER_TAG), variant = BtnVariant.PRIMARY) }
        }
        is FootState.Accepted -> {
            if (actions.onAccept != null && actions.planRevision != null) {
                Btn(
                    "Start Plan ${actions.planRevision}", actions.onAccept, Modifier.testTag(ACCEPT_TAG),
                    variant = BtnVariant.PRIMARY, enabled = !actions.sending && actions.outstanding.isEmpty(),
                )
            } else if (state.epic) {
                actions.onOpenEpic?.let { Btn("Open its Change", it, Modifier.testTag(OPEN_EPIC_TAG), glyph = Glyph.POOLS) }
            } else {
                setAside()
            }
        }
        is FootState.Aside -> actions.onReopen?.let { Btn("Reopen", it, Modifier.testTag(REOPEN_TAG), glyph = Glyph.RETRY) }
    }
}

/**
 * The set-aside sheet on the phone (O.asideSheet in contract.js): "Set ‹name› aside?", what follows, "Why, in your words"
 * over the box, a refusal under it, then Keep it proposed, quiet, and Set aside in the danger role, which waits for words.
 * Dismissing the sheet keeps the contract proposed, as Keep it proposed does.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AsideSheet(aside: AsideForm, actions: FootActions, error: String) {
    ModalBottomSheet(onDismissRequest = actions.onAsideCancel, containerColor = OrreryTokens.Surface.page) {
        Column(
            modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
            verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve),
        ) {
            Text("Set ${aside.name} aside?", style = OrreryTokens.Type.title, color = OrreryTokens.Ink.one)
            Text(
                aside.sentence,
                style = OrreryTokens.Type.body,
                color = OrreryTokens.Ink.two,
                modifier = Modifier.testTag(SET_ASIDE_SENTENCE_TAG),
            )
            Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four)) {
                Text(ASIDE_WORDS_LABEL.inLabelCase(), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.two)
                WordsArea(aside.words, enabled = !aside.sending, onWords = actions.onAsideWords)
            }
            if (error.isNotEmpty()) InlineNote(error, NoteTone.Error, Modifier.testTag(ACCEPT_BAR_ERROR_TAG), icon = true)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight, Alignment.End),
            ) {
                Btn(
                    "Keep it proposed",
                    actions.onAsideCancel,
                    Modifier.testTag(SET_ASIDE_KEEP_TAG),
                    variant = BtnVariant.QUIET,
                    enabled = !aside.sending,
                )
                Btn(
                    "Set aside",
                    actions.onAsideSend,
                    Modifier.testTag(SET_ASIDE_CONFIRM_TAG),
                    variant = BtnVariant.DANGER,
                    enabled = !aside.sending && aside.words.isNotBlank(),
                )
            }
        }
    }
}

/** The set-aside sheet's box: a few lines tall, on the well's ground with its hairline, named for the reader. */
@Composable
private fun WordsArea(words: String, enabled: Boolean, onWords: (String) -> Unit) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.two)
    BasicTextField(
        value = words,
        onValueChange = onWords,
        enabled = enabled,
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = OrreryTokens.Space.fortyEight + OrreryTokens.Space.thirtyTwo)
            .background(OrreryTokens.Surface.well, shape)
            .border(OrreryTokens.Size.hairline, OrreryTokens.Line.firm, shape)
            .testTag(SET_ASIDE_WORDS_TAG)
            .semantics { contentDescription = ASIDE_WORDS_LABEL },
        textStyle = OrreryTokens.Type.body.copy(color = OrreryTokens.Ink.one),
        cursorBrush = SolidColor(OrreryTokens.Role.focus),
        minLines = 3,
        decorationBox = { inner ->
            Box(Modifier.padding(horizontal = OrreryTokens.Space.twelve, vertical = OrreryTokens.Space.eight)) { inner() }
        },
    )
}

