package test.argos.testlab

import android.app.Activity
import android.os.Build
import android.os.Bundle
import android.os.Debug
import android.os.Process
import android.os.SystemClock
import android.util.Log
import android.view.ViewTreeObserver
import android.widget.TextView
import kotlin.concurrent.thread
import org.json.JSONObject
import test.argos.sdk.ArgosSeverity

/**
 * What the SDK costs in this process. Runs once, in a process of its own, so
 * that each figure is of a cold start; `ARGOS_SDK=off` measures the same
 * application without a client. Test Lab code, never part of a user build.
 */
class BenchActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val settings = intent.extras ?: Bundle()
        val began = System.nanoTime()
        val lab = if (settings.getString("ARGOS_SDK") == "off") null else Lab(this, settings)
        val initMilliseconds = lab?.let { (System.nanoTime() - began) / NANOS_PER_MILLISECOND }
        val view = TextView(this)
        setContentView(view)
        // The first frame is about to be drawn.
        view.viewTreeObserver.addOnPreDrawListener(object : ViewTreeObserver.OnPreDrawListener {
            override fun onPreDraw(): Boolean {
                view.viewTreeObserver.removeOnPreDrawListener(this)
                val startup = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                    (SystemClock.elapsedRealtime() - Process.getStartElapsedRealtime()).toDouble()
                } else {
                    null
                }
                thread { measure(settings, lab, initMilliseconds, startup) }
                return true
            }
        })
    }

    private fun measure(settings: Bundle, lab: Lab?, initMilliseconds: Double?, startup: Double?) {
        val report = JSONObject().put("sdk", if (lab == null) "off" else "on")
        initMilliseconds?.let { report.put("initMs", it) }
        startup?.let { report.put("startupMs", it) }
        // What the process holds, not what it has not yet given back.
        settle()
        report.put("footprintStartBytes", footprint())
        // The processor time of a quiet process, as a part of one core.
        val idle = settings.getString("ARGOS_IDLE")?.toDouble() ?: 0.0
        if (idle > 0) {
            val cpu = Process.getElapsedCpuTime()
            val at = System.nanoTime()
            Thread.sleep((idle * 1000).toLong())
            val elapsed = (System.nanoTime() - at) / NANOS_PER_MILLISECOND
            report.put("idleSeconds", elapsed / 1000)
            report.put("idleCpuPercent", (Process.getElapsedCpuTime() - cpu) / elapsed * 100)
        }
        val events = settings.getString("ARGOS_BENCH_EVENTS")?.toInt() ?: 1000
        if (lab != null && events > 0) {
            val micros = DoubleArray(events)
            for (index in 0 until events) {
                val at = System.nanoTime()
                lab.client.captureLog(ArgosSeverity.WARNING, "synthetic private message", "checkout")
                micros[index] = (System.nanoTime() - at) / 1000.0
            }
            micros.sort()
            report.put("captureMicrosP50", micros[events / 2])
            report.put("captureMicrosP95", micros[((events - 1) * 0.95).toInt()])
            report.put("captureMicrosMax", micros[events - 1])
            report.put("events", events)
        }
        report.put("footprintLoadedPeakBytes", footprint())
        settle()
        report.put("footprintLoadedBytes", footprint())
        lab?.client?.status()?.let { status ->
            report.put("pending", status.pending)
            report.put("losses", JSONObject(status.losses))
            report.put("captured", status.captured)
        }
        // The next launch starts from the same empty queue, not from the events of this one.
        lab?.client?.setConsent(false)
        Log.i("ArgosTestLab", "ARGOS_BENCH ${settings.getString("ARGOS_RUN")} $report")
    }

    /** Lets the runtime collect what is no longer used. */
    private fun settle() {
        Runtime.getRuntime().gc()
        Thread.sleep(SETTLE_MILLISECONDS)
    }

    /** What the system charges this process for, in bytes. */
    private fun footprint(): Long = Debug.getPss() * BYTES_PER_KIBIBYTE

    private companion object {
        const val NANOS_PER_MILLISECOND = 1_000_000.0
        const val BYTES_PER_KIBIBYTE = 1024L
        const val SETTLE_MILLISECONDS = 500L
    }
}
