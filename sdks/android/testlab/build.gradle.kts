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
