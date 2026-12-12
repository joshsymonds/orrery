package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import io.github.joshsymonds.orrery.api.ConversationContext
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/**
 * One project of the inbox tree as a page: its name in the title row with Back; its path and host on one line, and its
 * counts, each led by its icon; then its Conversations, each a line that says what its inbox row says (its glyph, title,
 * summary or what it asks, age and a chevron), and under each one card per design it works, which holds the design's
 * contracts and epics as its lines, then a WorkCard for each other thing it steers, with its ended epics folded under a
 * line. A design with no conversation drawn is a line of its own, named by its short name, with its card. The ended line
 * unfolds the ended conversations, shared with the inbox's own ended line. A command bar at the foot starts a session in
 * the project's directory, and is absent when the project has none.
 *
 * The page shows the tree [state] holds at once, reads the tree once at launch and keeps the answer in [state]. A press
 * opens what the inbox opens: a conversation through [onOpenPane]; a design, contract, epic or running step whose
 * conversation is drawn through [onOpenSheet], over that conversation; and a thing with no conversation drawn through its
 * page, [onOpenEpic], [onOpenContract] or [onOpenDesign].
 */
@Composable
internal fun ProjectPageScreen(
    client: OrreryClient,
    projectKey: String,
    state: PaneListState,
    onOpenPane: (Pane) -> Unit,
    onOpenEpic: (String) -> Unit,
    onNewHere: (host: String, dir: String) -> Unit,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
    onOpenContract: (String) -> Unit = {},
    onOpenSheet: (Pane, SheetSubject) -> Unit = { _, _ -> },
    onOpenDesign: (String) -> Unit = {},
    now: () -> Long = { System.currentTimeMillis() / 1000 },
) {
    var data by remember(client) { mutableStateOf(state.held) }
    var failed by remember(client) { mutableStateOf(false) }

    LaunchedEffect(client) {
        val read = readTree(client, state.held)
        if (read == null) {
            failed = true
        } else {
            data = read
            state.held = read
            failed = false
        }
    }

    val loaded = data
    val at = now()
    val projects = remember(loaded, state.view, at) {
        loaded?.let {
            inboxTree(
                it.panes,
                it.archived,
                it.epics,
                it.details,
                it.contracts,
                it.host,
                state.view,
                it.designs,
                it.hosts,
                it.records,
                it.lefts,
                nowSeconds = at,
            )
        }.orEmpty()
    }
    val project = projects.firstOrNull { it.key == projectKey }
    val epicOfStep = remember(loaded) { loaded?.let { epicOfStepOf(it) }.orEmpty() }
    val opener = TreeOpener(onOpenPane, onOpenSheet, onOpenEpic, onOpenContract, onOpenDesign)
    val onOpen: (String) -> Unit = { key -> treeOpeningOf(key, projects, epicOfStep)?.let(opener::open) }

    Column(modifier = modifier.fillMaxSize().testTag("project-page")) {
        TitleRow(crumbs = project?.let { listOf(Crumb(it.name)) }.orEmpty(), onBack = onBack)
        when {
            project != null -> ProjectBody(project, state, at, onOpen, onNewHere)
            loaded == null -> Text(
                if (failed) "The server did not answer." else "loading…",
                modifier = Modifier.padding(OrreryTokens.Space.sixteen),
                style = OrreryTokens.Type.body,
                color = if (failed) OrreryTokens.Role.bad else OrreryTokens.Ink.three,
            )
            else -> Text(
                "Nothing in the inbox is in this project.",
                modifier = Modifier.padding(OrreryTokens.Space.sixteen),
                style = OrreryTokens.Type.body,
                color = OrreryTokens.Ink.three,
            )
        }
    }
}

@Composable
private fun ColumnScope.ProjectBody(
    project: Project,
    state: PaneListState,
    now: Long,
    onOpen: (String) -> Unit,
    onNewHere: (host: String, dir: String) -> Unit,
) {
    Column(
        modifier = Modifier
            .weight(1f)
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.sixteen),
    ) {
        ProjectHead(project, now)
        Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
            Row(
                modifier = Modifier.testTag("project-section"),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                GlyphIcon(Glyph.CHAT, OrreryTokens.Ink.three)
                SectionHead("Conversations", count = conversationsOf(project).toString())
            }
            for (convo in project.convos) {
                ConvoBlock(convo, now, onOpen, state.foldOpen) { state.toggleFold(it) }
            }
        }
        if (project.ended.isNotEmpty()) {
            val unfolded = project.key in state.endedOpen
            EndedLine(project, unfolded, onClick = { state.toggleEnded(project.key) })
            if (unfolded) {
                for (convo in project.ended) {
                    ConvoBlock(convo, now, onOpen, state.foldOpen) { state.toggleFold(it) }
                }
            }
        }
    }
    if (project.dir.isNotEmpty()) {
        CommandBar {
            Button(
                onClick = { onNewHere(project.host, project.dir) },
                modifier = Modifier.weight(1f).testTag("project-new-here"),
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    GlyphIcon(Glyph.PLUS, OrreryTokens.Ink.onAccent)
                    Text("New session here")
                }
            }
        }
    }
}

