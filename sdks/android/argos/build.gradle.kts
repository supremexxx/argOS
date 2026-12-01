plugins {
    alias(libs.plugins.android.library)
}

val vectors = rootProject.file("../../protocol/fixtures/v1/sdk")

android {
    namespace = "test.argos.sdk"
    compileSdk = 37

    defaultConfig {
        minSdk = 23
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    sourceSets {
        // The vector runner serves the host tests and the device tests.
        getByName("test").kotlin.directories.add("src/sharedTest/kotlin")
        getByName("androidTest").kotlin.directories.add("src/sharedTest/kotlin")
        getByName("androidTest").assets.directories.add(vectors.path)
    }
    lint {
        warningsAsErrors = true
        abortOnError = true
        // Versions are pinned deliberately.
        disable += listOf("GradleDependency", "AndroidGradlePluginVersion", "NewerVersionAvailable")
    }
    testOptions {
        unitTests.all { it.systemProperty("argos.vectors", vectors.path) }
    }
}

kotlin {
    explicitApi()
    compilerOptions {
        allWarningsAsErrors.set(true)
    }
}

dependencies {
    testImplementation(libs.junit)
    androidTestImplementation(libs.junit)
    androidTestImplementation(libs.androidx.test.runner)
    androidTestImplementation(libs.androidx.test.junit)
}
