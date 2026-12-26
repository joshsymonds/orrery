pluginManagement {
    repositories {
        google()
        mavenCentral()
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        providers.environmentVariable("ORRERY_ROBOLECTRIC_REPOSITORY").orNull?.let { mirror ->
            maven(mirror) { content { includeGroup("org.robolectric") } }
        }
        mavenCentral()
    }
}

rootProject.name = "orrery-android"
include(":app")
