package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.UsageReadingsResponse
import org.json.JSONObject
import java.io.File
import java.util.Base64

internal data class UsageReplayScenario(
    val key: String,
    val storedActions: Map<String, List<String>>,
    val steps: List<UsageReplayStep>,
)

internal enum class UsageReplayEvent { RESPONSE, FAILURE, ADVANCE, RESUME }

internal data class UsageReplayStep(
    val name: String,
    val now: Long,
    val event: UsageReplayEvent,
    val response: UsageReadingsResponse?,
    val expected: JSONObject,
)

/** Decode only the wire bytes as input. Keep the independent JSON oracle for assertions after each event. */
internal fun usageReplay(): List<UsageReplayScenario> {
    val file = File(requireNotNull(System.getProperty("vada.usageReplay") ?: System.getProperty("orrery.usageReplay")))
    val scenarios = JSONObject(file.readText()).getJSONArray("scenarios")
    return List(scenarios.length()) { index ->
        val scenario = scenarios.getJSONObject(index)
        val actions = scenario.getJSONObject("storedActions")
        val steps = scenario.getJSONArray("steps")
        UsageReplayScenario(
            key = scenario.getString("key"),
            storedActions = actions.keys().asSequence().associateWith { id ->
                val values = actions.getJSONArray(id)
                List(values.length()) { values.getString(it) }
            },
            steps = List(steps.length()) { position ->
                val step = steps.getJSONObject(position)
                val event = UsageReplayEvent.valueOf(step.getString("event").uppercase())
                UsageReplayStep(
                    name = step.getString("name"),
                    now = step.getLong("now"),
                    event = event,
                    response = if (event == UsageReplayEvent.RESPONSE) {
                        UsageReadingsResponse.parseFrom(Base64.getDecoder().decode(step.getString("binary")))
                    } else {
                        null
                    },
                    expected = step.getJSONObject("expected"),
                )
            },
        )
    }
}
