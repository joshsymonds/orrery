package io.github.joshsymonds.orrery

import android.content.Intent
import android.graphics.Color
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.ContentTransform
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.windowInsetsTopHeight
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color as ComposeColor
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.push.PushNotifier
import io.github.joshsymonds.orrery.push.PushSetup
import io.github.joshsymonds.orrery.push.ackAlertSeen
import io.github.joshsymonds.orrery.ui.AccountsScreen
import io.github.joshsymonds.orrery.ui.TreeView
import io.github.joshsymonds.orrery.ui.Destination
import io.github.joshsymonds.orrery.ui.Workspace
import io.github.joshsymonds.orrery.ui.WorkspaceBook
import io.github.joshsymonds.orrery.ui.HostsView
import io.github.joshsymonds.orrery.ui.NoticesScreen
import io.github.joshsymonds.orrery.ui.PaneListScreen
import io.github.joshsymonds.orrery.ui.LocalRecentConversations
import io.github.joshsymonds.orrery.ui.RecentConversations
import io.github.joshsymonds.orrery.ui.PaneListState
import io.github.joshsymonds.orrery.ui.PaneScreen
import io.github.joshsymonds.orrery.ui.SessionScreen
import io.github.joshsymonds.orrery.ui.SettingsScreen
import io.github.joshsymonds.orrery.ui.WelcomeScreen
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTheme
import io.github.joshsymonds.orrery.ui.theme.animationsOn
import io.github.joshsymonds.orrery.ui.theme.spec
import java.io.IOException

internal const val ROOT_CONTENT_TAG = "root-content"
internal const val TOP_BAND_TAG = "top-band"
internal const val ROOT_SURFACE_TAG = "root-surface"

/** Semantics key: the colour the app's root surface is filled with, on that surface's node. */
val RootColourKey = SemanticsPropertyKey<ComposeColor>("RootColour")

