package io.github.joshsymonds.vada.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.font.FontWeight
import io.github.joshsymonds.vada.api.LlmAccount
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T
import io.github.joshsymonds.vada.ui.theme.UsageColors
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal val LlmAccount.accessRefused get() = accessStatus == "expired" || accessStatus == "rejected"

@Composable
internal fun WorkspaceAccounts(
    client: VadaClient,
    usage: UsageReads,
    quota: QuotaPresentation?,
    legacy: List<UsageRow>,
    spend: SpendTotals?,
    now: Long,
    provider: String,
    select: (String) -> Unit,
    close: () -> Unit,
    routes: () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val stored = usage.accounts
    val eligible = usage.eligibleUse
    val members = usageMembers(quota, stored, legacy)
    var adding by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    // A refresh may change a name, default, eligibility or verified link while a confirmation is open.
    // A ticking quota countdown or new ping time alone leaves the confirmation in place.
    val identities = members.map { it.row?.identity to it.stored?.copy(lastPingAt = null) }
    val controls = remember(stored?.defaultAccount, identities, eligible.keys) {
        AccountActs(client, scope, {}, { scope.launch { usage.read() } }, { scope.launch { usage.read() } })
    }
    var target by remember(controls) { mutableStateOf<LlmAccount?>(null) }
    var refusal by remember(controls) { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }
    UsageDrawer(
        members, provider, select, stored?.defaultAccount, eligible.keys, spend, now,
        when {
            usage.accountsFailed -> "Account refresh failed"
            quota?.readFailed == true || quota?.mode == QuotaMode.Unavailable -> "Usage unavailable"
            quota?.mode == QuotaMode.Incomplete -> "Quota incomplete"
            else -> controls.notice ?: notice
        },
        close, routes, { adding = true }, { account ->
            refusal = null
            target = account
        }, { controls.open(ActSheet.ConfirmRemove(it)) },
    )
    if (adding) {
        fun refresh(message: String?) {
            adding = false
            notice = message
            scope.launch { usage.read() }
        }
        AccountsAddSheet(client, { refresh(null) }, { refresh("No answer received. Refreshing accounts.") }, { adding = false })
    }
    AccountActsSheet(controls, emptyList())
    target?.let { account ->
        val clear = account.id == stored?.defaultAccount
        UsageConfirmSheet(
            account, refusal, { if (!saving) target = null }, {
                if (!saving) {
                    saving = true
                    scope.launch {
                        try {
                            refusal = withContext(Dispatchers.IO) { useAccount(client, if (clear) "" else account.id) }
                            if (refusal == null) target = null
                            usage.read()
                        } finally {
                            saving = false
                        }
                    }
                }
            }, clear = clear, saving = saving,
        )
    }
}

