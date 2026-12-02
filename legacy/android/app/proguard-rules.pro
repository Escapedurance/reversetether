# gomobile 生成的 bindings 由 R8 处理时保持类名，避免反射失效。
-keep class com.rvt.core.** { *; }
-keep class go.** { *; }
