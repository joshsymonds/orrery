package io.github.joshsymonds.orrery.magnum.conversation

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag

/** The conversation's entry point: a placeholder until the conversation's epic draws a conversation. */
@Composable
fun ConversationEntry() {
    Text("Magnum conversation", modifier = Modifier.testTag("magnum-conversation"))
}
