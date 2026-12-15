package io.github.joshsymonds.orrery.ui

import android.app.ActivityManager.TaskDescription
import androidx.activity.compose.LocalActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import io.github.joshsymonds.orrery.R

/** Name the Android window and its Recents entry for the conversation being read. */
@Composable
internal fun ConversationWindowTitle(label: String) {
    val activity = LocalActivity.current ?: return
    DisposableEffect(activity, label) {
        val original = activity.getString(R.string.app_name)
        fun show(name: String) {
            activity.title = name
            activity.setTaskDescription(TaskDescription.Builder().setLabel(name).build())
        }
        val name = if (label.isBlank()) original else "$label · $original"
        show(name)
        onDispose { if (activity.title == name) show(original) }
    }
}
