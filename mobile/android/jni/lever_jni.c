#include <jni.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <pthread.h>
#include <android/log.h>
#include "libLeverCore.h"

#define LOG_TAG "LeverCoreJNI"
#define LOGE(...) __android_log_print(ANDROID_LOG_ERROR, LOG_TAG, __VA_ARGS__)

static JavaVM* g_vm = NULL;
static pthread_mutex_t g_cb_lock = PTHREAD_MUTEX_INITIALIZER;
static jobject g_callback_obj = NULL;
static jmethodID g_mid_secret_get = NULL;
static jmethodID g_mid_secret_set = NULL;
static jmethodID g_mid_secret_del = NULL;
static jmethodID g_mid_event = NULL;
static jmethodID g_mid_discover_hook = NULL;
static jclass g_binary_cls = NULL;
static jmethodID g_mid_binary_ctor = NULL;
static jclass g_secret_res_cls = NULL;
static jfieldID g_fid_secret_status = NULL;
static jfieldID g_fid_secret_value = NULL;

static JNIEnv* attach_env(int* did_attach) {
    *did_attach = 0;
    if (!g_vm) return NULL;
    JNIEnv* env = NULL;
    jint status = (*g_vm)->GetEnv(g_vm, (void**)&env, JNI_VERSION_1_6);
    if (status == JNI_OK) {
        return env;
    }
    if (status == JNI_EDETACHED) {
        JavaVMAttachArgs args;
        args.version = JNI_VERSION_1_6;
        args.name = "LeverCoreGo";
        args.group = NULL;
        if ((*g_vm)->AttachCurrentThread(g_vm, &env, &args) == JNI_OK) {
            *did_attach = 1;
            return env;
        }
    }
    return NULL;
}

static void detach_env(int did_attach) {
    if (did_attach && g_vm) {
        (*g_vm)->DetachCurrentThread(g_vm);
    }
}

/*
 * Standard RFC 3629 UTF-8 <-> Java UTF-16 JNI string helpers.
 * JNI's NewStringUTF / GetStringUTFChars use Modified UTF-8 (6-byte CESU-8
 * surrogate pairs for U+10000..U+10FFFF), which corrupts 4-byte emojis / CJK
 * Ext B and triggers ART CheckJNI SIGABRT when passed standard UTF-8 from Go.
 */
static jstring jni_new_string_utf8(JNIEnv* env, const char* utf8) {
    if (!env || !utf8) return NULL;
    size_t byte_len = strlen(utf8);
    if (byte_len == 0) {
        jchar empty = 0;
        return (*env)->NewString(env, &empty, 0);
    }
    if (byte_len > (size_t)INT32_MAX || byte_len > SIZE_MAX / sizeof(jchar)) {
        return NULL;
    }

    jchar stack_buf[256];
    jchar* buf = stack_buf;
    if (byte_len > sizeof(stack_buf) / sizeof(stack_buf[0])) {
        buf = (jchar*)malloc(byte_len * sizeof(jchar));
        if (!buf) return NULL;
    }

    const unsigned char* s = (const unsigned char*)utf8;
    size_t i = 0;
    size_t out_len = 0;
    while (i < byte_len) {
        unsigned char b0 = s[i];
        if (b0 < 0x80) {
            buf[out_len++] = (jchar)b0;
            i += 1;
        } else if (b0 >= 0xC2 && b0 <= 0xDF) {
            if (i + 1 < byte_len && (s[i + 1] & 0xC0) == 0x80) {
                uint32_t cp = ((uint32_t)(b0 & 0x1F) << 6) | (uint32_t)(s[i + 1] & 0x3F);
                buf[out_len++] = (jchar)cp;
                i += 2;
            } else {
                buf[out_len++] = (jchar)0xFFFD;
                i += 1;
            }
        } else if (b0 >= 0xE0 && b0 <= 0xEF) {
            if (i + 2 < byte_len &&
                (s[i + 1] & 0xC0) == 0x80 &&
                (s[i + 2] & 0xC0) == 0x80 &&
                !(b0 == 0xE0 && s[i + 1] < 0xA0) &&
                !(b0 == 0xED && s[i + 1] >= 0xA0)) {
                uint32_t cp = ((uint32_t)(b0 & 0x0F) << 12) |
                              ((uint32_t)(s[i + 1] & 0x3F) << 6) |
                              (uint32_t)(s[i + 2] & 0x3F);
                buf[out_len++] = (jchar)cp;
                i += 3;
            } else {
                buf[out_len++] = (jchar)0xFFFD;
                i += 1;
            }
        } else if (b0 >= 0xF0 && b0 <= 0xF4) {
            if (i + 3 < byte_len &&
                (s[i + 1] & 0xC0) == 0x80 &&
                (s[i + 2] & 0xC0) == 0x80 &&
                (s[i + 3] & 0xC0) == 0x80 &&
                !(b0 == 0xF0 && s[i + 1] < 0x90) &&
                !(b0 == 0xF4 && s[i + 1] > 0x8F)) {
                uint32_t cp = ((uint32_t)(b0 & 0x07) << 18) |
                              ((uint32_t)(s[i + 1] & 0x3F) << 12) |
                              ((uint32_t)(s[i + 2] & 0x3F) << 6) |
                              (uint32_t)(s[i + 3] & 0x3F);
                uint32_t v = cp - 0x10000;
                buf[out_len++] = (jchar)(0xD800 | (v >> 10));
                buf[out_len++] = (jchar)(0xDC00 | (v & 0x3FF));
                i += 4;
            } else {
                buf[out_len++] = (jchar)0xFFFD;
                i += 1;
            }
        } else {
            buf[out_len++] = (jchar)0xFFFD;
            i += 1;
        }
    }

    jstring res = (*env)->NewString(env, buf, (jsize)out_len);
    if (buf != stack_buf) {
        free(buf);
    }
    return res;
}

