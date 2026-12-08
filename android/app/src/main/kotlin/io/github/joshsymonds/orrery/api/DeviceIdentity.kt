package io.github.joshsymonds.orrery.api

import android.content.Context
import android.os.Build
import androidx.core.content.edit
import java.util.UUID

/**
 * The device a client names on its requests, in the X-Orrery-Device header: its id and its name, and the device_seq its
 * next message takes. [DeviceIdentity] is the phone's store of it.
 */
interface ClientDevice {
    /** The id the device minted for itself. */
    val id: String

    /** The name the device gave itself. */
    val name: String

    /** The endpoint of the device's push subscription, or empty for none. */
    val push: String
        get() = ""

    /** The seq of the last inbox item the device has taken, or 0 before any, and for a device that keeps none. */
    val takeCursor: Long get() = 0L

    /** The device_seq the next message takes; each call returns the next one. */
    fun nextDeviceSeq(): Long
}

/**
 * The phone's store of its device identity, in its own SharedPreferences file: the device id, a UUID minted once; the
 * name, android.os.Build.MODEL; the endpoint of its push subscription; the next device_seq; and the Inbox.Take cursor,
 * the seq of the last inbox item taken.
 */
class DeviceIdentity(context: Context) : ClientDevice {
    private val preferences = context.getSharedPreferences(PREFERENCES_NAME, Context.MODE_PRIVATE)

    /** The device id, minted and kept on first use; every later read returns the same id. */
    override val id: String
        get() = synchronized(MINT_LOCK) {
            preferences.getString(ID_KEY, null) ?: UUID.randomUUID().toString().also { minted ->
                preferences.edit { putString(ID_KEY, minted) }
            }
        }

    /** The device name, android.os.Build.MODEL. */
    override val name: String
        get() = Build.MODEL

    /** The endpoint of the device's push subscription, kept as the phone last heard it, or empty for none. */
    override var push: String
        get() = preferences.getString(PUSH_KEY, null).orEmpty()
        set(value) {
            preferences.edit { putString(PUSH_KEY, value) }
        }

    /** The device_seq the next message takes; the stored value advances by one with each call. */
    override fun nextDeviceSeq(): Long = synchronized(SEQ_LOCK) {
        val next = preferences.getLong(SEQ_KEY, FIRST_DEVICE_SEQ)
        // Written before the seq is used, so a restart never takes it again.
        preferences.edit(commit = true) { putLong(SEQ_KEY, next + 1L) }
        next
    }

    /** The seq of the last inbox item the device has taken, or 0 before any. */
    override var takeCursor: Long
        get() = preferences.getLong(TAKE_CURSOR_KEY, 0L)
        set(value) {
            preferences.edit { putLong(TAKE_CURSOR_KEY, value) }
        }

    private companion object {
        const val PREFERENCES_NAME = "orrery-device"
        const val ID_KEY = "device-id"
        const val PUSH_KEY = "push-endpoint"
        const val SEQ_KEY = "next-device-seq"
        const val FIRST_DEVICE_SEQ = 1L
        const val TAKE_CURSOR_KEY = "take-cursor"

        // Two readers of a first start must not each mint an id: the first to mint keeps its id for both.
        val MINT_LOCK = Any()

        // Two sends at once must not take the same device_seq.
        val SEQ_LOCK = Any()
    }
}
