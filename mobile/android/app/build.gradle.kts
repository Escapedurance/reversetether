plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    namespace = "com.rvt.tether"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.rvt.tether"
        minSdk = 26
        targetSdk = 36
        versionCode = 1
        versionName = "1.0"
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro",
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        compose = true
    }

    packaging {
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }
}

// Go 核心通过 gomobile 打包成 aar，位于 app/libs/core.aar。
val coreAar = file("libs/core.aar")

dependencies {
    implementation(files(coreAar))

    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.activity:activity-compose:1.10.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.1")

    implementation(platform("androidx.compose:compose-bom:2025.02.00"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.ui:ui-tooling-preview")
    debugImplementation("androidx.compose.ui:ui-tooling")
}

// 缺 aar 时给出可操作的提示，而不是让 Gradle 抛一堆找不到符号的错误。
tasks.register("checkCoreAar") {
    doFirst {
        if (!coreAar.exists()) {
            throw GradleException(
                "缺少 app/libs/core.aar。请先在仓库根目录执行 ./build.sh android 生成 Go 核心，再同步 Gradle。",
            )
        }
    }
}

tasks.matching { it.name == "preBuild" }.configureEach {
    dependsOn("checkCoreAar")
}
