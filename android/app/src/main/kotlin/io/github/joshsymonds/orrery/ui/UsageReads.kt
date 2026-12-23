package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.orrery.api.LlmAccounts
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.SeatSpendRow
import io.github.joshsymonds.orrery.api.UsageReadingRow
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import java.io.IOException

/** How long the usage reads wait between reads while the inbox is started, in milliseconds. */
private const val READ_EVERY_MILLIS = 60_000L

/** The least span between two Spend reads, in seconds: a read is not made within this long after the last one. */
private const val SPEND_EVERY_SECONDS = 60L

/** The span a Spend read covers, ending at the read's time, in seconds: seven days. */
private const val SPEND_SPAN_SECONDS = 7L * 24 * 60 * 60

/**
 * The inbox retains accounts and routes, quota (or legacy [readings]) and spend independently.
 * An unanswered read keeps the last data for that resource and sets [failed]. The clock is Unix seconds.
 */
class UsageReads internal constructor(
    private val client: OrreryClient,
    private val environment: UsageReadEnvironment,
    private val now: () -> Long = environment.now,
) {
    constructor(client: OrreryClient, now: () -> Long) : this(client, UsageReadEnvironment(now = now))

    internal val quota = environment.quotaFor(client.controllerKey)
    private var latestRead: UsageQuota.Attempt? = null
    private var latestSpend: UsageQuota.Attempt? = null

    internal val eligibleUse get() = environment.capabilities(accounts).let { actions ->
        accounts.eligibleUse().filterKeys { id -> "use" in actions[id].orEmpty() }
    }

    internal fun updateQuota() {
        quota.update(now(), environment.capabilities(accounts))
    }

    var accounts: LlmAccounts? by mutableStateOf(null)
        private set

    var readings: List<UsageReadingRow>? by mutableStateOf(null)
        private set

    var spend: List<SeatSpendRow>? by mutableStateOf(null)
        private set

    internal var accountsFailed by mutableStateOf(false)
        private set
    private var spendFailed by mutableStateOf(false)
    val failed: Boolean get() = accountsFailed || quota.presentation.value.readFailed || spendFailed

    /** When the last Spend read was made, in unix seconds, or null before the first. A read that failed counts as made. */
    private var spendReadAt: Long? = null

    /**
     * Reads the accounts and the usage readings, and the spend over the seven days before now unless a Spend read was
     * made within the last [SPEND_EVERY_SECONDS]. Each read stands on its own: one that fails does not stop the others.
     */
    suspend fun read() {
        val attempt = quota.begin()
        latestRead = attempt
        try {
            val result = withContext(Dispatchers.IO) { client.llmAccounts() }
            if (attempt === latestRead) {
                accounts = result
                accountsFailed = false
                updateQuota()
            }
        } catch (error: IOException) {
            if (attempt === latestRead) accountsFailed = true
        }
        try {
            val result = withContext(Dispatchers.IO) { client.usageReadings() }
            updateQuota()
            attempt.success(result)
            if (quota.presentation.value.revision != null) {
                readings = null
            } else if (result.snapshot == null && attempt === latestRead) {
                readings = result.readings
            }
        } catch (error: IOException) {
            updateQuota()
            attempt.failure(error)
        }
        val at = now()
        if (!spendMadeWithin(at)) {
            spendReadAt = at
            latestSpend = attempt
            try {
                val result = withContext(Dispatchers.IO) { client.usageSpend(from = at - SPEND_SPAN_SECONDS, to = at) }
                if (latestSpend === attempt) {
                    spend = result
                    spendFailed = false
                }
            } catch (error: IOException) {
                if (latestSpend === attempt) spendFailed = true
            }
        }
    }

    /** Whether a Spend read was made less than [SPEND_EVERY_SECONDS] before [at]. A clock set back is not a read made within it. */
    private fun spendMadeWithin(at: Long): Boolean {
        val madeAt = spendReadAt ?: return false
        val age = at - madeAt
        return age in 0 until SPEND_EVERY_SECONDS
    }
}

/** Keep the revision fence when returning to a controller, but never share clients or their RPC state. */
private fun controllerQuotas(): (String) -> UsageQuota {
    val caches = mutableMapOf<String, UsageQuota>()
    return { key -> caches.getOrPut(key) { QuotaCache() } }
}

/** Same Use targets as the legacy sheet: stored accounts other than the selected default. */
private fun LlmAccounts?.eligibleUse() = this?.accounts.orEmpty()
    .filter { it.id.isNotBlank() && it.id != this?.defaultAccount }
    .associateBy { it.id }

internal fun LlmAccounts?.storedCapabilities(actions: (String) -> List<String> = { listOf("use") }): QuotaCapabilities =
    eligibleUse().mapValues { (id, _) -> actions(id) }

internal class UsageReadEnvironment(
    val now: () -> Long = { System.currentTimeMillis() / 1000 },
    val quotaFor: (controllerKey: String) -> UsageQuota = controllerQuotas(),
    val capabilities: (LlmAccounts?) -> QuotaCapabilities = { it.storedCapabilities() },
    val lifecycle: Lifecycle? = null,
    val whileStarted: suspend UsageReads.() -> Unit = {
        while (true) {
            read()
            delay(READ_EVERY_MILLIS)
        }
    },
)

internal val LocalUsageReadEnvironment = staticCompositionLocalOf { UsageReadEnvironment() }

/**
 * The usage reads of [client], read when the composition's lifecycle starts and every [READ_EVERY_MILLIS] while it is
 * started. Nothing is read while it is stopped.
 */
@Composable
fun rememberUsageReads(client: OrreryClient, now: () -> Long = LocalUsageReadEnvironment.current.now): UsageReads {
    val environment = LocalUsageReadEnvironment.current
    val clock by rememberUpdatedState(now)
    val reads = remember(client, environment) { UsageReads(client, environment) { clock() } }
    val lifecycle = environment.lifecycle ?: LocalLifecycleOwner.current.lifecycle
    // repeatOnLifecycle waits for its previous block to finish. A blocking RPC still winding
    // down from before a stop must not hold the foreground clock behind it.
    LaunchedEffect(reads, lifecycle) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                reads.updateQuota()
                delay(1_000L)
            }
        }
    }
    LaunchedEffect(reads, lifecycle) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            reads.updateQuota()
            environment.whileStarted(reads)
        }
    }
    return reads
}
