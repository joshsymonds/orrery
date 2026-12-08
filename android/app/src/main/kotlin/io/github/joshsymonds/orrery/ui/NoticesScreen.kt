package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import java.io.IOException
import java.time.Instant
import java.time.ZoneId
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

/** How long the notice history waits between reads while the screen is started, in milliseconds. */
private const val LIST_EVERY_MILLIS = 60_000L

private const val UNREAD_WORDS = "unread"
private const val BELL_WORDS = "notice"
private const val LOADING_WORDS = "loading…"
private const val FAILED_WORDS = "The notices could not be read."
private const val EMPTY_WORDS = "No notices."
private const val EMPTY_DETAIL_WORDS = "Questions, endings and failures from sessions and epics you are not looking at collect here."

/**
 * The notice history as the phone holds it: [rows], newest first, null until a read has answered; [failed] when the last
 * read did not answer, which keeps the rows of the last one that did. [unread] counts the rows not yet read.
 */
internal class NoticeRowsState(private val client: OrreryClient) {
    var rows: List<NoticeRow>? by mutableStateOf(null)
        private set

    var failed: Boolean by mutableStateOf(false)
        private set

    val unread: Int get() = rows.orEmpty().count { !it.read }

    // The reads take turns, so a read that began earlier never lands after one that began later.
    private val reads = Mutex()

    /** Reads the history again off the main thread. */
    suspend fun relist() = reads.withLock {
        try {
            rows = withContext(Dispatchers.IO) { client.notices() }
            failed = false
        } catch (error: IOException) {
            failed = true
        }
    }
}

/**
 * The notice history of [client], read when the composition's lifecycle starts and every [LIST_EVERY_MILLIS] while it is
 * started, and again at once for each alert the live streams take while it is started. Nothing is read while it is stopped.
 */
@Composable
internal fun rememberNoticeRows(client: OrreryClient): NoticeRowsState {
    val state = remember(client) { NoticeRowsState(client) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val live = LocalLiveStreams.current
    LaunchedEffect(state, lifecycle, live) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            coroutineScope {
                launch { live?.alerts?.collect { state.relist() } }
                while (true) {
                    state.relist()
                    delay(LIST_EVERY_MILLIS)
                }
            }
        }
    }
    return state
}

/**
 * The notice history by day: the head with Back, the title and Mark all read while any row is unread; then each day's
 * head and its rows, newest first, each led and worded as its notice says. A tap sends Seen for the row and hands it to
 * [onOpen], except an alert or an account's limit question, which opens nothing, and a design's notice, whose landing
 * ([designLandingOf], read against the tree the leads come from) goes to [onOpenDesign]. A read follows each Seen and
 * ReadAll. [now] is in unix seconds.
 */
