import java.nio.channels.FileChannel
import java.nio.file.StandardOpenOption
import org.gradle.api.services.BuildService
import org.gradle.api.services.BuildServiceParameters

pluginManagement {
    repositories {
        google()
        mavenCentral()
    }
}

// The builds of this project that share a Gradle home take turns. One Android build takes every core it is given and
// several gigabytes, so the gates, evidence captures and node checks that run Gradle on one host at once would take the
// host down between them. Every entry builds through these settings, so each one takes the lock: `just android-test`,
// `just android-install`, scripts/gate-remote.sh's Android gate and a capture that runs gradle itself. A commit older
// than this lock carries none of its own and builds without it.
//
// OrreryBuildLock holds an exclusive lock on orrery-build.lock in the Gradle home from when these settings are read until
// the build ends, when Gradle closes the service, or its process ends, when the kernel lets the lock go; a build that
// finds it held says so and waits. A daemon runs many builds, so the lock and the orrery.buildLock property go with each
// build, not with the process. A nested build in the same process (buildSrc, an included build), or a build under a
// Gradle home that still runs an older orreryd's init.d/orrery-build-lock.gradle, finds orrery.buildLock set and takes
// nothing. The configuration cache is off for this project; were it on, a build that reused it would not read these
// settings and would take no lock.
abstract class OrreryBuildLock : BuildService<OrreryBuildLock.Params>, AutoCloseable {
    interface Params : BuildServiceParameters {
        val file: Property<File>
    }

    private val channel: FileChannel =
        FileChannel.open(parameters.file.get().toPath(), StandardOpenOption.CREATE, StandardOpenOption.WRITE)

    init {
        if (channel.tryLock() == null) {
            Logging.getLogger(OrreryBuildLock::class.java)
                .warn("orrery: waiting for another Gradle build on this host (${parameters.file.get()})")
            channel.lock()
        }
        System.setProperty("orrery.buildLock", "held")
    }

    override fun close() {
        System.clearProperty("orrery.buildLock")
        channel.close()
    }
}

if (System.getProperty("orrery.buildLock") == null) {
    gradle.sharedServices.registerIfAbsent("orreryBuildLock", OrreryBuildLock::class) {
        parameters.file.set(File(gradle.gradleUserHomeDir, "orrery-build.lock"))
    }.get()
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "orrery-android"
include(":app")
