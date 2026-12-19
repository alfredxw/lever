#define NAPI_VERSION 8
#include <node_api.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Foundation/Foundation.h>
#import <IOKit/pwr_mgt/IOPMLib.h>

static napi_value RequestCapture(napi_env env, __unused napi_callback_info info) {
  napi_value result;
  napi_get_boolean(env, CGRequestScreenCaptureAccess(), &result);
  return result;
}

static napi_value WakeDisplay(napi_env env, __unused napi_callback_info info) {
  static IOPMAssertionID assertion = kIOPMNullAssertionID;
  IOPMAssertionDeclareUserActivity(CFSTR("Lever Remote Desktop"), kIOPMUserActiveRemote, &assertion);
  napi_value result;
  napi_get_undefined(env, &result);
  return result;
}

static int field(napi_env env, napi_value object, const char *key) {
  napi_value value;
  int32_t result = 0;
  if (napi_get_named_property(env, object, key, &value) == napi_ok) {
    napi_get_value_int32(env, value, &result);
  }
  return result;
}

static void sendEvent(CGEventRef event, CGEventFlags flags) {
  if (event) {
    CGEventSetFlags(event, flags);
    CGEventPost(kCGHIDEventTap, event);
    CFRelease(event);
  }
}

static napi_value Post(napi_env env, napi_callback_info info) {
  size_t argc = 1;
  napi_value input, value;
  if (napi_get_cb_info(env, info, &argc, &input, NULL, NULL) != napi_ok || argc != 1) return NULL;
  char kind[16] = {0};
  bool down = false;
  napi_get_named_property(env, input, "down", &value);
  napi_get_value_bool(env, value, &down);
  napi_get_named_property(env, input, "kind", &value);
  napi_get_value_string_utf8(env, value, kind, sizeof(kind), NULL);
  int code = field(env, input, "code");
  int x = field(env, input, "x"), y = field(env, input, "y");
  CGEventFlags flags = field(env, input, "flags");
  if (!strcmp(kind, "text")) {
    UniChar text[4097];
    size_t length = 0;
    napi_get_named_property(env, input, "text", &value);
    napi_get_value_string_utf16(env, value, (char16_t *)text, 4097, &length);
    for (size_t i = 0; i < length;) {
      size_t n = MIN(length - i, 20);
      if (i + n < length && CFStringIsSurrogateHighCharacter(text[i + n - 1])) n--;
      for (int press = 1; press >= 0; press--) {
        CGEventRef key = CGEventCreateKeyboardEvent(NULL, 0, press);
        if (key) CGEventKeyboardSetUnicodeString(key, n, &text[i]);
        sendEvent(key, 0);
      }
      i += n;
    }
  } else if (!strcmp(kind, "key")) {
    sendEvent(CGEventCreateKeyboardEvent(NULL, code, down), flags);
  } else if (!strcmp(kind, "wheel")) {
    sendEvent(CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitPixel, 2, -y, -x), flags);
  } else if (!strcmp(kind, "button") || !strcmp(kind, "move")) {
    CGMouseButton button = code == 2 ? kCGMouseButtonRight : code == 1 ? kCGMouseButtonCenter : kCGMouseButtonLeft;
    CGEventType type;
    if (!strcmp(kind, "button")) {
      type = code == 2 ? (down ? kCGEventRightMouseDown : kCGEventRightMouseUp)
           : code == 1 ? (down ? kCGEventOtherMouseDown : kCGEventOtherMouseUp)
                       : (down ? kCGEventLeftMouseDown : kCGEventLeftMouseUp);
    } else {
      type = code == 2 ? kCGEventRightMouseDragged : code == 1 ? kCGEventOtherMouseDragged
           : code == 0 ? kCGEventLeftMouseDragged : kCGEventMouseMoved;
    }
    CGEventRef mouse = CGEventCreateMouseEvent(NULL, type, CGPointMake(x, y), button);
    if (mouse && field(env, input, "clicks")) {
      CGEventSetIntegerValueField(mouse, kCGMouseEventClickState, field(env, input, "clicks"));
    }
    sendEvent(mouse, flags);
  }
  napi_get_undefined(env, &value);
  return value;
}

static napi_value Init(napi_env env, napi_value exports) {
  napi_value fn;
  napi_create_function(env, "post", NAPI_AUTO_LENGTH, Post, NULL, &fn);
  napi_set_named_property(env, exports, "post", fn);
  napi_create_function(env, "requestCapture", NAPI_AUTO_LENGTH, RequestCapture, NULL, &fn);
  napi_set_named_property(env, exports, "requestCapture", fn);
  napi_create_function(env, "wakeDisplay", NAPI_AUTO_LENGTH, WakeDisplay, NULL, &fn);
  napi_set_named_property(env, exports, "wakeDisplay", fn);
  return exports;
}

NAPI_MODULE(NODE_GYP_MODULE_NAME, Init)
