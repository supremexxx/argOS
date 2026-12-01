package test.argos.sdk

import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/**
 * Notices that the main thread has stopped answering. It reports once for each
 * such period, as an estimate: only the system can confirm that an application
 * did not respond. A silence is always seen when it lasts six fifths of the
 * threshold, and may be missed when shorter.
 */
internal class Watchdog(
    /** Asks the main thread to run a task. */
    private val post: (Runnable) -> Unit,
    private val thresholdMilliseconds: Long,
    /** Called on the watchdog's thread while the main thread is still blocked. */
    private val blocked: () -> Unit,
) {
    @Volatile private var running = true
    private val thread = Thread(::watch, "argos-watchdog").apply { isDaemon = true }

    fun start() = thread.start()

    fun stop() {
        running = false
        thread.interrupt()
    }

    private companion object {
        /** The thread is asked again this fraction of the threshold after answering. */
        const val PAUSES = 5
    }

    private fun watch() {
        try {
            while (running) {
                val answered = CountDownLatch(1)
                post { answered.countDown() }
                if (!answered.await(thresholdMilliseconds, TimeUnit.MILLISECONDS)) {
                    if (running) blocked()
                    answered.await()
                }
                Thread.sleep(maxOf(thresholdMilliseconds / PAUSES, 1))
            }
        } catch (_: InterruptedException) {
            // Stopped.
        }
    }
}
