package io.github.joshsymonds.orrery

import android.content.Context
import android.os.Build
import android.os.Looper
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryCallException
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.gen.orrery.v1.DeviceKind
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterResponse
import io.github.joshsymonds.orrery.push.PushPreferences
import io.github.joshsymonds.orrery.push.PushRegistration
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController

private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val DEVICES_REGISTER_PATH = "/orrery.v1.Devices/Register"
private const val PUSH_REGISTER_PATH = "/orrery.v1.Push/Register"
private const val DEVICE_HEADER = "x-orrery-device"
private const val ENDPOINT = "https://push.example.com/up/synthetic"
private const val PUBLIC_KEY = "synthetic-public-key"
private const val AUTH_SECRET = "synthetic-auth-secret"
private const val REFUSAL = "synthetic refusal"
private val UUID_FORM = Regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DeviceIdentityDroidTest {
    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeOrreryServer
    private lateinit var inbox: FakeInbox

    /** Every activity a test started, destroyed after it so no start outlives its test. */
    private val started = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun setUp() {
        context = ApplicationProvider.getApplicationContext()
        for (name in listOf("orrery-settings", "orrery-push", "orrery-device")) {
            context.getSharedPreferences(name, Context.MODE_PRIVATE).edit().clear().commit()
        }
        server = FakeOrreryServer()
        inbox = FakeInbox(server)
        ServerSettings(context).saveServerUrl(server.baseUrl)
        server.respond(PANES_PATH, PanesListResponse.getDefaultInstance())
        server.respond(EPICS_LIST_PATH, EpicsListResponse.getDefaultInstance())
    }

    @After
    fun tearDown() {
        started.forEach { it.pause().stop().destroy() }
        server.close()
    }

    /** Starts the app's main activity, as a launch or a relaunch does: its onCreate registers the device. */
    private fun start(): ActivityController<MainActivity> =
        Robolectric.buildActivity(MainActivity::class.java).setup().also { started += it }

    /** Waits until the app has made [count] Devices.Register calls, the work of its starts run on their own threads. */
    private fun awaitRegistrations(count: Int) {
        Quiescence.awaitUntil("$count Devices.Register call(s) from the app's start", step = { idleMainLooper() }) {
            inbox.registered.size >= count
        }
    }

    private fun idleMainLooper() {
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test
    fun theFirstStartMintsAnIdAndRegistersThePhoneNamedForItsModel() {
        start()
        awaitRegistrations(1)

        val registered = inbox.registered.single()
        assertTrue("the minted id is a UUID: ${registered.id}", UUID_FORM.matches(registered.id))
        assertEquals(DeviceIdentity(context).id, registered.id)
        assertEquals(Build.MODEL, registered.name)
        assertEquals(DeviceKind.DEVICE_KIND_ANDROID, registered.kind)
        assertEquals("", registered.push)
    }

    @Test
    fun aSecondStartRegistersTheSameDeviceId() {
        val first = start()
        awaitRegistrations(1)
        first.pause().stop().destroy()
        started.remove(first)

        start()
        awaitRegistrations(2)

        val id = DeviceIdentity(context).id
        assertEquals(listOf(id, id), inbox.registered.map { it.id })
    }

    @Test
    fun aCallRefusedAsUnregisteredRegistersTheDeviceOnceAndSurfacesTheRefusal() {
        server.fail(PANES_PATH, Code.UNAUTHENTICATED, REFUSAL)
        val identity = DeviceIdentity(context)

        val refusal = assertThrows(OrreryCallException::class.java) {
            OrreryClient(server.baseUrl, device = identity).panes()
        }

        assertEquals(Code.UNAUTHENTICATED, refusal.code)
        assertEquals(1, server.requests.count { it.rawPath == PANES_PATH })
        val registered = inbox.registered.single()
        assertEquals(identity.id, registered.id)
        assertEquals(Build.MODEL, registered.name)
    }

    @Test
    fun aRegisterRefusedAsUnregisteredStartsNoRegisterOfItsOwn() {
        server.fail(PANES_PATH, Code.UNAUTHENTICATED, REFUSAL)
        server.fail(DEVICES_REGISTER_PATH, Code.UNAUTHENTICATED, REFUSAL)

        assertThrows(OrreryCallException::class.java) {
            OrreryClient(server.baseUrl, device = DeviceIdentity(context)).panes()
        }

        assertEquals(1, server.requests.count { it.rawPath == DEVICES_REGISTER_PATH })
        assertEquals(1, server.requests.count { it.rawPath == PANES_PATH })
    }

    @Test
    fun aRefusalRegistersThePhoneWithThePushEndpointItHolds() {
        server.respond(PUSH_REGISTER_PATH, RegisterResponse.getDefaultInstance())
        val settings = ServerSettings(context)
        PushRegistration(settings, PushPreferences(context)).register(ENDPOINT, PUBLIC_KEY, AUTH_SECRET)
        server.fail(PANES_PATH, Code.UNAUTHENTICATED, REFUSAL)

        assertThrows(OrreryCallException::class.java) {
            OrreryClient(server.baseUrl, device = settings.device).panes()
        }

        assertEquals(ENDPOINT, inbox.registered.single().push)
    }

    @Test
    fun theIdIsInTheHeaderOfEveryCallIncludingPushRegister() {
        server.respond(PUSH_REGISTER_PATH, RegisterResponse.getDefaultInstance())
        val settings = ServerSettings(context)
        val id = settings.device.id
        val client = OrreryClient(server.baseUrl, device = settings.device)

        client.registerDevice(push = ENDPOINT)
        client.panes()
        PushRegistration(settings, PushPreferences(context)).register(ENDPOINT, PUBLIC_KEY, AUTH_SECRET)

        assertEquals(
            listOf(DEVICES_REGISTER_PATH to id, PANES_PATH to id, PUSH_REGISTER_PATH to id),
            server.requests.map { it.rawPath to it.headers[DEVICE_HEADER] },
        )
    }
}
