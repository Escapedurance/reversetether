import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.zip.ZipFile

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
        jniLibs {
            // Android 15+/16KB 页设备要求 APK 内原生库不压缩且按 16KB 边界对齐。
            useLegacyPackaging = false
        }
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

// 缺 aar 或 arm64 原生库未满足 16KB 页对齐时直接拦截构建，杜绝每次重编反复回归。
tasks.register("checkCoreAar") {
    doFirst {
        if (!coreAar.exists()) {
            throw GradleException(
                "缺少 app/libs/core.aar。请先在仓库根目录执行 .\\build.ps1 android 生成 16KB 对齐的 Go 核心。",
            )
        }
        ZipFile(coreAar).use { zip ->
            val entry = zip.getEntry("jni/arm64-v8a/libgojni.so")
                ?: throw GradleException("core.aar 缺少 jni/arm64-v8a/libgojni.so")
            val headerBytes = zip.getInputStream(entry).use { ins ->
                val buf = ByteArray(64 * 1024)
                var total = 0
                while (total < buf.size) {
                    val n = ins.read(buf, total, buf.size - total)
                    if (n <= 0) break
                    total += n
                }
                buf.copyOf(total)
            }
            if (headerBytes.size < 64 ||
                headerBytes[0] != 0x7f.toByte() ||
                headerBytes[1] != 'E'.code.toByte() ||
                headerBytes[2] != 'L'.code.toByte() ||
                headerBytes[3] != 'F'.code.toByte() ||
                headerBytes[4] != 2.toByte()
            ) {
                throw GradleException("jni/arm64-v8a/libgojni.so 不是合法的 ELF64 文件")
            }
            val bb = ByteBuffer.wrap(headerBytes).order(ByteOrder.LITTLE_ENDIAN)
            val phoff = bb.getLong(32).toInt()
            val phentsize = bb.getShort(54).toInt() and 0xFFFF
            val phnum = bb.getShort(56).toInt() and 0xFFFF
            for (i in 0 until phnum) {
                val off = phoff + i * phentsize
                if (off + 56 > headerBytes.size) break
                val pType = bb.getInt(off)
                if (pType == 1) { // PT_LOAD
                    val pAlign = bb.getLong(off + 48)
                    if (pAlign < 16384L) {
                        throw GradleException(
                            "core.aar 中 jni/arm64-v8a/libgojni.so 未满足 16KB 页对齐（PT_LOAD p_align=0x${pAlign.toString(16)} < 0x4000）。" +
                                "请使用 .\\build.ps1 android 重新编译（需附加 -Wl,-z,max-page-size=16384）。",
                        )
                    }
                }
            }
        }
    }
}

tasks.matching { it.name == "preBuild" }.configureEach {
    dependsOn("checkCoreAar")
}
