package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import io.github.joshsymonds.orrery.api.DesignKey
import io.github.joshsymonds.orrery.api.Pane

/** The question Q‹n› ([question]) the Director asked about [design], which a conversation is brought to. */
internal data class AskedQuestion(val design: String, val question: String)

/**
 * Where a design's notice lands on the phone (round 8, flows.md "Notices, and where each lands"): the conversation that
 * works the design, or the design's own page when no listed conversation works it.
 */
internal sealed interface DesignLanding {
    /**
     * The conversation of [pane]: with [sheet] open over it on the design, or brought to where the Director asked
     * [asked], or, with neither, at its newest line, where the Director asks.
     */
    data class Conversation(val pane: Pane, val sheet: SheetSubject? = null, val asked: AskedQuestion? = null) : DesignLanding

    /** The design [id]'s own page. */
    data class Design(val id: String) : DesignLanding
}

private const val RELEASED_STATE = "done"

/**
 * Where a tap on a design's notice lands, from the notice's design [key] and its [state], whether it comes from the notice
 * history or a push, against the [tree] read (null when none was read). Its design's conversation is the listed row whose
 * id is the conversation Designs.List names for the design. A question lands in that conversation at the message that asks
 * it; the steelman's choices and an epic that cannot start are asked in the conversation, so they land at its newest line;
 * proposed contracts and a release land on the design, as the sheet over its conversation. With no listed conversation the
 * design's own page opens.
 */
internal fun designLandingOf(key: DesignKey, state: String, tree: TreeData?): DesignLanding {
    val design = tree?.designs?.firstOrNull { it.id == key.design }
    val pane = design?.let { listed -> conversationOfDesign(listed.conversation, tree.panes) }
        ?: return DesignLanding.Design(key.design)
    return when {
        key.question.isNotEmpty() -> DesignLanding.Conversation(pane, asked = AskedQuestion(key.design, key.question))
        key.step.isNotEmpty() -> DesignLanding.Conversation(pane)
        key.epic.isNotEmpty() && state != RELEASED_STATE -> DesignLanding.Conversation(pane)
        else -> DesignLanding.Conversation(pane, sheet = SheetSubject.Thing(designLinkOf(design)))
    }
}

/** The listed row of the conversation [id]: a headless session by its id, a tmux pane by its orrery id. Null for none. */
internal fun conversationOfDesign(id: String, panes: List<Pane>): Pane? =
    if (id.isEmpty()) null else panes.firstOrNull { conversationIdOf(it) == id }

/**
 * Brings a conversation to where the Director asked [asked], once its [entries] draw that question's thread: [reveal] is
 * called once with the thread's key, as a design's thread does from its "also in the conversation". Nothing while the
 * entries do not hold it yet, and nothing for a null [asked].
 */
@Composable
internal fun RevealAsked(asked: AskedQuestion?, entries: List<ConvoEntry>, reveal: (String) -> Unit) {
    var pending by remember(asked) { mutableStateOf(asked) }
    LaunchedEffect(pending, entries) {
        val wanted = pending ?: return@LaunchedEffect
        val bring = threadInConversation(entries, wanted.design, wanted.question, fold = {}, reveal = reveal) ?: return@LaunchedEffect
        bring()
        pending = null
    }
}
