package test.argos.sdk

import android.annotation.SuppressLint
import android.annotation.TargetApi
import android.app.Activity
import android.app.ActivityManager
import android.app.Application
import android.content.ComponentCallbacks2
import android.content.res.Configuration
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.os.Process
import android.os.SystemClock
import android.view.FrameMetrics
import android.view.Window
import java.io.File
import java.util.IdentityHashMap

/**
 * Frames from `FrameMetrics` from Android 7, the resident memory of the process
 * and, before Android 14, the warnings of the system.
 */
internal class AndroidPerformance(private val application: Application) :
    PerformanceSource, Application.ActivityLifecycleCallbacks, ComponentCallbacks2 {
    override val frameMethod = Measure.FRAME_METHOD
    override val memoryMethod = Measure.MEMORY_METHOD

    // Android 14 no longer tells a running application that memory runs low.
    override val warningMethod = if (Build.VERSION.SDK_INT < UPSIDE_DOWN_CAKE) Measure.WARNING_METHOD else null

    override val processorMilliseconds: Long get() = Process.getElapsedCpuTime()
    override val uptimeMilliseconds: Long get() = SystemClock.uptimeMillis()

    override val memory: Long?
        get() = try {
            File("/proc/self/status").useLines { lines ->
                lines.firstOrNull { it.startsWith("VmRSS:") }
                    ?.split(' ', '\t')?.firstNotNullOfOrNull(String::toLongOrNull)?.times(1024)
            }
        } catch (_: Exception) {
            null
        }

    private val main = Handler(Looper.getMainLooper())

    /** Readings and frames are handled away from the main thread. */
    private val thread = lazy { HandlerThread("argos-performance").apply { start() } }
    private val worker by lazy { Handler(thread.value.looper) }

    @Volatile private var observer: ((PerformanceSample) -> Unit)? = null

    // Used on the main thread only.
    private val activities = IdentityHashMap<Activity, Boolean>()
    private val listened = IdentityHashMap<Window, FrameListener>()

    private val sampling = object : Runnable {
        override fun run() {
            val observe = observer ?: return
            memory?.let { observe(PerformanceSample.Memory(it)) }
            worker.postDelayed(this, MEMORY_INTERVAL)
        }
    }

    override fun attach(): () -> Unit {
        // A process started for something else than a screen has no launch to time.
        val state = ActivityManager.RunningAppProcessInfo()
        ActivityManager.getMyMemoryState(state)
        if (state.importance > ActivityManager.RunningAppProcessInfo.IMPORTANCE_FOREGROUND) launchPending = false
        application.registerActivityLifecycleCallbacks(this)
        application.registerComponentCallbacks(this)
        return {
            application.unregisterActivityLifecycleCallbacks(this)
            application.unregisterComponentCallbacks(this)
            stop()
            // Nothing of the application is held once it is not followed.
            onMain {
                activities.clear()
                listen()
                if (thread.isInitialized()) thread.value.quitSafely()
            }
        }
    }

    override fun start(observe: (PerformanceSample) -> Unit) {
        observer = observe
        worker.removeCallbacks(sampling)
        worker.postDelayed(sampling, MEMORY_INTERVAL)
        onMain(::listen)
    }

    override fun stop() {
        if (observer == null) return
        observer = null
        worker.removeCallbacks(sampling)
        onMain(::listen)
    }

    private fun onMain(work: () -> Unit) {
        if (Looper.myLooper() == Looper.getMainLooper()) work() else main.post { work() }
    }

    /** Listens to the frames of the started activities while observing. */
    private fun listen() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.N) return
        val wanted = if (observer == null) emptyList() else activities.keys.toList()
        val windows = wanted.associateBy { it.window }
        for (window in listened.keys.toList()) {
            if (window !in windows) listened.remove(window)?.detach(window)
        }
        for ((window, activity) in windows) {
            if (window == null || window in listened) continue
            @Suppress("DEPRECATION")
            val rate = activity.windowManager.defaultDisplay.refreshRate
            val listener = FrameListener(1000.0 / (if (rate >= 1) rate else 60f))
            if (listener.attach(window, worker)) listened[window] = listener
        }
    }

    // `RequiresApi` would add a dependency; the only caller checks the version.
    @SuppressLint("UseRequiresApi")
    @TargetApi(Build.VERSION_CODES.N)
    private inner class FrameListener(private val refresh: Double) {
        private val listener = Window.OnFrameMetricsAvailableListener { _, metrics, _ -> frame(metrics) }

        fun attach(window: Window, handler: Handler): Boolean = try {
            window.addOnFrameMetricsAvailableListener(listener, handler)
            true
        } catch (_: RuntimeException) {
            // A window drawn without hardware acceleration gives no metrics.
            false
        }

        fun detach(window: Window) {
            try {
                window.removeOnFrameMetricsAvailableListener(listener)
            } catch (_: RuntimeException) {
                // The window was never attached.
            }
        }

        private fun frame(metrics: FrameMetrics) {
            val observe = observer ?: return
            if (metrics.getMetric(FrameMetrics.FIRST_DRAW_FRAME) == 1L) {
                // The first drawing of a screen is expected to be long.
                if (launchPending) {
                    launchPending = false
                    val elapsed = SystemClock.elapsedRealtime() - Process.getStartElapsedRealtime()
                    if (elapsed in 1..LONGEST_LAUNCH) observe(PerformanceSample.FirstFrame(elapsed))
                }
                return
            }
            val budget = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                metrics.getMetric(FrameMetrics.DEADLINE) / 1e6
            } else {
                refresh
            }
            observe(PerformanceSample.Frame(metrics.getMetric(FrameMetrics.TOTAL_DURATION) / 1e6, budget))
        }
    }

    override fun onActivityStarted(activity: Activity) {
        activities[activity] = true
        listen()
    }

    override fun onActivityStopped(activity: Activity) {
        activities.remove(activity)
        listen()
    }

    // A screen that leaves without having been seen to start was there before
    // this observation: the launch is long over.
    override fun onActivityPaused(activity: Activity) {
        if (activity !in activities) launchPending = false
    }

    override fun onActivityResumed(activity: Activity) {
        // A screen shown while nothing was observed ends the launch unmeasured.
        if (observer == null) launchPending = false
    }

    @Deprecated("Deprecated by the platform")
    override fun onLowMemory() {
        if (warningMethod != null) observer?.invoke(PerformanceSample.MemoryWarning)
    }

    // The levels of a running application are the warnings counted.
    @SuppressLint("SwitchIntDef")
    @Suppress("DEPRECATION")
    override fun onTrimMemory(level: Int) {
        val low = level == ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW || level == ComponentCallbacks2.TRIM_MEMORY_RUNNING_CRITICAL
        if (low && warningMethod != null) observer?.invoke(PerformanceSample.MemoryWarning)
    }

    override fun onConfigurationChanged(newConfig: Configuration) {}
    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {}
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
    override fun onActivityDestroyed(activity: Activity) {}

    private companion object {
        const val UPSIDE_DOWN_CAKE = 34
        const val MEMORY_INTERVAL = 10_000L

        /** A launch longer than this does not say how long the user waited. */
        const val LONGEST_LAUNCH = 60_000L

        /** Whether the first frame of this process may still be measured. */
        @Volatile var launchPending = Build.VERSION.SDK_INT >= Build.VERSION_CODES.N
    }
}