@Composable
internal fun UsageDrawer(
    members: List<UsageMember>,
    provider: String,
    select: (String) -> Unit,
    defaultId: String?,
    eligible: Set<String>,
    spend: SpendTotals?,
    now: Long,
    notice: String?,
    close: () -> Unit,
    routes: () -> Unit,
    add: () -> Unit,
    choose: (LlmAccount) -> Unit,
    remove: (LlmAccount) -> Unit,
) {
    val available = members.map { it.provider }.toSet() + "claude"
    val providers = providerOrder.filter { it in available } + (available - providerOrder)
    val active = provider.takeIf { it in providers } ?: "claude"
    val readings = members.filter { it.provider == active }
    val selected = readings.selectedUsage(defaultId)
    val (accounts, sources) = readings.partition {
        val nativeSample = active == "codex" && it.row != null && it.row.storedAccountId == null &&
            it.row.current != true && it.row.isDefault != true
        !it.detailOnly && (!nativeSample || it === selected)
    }
    BackHandler(onBack = close)
    Column(Modifier.fillMaxSize().testTag(USAGE_SHEET_TAG).background(Color.Black.copy(alpha = T.Alpha.scrim))) {
        Box(Modifier.fillMaxWidth().fillMaxHeight(.05f).clickable(onClick = close))
        Column(
            Modifier.fillMaxSize().background(
                T.Surface.page, RoundedCornerShape(topStart = T.Space.twentyFour, topEnd = T.Space.twentyFour),
            ),
        ) {
            Box(Modifier.align(Alignment.CenterHorizontally).padding(top = T.Space.eight).size(T.Size.controlDesk, T.Space.four)
                .background(T.Line.firm, RoundedCornerShape(T.Space.two)))
            MobileSheetTitle("Account usage", "usage-title", action = {
                IconButton(Glyph.GEAR, "Accounts and routes", routes, Modifier.testTag(USAGE_SHEET_ACCOUNTS_TAG))
            }, onClose = close)
            spend?.let {
                val amount = SpanStyle(color = T.Ink.one, fontWeight = FontWeight.Bold)
                val styled = buildAnnotatedString {
                    append("Billed 7d ")
                    withStyle(amount) { append(usageDollars(it.billed)) }
                    append(" list ")
                    withStyle(amount) { append(usageDollars(it.list)) }
                }
                Text(styled, Modifier.padding(start = T.Space.sixteen, bottom = T.Space.eight),
                    style = T.Type.small, color = T.Ink.two)
            }
            ProviderTabs(providers, active, select)
            HorizontalDivider(color = T.Line.soft)
            key(active) {
                Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState())) {
                    if (notice != null) Text(notice, Modifier.padding(T.Space.sixteen), color = T.Role.attention, style = T.Type.small)
                    val duplicates = accounts.groupingBy { it.label }.eachCount()
                    for (member in accounts) {
                        key(member.row?.identity, member.stored?.id) {
                            UsageAccountLine(member, duplicates.getValue(member.label) > 1, defaultId, eligible, now, choose, remove)
                        }
                    }
                    if (accounts.isEmpty()) Text("No quota accounts", Modifier.padding(T.Space.sixteen), color = T.Ink.two)
                    if (sources.isNotEmpty()) {
                        var expanded by remember { mutableStateOf(false) }
                        TextButton(onClick = { expanded = !expanded }, modifier = Modifier.testTag("usage-sources")) {
                            Text(if (expanded) "Hide other readings" else "Other readings (${sources.size})")
                        }
                        if (expanded) sources.forEach { UsageAccountLine(it, true, defaultId, eligible, now, choose, remove) }
                    }
                    if (active == "claude") {
                        Text("Unpinned directories use the default account.", Modifier.padding(T.Space.sixteen), color = T.Ink.two, style = T.Type.small)
                    }
                }
            }
            HorizontalDivider(color = T.Line.soft)
            if (active == "claude") {
                Button(
                    onClick = add, modifier = Modifier.fillMaxWidth().padding(horizontal = T.Space.sixteen, vertical = T.Space.eight)
                        .heightIn(min = T.Size.controlTouch).testTag("usage-add"), shape = RoundedCornerShape(T.Radius.three),
                ) {
                    GlyphIcon(Glyph.PLUS, T.Ink.onAccent)
                    Spacer(Modifier.width(T.Space.eight))
                    Text("Add account", fontWeight = FontWeight.Bold)
                }
            } else {
                TextButton(onClick = { select("claude") }, modifier = Modifier.fillMaxWidth()) {
                    Text("Manage Claude accounts")
                }
            }
        }
    }
}

@Composable
private fun ProviderTabs(providers: List<String>, active: String, select: (String) -> Unit) {
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val cell = maxWidth / providers.size
        val fontScale = LocalDensity.current.fontScale
        Row(Modifier.horizontalScroll(rememberScrollState())) {
            for (provider in providers) {
                val current = active == provider
                val hue = providerColor(provider)
                Row(
                    Modifier.widthIn(min = cell).testTag("usage-tab:$provider").semantics { selected = current }
                        .clickable { select(provider) }.heightIn(min = T.Size.controlTouch)
                        .background(if (current) hue.copy(alpha = T.Alpha.tintFill) else Color.Transparent)
                        .drawBehind {
                            if (current) drawRect(hue, topLeft = Offset(0f, size.height - T.Space.two.toPx()),
                                size = Size(size.width, T.Space.two.toPx()))
                        }.padding(horizontal = if (cell.value / fontScale >= 90) T.Space.four else T.Size.rail),
                    horizontalArrangement = Arrangement.spacedBy(T.Space.four, Alignment.CenterHorizontally),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    ProviderMark(provider)
                    Text(providerTitle(provider), style = T.Type.small, color = if (current) hue else T.Ink.two,
                        fontWeight = if (current) FontWeight.Bold else FontWeight.Normal)
                }
            }
        }
    }
}

@Composable
private fun Note(text: String) = Text(text, style = T.Type.small, color = T.Ink.two)