@Composable
internal fun NoticesScreen(
    client: OrreryClient,
    onBack: () -> Unit,
    onOpen: (NoticeRow) -> Unit,
    modifier: Modifier = Modifier,
    onOpenDesign: (DesignLanding) -> Unit = {},
    now: () -> Long = { System.currentTimeMillis() / 1000 },
    zone: ZoneId = ZoneId.systemDefault(),
) {
    val notices = rememberNoticeRows(client)
    // The tree the leads come from, and whether its read has finished: a read that did not answer leads with what it can.
    var tree by remember(client) { mutableStateOf<TreeData?>(null) }
    var treeRead by remember(client) { mutableStateOf(false) }
    LaunchedEffect(client) {
        tree = readTree(client, held = null)
        treeRead = true
    }
    val scope = rememberCoroutineScope()
    val rows = notices.rows
    Column(modifier = modifier.fillMaxSize()) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(
                start = OrreryTokens.Space.four,
                end = OrreryTokens.Space.eight,
                top = OrreryTokens.Space.four,
                bottom = OrreryTokens.Space.eight,
            ),
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            RaisedIconButton(Glyph.BACK, "Back", onBack, Modifier.testTag("notices-back"))
            Text(
                "Notices",
                modifier = Modifier.weight(1f).testTag("notices-title"),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
            )
            if (notices.unread > 0) {
                TextButton(
                    onClick = {
                        scope.launch {
                            answered { client.readAllNotices() }
                            notices.relist()
                        }
                    },
                    modifier = Modifier.testTag("notices-read-all"),
                ) {
                    Text("Mark all read")
                }
            }
        }
        when {
            notices.failed -> Text(
                FAILED_WORDS,
                modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
                style = OrreryTokens.Type.small,
                color = OrreryTokens.Role.bad,
            )
            rows == null || !treeRead -> Text(
                LOADING_WORDS,
                modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
                color = OrreryTokens.Ink.three,
            )
            rows.isEmpty() -> Column(
                modifier = Modifier.padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.eight),
            ) {
                Text(EMPTY_WORDS, style = OrreryTokens.Type.body)
                Text(EMPTY_DETAIL_WORDS, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            }
            else -> {
                val today = Instant.ofEpochSecond(now()).atZone(zone).toLocalDate()
                val sorted = rows.sortedByDescending { it.time }
                val keyed = sorted.zip(noticeKeys(sorted))
                val days = keyed.groupBy { (row, _) -> Instant.ofEpochSecond(row.time).atZone(zone).toLocalDate() }
                LazyColumn(modifier = Modifier.weight(1f)) {
                    for ((day, dayRows) in days) {
                        item(key = "day:$day") {
                            Text(
                                dayHeadOf(day, today).inLabelCase(),
                                modifier = Modifier
                                    .padding(
                                        start = OrreryTokens.Space.sixteen,
                                        end = OrreryTokens.Space.sixteen,
                                        top = OrreryTokens.Space.eight,
                                        bottom = OrreryTokens.Space.four,
                                    )
                                    .testTag("notices-day:$day"),
                                style = OrreryTokens.Type.label,
                                color = OrreryTokens.Ink.three,
                            )
                        }
                        itemsIndexed(dayRows, key = { _, (_, key) -> key }) { index, (row, _) ->
                            NoticeRowItem(
                                row = row,
                                words = noticeWordsOf(row, tree, now()),
                                clock = contractClock(row.time, zone),
                                parted = index > 0,
                                onTap = {
                                    scope.launch {
                                        answered { client.noticeRowSeen(row) }
                                        when {
                                            row.design.isNotEmpty() -> onOpenDesign(designLandingOf(row.designKey, row.state, tree))
                                            row.alert.isEmpty() && row.account.isEmpty() -> onOpen(row)
                                        }
                                        notices.relist()
                                    }
                                },
                            )
                        }
                    }
                }
            }
        }
    }
}

/**
 * Runs one write off the main thread. A write that does not answer leaves the rows as they were, and the read after it
 * shows what the server kept.
 */
private suspend fun answered(write: () -> Unit) {
    try {
        withContext(Dispatchers.IO) { write() }
    } catch (error: IOException) {
        // The read that follows the write shows the notice as the server kept it.
    }
}

/** Semantics key: the tone a notice row's rail is drawn in, on the row's node. */
internal val NoticeToneKey = SemanticsPropertyKey<NoticeTone>("NoticeTone")

/**
 * One row of the history, as round 8's flat notice draws it (components.css .notice.flat): a rail down its left in the
 * notice's tone, the lead in that tone, then on the first line the directory in the place colour at regular weight and
 * what it says in bold, with the new dot after the bold words while it is unread, and its clock at the right; under them
 * the first line of its body. A hairline parts it from the row above when [parted].
 */
