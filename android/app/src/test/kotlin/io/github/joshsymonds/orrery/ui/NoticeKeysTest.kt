package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.NoticeRow
import org.junit.Assert.assertEquals
import org.junit.Test

class NoticeKeysTest {
    @Test
    fun twoRowsForOneKeyInOneSecondGetDistinctKeys() {
        val rows = listOf(row(pane = "%3", time = 100), row(pane = "%3", time = 100))

        val keys = noticeKeys(rows)

        assertEquals(2, keys.toSet().size)
    }

    @Test
    fun theSamePaneOnTwoHostsInOneSecondGetsDistinctKeys() {
        val rows = listOf(row(pane = "%3", host = "gnomon", time = 100), row(pane = "%3", time = 100))

        val keys = noticeKeys(rows)

        assertEquals(2, keys.toSet().size)
    }

    @Test
    fun aRowKeepsItsKeyWhenANewerRowForAnotherKeyArrives() {
        val older = row(epic = "orrery/e1", time = 100)
        val newer = row(epic = "orrery/e2", time = 200)

        assertEquals(noticeKeys(listOf(older)).single(), noticeKeys(listOf(newer, older))[1])
    }

    @Test
    fun `two notices that differ only by account are two notices`() {
        val first = row(account = "acct-a@100", time = 100)
        val second = row(account = "acct-b@100", time = 100)

        val keys = noticeKeys(listOf(second, first))

        assertEquals(2, keys.toSet().size)
        // The first keeps its key alone: its account, not the order of the rows, is what tells it from the second.
        assertEquals(noticeKeys(listOf(first)).single(), keys[1])
    }

    // Two notices of one design about different parts are different notices, so each keeps a key of its own whatever
    // else arrives (round 8, audit 1 N5).
    @Test
    fun aDesignsNoticesAboutTwoPartsKeepKeysOfTheirOwn() {
        val question = row(design = "orrery/d1", designQuestion = "Q1", time = 100)
        val contract = row(design = "orrery/d1", designContract = "orrery/c1", time = 100)

        assertEquals(noticeKeys(listOf(question)).single(), noticeKeys(listOf(contract, question))[1])
        assertEquals(noticeKeys(listOf(contract)).single(), noticeKeys(listOf(contract, question))[0])
    }

    private fun row(
        pane: String = "",
        epic: String = "",
        host: String = "",
        account: String = "",
        time: Long,
        design: String = "",
        designQuestion: String = "",
        designContract: String = "",
    ) = NoticeRow(
        pane = pane,
        session = "",
        epic = epic,
        alert = "",
        state = "waiting",
        title = "",
        body = "",
        blockKind = "",
        blockRef = "",
        time = time,
        read = false,
        host = host,
        account = account,
        design = design,
        designQuestion = designQuestion,
        designContract = designContract,
    )
}
