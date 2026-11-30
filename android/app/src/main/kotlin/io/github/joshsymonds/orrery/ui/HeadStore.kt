package io.github.joshsymonds.orrery.ui

import android.content.Context
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext

/**
 * How the conversation header shows on a phone: all of it, or its title row alone, while reading older lines or once the
 * owner hid it.
 */
enum class HeadFold { OPEN, READING, HIDDEN }

/**
 * The header's fold. The owner's hide wins; otherwise the header folds to its title row while the reader is away from the
 * newest line and the owner has not shown it again from More since.
 */
fun headFold(hidden: Boolean, atNewest: Boolean, tapped: Boolean): HeadFold =
    when {
        hidden -> HeadFold.HIDDEN
        !atNewest && !tapped -> HeadFold.READING
        else -> HeadFold.OPEN
    }

/**
 * The owner's choices to hide the header and to hide the machine's band in it, each kept on this device across
 * conversations and launches.
 */
class HeadStore(context: Context) {
    private val preferences = context.getSharedPreferences(PREFERENCES_NAME, Context.MODE_PRIVATE)

    var hidden: Boolean
        get() = preferences.getBoolean(HIDDEN_KEY, false)
        set(value) {
            preferences.edit().putBoolean(HIDDEN_KEY, value).apply()
        }

    /** Whether the owner hid the machine's band, as the web's `m` key and its More hide it. */
    var machineHidden: Boolean
        get() = preferences.getBoolean(MACHINE_HIDDEN_KEY, false)
        set(value) {
            preferences.edit().putBoolean(MACHINE_HIDDEN_KEY, value).apply()
        }

    private companion object {
        const val PREFERENCES_NAME = "orrery-settings"
        const val HIDDEN_KEY = "head-hidden"
        const val MACHINE_HIDDEN_KEY = "machine-hidden"
    }
}

/** The hidden choice as Compose state, read from [HeadStore] once and written through to it on every change. */
@Composable
fun rememberHeadHidden(): MutableState<Boolean> {
    val context = LocalContext.current
    return remember(context) {
        val store = HeadStore(context)
        WrittenThroughState(mutableStateOf(store.hidden)) { store.hidden = it }
    }
}

/** The machine's hidden choice as Compose state, read from [HeadStore] once and written through to it on every change. */
@Composable
fun rememberMachineHidden(): MutableState<Boolean> {
    val context = LocalContext.current
    return remember(context) {
        val store = HeadStore(context)
        WrittenThroughState(mutableStateOf(store.machineHidden)) { store.machineHidden = it }
    }
}

private class WrittenThroughState(
    private val state: MutableState<Boolean>,
    private val write: (Boolean) -> Unit,
) : MutableState<Boolean> by state {
    override var value: Boolean
        get() = state.value
        set(value) {
            state.value = value
            write(value)
        }
}
