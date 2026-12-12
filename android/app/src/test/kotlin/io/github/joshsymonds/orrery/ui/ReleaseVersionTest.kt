package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.EpicRow
import org.junit.Assert.assertEquals
import org.junit.Test
import java.time.ZoneOffset

// An epic that released says the version it released, "released v0.47.0", wherever the phone says an epic or a design's
// contract released (round8-epics-notices-activity R1; web/src/recordwords.ts releasedWordsOf), and "released" alone, or
// the row's "shipped", when its epic holds no tag. Synthetic epics and designs at a synthetic clock.
class ReleaseVersionTest {
    private val now = 100_000L

    private fun epic(
        id: String = "tidepool/change-feed",
        outcome: String = "released",
        live: Boolean = false,
        releaseTag: String = "",
    ) = EpicRow(
        id = id,
        repository = "tidepool",
        slug = id.substringAfter('/'),
        outcome = outcome,
        changed = now - 3 * 3_600,
        live = live,
        runningSteps = emptyList(),
        endedSteps = 3,
        phaseAt = now - 3 * 3_600,
        releaseTag = releaseTag,
    )

    private fun detail(epic: EpicRow) = EpicDetail(
        epic = epic,
        steps = emptyList(),
        requirements = listOf(
            EpicRequirementRow(id = "R1", text = "", evidence = "", kind = "check", state = "proven"),
            EpicRequirementRow(id = "R2", text = "", evidence = "", kind = "check", state = "proven"),
        ),
    )

    private fun contract(id: String, position: Long, epicPhase: String, after: List<String> = emptyList()) = DesignContractRow(
        id = id,
        title = "Example $id",
        repository = "tidepool",
        state = "accepted",
        position = position,
        after = after,
        epic = id,
        epicPhase = epicPhase,
    )

    private val feed = contract("tidepool/change-feed", 1L, "released")
    private val office = contract("tidepool/office-alerts", 2L, "building", after = listOf("tidepool/change-feed"))

    private fun design(vararg contracts: DesignContractRow) =
        DesignRow("tidepool/tide-alerts", "Tide alerts", "tide-chat", now - 3_600, false, "", contracts.toList())

    @Test
    fun releasedWordsNameTheTagAsStoredAndAreBareWithNone() {
        assertEquals("released v0.47.0", releasedWordsOf("v0.47.0"))
        assertEquals("released", releasedWordsOf(""))
    }

    @Test
    fun aReleasedEpicsStatePillSaysItsVersion() {
        assertEquals("released v0.47.0 · 3 h", epicPills(detail(epic(releaseTag = "v0.47.0")), now).first().text)
        assertEquals("released · 3 h", epicPills(detail(epic()), now).first().text)
    }

    @Test
    fun anEndedEpicsInboxRowSaysTheVersionItReleasedAndShippedWithNoTag() {
        val tagged = epic(releaseTag = "v0.47.0")
        assertEquals("released v0.47.0 · 3 h ago", epicRowWords(EpicNode(tagged, detail(tagged), null), now).words)
        val untagged = epic()
        assertEquals("shipped · 3 h ago", epicRowWords(EpicNode(untagged, detail(untagged), null), now).words)
    }

    @Test
    fun aDesignsContractWhoseEpicReleasedStandsReleasedWithItsTag() {
        val tagged = standOf(feed, listOf(feed, office), releaseTag = "v0.47.0")
        assertEquals(StandKey.RELEASED, tagged.key)
        assertEquals("released v0.47.0", tagged.words)
        assertEquals("released", standOf(feed, listOf(feed, office)).words)
        assertEquals("building", standOf(office, listOf(feed, office), releaseTag = "v0.47.0").words)
    }

    @Test
    fun aContractsCardStateSaysItsEpicsTagAndTheDesignStillCountsItReleased() {
        val tide = design(feed, office)
        assertEquals(ChildState("released v0.47.0", WordTone.OK), childState(tide, feed, "v0.47.0"))
        assertEquals(ChildState("released", WordTone.OK), childState(tide, feed))
        assertEquals(ChildState("building", WordTone.LIVE), childState(tide, office, "v0.47.0"))
        assertEquals("1 released · 1 building", designStateWords(tide, null, now))
    }

    @Test
    fun aDesignsCardReadsEachContractsTagFromTheEpicItHangsAndIsOkOnceAllReleased() {
        val shipped = epic(releaseTag = "v0.47.0")
        val second = contract("tidepool/office-alerts", 2L, "released", after = listOf("tidepool/change-feed"))
        val secondEpic = epic(id = "tidepool/office-alerts", releaseTag = "v0.48.0")
        val block = DesignBlock(
            design(feed, second),
            listOf(EpicNode(shipped, detail(shipped), null), EpicNode(secondEpic, detail(secondEpic), null)),
        )

        val card = designCardOf(block, now)

        assertEquals(listOf("released v0.47.0", "released v0.48.0"), card.lines.map { it.words })
        assertEquals(DesignTone.OK, card.tone)
        assertEquals("2 released", card.state)
    }

    @Test
    fun anAcceptedContractsHeldPillSaysItsEpicReleasedWithItsTag() {
        val listed = ContractRow(feed.id, "tidepool", "Change feed", "serious", "accepted", 2L, 0L, "tide-chat", now, now)

        val pills = contractPills(listed, null, HeldContract(feed, listOf(feed, office), releaseTag = "v0.47.0"), now)

        assertEquals(listOf("accepted · v2 · its Change released v0.47.0"), pills.map { it.text })
    }

    @Test
    fun theContractPagesEpicLineAndBandSayEachEpicsTag() {
        val record = ContractRecordRow(
            contract = ContractRow(feed.id, "tidepool", "Change feed", "serious", "accepted", 2L, 0L, "tide-chat", now, now),
            versions = emptyList(),
            states = emptyList(),
            stage = ContractStageRow(),
        )
        val second = contract("tidepool/office-alerts", 2L, "released", after = listOf("tidepool/change-feed"))
        val view = contractViewOf(
            ContractInput(
                record = record,
                listed = design(feed, second),
                hasEpic = true,
                epic = detail(epic(releaseTag = "v0.47.0")),
                zone = ZoneOffset.UTC,
                releaseTagOf = { id -> if (id == second.epic) "v0.48.0" else "" },
            ),
        )

        assertEquals("released v0.47.0 · 2 of 2 proven", view.line.epic)
        assertEquals(listOf("released v0.47.0", "released v0.48.0"), view.band.map { it.words })
    }
}
