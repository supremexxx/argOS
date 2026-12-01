package test.argos.testlab

import android.content.Context
import android.os.Bundle
import android.util.Base64
import java.util.concurrent.TimeUnit
import org.json.JSONObject
import test.argos.sdk.ArgosApplication
import test.argos.sdk.ArgosAttribute
import test.argos.sdk.ArgosClient
import test.argos.sdk.ArgosConfiguration
import test.argos.sdk.ArgosDestination
import test.argos.sdk.ArgosSeverity

private const val PRIVATE_TEXT = "synthetic private message"

/** A synthetic error of the Test Lab. */
class CheckoutError : RuntimeException(PRIVATE_TEXT)

/** The exception that nothing catches. */
class TestLabException : RuntimeException(PRIVATE_TEXT)

/** The client under test, configured by the extras of the launching intent. */
class Lab(context: Context, private val settings: Bundle) {
    val client: ArgosClient

    init {
        val endpoint = settings.getString("ARGOS_ENDPOINT")
        val key = settings.getString("ARGOS_KEY")
        val authority = settings.getString("ARGOS_CA")?.takeIf { it.isNotEmpty() }?.let { Base64.decode(it, Base64.DEFAULT) }
        val destination = if (endpoint == null || key == null) {
            null
        } else {
            ArgosDestination(endpoint, key, listOfNotNull(authority))
        }
        client = ArgosClient(
            context.applicationContext,
            ArgosConfiguration(
                application = ArgosApplication(id = "argos.testlab", release = "1.0", build = "1", environment = "test"),
                catalog = mapOf(
                    "payload.type" to listOf(CheckoutError::class.java.name, TestLabException::class.java.name),
                    "payload.frames[].module" to listOf(Lab::class.java.name),
                    "payload.frames[].function" to listOf("checkout"),
                    "payload.frames[].file" to listOf("Lab.kt"),
                    "payload.category" to listOf("checkout"),
                    "payload.screen" to listOf("Checkout"),
                    "breadcrumbs[].name" to listOf("Checkout", "checkout.open"),
                    "attributes.phase" to listOf("checkout"),
                ),
                consent = settings.getString("ARGOS_CONSENT") != "false",
                destination = destination,
                captureUncaughtExceptions = true,
                deviceContext = settings.getString("ARGOS_DEVICE") == "true",
                // Off unless asked, so that a scenario holds only what it captures.
                trackLifecycle = settings.getString("ARGOS_LIFECYCLE") == "true",
                automaticSessions = settings.getString("ARGOS_LIFECYCLE") == "true",
                sessionTimeoutMilliseconds = (settings.getString("ARGOS_SESSION_TIMEOUT")?.toLong() ?: 1800) * 1000,
            ),
        )
        client.start()
    }

    fun checkout() {
        try {
            throw CheckoutError()
        } catch (error: CheckoutError) {
            client.captureError(error)
        }
    }

    fun log() {
        client.captureLog(ArgosSeverity.WARNING, PRIVATE_TEXT, "checkout")
    }

    /** Sends and waits; never call it on the main thread. */
    fun send() {
        client.flush().get(60, TimeUnit.SECONDS)
    }

    fun summary(): String {
        val status = client.status()
        return JSONObject()
            .put("state", status.state.name.lowercase())
            .put("consent", status.consent)
            .put("pending", status.pending)
            .put("losses", JSONObject(status.losses))
            .put("storageFailures", status.storageFailures)
            .put("suspended", status.suspended)
            .toString()
    }

    /** Runs the scenario named by the intent, away from the main thread. */
    fun run(scenario: String) {
        val count = settings.getString("ARGOS_COUNT")?.toInt() ?: 1
        when (scenario) {
            // One handled error, then `ARGOS_COUNT` log entries.
            "capture", "hold" -> {
                checkout()
                repeat(count) { log() }
                if (scenario == "capture") send()
            }
            "deliver" -> {
                val seconds = settings.getString("ARGOS_WAIT")?.toLong() ?: 20
                val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(seconds)
                while (System.nanoTime() < deadline) {
                    send()
                    val status = client.status()
                    if (status.pending == 0 || status.suspended) break
                    Thread.sleep(250)
                }
            }
            "context" -> {
                client.setAttribute(ArgosAttribute.PHASE, "checkout")
                client.captureScreen("Checkout")
                client.addBreadcrumb("checkout.open")
                checkout()
                send()
            }
            "withdraw" -> {
                client.setConsent(false)
                client.setConsent(true)
                send()
            }
        }
    }
}
