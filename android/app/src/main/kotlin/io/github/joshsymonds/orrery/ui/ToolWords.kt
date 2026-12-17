package io.github.joshsymonds.orrery.ui

/** A tool in plain words, and whether it is a wait on background work. */
data class ToolWords(val text: String, val background: Boolean)

internal fun toolLabel(name: String): String =
    if (name.equals("commandExecution", ignoreCase = true)) "Shell" else name

private val waiting = ToolWords("waiting on background work", background = true)

private val wordsByShortName: Map<String, ToolWords> = mapOf(
    "Bash" to ToolWords("running a command", background = false),
    "Read" to ToolWords("reading a file", background = false),
    "Write" to ToolWords("writing a file", background = false),
    "Edit" to ToolWords("editing a file", background = false),
    "MultiEdit" to ToolWords("editing a file", background = false),
    "NotebookEdit" to ToolWords("editing a file", background = false),
    "Grep" to ToolWords("searching code", background = false),
    "Glob" to ToolWords("finding files", background = false),
    "WebFetch" to ToolWords("reading a web page", background = false),
    "WebSearch" to ToolWords("searching the web", background = false),
    "Agent" to ToolWords("running an agent", background = false),
    "Task" to ToolWords("running an agent", background = false),
    "TodoWrite" to ToolWords("updating its plan", background = false),
    "Skill" to ToolWords("loading a skill", background = false),
    "ToolSearch" to ToolWords("loading tools", background = false),
    "AskUserQuestion" to ToolWords("asking you", background = false),
    "Monitor" to waiting,
)

/**
 * The tool named in plain words. An MCP name such as `mcp__orrery__step_start`
 * is read by its short name, the part after its last `__`; a tool not in the
 * table answers its short name.
 */
fun toolWords(name: String): ToolWords {
    val shortName = name.substringAfterLast("__")
    if (toolLabel(shortName) == "Shell") return wordsByShortName.getValue("Bash")
    return wordsByShortName[shortName] ?: ToolWords(shortName, background = false)
}

/** A design's or a contract's tool call as its compact line says it: the tool's short [name] and its input's [words]. */
internal data class CompactTool(val name: String, val words: String)

// The prefix of orrery's MCP tools, and the tools drawn compactly.
private const val ORRERY_PREFIX = "mcp__orrery__"
private val compactTools = Regex("^(design|contract)_")

// The input fields a compact line leaves out: where a step runs, who made a decision and why, and the options a question
// offers, which its thread draws.
private val leftOut = setOf("repository", "revision", "maker", "makerReason", "delegation", "options", "recommendation")

// The fields that name a contract, a finding or a row by an id with a prefix, which a compact line shortens.
private val idFields = setOf("id", "contract", "item")

// fieldPattern matches one field of an object's JSON text: its key, then a string, a number or a boolean. A string the
// input's clipping cut short has no closing quote.
private val fieldPattern = Regex(""""([A-Za-z_]+)"\s*:\s*(?:"((?:[^"\\]|\\.)*)("?)|(-?\d+(?:\.\d+)?)|(true|false))""")
private val jsonEscape = Regex("""\\(["\\n])""")
private val capital = Regex("[A-Z]")
private val digits = Regex("""^\d+$""")

/** One field of a tool's input: its key, its value as text, and whether the input's clipping cut it short. */
private class Field(val key: String, val value: String, val cut: Boolean)

// fieldsOf reads the fields of a tool's input as the transcript holds it: a JSON object's text, which serve cuts at a fixed
// length, so a last string may have no end. A field whose value is an array or an object is not read.
private fun fieldsOf(input: String): List<Field> = fieldPattern.findAll(input).map { match ->
    val key = match.groupValues[1]
    val text = match.groups[2]
    if (text != null) {
        Field(key, unescapeJson(text.value), cut = match.groupValues[3].isEmpty())
    } else {
        Field(key, match.groups[4]?.value ?: match.groupValues[5], cut = false)
    }
}.toList()

// unescapeJson reads a JSON string's escapes: a quote, a backslash, and a line break as a space.
private fun unescapeJson(text: String): String =
    jsonEscape.replace(text) { if (it.groupValues[1] == "n") " " else it.groupValues[1] }

// passOf is a steelman call's pass in words: closure when it names what changed, else discovery.
private fun passOf(fields: List<Field>): String = when {
    fields.any { it.key == "delta" } -> "closure"
    else -> "discovery"
}

// valueWords is one field's value as a compact line says it: a design by its short name, a contract, a finding or a row by
// its id past its prefix, a question asked by its Q id (a research call's question is words, kept as they are), a flag
// that is set by its key in words, and any other value as it is, with an ellipsis where the input was cut.
private fun valueWords(field: Field): String {
    if (field.value == "false") return ""
    if (field.value == "true") return capital.replace(field.key) { " ${it.value.lowercase()}" }
    val value = when {
        field.key == "design" -> contractSlug(field.value)
        field.key in idFields -> contractSlug(field.value)
        else -> field.value
    }
    val text = if (field.key == "question" && digits.matches(value)) "Q$value" else value
    return if (field.cut) "$text…" else text
}

/**
 * The compact line of a design's or a contract's tool call (round 8, section 4: "design_steelman discovery",
 * "design_answer Q3 · Two days then."): the tool's name past orrery's MCP prefix, and the values of its input a reader
 * needs, joined by middots. Null for any other tool. A call whose input is not an object's JSON keeps its input as its
 * words, and the design is named only when it is the one value the call has. As the web's designToolLine reads it.
 */
internal fun compactToolOf(tool: String, input: String): CompactTool? {
    if (!tool.startsWith(ORRERY_PREFIX)) return null
    val name = tool.removePrefix(ORRERY_PREFIX)
    if (!compactTools.containsMatchIn(name)) return null
    val fields = fieldsOf(input)
    if (fields.isEmpty()) return CompactTool(name, input)
    val shown = fields.filter { it.key !in leftOut }
    val values = shown.filter { it.key != "design" }.map(::valueWords).filter { it.isNotEmpty() }
    val lead = if (name == "design_steelman") listOf(passOf(fields)) else emptyList()
    val parts = lead + values
    val design = shown.firstOrNull { it.key == "design" }
    val words = if (parts.isEmpty() && design != null) valueWords(design) else parts.joinToString(" · ")
    return CompactTool(name, words)
}

/** The name a call's line shows: its compact name for a design's or a contract's tool, else the tool as it is named. */
internal fun shownNameOf(call: ToolCall): String = compactToolOf(call.name, call.input)?.name ?: transcriptToolName(call.name)

/** The input a call's line shows and the find searches: its compact words for a design's or a contract's tool. */
internal fun shownInputOf(call: ToolCall): String = compactToolOf(call.name, call.input)?.words ?: call.command.ifEmpty { call.input }
