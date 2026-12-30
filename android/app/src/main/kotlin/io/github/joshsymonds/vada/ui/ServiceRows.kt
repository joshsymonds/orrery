package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.api.SchedulerHost
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T

internal fun Pane.placement() = listOf(host, placementReason).filter(String::isNotBlank).joinToString(" · ")

private val Pane.statusText: String get() = roleStatus.ifBlank { "Status unavailable" }

private val Pane.scopeName: String get() = if (serviceRole == "scheduler") "Entire fleet"
    else listOf(cwd.ifBlank { repositoryId }, host).filter(String::isNotBlank).joinToString(" · ")

internal val Pane.roleTitle: String? get() = when (serviceRole) {
    "scheduler" -> "Scheduler · Fleet"
    "shipper" -> "Shipper · $scopeName"
    else -> null
}


@Composable
private fun RoleIcon(fleet: Boolean) {
    if (!fleet) {
        GlyphIcon(Glyph.SHIPPER, T.Role.primary)
        return
    }
    Canvas(Modifier.size(T.Space.thirtyTwo + T.Space.eight).background(T.Role.engineFill, CircleShape)
        .border(T.Size.hairline, T.Role.engineLine, CircleShape).padding(T.Space.eight)) {
        val unit = size.width / 24
        val outline = Stroke(1.4f * unit)
        drawCircle(T.Role.engine, 7.6f * unit, style = outline)
        drawCircle(T.Role.engine, 2f * unit)
        rotate(-35f) {
            drawOval(T.Role.engine, Offset(1.3f * unit, 6.7f * unit), Size(21.4f * unit, 10.6f * unit), style = outline)
        }
        drawCircle(T.Role.engine, 1.5f * unit, Offset(18.5f * unit, 5.6f * unit))
    }
}

