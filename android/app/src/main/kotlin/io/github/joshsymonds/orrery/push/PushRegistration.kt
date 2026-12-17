package io.github.joshsymonds.orrery.push

import android.util.Log
import com.connectrpc.Code
import io.github.joshsymonds.orrery.ServerSettings
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import java.io.IOException

private const val TAG = "PushRegistration"

/**
 * Registers a UnifiedPush endpoint with the orrery server, backing off on transport failures.
 * Invalid subscriptions need new input from the distributor or a new server address.
 * Each attempt reads the address saved at that moment, so a loop started before the address was saved, or while it
 * changed, reaches the current one. The address the server accepted is recorded in [preferences]. The delay function
 * is injectable so tests run the retry loop without waiting.
 */
class PushRegistration(
    private val settings: ServerSettings,
    private val preferences: PushPreferences,
    private val sleep: (millis: Long) -> Unit = { Thread.sleep(it) },
) {
    fun register(endpoint: String, p256dh: String, auth: String) {
        // The phone holds this endpoint from now on, so a Register of the device names it.
        settings.device.push = endpoint
        var delayMillis = INITIAL_DELAY_MS
        while (settings.device.push == endpoint) {
            val address = settings.serverUrl
            try {
                OrreryClient(address, device = settings.device).registerPush(endpoint, p256dh, auth)
                if (settings.device.push == endpoint) preferences.registeredAddress = address
                return
            } catch (e: IOException) {
                if (e is OrreryCallException && e.code == Code.INVALID_ARGUMENT) {
                    if (settings.serverUrl != address) continue
                    if (settings.device.push == endpoint) preferences.registeredAddress = ""
                    Log.w(TAG, "Server rejected the push subscription. Check the distributor relay.")
                    return
                }
                Log.w(TAG, "push registration failed; retrying in ${delayMillis}ms", e)
            }
            sleep(delayMillis)
            delayMillis = minOf(delayMillis * 2, MAX_DELAY_MS)
        }
    }

    companion object {
        internal const val INITIAL_DELAY_MS = 1_000L
        internal const val MAX_DELAY_MS = 60_000L
    }
}
