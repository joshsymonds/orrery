package io.github.joshsymonds.orrery.ui

// Also compiled for Web and Electron by android/activity-js. Keep platform UI and the
// original searchable events out of these presentation decisions.
private val activitySuffix = Regex("""(?:^|\r?\n\r?\n)\*\*Activity · ([^*\r\n]+)\*\*\s*$""")

/** The group title and remaining prose, only for an agent's trailing activity paragraph. */
fun activityParts(kind: String, text: String): Array<String>? {
    if (kind != "reply") return null
    val note = activitySuffix.find(text) ?: return null
    val title = note.groupValues[1].trim()
    if (title.isEmpty()) return null
    return arrayOf(title, text.substring(0, note.range.first))
}

fun groupActivity(count: Int, titled: Boolean, live: Boolean): Boolean =
    count > 0 && (titled || live || count >= 3)

fun previewCall(running: Boolean, index: Int, count: Int): Boolean = running || index >= count - 4

fun activityTone(running: Boolean, flags: Int, complete: Boolean): String = when {
    running -> "live"
    flags > 0 -> "flagged"
    complete -> "ok"
    else -> ""
}

fun activityCount(count: Int): String = if (count == 1) "1 tool call" else "$count tool calls"

fun isShell(name: String): Boolean = name == "Bash" || name == "commandExecution"

fun transcriptToolName(name: String): String = if (isShell(name)) "Shell" else name

private val launcher = Regex("""^(?:/[^\s'"]+/)?(?:ba|da|z|k)?sh\s+-(?:l?c|cl)\s+""")

// Decode one literal shell argument, including adjacent quoted fragments. Never evaluate
// a command or hide extra arguments, expansions, redirections or a second command.
fun commandPreview(tool: String, input: String, clipped: Boolean): String {
    if (tool != "commandExecution") return input
    val prefix = launcher.find(input) ?: return input
    var i = prefix.value.length
    var quote: Char? = null
    val command = StringBuilder()
    while (i < input.length) {
        val ch = input[i++]
        when {
            ch == quote -> quote = null
            quote == null && (ch == '\'' || ch == '"') -> quote = ch
            quote == '\'' -> command.append(ch)
            ch == '\\' -> {
                if (i == input.length) return if (clipped && command.isNotEmpty()) "$command…" else input
                val next = input[i++]
                if (next == '\n') continue
                if (quote != null && next !in "\"\\$`") command.append('\\')
                command.append(next)
            }
            quote != null -> if (ch == '$' || ch == '`') return input else command.append(ch)
            ch in 'a'..'z' || ch in 'A'..'Z' || ch in '0'..'9' || ch in "_./:-" -> command.append(ch)
            else -> return input
        }
    }
    if (command.isEmpty()) return input
    if (quote != null) return if (clipped) "$command…" else input
    return command.toString()
}

fun showActivityTrail(live: Boolean, titled: Boolean, count: Int): Boolean =
    !live && !titled && previewCall(false, 0, count)
