package test.argos.sdk

import java.io.File
import java.security.MessageDigest

/**
 * Exclusive use of one queue directory in this process, so that two clients do
 * not send the same events.
 */
internal class QueueDirectory private constructor(val path: File) {
    private var released = false

    fun release() {
        synchronized(held) {
            if (released) return
            released = true
            held.remove(path.absolutePath)
        }
    }

    companion object {
        private val held = HashSet<String>()

        fun claim(path: File): QueueDirectory = synchronized(held) {
            if (!held.add(path.absolutePath)) throw ArgosConfigurationException(ArgosConfigurationException.Reason.QUEUE_IN_USE)
            QueueDirectory(path)
        }

        /**
         * One queue for each server origin, application and environment, so that
         * events never reach another destination and survive a key rotation.
         */
        fun standard(root: File, origin: String, application: ArgosApplication): File {
            val identity = listOf(origin, application.id, application.environment).joinToString("\n")
            val digest = MessageDigest.getInstance("SHA-256").digest(identity.toByteArray(Charsets.UTF_8))
            val name = digest.take(16).joinToString("") { (it.toInt() and 0xff).toString(16).padStart(2, '0') }
            return File(File(root, "argos"), name)
        }
    }
}
