package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/**
 * A directory's card: a head with the fold control, the folder, the name, the path with home as ~, and the card's host
 * below the path, leaving the full line for the directory. Folded, the head also says how
 * many conversations wait on you (only when [waiting] is not zero) and how many the card holds, and nothing
 * else is drawn. Open, its conversations sit on the card's ground, with no line, then the ended line, which shows the
 * count of ended conversations and opens to them. Each conversation is drawn by [convo].
 */
@Composable
internal fun ProjectCard(
    project: Project,
    folded: Boolean,
    waiting: Int,
    endedOpen: Boolean,
    onFold: () -> Unit,
    onEnded: () -> Unit,
    convo: @Composable (Convo) -> Unit,
    modifier: Modifier = Modifier,
    endedMoving: Boolean = false,
    nowSeconds: Long = 0L,
) {
    val fleet = project.convos.singleOrNull()?.takeIf { it.pane.serviceRole == "scheduler" }
    if (fleet != null) {
        Box(modifier) { convo(fleet) }
        return
    }
    Column(
        modifier = modifier
            .testTag("project:${project.key}")
            .fillMaxWidth()
            .clip(RoundedCornerShape(OrreryTokens.Radius.three))
            .background(OrreryTokens.Surface.well),
    ) {
        if (project.convos.any { it.pane.serviceRole == "shipper" }) {
            Row(Modifier.fillMaxWidth().heightIn(min = OrreryTokens.Size.controlTouch)
                .testTag("fold:${project.key}").clickable(role = Role.Button,
                    onClickLabel = if (folded) "Unfold" else "Fold", onClick = onFold)
                .padding(horizontal = OrreryTokens.Space.sixteen, vertical = OrreryTokens.Space.twelve),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight)) {
                Folder(OrreryTokens.Role.place)
                Column(Modifier.weight(1f)) {
                    Text(project.name, color = OrreryTokens.Role.place, style = ProjectNameStyle)
                    Text(listOf(project.path, project.host).filter(String::isNotEmpty).joinToString(" · "),
                        style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
                    if (folded && waiting > 0) Text("$waiting waiting", color = OrreryTokens.Role.attention)
                }
                if (folded) Chevron(false, OrreryTokens.Ink.two)
            }
        } else {
            ProjectHead(project, folded, waiting, onFold, nowSeconds)
        }
        if (!folded) {
            ProjectConversations(project, endedOpen, onEnded, convo, endedMoving)
        }
    }
}

/**
 * A directory's name as its inbox card's head draws it, in the place colour; a conversation's title row draws its
 * directory in it too.
 */
val ProjectNameStyle: TextStyle = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold)

@Composable
private fun ProjectHead(
    project: Project,
    folded: Boolean,
    waiting: Int,
    onFold: () -> Unit,
    nowSeconds: Long,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(
                start = OrreryTokens.Space.four,
                top = OrreryTokens.Space.four,
                end = OrreryTokens.Space.eight,
                bottom = OrreryTokens.Space.four,
            ),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        Box(
            modifier = Modifier
                .testTag("fold:${project.key}")
                .semantics { contentDescription = (if (folded) "Unfold " else "Fold ") + project.name }
                .width(OrreryTokens.Space.twentyFour)
                .height(OrreryTokens.Size.controlTouch)
                .clickable(role = Role.Button, onClick = onFold),
            contentAlignment = Alignment.Center,
        ) {
            Chevron(open = !folded, color = OrreryTokens.Ink.four)
        }
        Column(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .testTag("project-head:${project.key}"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                Folder(color = OrreryTokens.Role.place)
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        project.name,
                        color = OrreryTokens.Role.place,
                        style = ProjectNameStyle,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (project.path.isNotEmpty()) {
                        Text(
                            project.path,
                            color = OrreryTokens.Ink.three,
                            style = OrreryTokens.Type.small,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
            if (project.host.isNotEmpty()) {
                Box(Modifier.testTag("card-host:${project.key}")) {
                    HostLabel(
                        name = project.host,
                        presence = project.presence?.takeIf { presenceWords(it, nowSeconds) != null },
                        nowSeconds = nowSeconds,
                    )
                }
            }
        }
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            if (folded && waiting > 0) {
                Text(
                    "$waiting waiting",
                    color = OrreryTokens.Role.attention,
                    style = OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                )
            }
            if (folded) {
                Text(
                    conversationCount(project).toString(),
                    color = OrreryTokens.Ink.three,
                    style = OrreryTokens.Type.small,
                )
            }
        }
    }
}

@Composable
private fun ProjectConversations(
    project: Project,
    endedOpen: Boolean,
    onEnded: () -> Unit,
    convo: @Composable (Convo) -> Unit,
    endedMoving: Boolean,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(
                start = OrreryTokens.Space.four,
                end = OrreryTokens.Space.four,
                bottom = OrreryTokens.Space.eight,
            ),
    ) {
        for (c in project.convos) {
            convo(c)
        }
        if (project.ended.isNotEmpty()) {
            EndedLine(project, endedOpen, onEnded, endedMoving)
            if (endedOpen) {
                for (c in project.ended) {
                    convo(c)
                }
            }
        }
    }
}

