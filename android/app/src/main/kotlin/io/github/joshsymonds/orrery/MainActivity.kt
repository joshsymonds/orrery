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
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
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
import io.github.joshsymonds.orrery.api.DesignKey
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.StepRow
import io.github.joshsymonds.orrery.push.PushNotifier
import io.github.joshsymonds.orrery.push.PushSetup
import io.github.joshsymonds.orrery.push.ackAlertSeen
import io.github.joshsymonds.orrery.ui.AccountsScreen
import io.github.joshsymonds.orrery.ui.TreeView
import io.github.joshsymonds.orrery.ui.Destination
import io.github.joshsymonds.orrery.ui.Workspace
import io.github.joshsymonds.orrery.ui.WorkspaceBook
import io.github.joshsymonds.orrery.ui.AskedQuestion
import io.github.joshsymonds.orrery.ui.ContractScreen
import io.github.joshsymonds.orrery.ui.DesignLanding
import io.github.joshsymonds.orrery.ui.DesignScreen
import io.github.joshsymonds.orrery.ui.designLandingOf
import io.github.joshsymonds.orrery.ui.inboxTitleOf
import io.github.joshsymonds.orrery.ui.EpicOpening
import io.github.joshsymonds.orrery.ui.EpicScreen
import io.github.joshsymonds.orrery.ui.HostsView
import io.github.joshsymonds.orrery.ui.NoticesScreen
import io.github.joshsymonds.orrery.ui.PaneListScreen
import io.github.joshsymonds.orrery.ui.LocalRecentConversations
import io.github.joshsymonds.orrery.ui.RecentConversations
import io.github.joshsymonds.orrery.ui.PaneListState
import io.github.joshsymonds.orrery.ui.PaneScreen
import io.github.joshsymonds.orrery.ui.Phase as TaskPhase
import io.github.joshsymonds.orrery.ui.PhaseOutputScreen
import io.github.joshsymonds.orrery.ui.PickerPanel
import io.github.joshsymonds.orrery.ui.RowAbout
import io.github.joshsymonds.orrery.ui.PoolsScreen
import io.github.joshsymonds.orrery.ui.ProjectPageScreen
import io.github.joshsymonds.orrery.ui.SessionScreen
import io.github.joshsymonds.orrery.ui.SettingsScreen
import io.github.joshsymonds.orrery.ui.SheetSubject
import io.github.joshsymonds.orrery.ui.StepMode
import io.github.joshsymonds.orrery.ui.WelcomeScreen
import io.github.joshsymonds.orrery.ui.readTree
import io.github.joshsymonds.orrery.ui.steererOf
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTheme
import io.github.joshsymonds.orrery.ui.theme.animationsOn
import io.github.joshsymonds.orrery.ui.theme.spec
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.IOException

internal const val ROOT_CONTENT_TAG = "root-content"
internal const val TOP_BAND_TAG = "top-band"
internal const val ROOT_SURFACE_TAG = "root-surface"

/** Semantics key: the colour the app's root surface is filled with, on that surface's node. */
val RootColourKey = SemanticsPropertyKey<ComposeColor>("RootColour")

class MainActivity : ComponentActivity() {
    private var screen by mutableStateOf<Screen>(Screen.Panes)

    // Each epic's list state, by epic id, kept here rather than in the epic's screen so a visit to its contract leaves
    // the list where it was.
    private val epicListStates = mutableMapOf<String, LazyListState>()

    // The About a contract's row set, with the conversation screen it returns to. The screen shows it while it is the
    // one open, and a send or Not about this clears it.
    private var conversationAbout by mutableStateOf<ConversationAbout?>(null)