// The foot's command bar: on the well's ground under a soft line, its commands in a row.
@Composable
private fun CommandBar(content: @Composable RowScope.() -> Unit) {
    Column(modifier = Modifier.fillMaxWidth().testTag("project-cmdbar")) {
        Box(modifier = Modifier.fillMaxWidth().height(OrreryTokens.Size.hairline).background(OrreryTokens.Line.soft))
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(OrreryTokens.Surface.well)
                .padding(OrreryTokens.Space.eight),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            verticalAlignment = Alignment.CenterVertically,
            content = content,
        )
    }
}

/**
 * The project's path with "· on" its host, on one line, then its counts, each led by its icon: conversations, epics, what
 * waits on you in attention, the last change.
 */
@Composable
private fun ProjectHead(project: Project, now: Long) {
    val epics = project.convos.sumOf { convo -> convo.allHung.count { it is EpicNode } }
    val waits = projectWaiting(project)
    val newest = newestChangeOf(project)
    Column(
        modifier = Modifier.testTag("card-host:${project.key}"),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        if (project.path.isNotEmpty() || project.host.isNotEmpty()) {
            Row(
                modifier = Modifier.testTag("project-place"),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (project.path.isNotEmpty()) {
                    Text(
                        project.path,
                        modifier = Modifier.weight(1f, fill = false),
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Ink.three,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (project.host.isNotEmpty()) {
                    Text(
                        if (project.path.isNotEmpty()) "· on" else "on",
                        style = OrreryTokens.Type.small,
                        color = OrreryTokens.Ink.three,
                    )
                    HostLabel(name = project.host)
                }
            }
        }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.sixteen)) {
            HeadCount(Glyph.CHAT, countWords(conversationsOf(project), "conversation", "conversations"), "chat")
            HeadCount(Glyph.POOLS, countWords(epics, "Change", "Changes"), "epics")
            if (waits > 0) {
                HeadCount(Glyph.QUESTION, waitsWords(waits), "waits", OrreryTokens.Role.attention, bold = true)
            }
            if (newest != 0L) {
                HeadCount(Glyph.CLOCK, "last change ${ageOf((now - newest).coerceAtLeast(0L))} ago", "changed", OrreryTokens.Ink.three)
            }
        }
    }
}

// One count of the head, led by its icon in its colour.
@Composable
private fun HeadCount(glyph: Glyph, words: String, tag: String, color: Color = OrreryTokens.Ink.two, bold: Boolean = false) {
    Row(
        modifier = Modifier.testTag("project-count:$tag"),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlyphIcon(glyph, color, Modifier.testTag("project-count-icon:$tag"))
        Text(
            words,
            style = if (bold) OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold) else OrreryTokens.Type.small,
            color = color,
        )
    }
}

/**
 * One conversation and what it works: its line, then one card per design it works, then a WorkCard for each other thing
 * hung under it, then its folded ended epics under a fold line, which opens to them as WorkCards while [foldOpen] holds
 * its key. A row with no pane is an own row: a design's own row draws a line named by its short name over its card, and
 * any other thing draws as its WorkCard alone. A tap on the fold line calls [onFold] with the conversation's key.
 */
@Composable
private fun ConvoBlock(
    convo: Convo,
    now: Long,
    onOpen: (String) -> Unit,
    foldOpen: Set<String>,
    onFold: (String) -> Unit,
) {
    val pane = convo.pane
    val designed = convo.designs.flatMap { block -> block.kids.map { it.key } }.toSet()
    val loose = convo.hung.filterNot { it.key in designed }
    Column(modifier = Modifier.fillMaxWidth()) {
        if (pane != null) {
            ConvoLine(convo, pane, now, onOpen)
        } else {
            convo.designs.firstOrNull()?.let { OwnDesignLine(convo, it, now, onOpen) }
        }
        if (convo.designs.isNotEmpty() || loose.isNotEmpty() || convo.folded.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = OrreryTokens.Space.sixteen),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                for (block in convo.designs) {
                    DesignWorkCard(card = designCardOf(block, now), onOpen = onOpen)
                }
                for (hung in loose) {
                    WorkCard(card = workCardOf(hung, now), onOpen = onOpen)
                }
                if (convo.folded.isNotEmpty()) {
                    val open = convo.key in foldOpen
                    FoldLine(convo, open, onFold = { onFold(convo.key) })
                    if (open) {
                        for (epic in convo.folded) {
                            WorkCard(card = workCardOf(epic, now), onOpen = onOpen)
                        }
                    }
                }
            }
        }
    }
}

