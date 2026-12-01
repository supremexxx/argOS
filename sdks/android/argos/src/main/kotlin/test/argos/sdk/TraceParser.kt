package test.argos.sdk

import java.io.InputStream

/** What a system trace says about one thread. */
internal class Stack(val frames: List<Map<String, Any>>, val modules: List<CrashModule>)

/**
 * Reads the main thread of the text trace the system writes for an unresponsive
 * application. Lines it does not understand are skipped; messages and object
 * descriptions are never kept.
 */
internal object AnrTrace {
    private val managed = Regex("\\s+at ([^\\s(]+)\\.([^\\s.(]+)\\(([^():]*)(?::([0-9]+))?\\)")
    private val native = Regex("\\s+(?:native: )?#[0-9]+ pc ([0-9a-fA-F]{1,16})\\s+(\\S+)(.*)")
    private val buildId = Regex("\\(BuildId: ([0-9a-fA-F]+)\\)")
    private val symbol = Regex("\\(([^()]*(?:\\([^()]*\\))?[^()]*)\\+[0-9]+\\)")

    fun mainThread(text: String): Stack {
        val frames = ArrayList<Map<String, Any>>()
        val modules = LinkedHashMap<String, String?>()
        var inside = false
        for (line in text.lineSequence()) {
            if (line.startsWith("\"main\" ")) {
                inside = true
                continue
            }
            if (!inside) continue
            // A blank line or the next thread ends the main one.
            if (line.isBlank() || line.startsWith("\"")) break
            if (frames.size == ErrorReport.FRAME_LIMIT) break
            val java = managed.matchEntire(line)
            if (java != null) {
                val (type, method, file, number) = java.destructured
                val frame = linkedMapOf<String, Any>("module" to type, "function" to method)
                // A native method has no file.
                if (file.isNotEmpty() && file != "Native method") frame["file"] = file
                number.toIntOrNull()?.let { frame["line"] = it }
                frames.add(frame)
                continue
            }
            val low = native.matchEntire(line) ?: continue
            val (offset, path, rest) = low.destructured
            val module = path.substringAfterLast('/')
            if (module.isEmpty()) continue
            val frame = linkedMapOf<String, Any>("module" to module, "address" to "0x" + offset.trimStart('0').ifEmpty { "0" })
            symbol.find(rest)?.groupValues?.get(1)?.takeIf { it.isNotEmpty() }?.let { frame["function"] = it }
            frames.add(frame)
            val build = buildId.find(rest)?.groupValues?.get(1)
            if (build != null || module !in modules) modules[module] = build ?: modules[module]
        }
        return Stack(frames, modules.map { CrashModule(it.key, it.value) })
    }
}

/**
 * Reads the faulting thread of the protocol buffer that describes a native crash
 * (`tombstone.proto` of Android). Only frame positions, symbol names and module
 * identities are read; registers, memory, logs and messages are skipped.
 */
internal object Tombstone {
    private class Malformed : RuntimeException()

    private class Reader(val bytes: ByteArray, var position: Int, val end: Int) {
        fun done(): Boolean = position >= end

        fun varint(): Long {
            var result = 0L
            var shift = 0
            while (position < end && shift < 64) {
                val byte = bytes[position++].toInt()
                result = result or ((byte and 0x7f).toLong() shl shift)
                if (byte and 0x80 == 0) return result
                shift += 7
            }
            throw Malformed()
        }

        fun message(): Reader {
            val length = varint()
            if (length < 0 || length > end - position) throw Malformed()
            val inner = Reader(bytes, position, position + length.toInt())
            position += length.toInt()
            return inner
        }

        fun text(): String = message().let { String(bytes, it.position, it.end - it.position, Charsets.UTF_8) }

        /** Calls [read] with each field number and wire type; unread values are skipped. */
        fun fields(read: (Int, Int) -> Boolean) {
            while (!done()) {
                val key = varint()
                val number = (key ushr 3).toInt()
                val type = (key and 7).toInt()
                if (read(number, type)) continue
                when (type) {
                    0 -> varint()
                    1 -> skip(8)
                    2 -> message()
                    5 -> skip(4)
                    else -> throw Malformed()
                }
            }
        }

        private fun skip(count: Int) {
            if (count > end - position) throw Malformed()
            position += count
        }
    }

    // Field numbers of `Tombstone`, its `threads` map, `Thread` and `BacktraceFrame`.
    private const val CRASHING_THREAD = 6
    private const val THREADS = 16
    private const val MAP_KEY = 1
    private const val MAP_VALUE = 2
    private const val BACKTRACE = 4
    private const val RELATIVE_PC = 1
    private const val FUNCTION = 4
    private const val FILE = 6
    private const val BUILD_ID = 8

    /** The faulting thread, or an empty stack when the bytes cannot be read. */
    fun faultingThread(bytes: ByteArray): Stack {
        val frames = ArrayList<Map<String, Any>>()
        val modules = LinkedHashMap<String, String?>()
        var faulting = -1L
        val threads = HashMap<Long, Reader>()
        try {
            val tombstone = Reader(bytes, 0, bytes.size)
            tombstone.fields { number, type ->
                when {
                    number == CRASHING_THREAD && type == 0 -> {
                        faulting = tombstone.varint()
                        true
                    }
                    number == THREADS && type == 2 -> {
                        var id = -1L
                        var value: Reader? = null
                        val entry = tombstone.message()
                        entry.fields { field, wire ->
                            when {
                                field == MAP_KEY && wire == 0 -> id = entry.varint()
                                field == MAP_VALUE && wire == 2 -> value = entry.message()
                                else -> return@fields false
                            }
                            true
                        }
                        value?.let { threads[id] = it }
                        true
                    }
                    else -> false
                }
            }
        } catch (_: Malformed) {
            // A cut trace may still hold the faulting thread, which comes early.
        }
        val thread = threads[faulting] ?: return Stack(emptyList(), emptyList())
        try {
            thread.fields { number, type ->
                if (number != BACKTRACE || type != 2 || frames.size == ErrorReport.FRAME_LIMIT) return@fields false
                val frame = thread.message()
                var offset = 0L
                var function = ""
                var file = ""
                var build = ""
                frame.fields { field, wire ->
                    when {
                        field == RELATIVE_PC && wire == 0 -> offset = frame.varint()
                        field == FUNCTION && wire == 2 -> function = frame.text()
                        field == FILE && wire == 2 -> file = frame.text()
                        field == BUILD_ID && wire == 2 -> build = frame.text()
                        else -> return@fields false
                    }
                    true
                }
                val module = file.substringAfterLast('/')
                val position = linkedMapOf<String, Any>("address" to "0x" + java.lang.Long.toHexString(offset))
                if (module.isNotEmpty()) {
                    position["module"] = module
                    if (build.isNotEmpty() || module !in modules) modules[module] = build.ifEmpty { modules[module] }
                }
                if (function.isNotEmpty()) position["function"] = function
                frames.add(position)
                true
            }
        } catch (_: Malformed) {
            // What was read before the damage is kept.
        }
        return Stack(frames, modules.map { CrashModule(it.key, it.value) })
    }

    /** At most [limit] bytes; a longer trace is cut. */
    fun read(stream: InputStream, limit: Int = 2 * 1024 * 1024): ByteArray {
        val output = java.io.ByteArrayOutputStream()
        val chunk = ByteArray(8192)
        while (output.size() < limit) {
            val count = stream.read(chunk, 0, minOf(chunk.size, limit - output.size()))
            if (count < 0) break
            output.write(chunk, 0, count)
        }
        return output.toByteArray()
    }
}