static char* jni_get_string_utf8(JNIEnv* env, jstring jstr) {
    if (!env || !jstr) return NULL;
    jsize utf16_len = (*env)->GetStringLength(env, jstr);
    if (utf16_len < 0) return NULL;
    if (utf16_len == 0) {
        char* empty = (char*)malloc(1);
        if (empty) empty[0] = '\0';
        return empty;
    }
    if ((size_t)utf16_len > (SIZE_MAX - 1) / 3) {
        return NULL;
    }

    const jchar* chars = (*env)->GetStringChars(env, jstr, NULL);
    if (!chars) return NULL;

    char* out = (char*)malloc((size_t)utf16_len * 3 + 1);
    if (!out) {
        (*env)->ReleaseStringChars(env, jstr, chars);
        return NULL;
    }

    size_t pos = 0;
    for (jsize i = 0; i < utf16_len; i++) {
        uint32_t u = (uint32_t)chars[i];
        if (u < 0x80) {
            out[pos++] = (char)u;
        } else if (u < 0x800) {
            out[pos++] = (char)(0xC0 | (u >> 6));
            out[pos++] = (char)(0x80 | (u & 0x3F));
        } else if (u >= 0xD800 && u <= 0xDBFF) {
            if (i + 1 < utf16_len) {
                uint32_t low = (uint32_t)chars[i + 1];
                if (low >= 0xDC00 && low <= 0xDFFF) {
                    i++;
                    uint32_t cp = 0x10000 + (((u - 0xD800) << 10) | (low - 0xDC00));
                    out[pos++] = (char)(0xF0 | (cp >> 18));
                    out[pos++] = (char)(0x80 | ((cp >> 12) & 0x3F));
                    out[pos++] = (char)(0x80 | ((cp >> 6) & 0x3F));
                    out[pos++] = (char)(0x80 | (cp & 0x3F));
                    continue;
                }
            }
            out[pos++] = (char)0xEF;
            out[pos++] = (char)0xBF;
            out[pos++] = (char)0xBD;
        } else if (u >= 0xDC00 && u <= 0xDFFF) {
            out[pos++] = (char)0xEF;
            out[pos++] = (char)0xBF;
            out[pos++] = (char)0xBD;
        } else {
            out[pos++] = (char)(0xE0 | (u >> 12));
            out[pos++] = (char)(0x80 | ((u >> 6) & 0x3F));
            out[pos++] = (char)(0x80 | (u & 0x3F));
        }
    }
    out[pos] = '\0';
    (*env)->ReleaseStringChars(env, jstr, chars);
    return out;
}

