package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.LlmWrite
import io.github.joshsymonds.orrery.api.OrreryClient
import java.io.IOException

/** The reason a call that did not answer gives. */
private const val NO_ANSWER = "The server did not answer."

/**
 * Makes the account [id] the default account, with one SetDefault. Null when it landed; otherwise the line the confirm
 * sheet shows for why it did not. Makes a blocking call, so it runs off the main thread.
 */
internal fun useAccount(client: OrreryClient, id: String): String? = try {
    when (val write = client.setDefaultAccount(id)) {
        is LlmWrite.Done -> null
        is LlmWrite.Refused -> "The server refused it: ${write.reason}"
        LlmWrite.NoAnswer -> NO_ANSWER
    }
} catch (error: IOException) {
    NO_ANSWER
}
