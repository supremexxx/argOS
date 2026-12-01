package test.argos.sdk

import java.nio.ByteBuffer
import java.nio.charset.CharacterCodingException
import java.nio.charset.CodingErrorAction

// A small strict JSON reader and writer. `org.json` accepts repeated keys and
// loose syntax, which the acknowledgment contract forbids. Values are `Map`,
// `List`, `String`, `Double`, `Boolean` and null; maps keep member order.

internal object Json {
    const val MAXIMUM_DEPTH = 10

    private object Invalid : RuntimeException() {
        private fun readResolve(): Any = Invalid
        override fun fillInStackTrace(): Throwable = this
    }

    /** One complete value, or [Result] failure. See [parseObject]. */
    class Parsed(val value: Any?)

    /**
     * Reads one complete value. Invalid UTF-8, a byte order mark, repeated keys,
     * unpaired surrogates in keys, numbers out of range, nesting beyond
     * [MAXIMUM_DEPTH] and trailing text all give null.
     */
    fun parse(bytes: ByteArray, maximumDepth: Int = MAXIMUM_DEPTH): Parsed? {
        val text = try {
            Charsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT)
                .decode(ByteBuffer.wrap(bytes))
                .toString()
        } catch (_: CharacterCodingException) {
            return null
        }
        return try {
            val reader = Reader(text, maximumDepth)
            reader.skipSpace()
            val value = reader.value(1)
            reader.skipSpace()
            if (reader.position == text.length) Parsed(value) else null
        } catch (_: Invalid) {
            null
        }
    }

    fun parseObject(bytes: ByteArray): Map<*, *>? = parse(bytes)?.value as? Map<*, *>

    private class Reader(val text: String, val maximumDepth: Int) {
        var position = 0

        fun peek(): Char? = text.getOrNull(position)

        fun consume(expected: Char): Boolean {
            if (peek() != expected) return false
            position++
            return true
        }

        fun skipSpace() {
            while (true) {
                val next = peek()
                if (next != ' ' && next != '\t' && next != '\n' && next != '\r') return
                position++
            }
        }

        fun value(depth: Int): Any? = when (peek()) {
            '{' -> {
                if (depth > maximumDepth) throw Invalid
                position++
                members(depth)
            }
            '[' -> {
                if (depth > maximumDepth) throw Invalid
                position++
                elements(depth)
            }
            '"' -> string()
            't' -> word("true", true)
            'f' -> word("false", false)
            'n' -> word("null", null)
            else -> number()
        }

        private fun word(word: String, result: Boolean?): Boolean? {
            if (!text.startsWith(word, position)) throw Invalid
            position += word.length
            return result
        }

        private fun digits(): Boolean {
            val start = position
            while (peek().let { it != null && it in '0'..'9' }) position++
            return position > start
        }

        private fun number(): Double {
            val start = position
            consume('-')
            if (!consume('0') && !digits()) throw Invalid
            if (consume('.') && !digits()) throw Invalid
            if (consume('e') || consume('E')) {
                if (!consume('+')) consume('-')
                if (!digits()) throw Invalid
            }
            val number = text.substring(start, position).toDoubleOrNull() ?: throw Invalid
            if (number.isNaN() || number.isInfinite()) throw Invalid
            return number
        }

        private fun hexUnit(): Char {
            if (position + 4 > text.length) throw Invalid
            var unit = 0
            repeat(4) {
                val digit = when (val next = text[position++]) {
                    in '0'..'9' -> next - '0'
                    in 'a'..'f' -> next - 'a' + 10
                    in 'A'..'F' -> next - 'A' + 10
                    else -> throw Invalid
                }
                unit = unit * 16 + digit
            }
            return unit.toChar()
        }

        fun string(): String {
            if (!consume('"')) throw Invalid
            val output = StringBuilder()
            while (position < text.length) {
                val next = text[position++]
                if (next == '"') return output.toString()
                if (next < ' ') throw Invalid
                if (next != '\\') {
                    output.append(next)
                    continue
                }
                val escape = peek() ?: throw Invalid
                position++
                output.append(
                    when (escape) {
                        '"', '\\', '/' -> escape
                        'b' -> '\b'
                        'f' -> '\u000C'
                        'n' -> '\n'
                        'r' -> '\r'
                        't' -> '\t'
                        'u' -> hexUnit()
                        else -> throw Invalid
                    },
                )
            }
            throw Invalid
        }

        private fun members(depth: Int): Map<String, Any?> {
            val result = LinkedHashMap<String, Any?>()
            skipSpace()
            if (consume('}')) return result
            do {
                skipSpace()
                val key = string()
                if (hasUnpairedSurrogate(key) || result.containsKey(key)) throw Invalid
                skipSpace()
                if (!consume(':')) throw Invalid
                skipSpace()
                result[key] = value(depth + 1)
                skipSpace()
                if (consume('}')) return result
            } while (consume(','))
            throw Invalid
        }

        private fun elements(depth: Int): List<Any?> {
            val result = ArrayList<Any?>()
            skipSpace()
            if (consume(']')) return result
            do {
                skipSpace()
                result.add(value(depth + 1))
                skipSpace()
                if (consume(']')) return result
            } while (consume(','))
            throw Invalid
        }
    }

    private fun isPair(text: String, index: Int): Boolean =
        Character.isHighSurrogate(text[index]) && index + 1 < text.length && Character.isLowSurrogate(text[index + 1])

    private fun hasUnpairedSurrogate(text: String): Boolean {
        var index = 0
        while (index < text.length) {
            if (isPair(text, index)) {
                index += 2
                continue
            }
            if (Character.isSurrogate(text[index])) return true
            index++
        }
        return false
    }

    /** Compact UTF-8, escaped as `JSON.stringify` does. */
    fun encode(value: Any?): ByteArray = StringBuilder().also { write(value, it) }.toString().toByteArray(Charsets.UTF_8)

    private fun write(value: Any?, output: StringBuilder) {
        when (value) {
            null -> output.append("null")
            is Boolean -> output.append(value)
            is String -> writeText(value, output)
            is Number -> output.append(numberText(value.toDouble()))
            is Map<*, *> -> {
                output.append('{')
                var first = true
                for ((key, member) in value) {
                    if (!first) output.append(',')
                    first = false
                    writeText(key as String, output)
                    output.append(':')
                    write(member, output)
                }
                output.append('}')
            }
            is List<*> -> {
                output.append('[')
                value.forEachIndexed { index, element ->
                    if (index > 0) output.append(',')
                    write(element, output)
                }
                output.append(']')
            }
            else -> throw IllegalArgumentException("not a JSON value")
        }
    }

    private fun numberText(value: Double): String = when {
        value.isNaN() || value.isInfinite() -> "null"
        value == Math.rint(value) && Math.abs(value) <= 9_007_199_254_740_992.0 -> value.toLong().toString()
        else -> value.toString()
    }

    private fun writeText(text: String, output: StringBuilder) {
        output.append('"')
        var index = 0
        while (index < text.length) {
            val next = text[index]
            when {
                next == '"' || next == '\\' -> output.append('\\').append(next)
                next == '\b' -> output.append("\\b")
                next == '\t' -> output.append("\\t")
                next == '\n' -> output.append("\\n")
                next == '\u000C' -> output.append("\\f")
                next == '\r' -> output.append("\\r")
                next < ' ' -> escape(next, output)
                isPair(text, index) -> output.append(next).append(text[++index])
                // An unpaired surrogate has no UTF-8 form.
                Character.isSurrogate(next) -> escape(next, output)
                else -> output.append(next)
            }
            index++
        }
        output.append('"')
    }

    private fun escape(value: Char, output: StringBuilder) {
        output.append("\\u").append(Integer.toHexString(value.code).padStart(4, '0'))
    }
}
