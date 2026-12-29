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
        val repository = providers.environmentVariable("VADA_ROBOLECTRIC_REPOSITORY")
            .orElse(providers.environmentVariable("ORRERY_ROBOLECTRIC_REPOSITORY"))
        repository.orNull?.let { mirror ->
            maven(mirror) { content { includeGroup("org.robolectric") } }
        }
        mavenCentral()
    }
}

rootProject.name = "vada-android"
include(":app")