@Composable
private fun SchedulerHosts(hosts: List<SchedulerHost>) {
    if (hosts.isEmpty()) return
    HorizontalDivider(color = T.Role.engineLine)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val columns = (maxWidth / (T.Size.controlTouch * 2 * LocalDensity.current.fontScale)).toInt().coerceAtLeast(1)
        Column(verticalArrangement = Arrangement.spacedBy(T.Space.eight)) {
            for (line in hosts.chunked(columns)) {
                Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                    line.forEachIndexed { index, host ->
                        if (index > 0) Box(Modifier.fillMaxHeight().width(T.Size.hairline).background(T.Role.engineLine))
                        Column(Modifier.weight(1f).padding(start = if (index > 0) T.Space.eight else 0.dp, end = T.Space.four)) {
                            Text(host.name, color = T.Ink.one, style = T.Type.small, fontWeight = FontWeight.Bold)
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                                Box(Modifier.size(T.Size.dot).background(T.Role.engine, CircleShape))
                                Text(host.status, color = T.Ink.one, style = T.Type.small)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun ServiceRow(pane: Pane, modifier: Modifier, onOpen: () -> Unit) {
    val fleet = pane.serviceRole == "scheduler"
    val shape = RoundedCornerShape(if (fleet) T.Radius.three else T.Radius.two)
    val tone = if (fleet) T.Role.engine else T.Role.primary
    val status = pane.statusText
    val background = if (fleet) T.Role.engineFill.compositeOver(T.Surface.side)
        else T.Role.primaryFill.compositeOver(T.Surface.well)
    val inset = if (fleet) T.Space.twelve else T.Space.eight
    Column(modifier.fillMaxWidth().padding(if (fleet) 0.dp else T.Space.four).clip(shape)
        .background(background)
        .border(T.Size.hairline, if (fleet) T.Role.engineLine else T.Role.primaryLine, shape)
        .testTag("convo:${convoKeyOf(pane)}")
        .clickable(role = Role.Button, onClickLabel = "Open ${pane.roleTitle}", onClick = onOpen)
        .heightIn(min = T.Size.controlTouch).padding(inset + T.Space.two),
        verticalArrangement = Arrangement.spacedBy(T.Space.twelve)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.eight + T.Space.two)) {
            RoleIcon(fleet)
            if (fleet) {
                Column(Modifier.weight(1f)) {
                    Text("Scheduler", color = tone, style = T.Type.title)
                    Text(status, color = T.Ink.one, style = T.Type.small)
                }
            } else {
                Text("Shipper", color = tone, style = T.Type.body, fontWeight = FontWeight.Bold)
                Box(Modifier.weight(1f), contentAlignment = Alignment.CenterEnd) {
                    // Compact queue labels are decoration. Opening the thread shows the full reason and next action.
                    val label = when {
                        status.substringBefore(" · ").equals("Held", ignoreCase = true) -> "Held"
                        status.equals("Release queue idle", ignoreCase = true) || status.equals("Idle", ignoreCase = true) -> "Idle"
                        else -> status
                    }
                    val badge = if (label == "Held") T.Role.attention else T.Ink.one
                    Row(Modifier.semantics { if (label != status) stateDescription = status }
                        .background(badge.copy(alpha = T.Alpha.tintFill), RoundedCornerShape(T.Radius.two))
                        .padding(horizontal = T.Space.eight, vertical = T.Space.two), verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                        when (label) {
                            "Held" -> {
                                Row(Modifier.testTag("shipper-held"), horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                                    repeat(2) { Box(Modifier.size(T.Space.two, T.Space.eight + T.Space.two).background(badge)) }
                                }
                            }
                            "Idle" ->
                                Box(Modifier.testTag("shipper-idle").size(T.Space.eight).border(T.Size.hairline, badge, CircleShape))
                        }
                        Text(label, color = badge, style = T.Type.small, fontWeight = FontWeight.Medium)
                    }
                }
            }
            if (pane.unread()) NewDot(true)
            GlyphIcon(Glyph.CHEVRON_RIGHT, tone, Modifier.size(T.Size.icon))
        }
        if (fleet) SchedulerHosts(pane.schedulerHosts)
        if (waitsOnYou(pane)) Text(waitingLine(pane), style = T.Type.small, color = T.Role.attention)
    }
}

@Composable
internal fun ServiceHead(
    pane: Pane,
    failure: String?,
    back: () -> Unit,
    switch: (String) -> Unit,
    budget: Dp,
    onGoal: (() -> Unit)?,
    find: () -> Unit,
) {
    val fleet = pane.serviceRole == "scheduler"
    val rows = LocalWorkspace.current?.rows
    val others = remember(rows, pane.id) {
        rows?.panes.orEmpty().filter { it.serviceRole == "shipper" && it.id != pane.id }
    }
    var choosing by remember(pane.id) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().heightIn(max = budget).testTag("head").padding(horizontal = T.Space.eight)) {
        Row(Modifier.heightIn(max = budget - T.Size.controlTouch), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(T.Space.four + T.Space.two)) {
            IconButton(Glyph.BACK, "Back to Inbox", back, Modifier.testTag("head-back"))
            RoleIcon(fleet)
            Column(Modifier.weight(1f)) {
                Text(pane.scopeName, Modifier.weight(1f, fill = false).heightIn(max = T.Space.thirtyTwo * 2).verticalScroll(rememberScrollState()),
                    style = T.Type.small, color = T.Role.place)
                Text(if (fleet) "Scheduler" else "Shipper", style = T.Type.body, fontWeight = FontWeight.Bold,
                    color = if (fleet) T.Role.engine else T.Role.primary)
            }
            if (onGoal != null) IconButton(Glyph.TARGET, "Goal", onGoal, Modifier.testTag("head-goal"))
            IconButton(Glyph.SEARCH, "Find in conversation", find)
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState())
                .padding(horizontal = T.Space.eight, vertical = T.Space.four), verticalArrangement = Arrangement.spacedBy(T.Space.four)) {
                if (failure != null) Text(failure, style = T.Type.small, color = T.Role.attention)
                Text(pane.statusText, style = T.Type.small, color = T.Ink.one)
                if (fleet) SchedulerHosts(pane.schedulerHosts)
                if (pane.placementReason.isNotEmpty()) Text(pane.placement(), color = T.Ink.two, style = T.Type.small)
            }
            if (!fleet && others.isNotEmpty()) {
                Box {
                    Text("Switch repo", Modifier.clip(RoundedCornerShape(T.Radius.two)).background(T.Role.primaryFill)
                        .testTag("switch-repo").clickable(role = Role.Button) { choosing = true }
                        .heightIn(min = T.Size.controlTouch).padding(T.Space.twelve), color = T.Role.primary, style = T.Type.small)
                    DropdownMenu(expanded = choosing, onDismissRequest = { choosing = false }) {
                        others.forEach { other ->
                            Text(other.scopeName, Modifier.fillMaxWidth().testTag("switch:${other.id}")
                                .clickable(role = Role.Button) { choosing = false; switch(other.id) }
                                .heightIn(min = T.Size.controlTouch).padding(T.Space.twelve), style = T.Type.body)
                        }
                    }
                }
            }
        }
        HorizontalDivider(color = T.Line.soft)
    }
}
