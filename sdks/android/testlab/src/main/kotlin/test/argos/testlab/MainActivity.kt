package test.argos.testlab

import android.app.Activity
import android.os.Bundle
import android.util.Log
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import kotlin.concurrent.thread

/**
 * Buttons for manual use. With an `ARGOS_SCENARIO` extra, runs that scenario
 * and logs the result, which the end-to-end test reads.
 */
class MainActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val settings = intent.extras ?: Bundle()
        val lab = lab ?: Lab(this, settings).also { lab = it }
        val summary = TextView(this)
        val list = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        fun show() = runOnUiThread { summary.text = lab.summary() }
        fun button(title: String, action: () -> Unit) {
            val button = Button(this)
            button.text = title
            button.setOnClickListener {
                action()
                show()
            }
            list.addView(button)
        }
        button("Capture a handled error") { lab.checkout() }
        button("Capture a log entry") { lab.log() }
        button("Send now") {
            thread {
                lab.send()
                show()
            }
        }
        button("Withdraw consent") { lab.client.setConsent(false) }
        button("Grant consent") { lab.client.setConsent(true) }
        button("Raise an uncaught exception") { throw TestLabException() }
        button("Block the main thread") { lab.block() }
        button("Crash in native code") { lab.crashNatively() }
        list.addView(summary)
        setContentView(ScrollView(this).apply { addView(list) })
        show()

        val scenario = settings.getString("ARGOS_SCENARIO") ?: return
        // Posted, so that the activity has started when the scenario runs.
        when (scenario) {
            "crash" -> {
                list.post { throw TestLabException() }
                return
            }
            "native" -> {
                list.post { lab.crashNatively() }
                return
            }
            // Blocked long enough for the system to find it unresponsive once
            // it is given an input.
            "anr" -> {
                list.post { lab.block(120_000) }
                return
            }
            "block" -> list.post { lab.block() }
        }
        val finish = {
            thread {
                lab.run(scenario)
                Log.i("ArgosTestLab", "ARGOS_RESULT ${settings.getString("ARGOS_RUN")} ${lab.summary()}")
                show()
            }
        }
        // Draws many frames, one of them held for longer than a frozen frame.
        fun animate(step: Int) {
            if (step == FRAMES) {
                finish()
                return
            }
            summary.text = step.toString()
            // Held while the frame this change asks for is due.
            if (step == FRAMES / 2) lab.block(FREEZE)
            list.postDelayed({ animate(step + 1) }, 50)
        }
        list.post { if (scenario == "performance") animate(0) else finish() }
    }

    private companion object {
        const val FRAMES = 60
        const val FREEZE = 900L

        /** One client for the process, whatever happens to the activity. */
        var lab: Lab? = null
    }
}
