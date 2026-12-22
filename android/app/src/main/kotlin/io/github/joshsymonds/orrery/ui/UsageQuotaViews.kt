package io.github.joshsymonds.orrery.ui

import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmAccounts
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** Snapshot surfaces only. The inbox retains ownership of navigation and the existing Use confirmation. */
internal interface UsageQuotaViews {
    @Composable
    fun Band(
        quota: QuotaPresentation,
        spend: SpendTotals?,
        onOpen: () -> Unit,
        modifier: Modifier = Modifier,
    )

    /** Resolve a verified link against eligible stored accounts before offering Use; never pass a quota key. */
    @Composable
    fun Sheet(
        quota: QuotaPresentation,
        eligibleUse: Map<String, LlmAccount>,
        onClose: () -> Unit,
        onOpenAccounts: () -> Unit,
        onUse: (LlmAccount) -> Unit,
        stored: LlmAccounts? = null,
        spend: SpendTotals? = null,
    )
}

internal fun quotaRowTag(surface: String, id: QuotaIdentity) =
    "quota-$surface/${Uri.encode(id.provider)}/${id.kind}/${Uri.encode(id.key)}"

internal fun quotaWindowTag(surface: String, id: QuotaIdentity, claim: String) =
    "${quotaRowTag(surface, id)}/window/${Uri.encode(claim)}"

internal object SnapshotQuotaViews : UsageQuotaViews {
    @Composable
    override fun Band(quota: QuotaPresentation, spend: SpendTotals?, onOpen: () -> Unit, modifier: Modifier) {
        // Bound the scroll area independently of the number of accounts, leaving room for projects.
        val height = LocalConfiguration.current.screenHeightDp.dp / 3
        UsageBandFrame(spend, onOpen, modifier.heightIn(max = height).verticalScroll(rememberScrollState())) {
            AccountBand(quota)
        }
    }

    @Composable
    override fun Sheet(
        quota: QuotaPresentation,
        eligibleUse: Map<String, LlmAccount>,
        onClose: () -> Unit,
        onOpenAccounts: () -> Unit,
        onUse: (LlmAccount) -> Unit,
        stored: LlmAccounts?,
        spend: SpendTotals?,
    ) {
        UsageAccountsFrame("Account usage", onClose, onOpenAccounts) {
            spend?.let { Text(billedLine(it), Modifier.padding(horizontal = OrreryTokens.Space.sixteen),
                color = OrreryTokens.Ink.two, style = OrreryTokens.Type.small) }
            val links = quota.storedLinks()
            QuotaRows(quota) { row ->
                links[row.identity]?.let { id ->
                    StoredControl(id, quotaRowTag("sheet", row.identity), eligibleUse, stored?.defaultAccount, onUse)
                }
            }
            // A withdrawal removes quota evidence, not the stored account or its controls.
            val others = stored?.accounts.orEmpty().filterNot { it.id in links.values }
            if (others.isNotEmpty()) {
                Column(Modifier.padding(horizontal = OrreryTokens.Space.sixteen)) {
                    QuotaNote("Stored accounts")
                    for (account in others) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(account.name, Modifier.weight(1f), color = OrreryTokens.Ink.one)
                            StoredControl(account.id, "stored/${account.id}", eligibleUse, stored?.defaultAccount, onUse)
                        }
                    }
                }
            }
        }
    }
}

internal fun QuotaPresentation.storedLinks() = rows.mapNotNull { row ->
    row.storedAccountId?.takeIf { row.identity.kind == QuotaKeyKind.Account && it.isNotBlank() }
        ?.let { row.identity to it }
}.toMap()

@Composable
private fun StoredControl(
    id: String,
    tag: String,
    eligible: Map<String, LlmAccount>,
    defaultId: String?,
    onUse: (LlmAccount) -> Unit,
) {
    val account = eligible[id]
    if (id == defaultId) {
        QuotaNote("in use")
    } else if (account != null && account.id == id) {
        TextButton(onClick = { onUse(account) }, modifier = Modifier.testTag("$tag/use")) { Text("Use") }
    }
}

private val codexColumns = listOf(
    UsageColumn("primary", "Primary", OrreryTokens.Series.one),
    UsageColumn("secondary", "Secondary", OrreryTokens.Series.two),
)