class MainActivity : ComponentActivity() {
    private var screen by mutableStateOf<Screen>(Screen.Panes)

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        when (val current = screen) {
            is Screen.Session -> outState.putString("openSession", current.id)
            is Screen.Pane -> {
                outState.putString("openPane", current.id)
                outState.putString("openHost", current.host)
            }
            else -> Unit
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
        )
        val pushSetup = PushSetup(this)
        if (savedInstanceState == null) {
            pushSetup.start()
        }
        val session = savedInstanceState?.getString("openSession")
        val pane = savedInstanceState?.getString("openPane")
        when {
            session != null -> screen = Screen.Session(session)
            pane != null -> screen = Screen.Pane(pane, savedInstanceState.getString("openHost").orEmpty())
            savedInstanceState == null -> open(intent)
        }
        val settings = ServerSettings(this)
        registerDevice(settings)
        val initialController = settings.serverUrl.removeSuffix("/")
        val initialBook = WorkspaceBook(this, initialController)
        if (savedInstanceState == null && screen == Screen.Panes && settings.hasServer) {
            screen = tabScreen(initialBook.selected)
        }
        setContent {
            OrreryTheme {
                val ground = MaterialTheme.colorScheme.background
                Surface(
                    modifier = Modifier
                        .fillMaxSize()
                        .testTag(ROOT_SURFACE_TAG)
                        .semantics { set(RootColourKey, ground) },
                    color = ground,
                ) {
                    var client by remember { mutableStateOf(OrreryClient(settings.serverUrl, device = settings.device, cacheDir = cacheDir)) }
                    val book = remember(client) {
                        if (client.controllerKey == initialController) initialBook else WorkspaceBook(this, client.controllerKey)
                    }
                    val paneListState = remember(client) { PaneListState() }
                    // With no server saved or built in, Welcome is the only page; the screen asked for (a
                    // notification's, say) shows once an address answers.
                    var hasServer by remember { mutableStateOf(settings.hasServer) }
                    // The phone's live streams, one holder per client. They run while the activity is started, once a server
                    // is set, and the screens reach them through LocalLiveStreams.
                    val live = remember(client) { LiveStreams(client, settings.device, AlertBook(this), PushNotifier(this)) }
                    val lifecycle = LocalLifecycleOwner.current.lifecycle
                    LaunchedEffect(live, lifecycle, hasServer) {
                        if (!hasServer) return@LaunchedEffect
                        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { live.run() }
                    }
                    val animated = animationsOn()
                    val recent = remember(client) { RecentConversations() }
                    CompositionLocalProvider(LocalLiveStreams provides live, LocalRecentConversations provides recent) {
                        Box(modifier = Modifier.fillMaxSize()) {
                            Box(
                                modifier = Modifier
                                    .fillMaxSize()
                                    .windowInsetsPadding(WindowInsets.safeDrawing.union(WindowInsets.ime))
                                    .testTag(ROOT_CONTENT_TAG),
                            ) {
                                // Each screen, drawn by itself. With animations on, a change of screen moves between the
                                // two; at animator scale 0 the new screen replaces the old at once and no animation runs.
                                val screenContent: @Composable (Screen) -> Unit = { current ->
                                    when (current) {
                                        Screen.Panes -> PaneListScreen(
                                            client = client,
                                            onOpenPane = { screen = paneScreen(it) },
                                            onStartedSession = { screen = Screen.Session(it) },
                                            onOpenSettings = { screen = Screen.Settings },
                                            onOpenHosts = { screen = Screen.Hosts },
                                            onOpenNotices = { screen = Screen.Notices },
                                            onOpenAccounts = { screen = Screen.Accounts },
                                            state = paneListState,
                                        )
                                        is Screen.Pane -> {
                                            BackHandler { screen = current.back }
                                            PaneScreen(
                                                paneId = current.id,
                                                host = current.host,
                                                client = client,
                                                onBack = { screen = current.back },
                                            )
                                        }
                                        is Screen.Session -> {
                                            BackHandler { screen = current.back }
                                            SessionScreen(
                                                sessionId = current.id,
                                                client = client,
                                                onBack = { screen = current.back },
                                                reason = current.reason,
                                                onSwitch = { screen = Screen.Session(it) },
                                            )
                                        }
                                        Screen.Hosts -> {
                                            BackHandler { screen = Screen.Panes }
                                            HostsView(
                                                client = client,
                                                onBack = { screen = Screen.Panes },
                                            )
                                        }
                                        Screen.Notices -> {
                                            BackHandler { screen = Screen.Panes }
                                            NoticesScreen(
                                                client = client,
                                                onBack = { screen = Screen.Panes },
                                                onOpen = { row ->
                                                    targetScreen(row.pane, row.host, row.session, back = Screen.Notices)
                                                        ?.let { screen = it }
                                                },
                                            )
                                        }
                                        Screen.Settings -> {
                                            BackHandler { screen = Screen.Panes }
                                            SettingsScreen(
                                                settings = settings,
                                                onBack = { screen = Screen.Panes },
                                                onOpenAccounts = { screen = Screen.Accounts },
                                                onSaved = {
                                                    client = OrreryClient(settings.serverUrl, device = settings.device, cacheDir = cacheDir)
                                                    screen = Screen.Panes
                                                },
                                                startPushSetup = pushSetup::start,
                                            )
                                        }
                                        Screen.Accounts -> {
                                            BackHandler { screen = Screen.Settings }
                                            AccountsScreen(
                                                client = client,
                                                onBack = { screen = Screen.Settings },
                                            )
                                        }
                                    }
                                }
                                if (!hasServer) {
                                    WelcomeScreen(
                                        onConnected = {
                                            client = OrreryClient(settings.serverUrl, device = settings.device, cacheDir = cacheDir)
                                            hasServer = true
                                        },
                                        settings = settings,
                                        startPushSetup = pushSetup::start,
                                    )
                                } else if (screen == Screen.Panes || screen is Screen.Pane || screen is Screen.Session) {
                                val current = screen
                                val target = when (current) {
                                    is Screen.Session -> Destination(current.id)
                                    is Screen.Pane -> Destination(current.id, current.host)
                                    else -> null
                                }
                                Workspace(book, client, paneListState, target, navigate = { next ->
                                    if (next == null) {
                                        paneListState.view = TreeView.INBOX
                                        paneListState.search = null
                                    }
                                    screen = tabScreen(next)
                                }, accounts = { screen = Screen.Accounts }) { screenContent(current) }
                            } else if (animated) {
                                    AnimatedContent(
                                        targetState = screen,
                                        modifier = Modifier.fillMaxSize(),
                                        transitionSpec = {
                                            moveBetween(deeper = targetState.depth >= initialState.depth)
                                        },
                                    ) { screenContent(it) }
                                } else {
                                    screenContent(screen)
                                }
                            }
                            // A solid band over the status bar's inset, drawn last so nothing that
                            // scrolls or slides up from the content shows behind the clock and battery.
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .windowInsetsTopHeight(WindowInsets.safeDrawing)
                                    .background(MaterialTheme.colorScheme.background)
                                    .testTag(TOP_BAND_TAG),
                            )
                        }
                    }
                }
            }
        }
    }

    private fun tabScreen(target: Destination?): Screen = when {
        target == null -> Screen.Panes
        target.host == null -> Screen.Session(target.id)
        else -> Screen.Pane(target.id, target.host)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        open(intent)
    }

    /**
     * Registers this phone as a device with the server it talks to, with the push endpoint it holds, or none. Every start
     * does it, on its own thread. A failed Register shows nothing and changes nothing drawn.
     */
    private fun registerDevice(settings: ServerSettings) {
        BackgroundWork.run("device registration") {
            try {
                OrreryClient(settings.serverUrl, device = settings.device).registerDevice(settings.device.push)
            } catch (e: IOException) {
                // Shows nothing: the next call the server refuses as unregistered registers the device again.
            }
        }
    }

    /** Opens the screen a notice's [intent] names. An intent that names nothing leaves the screen as it is. */
    private fun open(intent: Intent) {
        val alert = intent.getStringExtra(PushNotifier.EXTRA_ALERT_ID).orEmpty()
        if (alert.isNotEmpty()) {
            PushNotifier(this).cancelAlert(alert)
            val app = applicationContext
            BackgroundWork.run("alert seen") { ackAlertSeen(app, alert) }
        }
        openExtra(intent)?.let { screen = it }
    }

    /** The screen a notice's intent opens: its pane or its headless session. */
    private fun openExtra(intent: Intent): Screen? = targetScreen(
        pane = intent.getStringExtra(PushNotifier.EXTRA_PANE).orEmpty(),
        host = intent.getStringExtra(PushNotifier.EXTRA_HOST).orEmpty(),
        session = intent.getStringExtra(PushNotifier.EXTRA_SESSION).orEmpty(),
    )

    /**
     * The screen a notice's target opens: the pane on [host], else the headless session, each of them empty when the
     * notice does not name it, and null when it names neither. [back] is where the opened screen returns to.
     */
    private fun targetScreen(pane: String, host: String, session: String, back: Screen = Screen.Panes): Screen? =
        when {
            pane.isNotEmpty() -> Screen.Pane(pane, host, back)
            session.isNotEmpty() -> Screen.Session(session, back = back)
            else -> null
        }

    /** The screen a conversation's pane opens: its session screen when headless, else its pane screen. */
    private fun paneScreen(pane: Pane): Screen =
        if (pane.headless) Screen.Session(pane.id, reason = pane.summary) else Screen.Pane(pane.id, pane.host)

    /**
     * The move between two screens. A deeper screen enters from the right and the one it covers leaves to the left, on
     * [Move.DRILL]; coming back is the mirror, on [Move.LEAVE]. It is used only while animations are on.
     */
    private fun moveBetween(deeper: Boolean): ContentTransform {
        val move = if (deeper) Move.DRILL else Move.LEAVE
        val side = if (deeper) 1 else -1
        val enter = slideInHorizontally(move.spec(true)) { side * it / 4 } + fadeIn(move.spec(true))
        val exit = slideOutHorizontally(move.spec(true)) { -side * it / 4 } + fadeOut(move.spec(true))
        return enter togetherWith exit
    }

    /**
     * How deep a screen sits: the home list is 0; the hosts, the notices or the settings is 1; the accounts and routes
     * page is 2; a pane or a session is one deeper than the screen it opened from.
     */
    private val Screen.depth: Int
        get() = when (this) {
            Screen.Panes -> 0
            Screen.Hosts, Screen.Notices, Screen.Settings -> 1
            is Screen.Pane -> back.depth + 1
            is Screen.Session -> back.depth + 1
            Screen.Accounts -> 2
        }

    private sealed interface Screen {
        data object Panes : Screen
        data object Settings : Screen
        /** The accounts and routes page, reached from Settings' first row: back returns to Settings. */
        data object Accounts : Screen
        /** The hosts view, reached from the Hosts action on the home list: back returns to the home list. */
        data object Hosts : Screen
        /** The notice history, reached from the bell on the home list: back returns to the home list. */
        data object Notices : Screen
        /**
         * A conversation's pane, the pane [id] on [host], reached from the home tree or a notice: back returns to [back].
         * Pane ids repeat across hosts, so the host names which pane it is; an empty host, as a notice of the
         * controller's own pane gives, takes the pane listed first with [id].
         */
        data class Pane(val id: String, val host: String, val back: Screen = Panes) : Screen

        /** A headless conversation, reached like [Pane]: back returns to [back]. */
        data class Session(val id: String, val reason: String = "", val back: Screen = Panes) : Screen
    }
}
