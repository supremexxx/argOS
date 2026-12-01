package test.argos.sdk

// Port of `protocol/contracts/v1/routes.mjs`, checked against the shared
// vectors. Text is compared code unit for code unit.

internal object Routes {
    const val UNMATCHED = "/[redacted]"

    /** The route format of the event schema. */
    fun isRoute(text: String): Boolean = text.startsWith("/") && !text.startsWith("//") && text.none(::isForbidden)

    // `?`, `#`, `\` and the white space of the reference.
    private fun isForbidden(character: Char): Boolean = when (character) {
        '?', '#', '\\', ' ', '\u00A0', '\u1680', '\u2028', '\u2029', '\u202F', '\u205F', '\u3000', '\uFEFF' -> true
        else -> character in '\t'..'\r' || character in '\u2000'..'\u200A'
    }

    /**
     * The template that names a percent-encoded path, which may still carry its
     * query and fragment. The path itself is never returned unless it is one.
     */
    fun match(templates: Collection<String>, path: String): String {
        val parts = path.takeWhile { it != '?' && it != '#' }.ifEmpty { "/" }.split("/")
        var best: Pair<String, List<String>>? = null
        for (template in templates) {
            if (!isRoute(template)) continue
            val segments = template.split("/")
            val matches = segments.size == parts.size &&
                segments.indices.all { if (isParameter(segments[it])) parts[it].isNotEmpty() else segments[it] == parts[it] }
            if (!matches) continue
            val current = best
            if (current == null || precedes(template to segments, current)) best = template to segments
        }
        return best?.first ?: UNMATCHED
    }

    /** A whole segment such as `{item}`. */
    private fun isParameter(segment: String): Boolean = segment.length > 2 && segment.first() == '{' && segment.last() == '}' &&
        segment.substring(1, segment.length - 1).none { it == '{' || it == '}' }

    /**
     * At the first segment where only one template has fixed text, that one wins;
     * otherwise their UTF-8 bytes order them.
     */
    private fun precedes(first: Pair<String, List<String>>, second: Pair<String, List<String>>): Boolean {
        for ((a, b) in first.second.zip(second.second)) {
            if (isParameter(a) != isParameter(b)) return !isParameter(a)
        }
        val left = first.first.toByteArray(Charsets.UTF_8)
        val right = second.first.toByteArray(Charsets.UTF_8)
        for (index in 0 until minOf(left.size, right.size)) {
            val difference = (left[index].toInt() and 0xff) - (right[index].toInt() and 0xff)
            if (difference != 0) return difference < 0
        }
        return left.size < right.size
    }
}