@Composable
private fun AccountBand(quota: QuotaPresentation) {
    val accounts = quota.rows.filter { it.identity.kind == QuotaKeyKind.Account || it.identity.nodeSubscription }
    if (quota.readFailed || quota.mode == QuotaMode.Unavailable) {
        Text("Unavailable", style = OrreryTokens.Type.small, color = OrreryTokens.Level.warn)
    }
    if (accounts.isEmpty()) {
        when {
            quota.rows.isNotEmpty() -> QuotaNote("Unattributed readings (${quota.rows.size})")
            quota.mode == QuotaMode.Complete -> QuotaNote("No quota accounts")
            !quota.readFailed && quota.mode != QuotaMode.Unavailable -> QuotaNote("Quota incomplete")
        }
    }
    for ((provider, group) in accounts.groupBy { it.identity.provider }) {
        val codex = provider == "codex"
        val subscription = group.first().identity.nodeSubscription
        val columns = if (subscription) {
            group.flatMap { row -> row.windows.map { it.key.claim } }.distinct().sorted().map { claim ->
                UsageColumn(claim, claim.replaceFirstChar { it.titlecase() },
                    if (claim == "weekly") OrreryTokens.Series.two else OrreryTokens.Series.one)
            }
        } else (if (codex) codexColumns else USAGE_COLUMNS).filter { column ->
            group.any { row -> row.windows.any { it.key.claim == column.claim } }
        }
        val weight = USAGE_COLUMNS.size.toFloat() / columns.size.coerceAtLeast(1)
        val gap = Arrangement.spacedBy(OrreryTokens.Space.four)
        Row(Modifier.fillMaxWidth(), horizontalArrangement = gap, verticalAlignment = Alignment.CenterVertically) {
            Text(provider.replaceFirstChar { it.titlecase() } + if (subscription) " · used" else "", Modifier.weight(2f), style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
            for (column in columns) {
                Text(column.head, Modifier.weight(weight), textAlign = TextAlign.End, style = OrreryTokens.Type.label, color = column.hue)
            }
            Text("Resets", Modifier.weight(1f), textAlign = TextAlign.End, style = OrreryTokens.Type.label, color = OrreryTokens.Ink.three)
        }
        for (row in group) {
            val active = row.current == true || row.isDefault == true
            val duplicate = group.count { it.label == row.label } > 1
            val name = if (duplicate) "${row.label} · ${row.identity.key.takeLast(6)}" else row.label
            Row(
                Modifier.fillMaxWidth().testTag(quotaRowTag("band", row.identity)),
                horizontalArrangement = gap,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(2f)) {
                    Text(
                        name, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        style = if (active) OrreryTokens.Type.small.copy(fontWeight = OrreryTokens.Font.Weight.bold) else OrreryTokens.Type.small,
                        color = if (active) OrreryTokens.Ink.one else OrreryTokens.Ink.two,
                    )
                    if (subscription && !row.unavailable && row.windows.all { it.freshness == QuotaFreshness.NoReadingYet }) {
                        QuotaNote("No reading yet")
                    }
                    if (active) QuotaNote(listOfNotNull("Current".takeIf { row.current == true }, "Default".takeIf { row.isDefault == true }).joinToString(" · "))
                    if (row.unavailable) QuotaNote("Unavailable")
                }
                for (column in columns) {
                    val window = row.windows.find { it.key.claim == column.claim }
                    val percent = window?.percent
                    val level = if (window?.limited == true) UsageLevel.CRIT else percent?.let(::levelOf)
                    val color = levelColorOf(level)
                    val cell = Modifier.weight(weight)
                    Column(
                        if (window == null) cell else cell.testTag(quotaWindowTag("band", row.identity, column.claim)),
                        horizontalAlignment = Alignment.End,
                        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
                    ) {
                        val reading = when {
                            percent != null -> "$percent%"
                            window?.freshness == QuotaFreshness.Expired -> "Expired"
                            else -> window?.status ?: "—"
                        }
                        val duration = if (codex) window?.label?.substringAfter(' ', "").orEmpty() else ""
                        Text(
                            if (duration.isEmpty()) reading else "$duration $reading",
                            style = OrreryTokens.Type.small, color = color ?: OrreryTokens.Ink.one,
                        )
                        if (percent != null) {
                            val fraction = (percent / 100f).coerceIn(0f, 1f)
                            MeterBar(fraction, color ?: column.hue, Modifier.semantics { progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f) })
                        }
                        if (window?.limited == true) LimitedMark()
                        if (window?.freshness == QuotaFreshness.Stale) QuotaNote("Stale")
                    }
                }
                val reset = row.windows.mapNotNull { it.reset as? QuotaReset.Remaining }.minByOrNull { it.seconds }
                    ?: row.windows.firstOrNull { it.reset == QuotaReset.Expired }?.reset
                val time = when (reset) {
                    is QuotaReset.Remaining -> interval(reset.seconds)
                    QuotaReset.Expired -> "Expired"
                    else -> "—"
                }
                Text(time, Modifier.weight(1f), textAlign = TextAlign.End, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.three)
            }
        }
    }
}

private fun QuotaRow.heading(duplicate: Boolean): String {
    if (identity.nodeSubscription) return "${identity.provider.replaceFirstChar { it.titlecase() }} · $label · used"
    val name = if (identity.kind == QuotaKeyKind.Source) "Account unknown" else label
    val origins = sources.flatMap { source ->
        listOfNotNull(source.host?.let { "host $it" }, source.seat?.let { "seat $it" })
            .ifEmpty { if (identity.kind == QuotaKeyKind.Source) listOf(source.key.takeLast(8)) else emptyList() }
    }
    return buildList {
        add("${identity.provider.replaceFirstChar { it.titlecase() }} $name")
        addAll(origins.distinct())
        if (duplicate && identity.key !in origins) add(identity.key.takeLast(8))
    }.joinToString(" · ")
}

