package io.github.joshsymonds.orrery.api

import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MagnumFixturesTest {
    @Test
    fun loadsAndDecodesEveryCommittedBinaryFixture() {
        val committed = MagnumFixtures.committedFiles()

        // Every committed binary has a decoder, and every decoder has a committed binary to read.
        assertEquals(MagnumFixtures.decodableFiles(), committed)
        for (file in committed) {
            val messages = MagnumFixtures.load(file)
            assertTrue("$file holds no message", messages.isNotEmpty())
        }
    }

    @Test
    fun answersEachNewCallWithItsFixtureThroughTheTestClient() {
        FakeOrreryServer().use { server ->
            MagnumFixtures.answer(server)
            val clients = MagnumClients(server.baseUrl)

            runBlocking {
                for (call in MagnumFixtures.calls) {
                    assertEquals(call.procedure, MagnumFixtures.load(call.fixture), call.send(clients))
                }
            }

            assertEquals(MagnumFixtures.calls.map { it.procedure }, server.requests.map { it.rawPath })
        }
    }
}