@Composable
private fun UsageAccountLine(
    member: UsageMember, duplicate: Boolean, defaultId: String?, eligible: Set<String>, now: Long,
    choose: (LlmAccount) -> Unit, remove: (LlmAccount) -> Unit,
) {
    val account = member.stored
    val row = member.row
    val isDefault = if (account != null) defaultId == account.id else row?.isDefault == true
    val limits = member.limits(now)
    val name = member.label.ifBlank { "Account unknown" }
    val tag = if (row != null) quotaRowTag("sheet", row.identity) else "stored/${account?.id}"
    Column(
        Modifier.fillMaxWidth().testTag(tag)
            .background(if (isDefault) UsageColors.active.copy(alpha = T.Alpha.tintFill) else Color.Transparent)
            .drawBehind { if (isDefault) drawRect(UsageColors.active, size = Size(T.Size.rail.toPx(), size.height)) }
            .padding(start = T.Space.sixteen, end = T.Space.eight, top = T.Space.four, bottom = T.Space.twelve),
    ) {
        Row(Modifier.fillMaxWidth().heightIn(min = T.Size.controlTouch), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                    Text(name, style = T.Type.body, fontWeight = FontWeight.Bold, color = T.Ink.one)
                    account?.plan?.takeIf { it.isNotBlank() }?.let { Note(it.replaceFirstChar { c -> c.titlecase() }) }
                }
                if (duplicate) Note(row?.heading(true) ?: account?.id.orEmpty().takeLast(8))
                if (row?.current == true) Note("Current")
            }
            if (isDefault) {
                GlyphIcon(Glyph.CHECK, UsageColors.active)
                Text(" Default", color = UsageColors.active, style = T.Type.small, fontWeight = FontWeight.Bold)
            } else if (account != null && account.id in eligible && !account.accessRefused) {
                TextButton(onClick = { choose(account) }, modifier = Modifier.testTag("$tag/use")) {
                    Text("Use", Modifier.background(T.Role.primaryFill, RoundedCornerShape(T.Space.eight))
                        .padding(horizontal = T.Space.twelve, vertical = T.Space.four), fontWeight = FontWeight.Bold)
                }
            }
            if (account != null && account.id.isNotBlank()) {
                if (isDefault) IconButton(Glyph.MORE, "Clear default for $name", { choose(account) }, Modifier.testTag("$tag/clear"))
                else IconButton(Glyph.TRASH, "Remove $name", { remove(account) }, Modifier.testTag("$tag/remove"))
            }
        }
        if (account != null && account.kind != "billed") PingLine(account, now)
        if (row?.unavailable == true) Note("Unavailable")
        else if (row != null && row.windows.all { it.freshness == QuotaFreshness.NoReadingYet }) Note("No reading yet")
        if (row?.windows?.any { it.freshness == QuotaFreshness.Stale } == true || member.legacy?.stale == true) Note("Stale")
        if (limits.isNotEmpty()) {
            var details by remember { mutableStateOf(false) }
            Column(
                Modifier.fillMaxWidth().then(if (row == null) Modifier else Modifier.clickable { details = !details })
                    .padding(top = T.Space.eight, end = T.Space.eight),
                verticalArrangement = Arrangement.spacedBy(T.Space.four),
            ) {
                LimitMeters(limits, compact = false)
                val next = limits.mapNotNull { it.seconds }.filter { it > 0 }.minOrNull()
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                    GlyphIcon(Glyph.CLOCK, T.Ink.two, Modifier.size(T.Space.twelve))
                    Note(if (next != null) "Next reset in ${countdown(next)}" else "Reset unknown")
                    Spacer(Modifier.weight(1f))
                    if (row != null) GlyphIcon(if (details) Glyph.CHEVRON_DOWN else Glyph.CHEVRON_RIGHT, T.Ink.two)
                }
                if (details && row != null) {
                    Note(row.heading(duplicate))
                    row.windows.forEach { WindowReading(it, quotaWindowTag("sheet", row.identity, it.key.claim)) }
                }
            }
        }
    }
    HorizontalDivider(color = T.Line.soft)
}

@Composable
private fun PingLine(account: LlmAccount, now: Long) {
    val (text, hue) = when (account.accessStatus) {
        "active" -> "Active" to UsageColors.active
        "expired" -> "Expired" to T.Role.bad
        "rejected" -> "Rejected" to T.Role.bad
        else -> "Unknown" to T.Ink.two
    }
    FlowRow(horizontalArrangement = Arrangement.spacedBy(T.Space.eight)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
            GlyphIcon(if (account.accessRefused) Glyph.WARN else if (account.accessStatus == "active") Glyph.CHECK else Glyph.CLOCK, hue)
            Text(text, style = T.Type.small, color = hue)
        }
        Note(account.lastPingAt?.let { "·  Last ping ${agoText(it, now)}" } ?: "·  No pings yet")
    }
}
