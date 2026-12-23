package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * R3 on Android: every host's meters come from its own entry's stats, as its host's newest Health gave them. The machine
 * band draws a conversation's host's entry, the hosts view draws each host's entry, and neither draws a load or memory
 * meter that the entries' stats do not hold. Checks read the composition's semantics only (tags, the text a node says),
 * never pixels, on invented hosts and the fixed clock [NOW].
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostMetersRestoredTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val MACHINE_BAND = "machine-band"
        const val HOST_OFFLINE = "host-offline"
        const val OFFLINE_WORDS = "offline · last heard 3 min ago"

        // Invented hosts. The controller serves; the worker answers with other stats; the quiet host answers with none; the
        // offline host was last heard three minutes ago; the unlisted host is named by no entry.
        const val CONTROLLER = "example-controller"
        const val WORKER = "example-worker"
        const val QUIET = "example-quiet"
        const val OFFLINE = "example-offline"
        const val UNLISTED = "example-unlisted"
    }

    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    /** Any of a meter's own tagged parts: its cell, its bar or its fill. */
    private val anyMeter = SemanticsMatcher("a meter") { node ->
        node.config.getOrElse(SemanticsProperties.TestTag) { "" }.startsWith("meter")
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /** The matcher [matcher] within the machine band. */
    private fun inBand(matcher: SemanticsMatcher): SemanticsMatcher =
        matcher and hasAnyAncestor(hasTestTag(MACHINE_BAND))

    /** The matcher [matcher] within the row of host [name] in the hosts view. */
    private fun inRow(name: String, matcher: SemanticsMatcher): SemanticsMatcher =
        matcher and hasAnyAncestor(hasTestTag("host-row:$name"))

    private fun stat(label: String, value: String, percent: Double?, level: String = "ok"): HostStat =
        HostStat(label, value, percent, level)

    private fun statProto(label: String, value: String, percent: Double?, level: String = "ok"): HostStatProto {
        val builder = HostStatProto.newBuilder().setLabel(label).setValue(value).setLevel(level)
        if (percent != null) builder.setPercent(percent)
        return builder.build()
    }

    private fun entryProto(
        name: String,
        heard: Long,
        stats: List<HostStatProto> = emptyList(),
        reachable: Boolean = true,
    ): HostEntryProto =
        HostEntryProto.newBuilder()
            .setName(name)
            .setLoadPercent(88.0)
            .setMemoryPercent(77.0)
            .setReachable(reachable)
            .setHeard(heard)
            .addAllStats(stats)
            .build()

    /** The controller and the worker, each with its own stats, both heard five seconds ago. */
    private fun bandHosts(): List<HostEntry> = listOf(
        HostEntry(CONTROLLER, 88.0, 77.0, true, heard = NOW - 5, stats = listOf(stat("cpu", "12%", 12.0))),
        HostEntry(
            WORKER,
            88.0,
            77.0,
            true,
            heard = NOW - 5,
            stats = listOf(stat("disk", "70%", 70.0, "warn"), stat("net", "↓1M ↑298K", null)),
        ),
    )

    /** The serving host's top-level stats, which the band of a host with an entry does not draw. */
    private val servedStats = listOf(stat("ram", "1G", 5.0))

    /** The machine of a conversation on [host], served by [CONTROLLER], as the band reads it from [hosts] on the fixed clock. */
    private fun machineOn(host: String, hosts: List<HostEntry>, served: List<HostStat> = servedStats): MachineView =
        checkNotNull(machineOf(host, CONTROLLER, served, hosts, presenceOf(hosts, host, NOW), NOW))

    private fun setBand(machine: MachineView) {
        composeRule.setContent {
            MaterialTheme {
                MachineBand(machine)
            }
        }
    }

    @Test
    fun aConversationOnTheControllerDrawsTheControllersOwnEntryStats() {
        setBand(machineOn(CONTROLLER, bandHosts()))

        composeRule.onNodeWithTag(MACHINE_BAND, useUnmergedTree = true).assertIsDisplayed()
        assertEquals(1, countNodes(inBand(hasTestTag("meter:cpu"))))
        assertEquals(1, countNodes(inBand(hasText("12%"))))
        assertEquals("the worker's disk is not the controller's meter", 0, countNodes(inBand(hasTestTag("meter:disk"))))
        assertEquals("the serving host's top-level stats are not drawn", 0, countNodes(inBand(hasTestTag("meter:ram"))))
    }

    @Test
    fun aConversationOnAnotherHostDrawsThatHostsOwnEntryStats() {
        setBand(machineOn(WORKER, bandHosts()))

        composeRule.onNodeWithTag(MACHINE_BAND, useUnmergedTree = true).assertIsDisplayed()
        assertEquals(1, countNodes(inBand(hasTestTag("meter:disk"))))
        assertEquals(1, countNodes(inBand(hasText("70%"))))
        assertEquals(1, countNodes(inBand(hasTestTag("meter:net"))))
        assertEquals("the controller's cpu is not the worker's meter", 0, countNodes(inBand(hasTestTag("meter:cpu"))))
        assertEquals("no load meter the worker's stats do not hold", 0, countNodes(inBand(hasTestTag("meter:load"))))
        assertEquals("no memory meter the worker's stats do not hold", 0, countNodes(inBand(hasTestTag("meter:memory"))))
    }

    @Test
    fun aConversationOnAHostNoEntryNamesDrawsNoMetersNotTheControllersEntry() {
        setBand(machineOn(UNLISTED, bandHosts()))

        composeRule.onNodeWithTag(MACHINE_BAND, useUnmergedTree = true).assertIsDisplayed()
        assertEquals(0, countNodes(inBand(anyMeter)))
    }

    @Test
    fun anOfflineHostsBandDrawsItsOfflineWordsAndNoMetersEvenWithStats() {
        val hosts = listOf(
            HostEntry(
                OFFLINE,
                5.0,
                6.0,
                true,
                heard = NOW - 180,
                stats = listOf(stat("cpu", "5%", 5.0)),
            ),
        )
        setBand(machineOn(OFFLINE, hosts))

        assertEquals(1, countNodes(inBand(hasTestTag(HOST_OFFLINE))))
        assertEquals(1, countNodes(inBand(hasText(OFFLINE_WORDS))))
        assertEquals(0, countNodes(inBand(anyMeter)))
    }

    /** The hosts view on [server]: the controller, the worker, a quiet host with no stats, and the offline host. */
    private fun setHosts(server: FakeOrreryServer) {
        server.respond(
            HOST_STATUS,
            HostStatusResponse.newBuilder()
                .setHost(CONTROLLER)
                .addHosts(
                    entryProto(CONTROLLER, heard = NOW - 5, stats = listOf(statProto("cpu", "12%", 12.0))),
                )
                .addHosts(
                    entryProto(
                        WORKER,
                        heard = NOW - 5,
                        stats = listOf(statProto("disk", "70%", 70.0, "warn"), statProto("net", "↓1M ↑298K", null)),
                    ),
                )
                .addHosts(entryProto(QUIET, heard = NOW - 5))
                .addHosts(
                    entryProto(OFFLINE, heard = NOW - 180, stats = listOf(statProto("cpu", "5%", 5.0))),
                )
                .build(),
        )
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                HostsView(client = client, onBack = {}, now = { NOW })
            }
        }
    }

    @Test
    fun theHostsViewDrawsEachLiveHostsOwnStats() {
        FakeOrreryServer().use { server ->
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$OFFLINE")) == 1 }

            assertEquals(1, countNodes(inRow(CONTROLLER, hasTestTag("meter:cpu"))))
            assertEquals(1, countNodes(inRow(CONTROLLER, hasText("12%"))))
            assertEquals(1, countNodes(inRow(WORKER, hasTestTag("meter:disk"))))
            assertEquals(1, countNodes(inRow(WORKER, hasTestTag("meter:net"))))
            assertEquals(1, countNodes(inRow(WORKER, hasText("70%"))))
            assertEquals("the controller's row draws no other host's meter", 0, countNodes(inRow(CONTROLLER, hasTestTag("meter:disk"))))
        }
    }

    @Test
    fun theHostsViewDrawsNoLoadOrMemoryMeterTheStatsDoNotHold() {
        FakeOrreryServer().use { server ->
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$OFFLINE")) == 1 }

            // Every entry reports a load of 88% and a memory of 77%, which no row draws, since no stats say so.
            listOf(CONTROLLER, WORKER).forEach { name ->
                assertEquals("$name draws no load meter", 0, countNodes(inRow(name, hasTestTag("meter:load"))))
                assertEquals("$name draws no memory meter", 0, countNodes(inRow(name, hasTestTag("meter:memory"))))
            }
            assertEquals(0, countNodes(hasText("88%")))
            assertEquals(0, countNodes(hasText("77%")))
        }
    }

    @Test
    fun aLiveHostWithNoStatsDrawsItsLabelAndNoMeters() {
        FakeOrreryServer().use { server ->
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$OFFLINE")) == 1 }

            assertEquals(1, countNodes(inRow(QUIET, hasTestTag("host-label"))))
            assertEquals("a live host with no stats is not offline", 0, countNodes(inRow(QUIET, hasTestTag(HOST_OFFLINE))))
            assertEquals("a host with no stats draws no meters", 0, countNodes(inRow(QUIET, anyMeter)))
        }
    }

    @Test
    fun anOfflineHostsRowDrawsItsOfflineWordsAndNoMetersEvenWithStats() {
        FakeOrreryServer().use { server ->
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$OFFLINE")) == 1 }

            assertEquals(1, countNodes(inRow(OFFLINE, hasTestTag(HOST_OFFLINE))))
            assertEquals(1, countNodes(inRow(OFFLINE, hasText(OFFLINE_WORDS))))
            assertEquals("an offline host draws no meter its stats carry", 0, countNodes(inRow(OFFLINE, anyMeter)))
            assertEquals(0, countNodes(inRow(OFFLINE, hasText("5%"))))
        }
    }

    @Test
    fun hostStatusMapsEachEntrysStatsAndItsStatsUnread() {
        FakeOrreryServer().use { server ->
            server.respond(
                HOST_STATUS,
                HostStatusResponse.newBuilder()
                    .setHost(CONTROLLER)
                    .addHosts(
                        HostEntryProto.newBuilder()
                            .setName(CONTROLLER)
                            .setReachable(true)
                            .addStats(statProto("cpu", "12%", 12.0))
                            .addStats(statProto("disk", "n/a", null, "warn")),
                    )
                    .addHosts(
                        HostEntryProto.newBuilder()
                            .setName(WORKER)
                            .setReachable(true)
                            .setStatsUnread("no health received"),
                    )
                    .build(),
            )

            val hosts = OrreryClient(server.baseUrl).host()?.hosts

            assertEquals(
                listOf(
                    HostEntry(
                        CONTROLLER,
                        0.0,
                        0.0,
                        true,
                        stats = listOf(stat("cpu", "12%", 12.0), stat("disk", "n/a", null, "warn")),
                    ),
                    HostEntry(WORKER, 0.0, 0.0, true, statsUnread = "no health received"),
                ),
                hosts,
            )
        }
    }
}