@Composable
private fun QuotaRows(
    quota: QuotaPresentation,
    control: @Composable (QuotaRow) -> Unit,
) {
    val surface = "sheet"
    val inset = Modifier.padding(horizontal = OrreryTokens.Space.sixteen)
    if (quota.readFailed || quota.mode == QuotaMode.Unavailable) {
        Text("Unavailable", modifier = inset, style = OrreryTokens.Type.body, color = OrreryTokens.Level.warn)
    } else if (quota.rows.isEmpty()) {
        val message = if (quota.mode == QuotaMode.Complete) "No quota accounts" else "Quota incomplete"
        Text(message, modifier = inset, style = OrreryTokens.Type.body, color = OrreryTokens.Ink.two)
    }
    val counts = quota.rows.groupingBy { it.heading(false) }.eachCount()
    val (accounts, sources) = quota.rows.partition { it.identity.kind == QuotaKeyKind.Account || it.identity.nodeSubscription }
    @Composable
    fun cards(rows: List<QuotaRow>) {
        rows.forEach { row ->
            key(row.identity) {
                val card = inset.padding(vertical = OrreryTokens.Space.four)
                    .background(OrreryTokens.Surface.page, RoundedCornerShape(OrreryTokens.Radius.three))
                    .padding(OrreryTokens.Space.twelve)
                Column(
                    modifier = card.fillMaxWidth().testTag(quotaRowTag(surface, row.identity)),
                    verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            row.heading(counts.getValue(row.heading(false)) > 1),
                            modifier = Modifier.weight(1f),
                            style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                            color = OrreryTokens.Ink.one,
                        )
                        control(row)
                    }
                    if (row.identity.kind == QuotaKeyKind.Account) {
                        val markers = listOfNotNull(
                            "Current".takeIf { row.current == true },
                            "Default".takeIf { row.isDefault == true },
                        )
                        if (markers.isNotEmpty()) QuotaNote(markers.joinToString(" · "))
                    }
                    if (row.unavailable) {
                        Text("Unavailable", style = OrreryTokens.Type.small, color = OrreryTokens.Level.warn)
                    }
                    row.windows.forEach { window ->
                        key(window.key) {
                            WindowReading(window, quotaWindowTag(surface, row.identity, window.key.claim))
                        }
                    }
                }
            }
        }
    }
    cards(accounts)
    if (sources.isNotEmpty()) {
        val expanded = remember { mutableStateOf(false) }
        TextButton(onClick = { expanded.value = !expanded.value }, modifier = inset.testTag("usage-sources")) {
            Text(if (expanded.value) "Hide unattributed readings" else "Unattributed readings (${sources.size})")
        }
        if (expanded.value) cards(sources)
    }
}

@Composable
private fun QuotaNote(text: String) {
    Text(text, style = OrreryTokens.Type.small, color = OrreryTokens.Ink.two)
}

private fun interval(seconds: Long): String = if (seconds < 60) "${seconds}s" else untilWords(seconds)

@Composable
private fun WindowReading(window: QuotaWindow, tag: String) {
    val series = USAGE_COLUMNS.find { it.claim == window.key.claim }?.hue
        ?: if (window.key.claim == "secondary") OrreryTokens.Series.two else OrreryTokens.Series.one
    val level = if (window.limited == true) UsageLevel.CRIT else window.percent?.let(::levelOf)
    val hue = levelColorOf(level) ?: series
    Column(
        modifier = Modifier.fillMaxWidth().padding(top = OrreryTokens.Space.four).testTag(tag),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
        ) {
            Text(if (window.key.claim == "7d_oi") "Fable" else window.label, Modifier.weight(1f), style = OrreryTokens.Type.label, color = hue)
            if (window.limited == true) LimitedMark()
            window.percent?.let {
                Text("$it%", style = OrreryTokens.Type.small, color = levelColorOf(level) ?: OrreryTokens.Ink.one)
            }
        }
        window.percent?.let {
            val fraction = (it / 100f).coerceIn(0f, 1f)
            MeterBar(fraction, hue, Modifier.semantics { progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f) })
        }
        val details = buildList {
            window.ageSeconds?.let { add("${interval(it)} ago") }
            add(when (window.freshness) {
                QuotaFreshness.NoReadingYet -> "No reading yet"
                QuotaFreshness.Unknown -> "Freshness unknown"
                QuotaFreshness.Fresh -> "Fresh"
                QuotaFreshness.Stale -> "Stale"
                QuotaFreshness.Expired -> "Expired"
            })
            when (val reset = window.reset) {
                is QuotaReset.Remaining -> add("Resets in ${if (reset.seconds < 60) interval(reset.seconds) else countdown(reset.seconds)}")
                QuotaReset.Unknown -> add("Reset unknown")
                QuotaReset.Expired -> Unit // Already the freshness label.
            }
            window.status?.let { add(it) }
            if (window.limited == true) add("Limited")
        }
        QuotaNote(details.joinToString(" · "))
    }
}