static int jni_secret_get(const char* key, char** out_value) {
    if (out_value) *out_value = NULL;
    if (!key) return LEVER_SECRET_TRANSIENT_ERR;
    pthread_mutex_lock(&g_cb_lock);
    jobject cb = g_callback_obj;
    jmethodID mid = g_mid_secret_get;
    pthread_mutex_unlock(&g_cb_lock);
    if (!cb || !mid || !g_fid_secret_status || !g_fid_secret_value) {
        return LEVER_SECRET_TRANSIENT_ERR;
    }

    int attached = 0;
    JNIEnv* env = attach_env(&attached);
    if (!env) return LEVER_SECRET_TRANSIENT_ERR;

    int rc = LEVER_SECRET_TRANSIENT_ERR;
    jstring jkey = jni_new_string_utf8(env, key);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    } else if (jkey) {
        jobject jres = (*env)->CallObjectMethod(env, cb, mid, jkey);
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        } else if (jres) {
            jint st = (*env)->GetIntField(env, jres, g_fid_secret_status);
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
            } else if (st == LEVER_SECRET_OK) {
                jstring jval = (jstring)(*env)->GetObjectField(env, jres, g_fid_secret_value);
                if ((*env)->ExceptionCheck(env)) {
                    (*env)->ExceptionClear(env);
                } else if (jval) {
                    char* utf8 = jni_get_string_utf8(env, jval);
                    if ((*env)->ExceptionCheck(env)) {
                        (*env)->ExceptionClear(env);
                        free(utf8);
                    } else if (utf8) {
                        if (out_value) {
                            *out_value = utf8;
                        } else {
                            free(utf8);
                        }
                        rc = LEVER_SECRET_OK;
                    }
                    (*env)->DeleteLocalRef(env, jval);
                }
            } else if (st == LEVER_SECRET_NOT_FOUND) {
                rc = LEVER_SECRET_NOT_FOUND;
            } else {
                rc = LEVER_SECRET_TRANSIENT_ERR;
            }
            (*env)->DeleteLocalRef(env, jres);
        }
    }
    if (jkey) (*env)->DeleteLocalRef(env, jkey);
    detach_env(attached);
    return rc;
}

static int jni_secret_set(const char* key, const char* val) {
    if (!key || !val) return -1;
    pthread_mutex_lock(&g_cb_lock);
    jobject cb = g_callback_obj;
    jmethodID mid = g_mid_secret_set;
    pthread_mutex_unlock(&g_cb_lock);
    if (!cb || !mid) return -1;

    int attached = 0;
    JNIEnv* env = attach_env(&attached);
    if (!env) return -1;

    int rc = -1;
    jstring jkey = jni_new_string_utf8(env, key);
    jstring jval = (jkey && !(*env)->ExceptionCheck(env)) ? jni_new_string_utf8(env, val) : NULL;
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    } else if (jkey && jval) {
        jboolean ok = (*env)->CallBooleanMethod(env, cb, mid, jkey, jval);
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
            rc = -1;
        } else {
            rc = ok ? 0 : -1;
        }
    }
    if (jkey) (*env)->DeleteLocalRef(env, jkey);
    if (jval) (*env)->DeleteLocalRef(env, jval);
    detach_env(attached);
    return rc;
}

static int jni_secret_del(const char* key) {
    if (!key) return -1;
    pthread_mutex_lock(&g_cb_lock);
    jobject cb = g_callback_obj;
    jmethodID mid = g_mid_secret_del;
    pthread_mutex_unlock(&g_cb_lock);
    if (!cb || !mid) return -1;

    int attached = 0;
    JNIEnv* env = attach_env(&attached);
    if (!env) return -1;

    int rc = -1;
    jstring jkey = jni_new_string_utf8(env, key);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    } else if (jkey) {
        jboolean ok = (*env)->CallBooleanMethod(env, cb, mid, jkey);
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
            rc = -1;
        } else {
            rc = ok ? 0 : -1;
        }
    }
    if (jkey) (*env)->DeleteLocalRef(env, jkey);
    detach_env(attached);
    return rc;
}

