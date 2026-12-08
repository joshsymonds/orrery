package io.github.joshsymonds.orrery.api

import android.content.Context

/**
 * The device a client names on its requests, in the X-Orrery-Device header: its id and its name, and the device_seq its
 * next message takes. [DeviceIdentity] is the phone's store of it.
 */
interface ClientDevice {
    /** The id the device minted for itself. */
    val id: String

    /** The name the device gave itself. */
    val name: String

    /** The seq of the last inbox item the device has taken, or 0 before any, and for a device that keeps none. */
    val takeCursor: Long get() = 0L

    /** The device_seq the next message takes; each call returns the next one. */
    fun nextDeviceSeq(): Long
}

/**
 * The phone's store of its device identity, in its own SharedPreferences file: the device id, a UUID minted once; the
 * name, android.os.Build.MODEL; the next device_seq; and the Inbox.Take cursor, the seq of the last inbox item taken.
 */
class DeviceIdentity(context: Context) : ClientDevice {
    /** The device id, minted and kept on first use. */
    override val id: String
        get() = TODO("the device store's minted id")

    /** The device name, android.os.Build.MODEL. */
    override val name: String
        get() = TODO("the device store's name")

    /** The device_seq the next message takes; the stored value advances by one with each call. */
    override fun nextDeviceSeq(): Long = TODO("the device store's next device_seq")

    /** The seq of the last inbox item the device has taken, or 0 before any. */
    override var takeCursor: Long
        get() = TODO("the device store's Take cursor")
        set(value) = TODO("the device store's Take cursor")
}
