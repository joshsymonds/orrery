package io.github.joshsymonds.orrery.api

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.util.concurrent.Callable
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val DEVICE_PREFERENCES = "orrery-device"
private const val THREADS = 4
private const val CALLS_PER_THREAD = 250

// The device_seq a phone's messages take: it starts at 1, carries on across a restart, and no two callers share one.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DeviceIdentitySeqTest {
    private lateinit var context: Context

    @Before
    fun setUp() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(DEVICE_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
    }

    @Test
    fun aFreshDeviceStartsItsSeqAtOne() {
        val identity = DeviceIdentity(context)

        assertEquals(1L, identity.nextDeviceSeq())
        assertEquals(2L, identity.nextDeviceSeq())
    }

    @Test
    fun aNewIdentityOnTheSameContextCarriesTheSeqOn() {
        val first = DeviceIdentity(context)
        assertEquals(listOf(1L, 2L, 3L), List(3) { first.nextDeviceSeq() })

        assertEquals(4L, DeviceIdentity(context).nextDeviceSeq())
    }

    @Test
    fun concurrentCallsNeverShareASeq() {
        val identity = DeviceIdentity(context)
        val start = CountDownLatch(1)
        val pool = Executors.newFixedThreadPool(THREADS)
        try {
            val batches = List(THREADS) {
                pool.submit(
                    Callable {
                        start.await()
                        List(CALLS_PER_THREAD) { identity.nextDeviceSeq() }
                    },
                )
            }
            start.countDown()
            val seqs = batches.flatMap { it.get() }

            assertEquals((1L..THREADS * CALLS_PER_THREAD).toList(), seqs.sorted())
        } finally {
            pool.shutdownNow()
        }
    }
}
