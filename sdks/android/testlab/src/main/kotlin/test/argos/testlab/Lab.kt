package test.argos.testlab

import android.content.Context
import android.os.Bundle
import android.os.Process
import android.util.Base64
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.TimeUnit
import org.json.JSONObject
import test.argos.sdk.ArgosApplication
import test.argos.sdk.ArgosAttribute
import test.argos.sdk.ArgosClient
import test.argos.sdk.ArgosConfiguration
import test.argos.sdk.ArgosDestination
import test.argos.sdk.ArgosSeverity
import test.argos.sdk.ArgosSpan
import test.argos.sdk.ArgosSpanStatus

private const val PRIVATE_TEXT = "synthetic private message"
private const val PRIVATE_TOKEN = "synthetic-private-token"
private const val PRIVATE_ACCOUNT = "synthetic-private-account"
private const val SEGMENTATION_FAULT = 11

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
                    // What a hang or a crash of the system's libraries shows.
                    "payload.threads[].frames[].module" to listOf(Lab::class.java.name, "libc.so"),
                    "payload.threads[].frames[].function" to listOf("block"),
                    "payload.threads[].frames[].file" to listOf("Lab.kt"),
                    "payload.modules[].name" to listOf("libc.so"),
                    "payload.category" to listOf("checkout"),
                    "payload.screen" to listOf("Checkout"),
                    "breadcrumbs[].name" to listOf("Checkout", "checkout.open"),
                    "attributes.phase" to listOf("checkout"),
                    "payload.route" to listOf("/items/{item}"),
                    "payload.name" to listOf("checkout", "payment", "tapped"),
                    "payload.definition" to listOf("onboarding"),
                    "payload.version" to listOf("1"),
                    "payload.step" to listOf("profile", "avatar"),
                ),
                consent = settings.getString("ARGOS_CONSENT") != "false",
                destination = destination,
                captureUncaughtExceptions = true,
                deviceContext = settings.getString("ARGOS_DEVICE") == "true",
                // Off unless asked, so that a scenario holds only what it captures.
                trackLifecycle = settings.getString("ARGOS_LIFECYCLE") == "true",
                automaticSessions = settings.getString("ARGOS_LIFECYCLE") == "true",
                sessionTimeoutMilliseconds = (settings.getString("ARGOS_SESSION_TIMEOUT")?.toLong() ?: 1800) * 1000,
                captureSystemDiagnostics = settings.getString("ARGOS_DIAGNOSTICS") == "true",
                detectHangs = settings.getString("ARGOS_HANGS") == "true",
                hangThresholdMilliseconds = settings.getString("ARGOS_HANG_THRESHOLD")?.toLong() ?: 5000,
                captureNetwork = settings.getString("ARGOS_NETWORK") == "true",
                capturePerformance = settings.getString("ARGOS_PERFORMANCE") == "true",
                captureTraces = settings.getString("ARGOS_TRACES") == "true",
                traceSampleRate = settings.getString("ARGOS_TRACE_RATE")?.toDouble() ?: 1.0,
                captureFlows = settings.getString("ARGOS_FLOWS") == "true",
                remoteConfiguration = settings.getString("ARGOS_REMOTE") == "true",
                sendDiagnostics = settings.getString("ARGOS_SELF_DIAGNOSTICS") == "true",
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

    /** Keeps the calling thread busy, as a frozen screen would. */
    fun block(milliseconds: Long = settings.getString("ARGOS_BLOCK")?.toLong() ?: 7000) {
        Thread.sleep(milliseconds)
    }

    /** Ends the process as a fault in native code would. */
    fun crashNatively() {
        Process.sendSignal(Process.myPid(), SEGMENTATION_FAULT)
    }

    /** Asks for an address and records the request. */
    fun get(address: String, span: ArgosSpan? = null) {
        val request = client.startRequest("GET", address, span)
        try {
            val connection = URL(address).openConnection() as HttpURLConnection
            connection.connectTimeout = 5000
            connection.readTimeout = 5000
            val status = connection.responseCode
            val body = if (status < 400) connection.inputStream else connection.errorStream
            request.succeed(status, responseBytes = body?.use { it.readBytes().size.toLong() })
        } catch (error: IOException) {
            request.fail(error)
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
            .put("configurationVersion", status.configurationVersion)
            .put("captured", status.captured)
            .put("deliveryFailures", status.deliveryFailures)
            .toString()
    }

    /** Runs the scenario named by the intent, away from the main thread. */
    fun run(scenario: String) {
        val count = settings.getString("ARGOS_COUNT")?.toInt() ?: 1
        // What the server says comes before what the scenario does.
        if (settings.getString("ARGOS_REMOTE") == "true") client.refreshConfiguration().get(60, TimeUnit.SECONDS)
        when (scenario) {
            // One handled error, then `ARGOS_COUNT` log entries.
            "capture", "hold" -> {
                checkout()
                repeat(count) { log() }
                if (scenario == "capture") send()
            }
            // A burst of events at once, delivered unless `ARGOS_DELIVER` says not to.
            "burst" -> {
                repeat(count) { log() }
                if (settings.getString("ARGOS_DELIVER") != "false") send()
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
            // The main thread was blocked before this ran.
            "block" -> send()
            // An answered request, a missing page and a server that is not there.
            "network" -> {
                val target = settings.getString("ARGOS_TARGET")!!
                get("$target/items/42?token=$PRIVATE_TOKEN")
                get("$target/accounts/$PRIVATE_ACCOUNT")
                get("http://127.0.0.1:9/items/$PRIVATE_ACCOUNT")
                send()
            }
            // A trace of two spans and a request made within it.
            "trace" -> {
                val target = settings.getString("ARGOS_TARGET")!!
                val root = client.startTrace("checkout")
                val child = root.startSpan("payment")
                get("$target/items/42", child)
                child.end(ArgosSpanStatus.OK)
                root.end(ArgosSpanStatus.OK)
                send()
            }
            // Three flows: one completed, one abandoned, one left open, and a named event.
            "flow" -> {
                client.startFlow("onboarding", "1")?.let {
                    it.step("profile")
                    it.step("avatar")
                    it.complete()
                }
                client.startFlow("onboarding", "1")?.let {
                    it.step("profile")
                    it.abandon()
                }
                client.startFlow("onboarding", "1")?.step("profile")
                client.captureEvent("tapped")
                send()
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
