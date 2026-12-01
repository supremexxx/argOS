package test.argos.sdk

import android.os.Build

/** The system and model of the device: no name, no identifier of the hardware. */
internal object DeviceContext {
    val fields: List<String> = listOf("os_name", "os_version", "model")

    fun current(): Map<String, String> = mapOf(
        "os_name" to "Android",
        "os_version" to Build.VERSION.RELEASE,
        "model" to Build.MODEL,
    )
}
