repositories { mavenCentral() }

val compiler = configurations.create("compiler")
val stdlib = configurations.create("stdlib") {
    isTransitive = false
    attributes.attribute(Usage.USAGE_ATTRIBUTE, objects.named("kotlin-api"))
}
val version = "2.4.21"
dependencies {
    compiler("org.jetbrains.kotlin:kotlin-compiler-embeddable:$version")
    stdlib("org.jetbrains.kotlin:kotlin-stdlib-js:$version@klib")
}

val output = layout.buildDirectory.get().asFile
val source = file("../app/src/main/kotlin/io/github/joshsymonds/orrery/ui/ActivityPresentation.kt")
val exported = output.resolve("ActivityPresentation.kt")
val compile = tasks.register<JavaExec>("compile") {
    classpath = compiler
    mainClass.set("org.jetbrains.kotlin.cli.js.K2JSCompiler")
    args("-libraries", stdlib.singleFile, "-ir-output-dir", output, "-ir-output-name", "activity", exported)
    doFirst {
        output.mkdirs()
        exported.writeText("@file:OptIn(ExperimentalJsExport::class)\n@file:JsExport\n" + source.readText())
    }
}
tasks.register<JavaExec>("bundle") {
    dependsOn(compile)
    classpath = compiler
    mainClass.set("org.jetbrains.kotlin.cli.js.K2JSCompiler")
    args("-libraries", stdlib.singleFile, "-Xir-produce-js", "-Xir-dce", "-Xir-minimized-member-names", "-Xinclude=$output/activity.klib",
        "-module-kind", "es", "-target", "es2015", "-Xgenerate-dts", "-ir-output-dir", "$output/js", "-ir-output-name", "activity")
}
