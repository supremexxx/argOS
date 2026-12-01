package test.argos.sdk

import android.app.Activity
import android.app.Application
import android.os.Bundle
import java.lang.ref.WeakReference
import java.util.Collections
import java.util.IdentityHashMap

/**
 * Tells a client when the application enters the foreground, with its first
 * started activity, or the background, with its last stopped one. A change of
 * configuration is neither.
 */
internal class LifecycleObserver(private val application: Application, client: ArgosClient) :
    Application.ActivityLifecycleCallbacks {
    private val client = WeakReference(client)
    private val started: MutableSet<Activity> = Collections.newSetFromMap(IdentityHashMap())

    fun start() = application.registerActivityLifecycleCallbacks(this)

    fun stop() = application.unregisterActivityLifecycleCallbacks(this)

    override fun onActivityStarted(activity: Activity) {
        started.add(activity)
        client.get()?.applicationEnteredForeground()
    }

    override fun onActivityStopped(activity: Activity) {
        started.remove(activity)
        if (started.isNotEmpty() || activity.isChangingConfigurations) return
        val current = client.get() ?: return
        current.applicationEnteredBackground()
        // A last attempt before the system may freeze the process.
        current.flush()
    }

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) {}
    override fun onActivityResumed(activity: Activity) {}
    override fun onActivityPaused(activity: Activity) {}
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) {}
    override fun onActivityDestroyed(activity: Activity) {}
}
