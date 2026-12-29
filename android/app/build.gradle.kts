import java.time.Duration

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "io.github.joshsymonds.orrery"
    compileSdk {
        version = release(37) {
            minorApiLevel = 0
        }
    }
    buildToolsVersion = "36.0.0"

    defaultConfig {
        applicationId = "io.github.joshsymonds.orrery"
        minSdk = 34
        targetSdk = 36
        versionCode = 1
        // Settings shows the newest tag passed by `just android-install`, or dev when unset.
        versionName = providers.gradleProperty("vada.version")
            .orElse(providers.gradleProperty("orrery.version")).orElse("dev").get().trim()
        // A fresh install asks for the server unless built with `-Pvada.defaultServer=https://host:8490`.
        val defaultServer = providers.gradleProperty("vada.defaultServer")
            .orElse(providers.gradleProperty("orrery.defaultServer")).orElse("").get().trim()
        buildConfigField("String", "DEFAULT_SERVER_URL", javaString(defaultServer))
    }

    sourceSets.getByName("main").assets {
        directories.add("../../web/diagram")
        val mermaid = providers.environmentVariable("VADA_MERMAID")
            .orElse(providers.environmentVariable("ORRERY_MERMAID"))
        directories.add(mermaid.get())
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    testOptions {
        unitTests.isIncludeAndroidResources = true
    }

    lint {
        // A lint error fails `gradle lintDebug`, in CI and locally. Warnings
        // do not fail the build but are printed, so they stay visible instead
        // of hiding in an HTML report nobody opens.
        abortOnError = true
        warningsAsErrors = false
        textReport = true
        htmlReport = false
    }
}

/** [value] as a Java string literal, for a BuildConfig field. */
fun javaString(value: String): String = "\"" + value.replace("\\", "\\\\").replace("\"", "\\\"") + "\""

// Debug builds only: no release variant exists, so no unsigned or signed
// release APK can be produced from this tree.
androidComponents {
    beforeVariants(selector().withBuildType("release")) { variant ->
        variant.enable = false
    }
}

dependencies {
    implementation("androidx.activity:activity-compose:1.10.1")
    implementation("com.connectrpc:connect-kotlin-okhttp:0.10.0")
    implementation("com.connectrpc:connect-kotlin-google-javalite-ext:0.10.0")
    implementation("com.google.protobuf:protobuf-javalite:4.36.2")
    implementation("com.squareup.okhttp3:okhttp:5.5.0")
    implementation(platform("androidx.compose:compose-bom:2025.04.01"))
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui")
    implementation("org.unifiedpush.android:connector:3.0.10") {
        // The connector's Tink pulls protobuf-java, which clashes with
        // protobuf-javalite. tink-android is Tink built for protobuf-lite.
        exclude(group = "com.google.crypto.tink", module = "tink")
    }
    implementation("com.google.crypto.tink:tink-android:1.17.0")

    testImplementation(platform("androidx.compose:compose-bom:2025.04.01"))
    testImplementation("androidx.compose.ui:ui-test-junit4")
    testImplementation("androidx.test:core:1.6.1")
    testImplementation("androidx.test.espresso:espresso-idling-resource:3.6.1")
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
    testImplementation("org.robolectric:robolectric:4.14.1")

    debugImplementation(platform("androidx.compose:compose-bom:2025.04.01"))
    debugImplementation("androidx.compose.ui:ui-test-manifest")
}

tasks.withType<org.jetbrains.kotlin.gradle.tasks.KotlinCompile>().configureEach {
    if (name.contains("UnitTest")) {
        compilerOptions.noJdk.set(false)
        compilerOptions.freeCompilerArgs.add("-Xadd-modules=jdk.httpserver")
    }
}

// The committed usage replay. The JVM tests read it from this path, which the build hands them as a system property; an
// input, so a changed fixture reruns the tests.
val usageReplay = file("../../testdata/usage/replay.json")

tasks.withType<org.gradle.api.tasks.testing.Test>().configureEach {
    // Partition Gradle's normal class discovery without assuming a naming convention.
    // Keep nested classes and their enclosing test on the same runner.
    val testShard = providers.gradleProperty("vada.testShard").orElse(providers.gradleProperty("orrery.testShard"))
    testShard.orNull?.let { shard ->
        val (index, count) = shard.split('/').map(String::toInt)
        require(index in 0 until count) { "Invalid test shard $shard" }
        include { file ->
            val path = file.relativePath.pathString.substringBefore('$').removeSuffix(".class")
            file.isDirectory || Math.floorMod(path.hashCode(), count) == index
        }
    }
    // Robolectric fetches the instrumented Android image outside Gradle.
    val repository = providers.environmentVariable("VADA_ROBOLECTRIC_REPOSITORY")
        .orElse(providers.environmentVariable("ORRERY_ROBOLECTRIC_REPOSITORY"))
    repository.orNull?.let { mirror ->
        systemProperty("robolectric.dependency.repo.url", mirror)
    }
    jvmArgs("--add-modules", "jdk.httpserver")
    inputs.file(usageReplay)
    systemProperty("vada.usageReplay", usageReplay.absolutePath)
    // Test classes run in parallel JVMs, half the cores and at most four; each JVM starts its own
    // Robolectric sandbox. Four 1 GB forks fit beside Gradle on a 16 GB CI runner. 1 GB is twice
    // Gradle's 512 MB default test heap.
    maxParallelForks = (Runtime.getRuntime().availableProcessors() / 2).coerceIn(1, 4)
    maxHeapSize = "1g"
    // The tests' waits fail as soon as nothing is in flight (test Quiescence), never on a wall clock; this only stops a
    // test that hangs outside them. A clean run takes about 3 minutes.
    timeout.set(Duration.ofMinutes(20))
    // Gradle names each test that passes, so a run's output shows which tests it ran.
    testLogging { events("passed", "skipped", "failed") }
    // A test task restored from the build cache runs nothing and names no test, so tests always run.
    outputs.cacheIf { false }
}
