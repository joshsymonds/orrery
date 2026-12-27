package io.github.joshsymonds.orrery.ui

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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.SchedulerHost
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens as T

internal fun Pane.placement() = listOf(host, placementReason).filter(String::isNotBlank).joinToString(" · ")

private val Pane.scopeName: String get() = if (serviceRole == "scheduler") "Entire fleet"
    else listOf(cwd.ifBlank { repositoryId }, host).filter(String::isNotBlank).joinToString(" · ")

internal val Pane.roleTitle: String? get() = when (serviceRole) {
    "scheduler" -> "Scheduler · Fleet"
    "shipper" -> "Shipper · $scopeName"
    else -> null
}

private val mint = Color(0xFF79ECD4)
private val lilac = Color(0xFFD4B6FF)
private val fleetLine = Color(0xFF346065)

@Composable
private fun RoleIcon(fleet: Boolean) {
    if (!fleet) {
        GlyphIcon(Glyph.SHIPPER, lilac)
        return
    }
    Canvas(Modifier.size(40.dp).background(mint.copy(alpha = .08f), CircleShape)
        .border(1.dp, mint.copy(alpha = .22f), CircleShape).padding(7.dp)) {
        val unit = size.width / 24
        val outline = Stroke(1.4f * unit)
        drawCircle(mint, 7.6f * unit, style = outline)
        drawCircle(mint, 2f * unit)
        rotate(-35f) {
            drawOval(mint, Offset(1.3f * unit, 6.7f * unit), Size(21.4f * unit, 10.6f * unit), style = outline)
        }
        drawCircle(mint, 1.5f * unit, Offset(18.5f * unit, 5.6f * unit))
    }
}

@Composable
private fun SchedulerHosts(hosts: List<SchedulerHost>) {
    if (hosts.isEmpty()) return
    HorizontalDivider(color = fleetLine)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val columns = (maxWidth / (92.dp * LocalDensity.current.fontScale)).toInt().coerceAtLeast(1)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            for (line in hosts.chunked(columns)) {
                Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min)) {
                    line.forEachIndexed { index, host ->
                        if (index > 0) Box(Modifier.fillMaxHeight().width(1.dp).background(fleetLine))
                        Column(Modifier.weight(1f).padding(start = if (index > 0) 8.dp else 0.dp, end = 4.dp)) {
                            Text(host.name, color = T.Ink.one, style = T.Type.small, fontWeight = FontWeight.Bold)
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                Box(Modifier.size(6.dp).background(mint, CircleShape))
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
    val shape = RoundedCornerShape(if (fleet) 13.dp else 9.dp)
    val tone = if (fleet) mint else lilac
    val status = pane.roleStatus.ifBlank { "Status unavailable" }
    Column(modifier.fillMaxWidth().padding(if (fleet) 0.dp else 4.dp).clip(shape)
        .background(if (fleet) Color(0xFF1A2C35) else Color(0xFF2C2741))
        .border(1.dp, if (fleet) fleetLine else Color(0xFF4B4065), shape)
        .testTag("convo:${convoKeyOf(pane)}")
        .clickable(role = Role.Button, onClickLabel = "Open ${pane.roleTitle}", onClick = onOpen)
        .heightIn(min = T.Size.controlTouch).padding(if (fleet) 14.dp else 10.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            RoleIcon(fleet)
            if (fleet) {
                Column(Modifier.weight(1f)) {
                    Text("Scheduler", color = tone, style = T.Type.title)
                    Text(status, color = T.Ink.one, style = T.Type.small)
                }
            } else {
                Text("Shipper", color = tone, style = T.Type.body, fontWeight = FontWeight.Bold)
                Box(Modifier.weight(1f), contentAlignment = Alignment.CenterEnd) {
                    // The badge is decoration only. Always show the server's full status.
                    val badge = if (status.equals("Held", ignoreCase = true)) T.Role.attention else T.Ink.one
                    Row(Modifier.background(badge.copy(alpha = .09f), RoundedCornerShape(7.dp))
                        .padding(horizontal = 7.dp, vertical = 2.dp), verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        when {
                            status.equals("Held", ignoreCase = true) -> {
                                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                    repeat(2) { Box(Modifier.size(2.dp, 10.dp).background(badge)) }
                                }
                            }
                            status.equals("Idle", ignoreCase = true) ->
                                Box(Modifier.size(8.dp).border(1.dp, badge, CircleShape))
                        }
                        Text(status, color = badge, style = T.Type.small, fontWeight = FontWeight.Medium)
                    }
                }
            }
            if (pane.unread()) NewDot(true)
            GlyphIcon(Glyph.CHEVRON_RIGHT, tone, Modifier.size(16.dp))
        }
        if (fleet) SchedulerHosts(pane.schedulerHosts)
        if (waitsOnYou(pane)) Text(waitingLine(pane), style = T.Type.small, color = T.Role.attention)
    }
}

@Composable
internal fun ServiceHead(pane: Pane, failure: String?, back: () -> Unit, switch: (String) -> Unit, find: () -> Unit) {
    val fleet = pane.serviceRole == "scheduler"
    val rows = LocalWorkspace.current?.rows
    val others = remember(rows, pane.id) {
        rows?.panes.orEmpty().filter { it.serviceRole == "shipper" && it.id != pane.id }
    }
    var choosing by remember(pane.id) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().testTag("head").padding(horizontal = 8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            IconButton(Glyph.BACK, "Back to Inbox", back, Modifier.testTag("head-back"))
            RoleIcon(fleet)
            Column(Modifier.weight(1f)) {
                Text(pane.scopeName, Modifier.heightIn(max = 64.dp).verticalScroll(rememberScrollState()),
                    style = T.Type.small, color = T.Role.place)
                Text(if (fleet) "Scheduler" else "Shipper", style = T.Type.body, fontWeight = FontWeight.Bold,
                    color = if (fleet) mint else lilac)
            }
            IconButton(Glyph.SEARCH, "Find in conversation", find)
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f).heightIn(max = 100.dp).verticalScroll(rememberScrollState())
                .padding(horizontal = 8.dp, vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (failure != null) Text(failure, style = T.Type.small, color = T.Role.attention)
                Text(pane.roleStatus.ifEmpty { "Status unavailable" }, style = T.Type.small, color = T.Ink.one)
                if (fleet) SchedulerHosts(pane.schedulerHosts)
                if (pane.placementReason.isNotEmpty()) Text(pane.placement(), color = T.Ink.two, style = T.Type.small)
            }
            if (!fleet && others.isNotEmpty()) {
                Box {
                    Text("Switch repo", Modifier.clip(RoundedCornerShape(8.dp)).background(T.Role.primaryFill)
                        .testTag("switch-repo").clickable(role = Role.Button) { choosing = true }
                        .heightIn(min = T.Size.controlTouch).padding(12.dp), color = lilac, style = T.Type.small)
                    DropdownMenu(expanded = choosing, onDismissRequest = { choosing = false }) {
                        others.forEach { other ->
                            Text(other.scopeName, Modifier.fillMaxWidth().testTag("switch:${other.id}")
                                .clickable(role = Role.Button) { choosing = false; switch(other.id) }
                                .heightIn(min = T.Size.controlTouch).padding(12.dp), style = T.Type.body)
                        }
                    }
                }
            }
        }
        HorizontalDivider(color = T.Line.soft)
    }
}
