package test.argos.sdk

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

private class Phone(override val warningMethod: String? = Measure.WARNING_METHOD) : PerformanceSource {
    override val frameMethod = Measure.FRAME_METHOD
    override val memoryMethod = Measure.MEMORY_METHOD
    override var processorMilliseconds = 2000L
    override var uptimeMilliseconds = 100_000L
    override var memory: Long? = 1000
    var attached = 0
    var detached = 0
    var started = 0
    var stopped = 0

    /** Reaches the last observer, even after [stop], as a late callback would. */
    var observe: (PerformanceSample) -> Unit = {}

    override fun attach(): () -> Unit {
        attached++
        return { detached++ }
    }

    override fun start(observe: (PerformanceSample) -> Unit) {
        this.observe = observe
        started++
    }

    override fun stop() {
        stopped++
    }

    fun advance(milliseconds: Long, processor: Long = 0) {
        uptimeMilliseconds += milliseconds
        processorMilliseconds += processor
    }
}

private class Measured(
    consent: Boolean = true,
    val phone: Phone = Phone(),
    change: (ArgosConfiguration) -> ArgosConfiguration = { it },
) {
    val queue = MemoryEventQueue()
    val client = ArgosClient(
        change(ArgosConfiguration(application, consent = consent, trackLifecycle = false, capturePerformance = true)),
        Parts(queue, performance = phone),
    ).also { it.start() }

    fun events(): List<Map<*, *>> = queue.due(Long.MAX_VALUE, 1000).map { parsed(it.body) }

    fun payloads(): List<Map<*, *>> = events().map { it["payload"] as Map<*, *> }

    /** Each measure as its name and value. */
    fun values(): Map<Any?, Any?> = payloads().associate { it["metric"] to it["value"] }
}

class PerformanceTest {
    private fun frame(milliseconds: Double) = PerformanceSample.Frame(milliseconds, 25.0)

    @Test fun aPeriodInTheForegroundIsSummedUpWhenItEnds() {
        val device = Measured()
        device.client.applicationEnteredForeground()
        device.client.applicationEnteredForeground()
        assertEquals(1, device.phone.started)
        repeat(7) { device.phone.observe(frame(16.0)) }
        repeat(2) { device.phone.observe(frame(30.0)) }
        device.phone.observe(frame(800.0))
        device.phone.observe(PerformanceSample.Memory(5000))
        repeat(2) { device.phone.observe(PerformanceSample.MemoryWarning) }
        assertEquals(emptyList<Any>(), device.events())
        device.phone.memory = 2000
        device.phone.advance(10_000, processor = 500)
        device.client.applicationEnteredBackground()
        assertEquals(1, device.phone.stopped)
        assertEquals(
            mapOf<Any?, Any?>(
                "frames.slow" to 30.0, "frames.frozen" to 10.0, "memory.peak" to 5000.0, "memory.warnings" to 2.0, "cpu.usage" to 5.0,
            ),
            device.values(),
        )
        assertEquals(
            listOf("render", "render", "memory", "memory", "cpu").map { "performance.$it" },
            device.events().map { it["event_type"] },
        )
        assertEquals(
            mapOf<String, Any>(
                "metric" to "frames.slow", "value" to 30.0, "unit" to "%", "method" to "frame_metrics",
                "period_ms" to 10_000.0, "coverage" to 1.0,
            ),
            device.payloads().first(),
        )
        assertEquals(
            listOf("frame_metrics", "frame_metrics", "resident_set", "trim_memory", "process_time"),
            device.payloads().map { it["method"] },
        )
        assertTrue(device.queue.due(Long.MAX_VALUE, 10).all { it.importance == Importance.MEASURE })
    }

    @Test fun eachPeriodStartsAfreshAndSaysOnlyWhatWasMeasured() {
        val device = Measured(phone = Phone(warningMethod = null))
        device.client.applicationEnteredForeground()
        device.phone.observe(frame(1000.0))
        device.phone.advance(5000, processor = 5000)
        device.client.applicationEnteredBackground()
        val first = device.events().size
        device.phone.observe(PerformanceSample.Memory(9000))
        device.phone.advance(60_000, processor = 60_000)
        device.client.applicationEnteredForeground()
        device.phone.advance(2000, processor = 1000)
        device.client.applicationEnteredBackground()
        // No frame, and a system that warns of nothing.
        assertEquals(
            listOf("memory.peak" to 1000.0, "cpu.usage" to 50.0),
            device.payloads().drop(first).map { it["metric"] to it["value"] },
        )
    }

    @Test fun aTooShortPeriodSaysNothing() {
        val device = Measured()
        device.client.applicationEnteredForeground()
        device.phone.advance(999)
        device.client.applicationEnteredBackground()
        assertEquals(emptyList<Any>(), device.events())
    }

    @Test fun theFirstFrameReportsTheColdStartAtOnce() {
        val device = Measured()
        device.client.applicationEnteredForeground()
        device.phone.observe(PerformanceSample.FirstFrame(813))
        assertEquals("performance.startup", device.events().single()["event_type"])
        assertEquals(
            mapOf<String, Any>(
                "metric" to "startup.cold", "value" to 813.0, "unit" to "ms", "method" to "process_to_first_frame",
                "period_ms" to 813.0, "coverage" to 1.0,
            ),
            device.payloads().single(),
        )
    }

    @Test fun nothingIsMeasuredInTheBackgroundOrWithoutConsent() {
        val device = Measured(consent = false)
        device.client.applicationEnteredForeground()
        assertEquals(0, device.phone.started)
        // Consent given while visible starts a period from then.
        device.client.setConsent(true)
        assertEquals(1, device.phone.started)
        device.phone.advance(5000)
        device.client.setConsent(false)
        assertEquals(1, device.phone.stopped)
        device.phone.observe(PerformanceSample.FirstFrame(1))
        device.client.applicationEnteredBackground()
        device.client.setConsent(true)
        assertEquals(1, device.phone.started)
        assertEquals(emptyList<Any>(), device.events())
    }

    @Test fun shuttingDownReportsThePeriodAndStopsFollowing() {
        val device = Measured()
        assertEquals(1, device.phone.attached)
        device.client.applicationEnteredForeground()
        device.phone.advance(3000)
        device.client.shutdown()
        assertTrue("cpu.usage" in device.values().keys)
        assertEquals(1, device.phone.detached)
    }

    @Test fun nothingIsMeasuredUnlessAsked() {
        val device = Measured { it.copy(capturePerformance = false) }
        device.client.applicationEnteredForeground()
        device.phone.advance(5000)
        device.client.applicationEnteredBackground()
        assertEquals(0 to 0, device.phone.attached to device.phone.started)
        assertEquals(emptyList<Any>(), device.events())
    }
}