// A conversation's line, as its inbox row says it: its glyph (waiting while its design asks through it), its title, the
// stored summary on two lines, or one line for a row that waits, failed, runs a tool, is unbound or its host is offline,
// then its bare context meter when its row has a figure (round 8 pc-row, audit 3 K3), its age and a chevron. A tap opens it.
@Composable
private fun ConvoLine(convo: Convo, listed: Pane, now: Long, onOpen: (String) -> Unit) {
    val pane = drawnPaneOf(convo, listed)
    val offline = convo.presence?.offline == true
    PageLine(convo.key, glyphOfRow(pane, offline), inboxTitleOf(pane), pane.changed, now, onOpen, pane.context) {
        if (keepsOneLine(pane, offline)) {
            Text(
                convoLineText(convo.copy(pane = pane), now),
                style = OrreryTokens.Type.small,
                color = if (pane.state == STATE_WAITING && !offline) OrreryTokens.Role.attention else OrreryTokens.Ink.three,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        } else if (pane.conversationSummary.isNotEmpty()) {
            Text(
                pane.conversationSummary,
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.three,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

// The line of a design with no conversation drawn: its card's state as a glyph, waiting while it asks, working while it
// builds or runs a step, done once it has released, else idle; its short name; when it was made; and a chevron. A tap
// opens the design.
@Composable
private fun OwnDesignLine(convo: Convo, block: DesignBlock, now: Long, onOpen: (String) -> Unit) {
    val glyph = when (designCardOf(block, now).tone) {
        DesignTone.ATTENTION -> STATE_WAITING
        DesignTone.LIVE -> "working"
        DesignTone.OK -> "done"
        DesignTone.NONE -> "idle"
    }
    PageLine(convo.key, glyph, contractSlug(block.design.id), block.design.created, now, onOpen) {}
}

// One line of the page's Conversations: its glyph, its title over what [said] draws, the bare meter of its [context] when
// it has one, its age, and a chevron.
@Composable
private fun PageLine(
    key: String,
    glyph: String,
    title: String,
    changed: Long,
    now: Long,
    onOpen: (String) -> Unit,
    context: ConversationContext? = null,
    said: @Composable () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("project-convo:$key")
            .clickable { onOpen(key) }
            .padding(vertical = OrreryTokens.Space.eight),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.Top,
    ) {
        StateGlyph(glyph, Modifier.padding(top = OrreryTokens.Space.four))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                title,
                style = OrreryTokens.Type.body,
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            said()
        }
        BareContextMeter(context, Modifier.testTag("project-convo-context:$key"))
        if (changed != 0L) {
            Text(
                ageOf((now - changed).coerceAtLeast(0L)),
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Ink.three,
            )
        }
        GlyphIcon(Glyph.CHEVRON_RIGHT, OrreryTokens.Ink.three, Modifier.testTag("project-convo-chevron:$key"))
    }
}

/** The ended line: a chevron that says whether its conversations are unfolded below it, then their count. */
@Composable
private fun EndedLine(project: Project, unfolded: Boolean, onClick: () -> Unit) {
    Row(
        modifier = Modifier
            .testTag("project-ended")
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onClick)
            .padding(vertical = OrreryTokens.Space.eight),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlyphIcon(
            if (unfolded) Glyph.CHEVRON_DOWN else Glyph.CHEVRON_RIGHT,
            OrreryTokens.Ink.three,
            Modifier.testTag("project-ended-chevron"),
        )
        Text(
            countWords(project.ended.size, "ended conversation", "ended conversations"),
            style = OrreryTokens.Type.small,
            color = OrreryTokens.Ink.three,
        )
    }
}

private const val STATE_WAITING = "waiting"

private fun countWords(count: Int, one: String, many: String): String = "$count ${if (count == 1) one else many}"

/** A project's conversations as the page counts them: the rows with a pane, not the own rows of things with none. */
private fun conversationsOf(project: Project): Int = project.convos.count { it.pane != null }

private fun waitsWords(count: Int): String = if (count == 1) "1 thing waits on you" else "$count things wait on you"

/** The newest change among the project's conversations and what hangs under them, unix seconds; zero when none has one. */
private fun newestChangeOf(project: Project): Long =
    (project.convos + project.ended).maxOfOrNull { convo ->
        convo.pane?.changed ?: convo.allHung.maxOfOrNull { stampOf(it) } ?: 0L
    } ?: 0L

private fun stampOf(hung: Hung): Long = when (hung) {
    is EpicNode -> hung.epic.changed
    is ContractNode -> hung.contract.changed
}

// The age of a stamp in seconds: "30s", "12m", "3h", "2d".
private fun ageOf(seconds: Long): String = when {
    seconds < 60 -> "${seconds}s"
    seconds < 3_600 -> "${seconds / 60}m"
    seconds < 86_400 -> "${seconds / 3_600}h"
    else -> "${seconds / 86_400}d"
}
