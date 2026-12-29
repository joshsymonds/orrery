package io.github.joshsymonds.orrery.push

import io.github.joshsymonds.vada.push.VadaAlertSeenReceiver
import io.github.joshsymonds.vada.push.VadaPushService
import io.github.joshsymonds.vada.push.VadaReplyReceiver

// Preserve the component names held by UnifiedPush and outstanding notification intents.
class OrreryPushService : VadaPushService()
class ReplyReceiver : VadaReplyReceiver()
class AlertSeenReceiver : VadaAlertSeenReceiver()