static void jni_event_emit(const char* kind, const char* payload) {
    pthread_mutex_lock(&g_cb_lock);
    jobject cb = g_callback_obj;
    jmethodID mid = g_mid_event;
    pthread_mutex_unlock(&g_cb_lock);
    if (!cb || !mid) return;

    int attached = 0;
    JNIEnv* env = attach_env(&attached);
    if (!env) return;

    jstring jkind = jni_new_string_utf8(env, kind ? kind : "");
    jstring jpayload = (jkind && !(*env)->ExceptionCheck(env)) ? jni_new_string_utf8(env, payload ? payload : "") : NULL;
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    } else if (jkind && jpayload) {
        (*env)->CallVoidMethod(env, cb, mid, jkind, jpayload);
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
    }
    if (jkind) (*env)->DeleteLocalRef(env, jkind);
    if (jpayload) (*env)->DeleteLocalRef(env, jpayload);
    detach_env(attached);
}

static void jni_free_str(char* ptr) {
    if (ptr) free(ptr);
}

static void jni_discover_hook(void) {
    pthread_mutex_lock(&g_cb_lock);
    jobject cb = g_callback_obj;
    jmethodID mid = g_mid_discover_hook;
    pthread_mutex_unlock(&g_cb_lock);
    if (!cb || !mid) return;

    int attached = 0;
    JNIEnv* env = attach_env(&attached);
    if (!env) return;

    (*env)->CallVoidMethod(env, cb, mid);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
    }
    detach_env(attached);
}