    // The design notice a notification's tap asked to open, until the tree it lands against is read; null when none waits.
    private var designOpening by mutableStateOf<DesignOpening?>(null)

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
        if (savedInstanceState == null && screen == Screen.Panes && designOpening == null && settings.hasServer) {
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
                    // A design notice's tap lands where its row on the notices page lands, against the tree read now,
                    // once a server answers.
                    val opening = designOpening
                    LaunchedEffect(opening, client, hasServer) {
                        if (opening == null || !hasServer) return@LaunchedEffect
                        val tree = readTree(client, held = null)
                        screen = landingScreen(designLandingOf(opening.key, opening.state, tree), back = Screen.Panes)
                        designOpening = null
                    }
                    val scope = rememberCoroutineScope()
                    // Opens the conversation that steers an epic once a steering settles on it.
                    val openSteerer: (String) -> Unit = { id -> scope.launch { screen = steererScreen(client, id) } }
                    // The listed conversation an epic's steering names. The screen that draws it reads it off the main
                    // thread.
                    val listedSteerer: (String) -> Pane? = remember(client) {
                        { id -> steererOf(client.panes() + client.headless(), id) }
                    }
                    // The directory a project page's New session here opens the picker on, null while it is closed.
                    var pickerDir by remember { mutableStateOf<String?>(null) }
                    // The host that directory is on, which the picker opens on; null reads as the serving host.
                    var pickerHost by remember { mutableStateOf<String?>(null) }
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
                                            onOpenEpic = { screen = Screen.Epic(it) },
                                            onOpenProject = { screen = Screen.Project(it) },
                                            onOpenContract = { id -> screen = Screen.Contract(id, back = Screen.Panes) },
                                            onOpenSheet = { pane, subject -> screen = paneScreen(pane, sheet = subject) },
                                            onOpenDesign = { id -> screen = Screen.Design(id, back = Screen.Panes) },
                                            onOpenSettings = { screen = Screen.Settings },
                                            onOpenHosts = { screen = Screen.Hosts },
                                            onOpenPools = { screen = Screen.Pools },
                                            onOpenNotices = { screen = Screen.Notices },
                                            onOpenAccounts = { screen = Screen.Accounts },
                                            state = paneListState,
                                        )
                                        is Screen.Project -> {
                                            BackHandler { screen = Screen.Panes }
                                            ProjectPageScreen(
                                                client = client,
                                                projectKey = current.key,
                                                state = paneListState,
                                                onOpenPane = { screen = paneScreen(it, back = current) },
                                                onOpenEpic = { screen = Screen.Epic(it, back = current) },
                                                onNewHere = { host, dir ->
                                                    pickerHost = host
                                                    pickerDir = dir
                                                },
                                                onBack = { screen = Screen.Panes },
                                                onOpenContract = { id -> screen = Screen.Contract(id, back = current) },
                                                onOpenSheet = { pane, subject ->
                                                    screen = paneScreen(pane, back = current, sheet = subject)
                                                },
                                                onOpenDesign = { id -> screen = Screen.Design(id, back = current) },
                                            )
                                        }
                                        is Screen.Design -> {
                                            BackHandler { screen = current.back }
                                            DesignScreen(
                                                client = client,
                                                designId = current.id,
                                                onBack = { screen = current.back },
                                                onOpenContract = { id -> screen = Screen.Contract(id, back = current) },
                                                onOpenRow = { id, row -> screen = Screen.Contract(id, back = current, row = row) },
                                            )
                                        }
                                        is Screen.Epic -> {
                                            BackHandler { screen = current.back }
                                            EpicScreen(
                                                client = client,
                                                epicId = current.id,
                                                onBack = { screen = current.back },
                                                onOpenStep = {
                                                    screen = Screen.Step(
                                                        it.id,
                                                        held = it.held,
                                                        back = current,
                                                        label = it.task.ifEmpty { it.agent },
                                                        doing = it.doing,
                                                        epic = current.id,
                                                        task = it.task,
                                                        host = it.host,
                                                    )
                                                },
                                                onOpenContract = {
                                                    screen = Screen.Contract(current.id, back = current.copy(open = null))
                                                },
                                                onOpenPhase = { task, phase ->
                                                    screen = Screen.Phase(
                                                        current.id,
                                                        task,
                                                        phase,
                                                        back = current.copy(open = null),
                                                    )
                                                },
                                                onTalk = openSteerer,
                                                listedSteerer = listedSteerer,
                                                onSteered = openSteerer,
                                                listState = epicListStates.getOrPut(current.id) { LazyListState() },
                                                openAt = current.open,
                                            )
                                        }
                                        is Screen.Phase -> {
                                            BackHandler { screen = current.back }
                                            PhaseOutputScreen(
                                                client = client,
                                                epicId = current.epicId,
                                                epic = current.epicId.substringAfterLast('/'),
                                                task = current.task,
                                                onOpenEpic = { screen = current.back },
                                                onOpenTask = { task, phase ->
                                                    screen = Screen.Phase(current.epicId, task, phase, back = current.back)
                                                },
                                                onOpenSession = {
                                                    screen = Screen.Step(
                                                        it.id,
                                                        held = it.held,
                                                        back = current,
                                                        label = it.task.ifEmpty { it.agent },
                                                        doing = it.doing,
                                                        epic = current.epicId,
                                                        task = it.task,
                                                        host = it.host,
                                                    )
                                                },
                                            )
                                        }
                                        is Screen.Contract -> {
                                            BackHandler { screen = current.back }
                                            ContractScreen(
                                                client = client,
                                                epicId = current.epicId,
                                                onBack = { screen = current.back },
                                                onHome = { screen = Screen.Panes },
                                                live = current.live,
                                                onAbout = if (current.live) {
                                                    { about: RowAbout ->
                                                        conversationAbout = ConversationAbout(current.talk, about)
                                                        screen = current.talk
                                                    }
                                                } else {
                                                    null
                                                },
                                                onTalk = if (current.live) { { screen = current.talk } } else null,
                                                onOpenEpic = { id -> screen = Screen.Epic(id, back = current) },
                                                onOpenContract = { id ->
                                                    screen = current.copy(epicId = id, row = null)
                                                },
                                                onOpenWriter = openSteerer,
                                                onOpenDesign = { id -> screen = Screen.Design(id, back = current) },
                                                writerOf = { id -> listedSteerer(id)?.let(::inboxTitleOf) },
                                                row = current.row,
                                            )
                                        }
                                        is Screen.Step -> {
                                            BackHandler { screen = current.back }
                                            SessionScreen(
                                                sessionId = current.id,
                                                client = client,
                                                onBack = { screen = current.back },
                                                step = StepMode(
                                                    held = current.held,
                                                    label = current.label,
                                                    doing = current.doing,
                                                    epic = current.epic,
                                                    task = current.task,
                                                    host = current.host,
                                                ),
                                                onOpenEpic = { screen = Screen.Epic(it) },
                                                onOpenTask = { task, phase ->
                                                    screen = Screen.Phase(current.epic, task, phase, back = Screen.Epic(current.epic))
                                                },
                                                about = aboutOf(current),
                                                onClearAbout = { conversationAbout = null },
                                                onOpenContract = { id, live ->
                                                    screen = Screen.Contract(id, back = current, live = live)
                                                },
                                                onSteered = openSteerer,
                                                onAbout = { about -> conversationAbout = ConversationAbout(current, about) },
                                                onOpenStep = { epic, step -> screen = stepScreenOf(epic, step, back = current) },
                                                onOpenPhase = { epic, task, phase ->
                                                    screen = Screen.Phase(epic, task, phase, back = current)
                                                },
                                                listedSteerer = listedSteerer,
                                            )
                                        }
                                        is Screen.Pane -> {
                                            BackHandler { screen = current.back }
                                            PaneScreen(
                                                paneId = current.id,
                                                host = current.host,
                                                client = client,
                                                onBack = { screen = current.back },
                                                onOpenEpic = { screen = Screen.Epic(it) },
                                                about = aboutOf(current),
                                                onClearAbout = { conversationAbout = null },
                                                onOpenContract = { id, live ->
                                                    screen = Screen.Contract(id, back = current, live = live)
                                                },
                                                onAbout = { about -> conversationAbout = ConversationAbout(current, about) },
                                                onOpenStep = { epic, step -> screen = stepScreenOf(epic, step, back = current) },
                                                onOpenPhase = { epic, task, phase ->
                                                    screen = Screen.Phase(epic, task, phase, back = current)
                                                },
                                                listedSteerer = listedSteerer,
                                                onSteered = openSteerer,
                                                openSheet = current.sheet,
                                                openAsked = current.asked,
                                            )
                                        }
                                        is Screen.Session -> {
                                            BackHandler { screen = current.back }
                                            SessionScreen(
                                                sessionId = current.id,
                                                client = client,
                                                onBack = { screen = current.back },
                                                reason = current.reason,
                                                onOpenEpic = { screen = Screen.Epic(it) },
                                                about = aboutOf(current),
                                                onClearAbout = { conversationAbout = null },
                                                onOpenContract = { id, live ->
                                                    screen = Screen.Contract(id, back = current, live = live)
                                                },
                                                onSteered = openSteerer,
                                                onAbout = { about -> conversationAbout = ConversationAbout(current, about) },
                                                onOpenStep = { epic, step -> screen = stepScreenOf(epic, step, back = current) },
                                                onOpenPhase = { epic, task, phase ->
                                                    screen = Screen.Phase(epic, task, phase, back = current)
                                                },
                                                listedSteerer = listedSteerer,
                                                openSheet = current.sheet,
                                                openAsked = current.asked,
                                            )
                                        }
                                        Screen.Hosts -> {
                                            BackHandler { screen = Screen.Panes }
                                            HostsView(
                                                client = client,
                                                onBack = { screen = Screen.Panes },
                                            )
                                        }
                                        Screen.Pools -> {
                                            BackHandler { screen = Screen.Panes }
                                            PoolsScreen(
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
                                                    targetScreen(
                                                        row.pane,
                                                        row.host,
                                                        row.session,
                                                        row.epic,
                                                        row.blockKind,
                                                        back = Screen.Notices,
                                                    )?.let { screen = it }
                                                },
                                                onOpenDesign = { landing -> screen = landingScreen(landing, back = Screen.Notices) },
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
                            pickerDir?.let { dir ->
                                PickerPanel(
                                    client = client,
                                    onStarted = { sessionId ->
                                        pickerDir = null
                                        pickerHost = null
                                        screen = Screen.Session(sessionId)
                                    },
                                    onClose = {
                                        pickerDir = null
                                        pickerHost = null
                                    },
                                    startIn = dir,
                                    startHost = pickerHost,
                                )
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

    /**
     * Opens what a notice's [intent] names: a design's notice once the tree it lands against is read, else the screen
     * [openExtra] gives at once. An intent that names nothing leaves the screen as it is.
     */
    private fun open(intent: Intent) {
        val alert = intent.getStringExtra(PushNotifier.EXTRA_ALERT_ID).orEmpty()
        if (alert.isNotEmpty()) {
            PushNotifier(this).cancelAlert(alert)
            val app = applicationContext
            BackgroundWork.run("alert seen") { ackAlertSeen(app, alert) }
        }
        val design = intent.getStringExtra(PushNotifier.EXTRA_DESIGN).orEmpty()
        if (design.isEmpty()) {
            openExtra(intent)?.let { screen = it }
            return
        }
        designOpening = DesignOpening(
            DesignKey(
                design = design,
                epic = intent.getStringExtra(PushNotifier.EXTRA_DESIGN_EPIC).orEmpty(),
                contract = intent.getStringExtra(PushNotifier.EXTRA_DESIGN_CONTRACT).orEmpty(),
                question = intent.getStringExtra(PushNotifier.EXTRA_DESIGN_QUESTION).orEmpty(),
                step = intent.getStringExtra(PushNotifier.EXTRA_DESIGN_STEP).orEmpty(),
            ),
            state = intent.getStringExtra(PushNotifier.EXTRA_STATE).orEmpty(),
        )
    }

    /** The screen a notice's intent opens: its pane, its headless session, or its epic at the block it is about. */
    private fun openExtra(intent: Intent): Screen? = targetScreen(
        pane = intent.getStringExtra(PushNotifier.EXTRA_PANE).orEmpty(),
        host = intent.getStringExtra(PushNotifier.EXTRA_HOST).orEmpty(),
        session = intent.getStringExtra(PushNotifier.EXTRA_SESSION).orEmpty(),
        epic = intent.getStringExtra(PushNotifier.EXTRA_EPIC).orEmpty(),
        block = intent.getStringExtra(PushNotifier.EXTRA_BLOCK).orEmpty(),
    )

    /**
     * The screen a notice's target opens: the pane on [host], else the headless session, else the epic at [block], each
     * of them empty when the notice does not name it. [back] is where the opened screen returns to; null keeps each screen's own,
     * which is the home list, or the epic for a contract.
     */
    private fun targetScreen(
        pane: String,
        host: String,
        session: String,
        epic: String,
        block: String,
        back: Screen? = null,
    ): Screen? =
        when {
            pane.isNotEmpty() -> Screen.Pane(pane, host, back ?: Screen.Panes)
            session.isNotEmpty() -> Screen.Session(session, back = back ?: Screen.Panes)
            epic.isNotEmpty() -> epicScreenOf(epic, block, back)
            else -> null
        }

    /**
     * The screen a notice opens its epic at: the contract for a contract block, the epic's now section for a question
     * or a release step, and its top when there is no block. [back] is as in [targetScreen].
     */
    private fun epicScreenOf(epicId: String, block: String, back: Screen?): Screen = when (block) {
        "contract" -> Screen.Contract(epicId, back = back ?: Screen.Epic(epicId))
        "question", "release_step" -> Screen.Epic(epicId, EpicOpening("now"), back ?: Screen.Panes)
        else -> Screen.Epic(epicId, back = back ?: Screen.Panes)
    }

    /**
     * The screen an epic's steering session opens: the tmux pane whose orrery id is [id], else the headless session [id].
     * The pane list is read off the main thread; a list that does not read opens the session, as an id that no pane has
     * does.
     */
    private suspend fun steererScreen(client: OrreryClient, id: String): Screen {
        val pane = try {
            withContext(Dispatchers.IO) { client.panes().firstOrNull { it.orreryId == id } }
        } catch (error: IOException) {
            null
        }
        return if (pane == null) Screen.Session(id) else Screen.Pane(pane.id, pane.host)
    }

    /**
     * The screen a conversation's pane opens: its session screen when headless, else its pane screen, returning to
     * [back], with [sheet] as its phone sheet when one is given, or brought to where the Director [asked] a question.
     */
    private fun paneScreen(
        pane: Pane,
        back: Screen = Screen.Panes,
        sheet: SheetSubject? = null,
        asked: AskedQuestion? = null,
    ): Screen =
        if (pane.headless) {
            Screen.Session(pane.id, reason = pane.summary, back = back, sheet = sheet, asked = asked)
        } else {
            Screen.Pane(pane.id, pane.host, back = back, sheet = sheet, asked = asked)
        }

    /** The screen a design notice's [landing] opens, returning to [back]: its conversation as the landing says, or the design. */
    private fun landingScreen(landing: DesignLanding, back: Screen): Screen = when (landing) {
        is DesignLanding.Conversation -> paneScreen(landing.pane, back, landing.sheet, landing.asked)
        is DesignLanding.Design -> Screen.Design(landing.id, back)
    }

    /** The screen a step's session opens from its [epic] at [step], returning to [back]. */
    private fun stepScreenOf(epic: String, step: StepRow, back: Screen): Screen = Screen.Step(
        step.id,
        held = step.held,
        back = back,
        label = step.task.ifEmpty { step.agent },
        doing = step.doing,
        epic = epic,
        task = step.task,
        host = step.host,
    )

    /** The About set on [conversation], the screen a contract's row returned to, or null. */
    private fun aboutOf(conversation: Screen): RowAbout? = conversationAbout?.takeIf { it.screen == conversation }?.about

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
     * How deep a screen sits: the home list is 0; a project's page, the hosts, the pools, the notices or the settings is
     * 1; an epic's contract, a task's phase output or the accounts and routes page is 2; a pane, a session, an epic or a
     * step's session is one deeper than the screen it opened from.
     */
    private val Screen.depth: Int
        get() = when (this) {
            Screen.Panes -> 0
            Screen.Hosts, Screen.Pools, Screen.Notices, Screen.Settings, is Screen.Project -> 1
            is Screen.Pane -> back.depth + 1
            is Screen.Session -> back.depth + 1
            is Screen.Epic -> back.depth + 1
            is Screen.Design -> back.depth + 1
            is Screen.Contract, is Screen.Phase, Screen.Accounts -> 2
            is Screen.Step -> back.depth + 1
        }

    /** A row's About, and the conversation screen it was set on, which the About returns to. */
    private data class ConversationAbout(val screen: Screen, val about: RowAbout)

    /** A design notice a notification's tap opens: its design [key] and its [state], which say where it lands. */
    private data class DesignOpening(val key: DesignKey, val state: String)

    private sealed interface Screen {
        data object Panes : Screen
        data object Settings : Screen
        /** The accounts and routes page, reached from Settings' first row: back returns to Settings. */
        data object Accounts : Screen
        data object Pools : Screen
        /** The hosts view, reached from the Hosts action on the home list: back returns to the home list. */
        data object Hosts : Screen
        /** The notice history, reached from the bell on the home list: back returns to the home list. */
        data object Notices : Screen
        /**
         * A conversation's pane, the pane [id] on [host], reached from the home tree or a project's page: back returns
         * to [back]. Pane ids repeat across hosts, so the host names which pane it is; an empty host, as a notice of the
         * controller's own pane gives, takes the pane listed first with [id]. [sheet] is the phone sheet it opens on, as
         * a press on a thing the conversation works opens it; null opens its chat. [asked] is the question a design's
         * notice brings the chat to, where the Director asked it; null opens it at its newest line.
         */
        data class Pane(
            val id: String,
            val host: String,
            val back: Screen = Panes,
            val sheet: SheetSubject? = null,
            val asked: AskedQuestion? = null,
        ) : Screen

        /** A headless conversation, reached like [Pane]: back returns to [back], and [sheet] and [asked] are as [Pane]'s. */
        data class Session(
            val id: String,
            val reason: String = "",
            val back: Screen = Panes,
            val sheet: SheetSubject? = null,
            val asked: AskedQuestion? = null,
        ) : Screen

        /**
         * A design's own page, for a design the home tree or a project's page draws with no conversation that works it:
         * back returns to [back].
         */
        data class Design(val id: String, val back: Screen) : Screen

        /** One project of the home tree as its page, reached from its name there: back returns to the tree. */
        data class Project(val key: String) : Screen
        /**
         * An epic, at its top or, when [open] is set, at that section. Back returns to [back], which is the home tree
         * unless a project's page opened it.
         */
        data class Epic(val id: String, val open: EpicOpening? = null, val back: Screen = Panes) : Screen

        /**
         * A contract, reached from its epic's summary, a notice's contract block, a conversation's work link or
         * transcript line, or a contract row in the inbox tree: back returns to [back], which is the epic unless a
         * conversation or the inbox opened it. [live] is whether the contract's row controls and its actions are on, which
         * a conversation sets while it is not stopped or failed. [talk] is the conversation screen that a row's control or
         * Talk about it opens with its About set, which is [back] when a conversation opened it. [row] is the row it opens
         * at, as a research report's Became link on a design's page names it; null opens it at its top.
         */
        data class Contract(
            val epicId: String,
            val back: Screen = Epic(epicId),
            val live: Boolean = false,
            val talk: Screen = back,
            val row: String? = null,
        ) : Screen

        /** A task's phase output, reached from its epic: back returns to [back], the epic, and [phase] is open. */
        data class Phase(val epicId: String, val task: String, val phase: TaskPhase, val back: Screen) : Screen

        /**
         * A step's session, reached from its epic or from a task's phase output: back returns to [back]. [held] is the
         * step's held state when it was opened, and [label] and [doing] name the step and say what it is doing in its
         * dock. [epic] and [task] are the step's epic and task, whose record the session's band and crumbs read.
         * [host] is the step's host, which its title row names; empty reads as the serving host.
         */
        data class Step(
            val id: String,
            val held: Boolean,
            val back: Screen,
            val label: String,
            val doing: String,
            val epic: String,
            val task: String,
            val host: String,
        ) : Screen
    }
}
