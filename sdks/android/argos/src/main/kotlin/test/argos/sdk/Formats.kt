package test.argos.sdk

// Text formats of the version 1 schemas. `matches` covers the whole text, so a
// trailing line break never passes, and the classes name ASCII only.

internal object Formats {
    private val uuid = Regex("[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")
    private val version = Regex("1\\.(0|[1-9][0-9]*)")
    private val unsigned = Regex("0|[1-9][0-9]{0,19}")
    private val lowerHex = Regex("[0-9a-f]+")
    private val address = Regex("0[xX][0-9a-fA-F]{1,16}")
    private val timestamp = Regex("([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})(\\.[0-9]+)?(Z|\\+00:00)")

    fun isUuid(text: String): Boolean = uuid.matches(text)

    /** `1.0`, `1.7`, `1.12`, without a leading zero in the minor number. */
    fun isVersion(text: String): Boolean = version.matches(text)

    private val buildId = Regex(
        "[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}|[0-9A-Fa-f]{16,64}",
    )

    /** A UUID, or 16 to 64 hexadecimal digits. */
    fun isBuildId(text: String): Boolean = buildId.matches(text)

    private val systems = setOf("Android", "iOS", "iPadOS", "macOS", "tvOS", "visionOS", "watchOS")
    private val systemVersion = Regex("[0-9]{1,4}(\\.[0-9]{1,6}){0,3}")
    private val model = Regex("[A-Za-z0-9][A-Za-z0-9 ,._()+-]{0,63}")

    /** The narrow formats of the three device fields. */
    fun isDeviceValue(text: String, field: String): Boolean = when (field) {
        "os_name" -> text in systems
        "os_version" -> systemVersion.matches(text)
        "model" -> model.matches(text)
        else -> false
    }

    fun isUInt64(text: String): Boolean =
        unsigned.matches(text) && (text.length < 20 || text <= "18446744073709551615")

    /** Lowercase trace or span identifier that is not all zeros. */
    fun isTraceId(text: String, length: Int): Boolean =
        text.length == length && lowerHex.matches(text) && text.any { it != '0' }

    fun isAddress(text: String): Boolean = address.matches(text)

    /**
     * `YYYY-MM-DDTHH:MM:SS[.f](Z|+00:00)` naming a real instant, with the leap
     * second allowed at the end of a day.
     */
    fun isUtcTimestamp(text: String): Boolean {
        val parts = timestamp.matchEntire(text)?.groupValues ?: return false
        val (year, month, day) = listOf(parts[1].toInt(), parts[2].toInt(), parts[3].toInt())
        val (hour, minute, second) = listOf(parts[4].toInt(), parts[5].toInt(), parts[6].toInt())
        if (month !in 1..12 || day !in 1..daysIn(month, year)) return false
        return (hour <= 23 && minute <= 59 && second <= 59) || (hour == 23 && minute == 59 && second == 60)
    }

    fun daysIn(month: Int, year: Int): Int {
        val leap = year % 4 == 0 && (year % 100 != 0 || year % 400 == 0)
        return if (month == 2 && leap) 29 else intArrayOf(31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31)[month - 1]
    }
}