static jstring take_cstr(JNIEnv* env, char* ptr) {
    if (!ptr) return NULL;
    jstring out = jni_new_string_utf8(env, ptr);
    LeverCore_Free(ptr);
    return out;
}

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM* vm, void* reserved) {
    (void)reserved;
    g_vm = vm;
    JNIEnv* env = NULL;
    if ((*vm)->GetEnv(vm, (void**)&env, JNI_VERSION_1_6) != JNI_OK) {
        return JNI_ERR;
    }
    jclass localCls = (*env)->FindClass(env, "app/lever/mobile/core/NativeBinaryResult");
    if (localCls) {
        g_binary_cls = (jclass)(*env)->NewGlobalRef(env, localCls);
        g_mid_binary_ctor = (*env)->GetMethodID(
            env,
            g_binary_cls,
            "<init>",
            "(ILjava/lang/String;Ljava/lang/String;[B)V"
        );
        (*env)->DeleteLocalRef(env, localCls);
    }
    jclass secretResCls = (*env)->FindClass(env, "app/lever/mobile/core/NativeSecretReadResult");
    if (secretResCls) {
        g_secret_res_cls = (jclass)(*env)->NewGlobalRef(env, secretResCls);
        g_fid_secret_status = (*env)->GetFieldID(env, g_secret_res_cls, "status", "I");
        g_fid_secret_value = (*env)->GetFieldID(env, g_secret_res_cls, "value", "Ljava/lang/String;");
        (*env)->DeleteLocalRef(env, secretResCls);
    }
    return JNI_VERSION_1_6;
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeInit(
    JNIEnv* env,
    jobject thiz,
    jobject callback
) {
    (void)thiz;
    if (!callback) return;

    jclass cls = (*env)->GetObjectClass(env, callback);
    jmethodID mGet = (*env)->GetMethodID(env, cls, "onSecretGet", "(Ljava/lang/String;)Lapp/lever/mobile/core/NativeSecretReadResult;");
    jmethodID mSet = (*env)->GetMethodID(env, cls, "onSecretSet", "(Ljava/lang/String;Ljava/lang/String;)Z");
    jmethodID mDel = (*env)->GetMethodID(env, cls, "onSecretDelete", "(Ljava/lang/String;)Z");
    jmethodID mEvt = (*env)->GetMethodID(env, cls, "onEvent", "(Ljava/lang/String;Ljava/lang/String;)V");
    jmethodID mDisc = (*env)->GetMethodID(env, cls, "onDiscoveryHook", "()V");
    (*env)->DeleteLocalRef(env, cls);

    if (!mGet || !mSet || !mDel || !mEvt) {
        LOGE("Failed to resolve LeverCoreNative callback methods");
        return;
    }

    jobject globalCb = (*env)->NewGlobalRef(env, callback);
    pthread_mutex_lock(&g_cb_lock);
    jobject oldCb = g_callback_obj;
    g_callback_obj = globalCb;
    g_mid_secret_get = mGet;
    g_mid_secret_set = mSet;
    g_mid_secret_del = mDel;
    g_mid_event = mEvt;
    g_mid_discover_hook = mDisc;
    pthread_mutex_unlock(&g_cb_lock);

    if (oldCb) {
        (*env)->DeleteGlobalRef(env, oldCb);
    }

    LeverCore_Init(jni_secret_get, jni_secret_set, jni_secret_del, jni_event_emit, jni_free_str);
    if (mDisc) {
        LeverCore_SetDiscoveryHook(jni_discover_hook);
    }
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeSetPlatform(
    JNIEnv* env,
    jobject thiz,
    jstring platform,
    jstring defaultName
) {
    (void)thiz;
    char* p = platform ? jni_get_string_utf8(env, platform) : NULL;
    char* n = (defaultName && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, defaultName) : NULL;
    if (!(*env)->ExceptionCheck(env)) {
        LeverCore_SetPlatform(p, n);
    }
    free(p);
    free(n);
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeStatus(
    JNIEnv* env,
    jobject thiz
) {
    (void)thiz;
    return take_cstr(env, LeverCore_Status());
}

JNIEXPORT jboolean JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeValidPairLink(
    JNIEnv* env,
    jobject thiz,
    jstring link
) {
    (void)thiz;
    if (!link) return JNI_FALSE;
    char* c = jni_get_string_utf8(env, link);
    if (!c) return JNI_FALSE;
    int ok = LeverCore_ValidPairLink(c);
    free(c);
    return ok == 1 ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativePair(
    JNIEnv* env,
    jobject thiz,
    jstring link,
    jstring deviceName
) {
    (void)thiz;
    char* cl = link ? jni_get_string_utf8(env, link) : NULL;
    char* cn = (deviceName && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, deviceName) : NULL;
    if ((*env)->ExceptionCheck(env) || (link && !cl) || (deviceName && !cn)) {
        free(cl);
        free(cn);
        return NULL;
    }
    char* res = LeverCore_Pair(cl ? cl : "", cn ? cn : "");
    free(cl);
    free(cn);
    return take_cstr(env, res);
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeUnpair(
    JNIEnv* env,
    jobject thiz
) {
    (void)thiz;
    return take_cstr(env, LeverCore_Unpair());
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeRequest(
    JNIEnv* env,
    jobject thiz,
    jlong reqId,
    jstring method,
    jstring path,
    jstring body
) {
    (void)thiz;
    char* cm = method ? jni_get_string_utf8(env, method) : NULL;
    char* cp = (path && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, path) : NULL;
    char* cb = (body && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, body) : NULL;
    if ((*env)->ExceptionCheck(env) || (method && !cm) || (path && !cp) || (body && !cb)) {
        free(cm);
        free(cp);
        free(cb);
        return NULL;
    }
    char* res = LeverCore_Request((uint64_t)reqId, cm ? cm : "GET", cp ? cp : "", cb ? cb : "");
    free(cm);
    free(cp);
    free(cb);
    return take_cstr(env, res);
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeCancelRequest(
    JNIEnv* env,
    jobject thiz,
    jlong reqId
) {
    (void)env;
    (void)thiz;
    LeverCore_CancelRequest((uint64_t)reqId);
}

JNIEXPORT jobject JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeFetchBinary(
    JNIEnv* env,
    jobject thiz,
    jlong reqId,
    jstring path
) {
    (void)thiz;
    if (!g_binary_cls || !g_mid_binary_ctor || !path) return NULL;
    char* cp = jni_get_string_utf8(env, path);
    if (!cp) return NULL;
    lever_binary_result* res = LeverCore_FetchBinary((uint64_t)reqId, cp);
    free(cp);
    if (!res) return NULL;

    jstring jct = res->content_type ? jni_new_string_utf8(env, res->content_type) : NULL;
    jstring jerr = (res->error && !(*env)->ExceptionCheck(env)) ? jni_new_string_utf8(env, res->error) : NULL;
    jbyteArray jbytes = NULL;
    if (!(*env)->ExceptionCheck(env) && res->data && res->length > 0 && res->length <= INT32_MAX) {
        jbytes = (*env)->NewByteArray(env, (jsize)res->length);
        if (jbytes && !(*env)->ExceptionCheck(env)) {
            (*env)->SetByteArrayRegion(env, jbytes, 0, (jsize)res->length, (const jbyte*)res->data);
        }
    }
    jobject obj = NULL;
    if (!(*env)->ExceptionCheck(env)) {
        obj = (*env)->NewObject(env, g_binary_cls, g_mid_binary_ctor, (jint)res->status, jct, jerr, jbytes);
    }
    if (jct) (*env)->DeleteLocalRef(env, jct);
    if (jerr) (*env)->DeleteLocalRef(env, jerr);
    if (jbytes) (*env)->DeleteLocalRef(env, jbytes);
    LeverCore_FreeBinary(res);
    return obj;
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeWatch(
    JNIEnv* env,
    jobject thiz,
    jboolean active,
    jlong gen
) {
    (void)thiz;
    return take_cstr(env, LeverCore_Watch(active ? 1 : 0, (uint64_t)gen));
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeWatchChat(
    JNIEnv* env,
    jobject thiz,
    jstring nodeId,
    jstring chatId,
    jstring after
) {
    (void)thiz;
    char* cn = nodeId ? jni_get_string_utf8(env, nodeId) : NULL;
    char* cc = (chatId && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, chatId) : NULL;
    char* ca = (after && !(*env)->ExceptionCheck(env)) ? jni_get_string_utf8(env, after) : NULL;
    if (!(*env)->ExceptionCheck(env) && (!nodeId || cn) && (!chatId || cc) && (!after || ca)) {
        LeverCore_WatchChat(cn ? cn : "", cc ? cc : "", ca ? ca : "");
    }
    free(cn);
    free(cc);
    free(ca);
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeSetLANAvailable(
    JNIEnv* env,
    jobject thiz,
    jboolean available
) {
    (void)env;
    (void)thiz;
    LeverCore_SetLANAvailable(available ? 1 : 0);
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeNetworkChanged(
    JNIEnv* env,
    jobject thiz
) {
    (void)env;
    (void)thiz;
    LeverCore_NetworkChanged();
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativePrepareReconnect(
    JNIEnv* env,
    jobject thiz,
    jboolean forceRestart
) {
    (void)env;
    (void)thiz;
    LeverCore_PrepareReconnect(forceRestart ? 1 : 0);
}

JNIEXPORT void JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeClearSecretCache(
    JNIEnv* env,
    jobject thiz
) {
    (void)env;
    (void)thiz;
    LeverCore_ClearSecretCache();
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeRegisterPushToken(
    JNIEnv* env,
    jobject thiz,
    jstring token
) {
    (void)thiz;
    char* ct = token ? jni_get_string_utf8(env, token) : NULL;
    if ((*env)->ExceptionCheck(env) || (token && !ct)) {
        free(ct);
        return NULL;
    }
    char* res = LeverCore_RegisterPushToken(ct ? ct : "");
    free(ct);
    return take_cstr(env, res);
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeDisablePush(
    JNIEnv* env,
    jobject thiz
) {
    (void)thiz;
    return take_cstr(env, LeverCore_DisablePush());
}

JNIEXPORT jstring JNICALL Java_app_lever_mobile_core_LeverCoreNative_nativeOpenPush(
    JNIEnv* env,
    jobject thiz,
    jstring payload
) {
    (void)thiz;
    char* cp = payload ? jni_get_string_utf8(env, payload) : NULL;
    if ((*env)->ExceptionCheck(env) || (payload && !cp)) {
        free(cp);
        return NULL;
    }
    char* res = LeverCore_OpenPush(cp ? cp : "");
    free(cp);
    return take_cstr(env, res);
}
