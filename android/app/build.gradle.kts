plugins {
    id("com.android.application")
}

// A release passes -Pversion=1.2.3.
val release = (findProperty("version") as String?)?.removePrefix("v")?.takeIf { it.first().isDigit() } ?: "0.0.0-dev"

// Android only installs an update whose code is higher, so 1.2.3 becomes 1002003.
fun code(name: String): Int {
    val (major, minor, patch) = (name.substringBefore('-').split('.').map { it.toInt() } + listOf(0, 0)).take(3)
    require(minor < 1000 && patch < 1000) { "version $name is out of range" }
    return maxOf(1, major * 1_000_000 + minor * 1_000 + patch)
}

val keystore: String? = System.getenv("ANDROID_KEYSTORE")

android {
    namespace = "io.github.asticore.videoplus"
    compileSdk = 36
    defaultConfig {
        applicationId = "io.github.asticore.videoplus"
        minSdk = 26
        targetSdk = 36
        versionName = release
        versionCode = code(release)
    }
    signingConfigs {
        if (keystore != null) create("release") {
            storeFile = file(keystore)
            storeType = "PKCS12"
            storePassword = System.getenv("ANDROID_KEYSTORE_PASSWORD")
            keyAlias = "videoplus"
            keyPassword = System.getenv("ANDROID_KEYSTORE_PASSWORD")
        }
    }
    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
            // Without the real key the app still installs, but cannot update an official one.
            signingConfig = signingConfigs.getByName(if (keystore != null) "release" else "debug")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildFeatures { viewBinding = true }
    lint { warningsAsErrors = false; abortOnError = true }
    testOptions { unitTests.isReturnDefaultValues = true }
}

dependencies {
    val media3 = "1.11.2"
    implementation("androidx.media3:media3-exoplayer:$media3")
    implementation("androidx.media3:media3-exoplayer-hls:$media3")
    implementation("androidx.media3:media3-session:$media3")
    implementation("androidx.media3:media3-ui:$media3")
    implementation("androidx.activity:activity-ktx:1.10.1")
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("androidx.webkit:webkit:1.14.0")
    implementation("androidx.work:work-runtime-ktx:2.11.2")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    testImplementation("junit:junit:4.13.2")
}