@Composable
private fun NoticeRowItem(row: NoticeRow, words: NoticeWords, clock: String, parted: Boolean, onTap: () -> Unit) {
    val unread = !row.read
    val rail = railColourOf(words.tone)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("notice-row")
            .semantics(mergeDescendants = true) { set(NoticeToneKey, words.tone) }
            .clickable(onClick = onTap)
            .drawBehind {
                drawRect(rail, size = Size(OrreryTokens.Size.rail.toPx(), size.height))
                if (parted) {
                    val edge = OrreryTokens.Size.hairline.toPx()
                    drawLine(OrreryTokens.Line.soft, Offset(0f, edge / 2), Offset(size.width, edge / 2), edge)
                }
            }
            .padding(start = OrreryTokens.Size.rail + OrreryTokens.Space.twelve, end = OrreryTokens.Space.twelve)
            .padding(vertical = OrreryTokens.Space.twelve),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.twelve),
        verticalAlignment = Alignment.Top,
    ) {
        NoticeLeadMark(words.lead, row.epic, leadColourOf(words.tone))
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                Text(
                    buildAnnotatedString {
                        if (words.dir.isNotEmpty()) {
                            withStyle(SpanStyle(color = OrreryTokens.Role.place, fontWeight = OrreryTokens.Font.Weight.regular)) {
                                append(words.dir)
                            }
                            append(" ")
                        }
                        append(words.what)
                    },
                    modifier = Modifier.weight(1f, fill = false).testTag("notice-what"),
                    style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                    color = OrreryTokens.Ink.one,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (unread) {
                    Box(
                        modifier = Modifier
                            .size(OrreryTokens.Size.dot)
                            .background(OrreryTokens.Role.new, CircleShape)
                            .semantics { contentDescription = UNREAD_WORDS },
                    )
                }
            }
            if (words.body.isNotEmpty()) {
                Text(
                    words.body,
                    modifier = Modifier.testTag("notice-body"),
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Ink.two,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Text(clock, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three, maxLines = 1)
    }
}

// The rail of a notice in its tone: attention, ok, bad, else the firm line.
private fun railColourOf(tone: NoticeTone): Color = when (tone) {
    NoticeTone.ATTENTION -> OrreryTokens.Role.attention
    NoticeTone.OK -> OrreryTokens.Role.ok
    NoticeTone.BAD -> OrreryTokens.Role.bad
    NoticeTone.NONE -> OrreryTokens.Line.firm
}

// An icon lead takes the rail's tone; an untoned notice's icon is in the second ink.
private fun leadColourOf(tone: NoticeTone): Color = if (tone == NoticeTone.NONE) OrreryTokens.Ink.two else railColourOf(tone)

/**
 * A notice's lead: an epic's mark, a state's glyph, each in its own colours, or an icon in [iconColour], named for the
 * reader as a notice.
 */
@Composable
internal fun NoticeLeadMark(lead: NoticeLead, epicId: String, iconColour: Color = OrreryTokens.Ink.two) {
    when (lead) {
        is NoticeLead.Mark -> EpicMark(epicId, lead.mark, OrreryTokens.Size.gauge)
        is NoticeLead.State -> StateGlyph(lead.state, Modifier.padding(top = OrreryTokens.Space.four))
        is NoticeLead.Icon -> GlyphIcon(
            lead.glyph,
            iconColour,
            Modifier
                .padding(top = OrreryTokens.Space.four)
                .testTag("notice-icon:${lead.glyph.name.lowercase()}")
                .semantics { contentDescription = BELL_WORDS },
        )
    }
}

/**
 * One list key per notice row, in order: what the notice is about, its host, its account and its time. The history keeps
 * several rows for one key, and two can land in the same second, so a key that repeats gets an occurrence suffix; the list
 * would otherwise throw on the repeated key and close the app.
 */
internal fun noticeKeys(rows: List<NoticeRow>): List<String> {
    val seen = HashMap<String, Int>()
    return rows.map { row ->
        val parts = listOf(row.host, row.pane, row.session, row.epic, row.alert, row.account) +
            listOf(row.design, row.designEpic, row.designContract, row.designQuestion, row.designStep)
        val base = parts.joinToString("|") + "@${row.time}"
        val occurrence = seen.getOrDefault(base, 0)
        seen[base] = occurrence + 1
        if (occurrence == 0) base else "$base#$occurrence"
    }
}