@Composable
private fun EndedLine(project: Project, endedOpen: Boolean, onEnded: () -> Unit, moving: Boolean) {
    Row(
        modifier = Modifier
            .testTag("ended:${project.key}")
            .then(if (moving) Modifier.semantics { this.moving = true } else Modifier)
            .arrival(moving)
            .fillMaxWidth()
            .height(OrreryTokens.Size.controlTouch)
            .clickable(role = Role.Button, onClick = onEnded),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        Chevron(open = endedOpen, color = OrreryTokens.Ink.four)
        Text(
            "${project.ended.size} ended",
            color = OrreryTokens.Ink.three,
            style = OrreryTokens.Type.small,
        )
    }
}

/** A card's conversations, each row once. */
private fun conversationCount(project: Project): Int =
    (project.convos + project.ended).distinctBy { it.key }.size

/** The two chips under the head: what waits on you, and what is new. Each is drawn only when its count is not zero. */
@Composable
internal fun InboxChips(
    counts: Counts,
    narrow: Narrow,
    onNarrow: (Narrow) -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier = modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        if (counts.waiting != 0) {
            val label = if (counts.waiting == 1) "waits on you" else "wait on you"
            FilterChip(
                count = counts.waiting,
                label = label,
                tone = OrreryTokens.Role.attention,
                on = narrow == Narrow.WAITING,
                testTag = "chip-waiting",
                onPress = { onNarrow(if (narrow == Narrow.WAITING) Narrow.NONE else Narrow.WAITING) },
            )
        }
        if (counts.fresh != 0) {
            FilterChip(
                count = counts.fresh,
                label = "new",
                tone = OrreryTokens.Role.new,
                on = narrow == Narrow.NEW,
                testTag = "chip-new",
                onPress = { onNarrow(if (narrow == Narrow.NEW) Narrow.NONE else Narrow.NEW) },
            )
        }
    }
}

/**
 * Round 6's FilterChip: a round chip a desk control high on both clients, its count in bold, then its label, in the
 * tone's colour, centred top to bottom; pressed, it takes the on look.
 */
@Composable
private fun FilterChip(
    count: Int,
    label: String,
    tone: Color,
    on: Boolean,
    testTag: String,
    onPress: () -> Unit,
) {
    val shape = RoundedCornerShape(OrreryTokens.Radius.round)
    val text = buildAnnotatedString {
        withStyle(SpanStyle(color = OrreryTokens.Ink.one, fontWeight = OrreryTokens.Font.Weight.bold)) {
            append(count.toString())
        }
        append(" ")
        append(label)
    }
    Box(
        modifier = Modifier
            .testTag(testTag)
            .height(OrreryTokens.Size.controlDesk)
            .clip(shape)
            .border(OrreryTokens.Size.hairline, if (on) tone else OrreryTokens.Line.firm, shape)
            .then(if (on) Modifier.background(OrreryTokens.Surface.raised) else Modifier)
            .selectable(selected = on, role = Role.Button, onClick = onPress)
            .padding(horizontal = OrreryTokens.Space.twelve),
        contentAlignment = Alignment.Center,
    ) {
        Text(text = text, color = tone, style = OrreryTokens.Type.small, maxLines = 1)
    }
}

/** The fold control's chevron: pointing down when open, right when folded or ended-closed. */
@Composable
private fun Chevron(open: Boolean, color: Color) {
    Canvas(Modifier.size(OrreryTokens.Size.icon)) {
        val w = size.width
        val h = size.height
        val path = Path().apply {
            if (open) {
                moveTo(w * 0.25f, h * 0.375f)
                lineTo(w * 0.5f, h * 0.625f)
                lineTo(w * 0.75f, h * 0.375f)
            } else {
                moveTo(w * 0.375f, h * 0.25f)
                lineTo(w * 0.625f, h * 0.5f)
                lineTo(w * 0.375f, h * 0.75f)
            }
        }
        drawPath(path, color, style = Stroke(width = OrreryTokens.Size.hairline.toPx()))
    }
}

/** The folder glyph a card's name is set against. */
@Composable
private fun Folder(color: Color) {
    Canvas(Modifier.size(OrreryTokens.Size.icon)) {
        val w = size.width
        val h = size.height
        val path = Path().apply {
            moveTo(w * 0.125f, h * 0.25f)
            lineTo(w * 0.4f, h * 0.25f)
            lineTo(w * 0.5f, h * 0.375f)
            lineTo(w * 0.875f, h * 0.375f)
            lineTo(w * 0.875f, h * 0.75f)
            lineTo(w * 0.125f, h * 0.75f)
            close()
        }
        drawPath(path, color, style = Stroke(width = OrreryTokens.Size.hairline.toPx()))
    }
}
