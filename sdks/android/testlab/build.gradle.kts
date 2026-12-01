plugins {
    alias(libs.plugins.android.application)
}

android {
    namespace = "test.argos.testlab"
    compileSdk = 37

    defaultConfig {
        applicationId = "test.argos.testlab"
        minSdk = 23
        targetSdk = 37
        versionCode = 1
        versionName = "1.0"
    }
    buildTypes {
        // What the benchmarks measure: not debuggable, as a user's build is, and signed with the
        // debug key so that it installs. Not shrunk, as shrinking needs a tool the checks do not use.
        create("benchmark") {
            initWith(getByName("release"))
            signingConfig = signingConfigs.getByName("debug")
            matchingFallbacks += "release"
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    lint {
        warningsAsErrors = true
        abortOnError = true
        // Versions are pinned deliberately. A test harness needs no icon,
        // translation or release configuration.
        disable += listOf(
            "GradleDependency", "AndroidGradlePluginVersion", "NewerVersionAvailable", "OldTargetApi",
            "MissingApplicationIcon", "SetTextI18n", "HardcodedText", "DataExtractionRules",
        )
    }
}

kotlin {
    compilerOptions {
        allWarningsAsErrors.set(true)
    }
}

dependencies {
    implementation(project(":argos"))
}
