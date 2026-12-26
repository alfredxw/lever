# Keep JNI entrypoints & callbacks used by libLeverCoreJNI.so
-keep class app.lever.mobile.core.LeverCoreNative { *; }
-keep class app.lever.mobile.core.LeverCoreCallbacks { *; }
-keep class app.lever.mobile.core.NativeBinaryResult { *; }
-keep class app.lever.mobile.core.NativeSecretReadResult { *; }

# Keep WebView @JavascriptInterface bridges
-keepclassmembers class * {
    @android.webkit.JavascriptInterface <methods>;
}

# Keep Kotlinx Serialization generated serializers
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.AnnotationsKt
-keepclassmembers class kotlinx.serialization.json.** {
    *** Companion;
}
-keepclasseswithmembers class kotlinx.serialization.json.** {
    kotlinx.serialization.KSerializer serializer(...);
}
-keep,includedescriptorclasses class app.lever.mobile.model.**$$serializer { *; }
-keepclassmembers class app.lever.mobile.model.** {
    *** Companion;
}
-keepclasseswithmembers class app.lever.mobile.model.** {
    kotlinx.serialization.KSerializer serializer(...);
}
-keep,includedescriptorclasses class app.lever.mobile.core.**$$serializer { *; }
-keepclassmembers class app.lever.mobile.core.** {
    *** Companion;
}
-keepclasseswithmembers class app.lever.mobile.core.** {
    kotlinx.serialization.KSerializer serializer(...);
}

# Optional Firebase dynamic initialization
-dontwarn com.google.firebase.**
-keep class app.lever.mobile.core.push.LeverFirebaseInit { *; }
-keep class app.lever.mobile.core.push.LeverMessagingService { *; }
-keep class app.lever.mobile.core.push.NotificationActionReceiver { *; }
-keep class app.lever.mobile.core.push.DeadlineAlarmReceiver { *; }
