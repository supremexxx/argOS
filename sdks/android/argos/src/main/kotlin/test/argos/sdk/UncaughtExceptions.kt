package test.argos.sdk

import java.lang.ref.WeakReference
import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock

/**
 * The process-wide handler of uncaught exceptions. It is installed once, saves
 * the report to the observing clients, then calls the handler that was there
 * before, so that the process ends as it would have.
 */
internal object UncaughtExceptions : Thread.UncaughtExceptionHandler {
    private val lock = ReentrantLock()

    // `lock` guards the three properties below.
    private val observers = ArrayList<WeakReference<ArgosClient>>()
    private var previous: Thread.UncaughtExceptionHandler? = null
    private var installed = false

    fun observe(client: ArgosClient) {
        lock.lock()
        try {
            observers.removeAll { it.get() == null }
            observers.add(WeakReference(client))
            if (installed) return
            installed = true
            previous = Thread.getDefaultUncaughtExceptionHandler()
            Thread.setDefaultUncaughtExceptionHandler(this)
        } finally {
            lock.unlock()
        }
    }

    fun forget(client: ArgosClient) {
        lock.lock()
        try {
            observers.removeAll { it.get() == null || it.get() === client }
        } finally {
            lock.unlock()
        }
    }

    override fun uncaughtException(thread: Thread, error: Throwable) {
        var next: Thread.UncaughtExceptionHandler? = null
        try {
            // The process is failing: never wait for a lock without a limit.
            if (lock.tryLock(1, TimeUnit.SECONDS)) {
                val clients: List<ArgosClient>
                try {
                    clients = observers.mapNotNull { it.get() }
                    next = previous
                } finally {
                    lock.unlock()
                }
                for (client in clients) client.captureUncaught(error)
            } else {
                next = previous
            }
        } finally {
            next?.uncaughtException(thread, error)
        }
    }
}
