#define NAPI_VERSION 8
#include <node_api.h>
#import <ApplicationServices/ApplicationServices.h>
#import <AppKit/AppKit.h>

// CoreGraphics does not publish these classes in the SDK. Resolve them only
// on supported hosts, independently of input and ordinary screen sharing.
@protocol DisplayDescriptor
@property(nonatomic, copy) NSString *name;
@property(nonatomic) uint32_t vendorID, productID, serialNum;
@property(nonatomic) uint32_t maxPixelsWide, maxPixelsHigh;
@property(nonatomic) CGSize sizeInMillimeters;
@property(nonatomic) CGPoint redPrimary, greenPrimary, bluePrimary, whitePoint;
@property(nonatomic, strong) dispatch_queue_t queue;
@end

@protocol DisplayMode
- (instancetype)initWithWidth:(uint32_t)width height:(uint32_t)height refreshRate:(double)hz;
@end

@protocol DisplaySettings
@property(nonatomic) uint32_t hiDPI;
@property(nonatomic, copy) NSArray *modes;
@end

@protocol VirtualDisplay
- (instancetype)initWithDescriptor:(id)descriptor;
- (BOOL)applySettings:(id)settings;
@property(nonatomic, readonly) CGDirectDisplayID displayID;
@end

static id<VirtualDisplay> display;
static CGDirectDisplayID ownedID;

static BOOL supports(NSString *name, NSArray<NSString *> *selectors) {
  Class cls = NSClassFromString(name);
  for (NSString *s in selectors) {
    if (![cls instancesRespondToSelector:NSSelectorFromString(s)]) return NO;
  }
  return YES;
}

static BOOL available(void) {
  return supports(@"CGVirtualDisplay", @[@"initWithDescriptor:", @"applySettings:", @"displayID"]) &&
    supports(@"CGVirtualDisplayDescriptor", @[@"setName:", @"setVendorID:", @"setProductID:", @"setSerialNum:",
      @"setMaxPixelsWide:", @"setMaxPixelsHigh:", @"setSizeInMillimeters:", @"setQueue:",
      @"setRedPrimary:", @"setGreenPrimary:", @"setBluePrimary:", @"setWhitePoint:"]) &&
    supports(@"CGVirtualDisplaySettings", @[@"setHiDPI:", @"setModes:"]) &&
    supports(@"CGVirtualDisplayMode", @[@"initWithWidth:height:refreshRate:"]);
}

static uint32_t createDisplay(uint32_t width, uint32_t height) {
  if (display || !available() || width < 540 || height < 540 || width > 1600 || height > 1600 ||
      width * height > 1200000) return 0;
  id<DisplayDescriptor> descriptor = [NSClassFromString(@"CGVirtualDisplayDescriptor") new];
  descriptor.name = @"Lever";
  descriptor.queue = dispatch_get_main_queue();
  descriptor.vendorID = 0x4c56;
  descriptor.productID = 1;
  descriptor.serialNum = 1;
  descriptor.maxPixelsWide = width * 2;
  descriptor.maxPixelsHigh = height * 2;
  descriptor.sizeInMillimeters = CGSizeMake(width * 25.4 / 110, height * 25.4 / 110);
  descriptor.redPrimary = CGPointMake(0.64, 0.33);
  descriptor.greenPrimary = CGPointMake(0.30, 0.60);
  descriptor.bluePrimary = CGPointMake(0.15, 0.06);
  descriptor.whitePoint = CGPointMake(0.3127, 0.3290);

  id<DisplayMode> mode = [(id<DisplayMode>)[NSClassFromString(@"CGVirtualDisplayMode") alloc]
      initWithWidth:width height:height refreshRate:60.0];
  if (!mode) return 0;
  id<DisplaySettings> settings = [NSClassFromString(@"CGVirtualDisplaySettings") new];
  settings.hiDPI = 1;
  settings.modes = @[mode];
  id<VirtualDisplay> next = [(id<VirtualDisplay>)[NSClassFromString(@"CGVirtualDisplay") alloc]
      initWithDescriptor:descriptor];
  if (!next.displayID || ![next applySettings:settings]) return 0;
  ownedID = next.displayID;
  display = next;
  return ownedID;
}

static BOOL independent(uint32_t ident) {
  return ident && ident == ownedID && CGDisplayIsActive(ident) && !CGDisplayIsMain(ident) &&
      !CGDisplayIsInMirrorSet(ident) && !CGDisplayMirrorsDisplay(ident);
}

// Cover only the local displays. The sender continues to capture its own
// independent monitor, so it does not rely on screen-recording exclusions.
@interface LeverDesktopCurtain : NSPanel
@property(nonatomic) BOOL stopped;
@end

@implementation LeverDesktopCurtain
- (void)stopSharing:(__unused id)sender { self.stopped = YES; }
- (BOOL)canBecomeKeyWindow { return NO; }
- (BOOL)canBecomeMainWindow { return NO; }
@end

static NSMutableDictionary<NSNumber *, LeverDesktopCurtain *> *curtains;

static void uncover(void) {
  for (LeverDesktopCurtain *window in curtains.allValues) [window orderOut:nil];
  curtains = nil;
}

static BOOL covered(uint32_t ident) {
  if (!curtains.count || !independent(ident)) return NO;
  NSArray<NSScreen *> *screens = NSScreen.screens;
  if (screens.count != curtains.count + 1) return NO;
  for (NSScreen *screen in screens) {
    NSNumber *key = screen.deviceDescription[@"NSScreenNumber"];
    if (key.unsignedIntValue == ident) continue;
    LeverDesktopCurtain *window = curtains[key];
    if (!window.visible || window.stopped || ![window isOnActiveSpace] ||
        !NSEqualRects(window.frame, screen.frame)) return NO;
  }
  return YES;
}

static BOOL cover(uint32_t ident, NSString *message) {
  if (!independent(ident) || !message.length) return NO;
  if (curtains) return covered(ident);
  curtains = [NSMutableDictionary dictionary];
  for (NSScreen *screen in NSScreen.screens) {
    NSNumber *key = screen.deviceDescription[@"NSScreenNumber"];
    if (key.unsignedIntValue == ident) continue;
    LeverDesktopCurtain *window = [[LeverDesktopCurtain alloc]
        initWithContentRect:screen.frame styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
        backing:NSBackingStoreBuffered defer:NO];
    curtains[key] = window;
    window.releasedWhenClosed = NO;
    window.level = NSScreenSaverWindowLevel;
    window.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorStationary |
        NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorIgnoresCycle;
    window.hidesOnDeactivate = NO;
    window.canHide = NO;
    window.opaque = YES;
    window.hasShadow = NO;
    window.backgroundColor = NSColor.blackColor;
    window.animationBehavior = NSWindowAnimationBehaviorNone;
    [window setFrame:screen.frame display:NO];
    NSButton *stop = [NSButton buttonWithTitle:message target:window action:@selector(stopSharing:)];
    stop.bezelStyle = NSBezelStyleRounded;
    [stop sizeToFit];
    NSRect bounds = window.contentView.bounds;
    [stop setFrameOrigin:NSMakePoint(round(NSMidX(bounds) - NSWidth(stop.frame) / 2),
                                     round(NSMidY(bounds) - NSHeight(stop.frame) / 2))];
    [window.contentView addSubview:stop];
    [window orderFrontRegardless];
  }
  return covered(ident);
}

static napi_value SetPrivacy(napi_env env, napi_callback_info info) {
  napi_value args[2], result;
  size_t count = 2;
  uint32_t ident;
  BOOL ok = NO;
  if (napi_get_cb_info(env, info, &count, args, NULL, NULL) == napi_ok && count == 2 &&
      napi_get_value_uint32(env, args[0], &ident) == napi_ok && ident && ident == ownedID) {
    @autoreleasepool {
      @try {
        char text[512];
        if (napi_get_value_string_utf8(env, args[1], text, sizeof(text), NULL) == napi_ok)
          ok = cover(ident, [NSString stringWithUTF8String:text]);
      } @catch (__unused NSException *error) {
        ok = NO;
      }
      if (!ok) uncover();
    }
  }
  napi_get_boolean(env, ok, &result);
  return result;
}

static void releaseDisplay(__unused void *data) {
  uncover();
  ownedID = 0;
  display = nil;
}

static napi_value Create(napi_env env, napi_callback_info info) {
  size_t count = 2;
  napi_value args[2], result;
  uint32_t width, height, ident = 0;
  if (napi_get_cb_info(env, info, &count, args, NULL, NULL) == napi_ok && count == 2 &&
      napi_get_value_uint32(env, args[0], &width) == napi_ok &&
      napi_get_value_uint32(env, args[1], &height) == napi_ok) {
    @autoreleasepool {
      @try {
        ident = createDisplay(width, height);
      } @catch (__unused NSException *error) {
        ident = 0;
      }
    }
  }
  napi_create_uint32(env, ident, &result);
  return result;
}

static uint32_t displayArgument(napi_env env, napi_callback_info info) {
  size_t count = 1;
  napi_value arg;
  uint32_t ident = 0;
  if (napi_get_cb_info(env, info, &count, &arg, NULL, NULL) == napi_ok && count == 1)
    napi_get_value_uint32(env, arg, &ident);
  return ident;
}

// Only an explicit request on the selected display can relocate a window.
// Resolve the focused window locally, without exposing app or window IDs.
static BOOL moveFocused(uint32_t ident) {
  if (!independent(ident) || !AXIsProcessTrusted()) return NO;
  pid_t pid = NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;
  if (pid <= 0) return NO;
  AXUIElementRef app = AXUIElementCreateApplication(pid);
  AXUIElementSetMessagingTimeout(app, 0.25);
  CFTypeRef value = NULL;
  AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, &value);
  CFRelease(app);
  if (!value || CFGetTypeID(value) != AXUIElementGetTypeID()) {
    if (value) CFRelease(value);
    return NO;
  }
  AXUIElementRef window = (AXUIElementRef)value;
  AXUIElementSetMessagingTimeout(window, 0.25);
  CGRect bounds = CGRectInset(CGDisplayBounds(ident), 16, 48);
  CGPoint position = bounds.origin;
  AXValueRef point = AXValueCreate(kAXValueCGPointType, &position);
  BOOL moved = AXUIElementSetAttributeValue(window, kAXPositionAttribute, point) == kAXErrorSuccess;
  CFRelease(point);
  if (moved) {
    AXValueRef size = AXValueCreate(kAXValueCGSizeType, &bounds.size);
    AXUIElementSetAttributeValue(window, kAXSizeAttribute, size);
    CFRelease(size);
  }
  CFRelease(window);
  return moved;
}

static napi_value MoveFocused(napi_env env, napi_callback_info info) {
  napi_value result;
  napi_get_boolean(env, moveFocused(displayArgument(env, info)), &result);
  return result;
}

static napi_value Covered(napi_env env, napi_callback_info info) {
  napi_value result;
  napi_get_boolean(env, covered(displayArgument(env, info)), &result);
  return result;
}

static napi_value Independent(napi_env env, napi_callback_info info) {
  napi_value result;
  napi_get_boolean(env, independent(displayArgument(env, info)), &result);
  return result;
}

static napi_value Release(napi_env env, napi_callback_info info) {
  napi_value result;
  if (ownedID && displayArgument(env, info) == ownedID) releaseDisplay(NULL);
  napi_get_undefined(env, &result);
  return result;
}

static napi_value Init(napi_env env, napi_value exports) {
  napi_value supported;
  napi_get_boolean(env, available(), &supported);
  napi_set_named_property(env, exports, "available", supported);
  const napi_property_descriptor methods[] = {
    { "setPrivacy", NULL, SetPrivacy, NULL, NULL, NULL, napi_default, NULL },
    { "covered", NULL, Covered, NULL, NULL, NULL, napi_default, NULL },
    { "moveFocused", NULL, MoveFocused, NULL, NULL, NULL, napi_default, NULL },
    { "create", NULL, Create, NULL, NULL, NULL, napi_default, NULL },
    { "independent", NULL, Independent, NULL, NULL, NULL, napi_default, NULL },
    { "release", NULL, Release, NULL, NULL, NULL, napi_default, NULL },
  };
  napi_define_properties(env, exports, sizeof(methods) / sizeof(methods[0]), methods);
  napi_add_env_cleanup_hook(env, releaseDisplay, NULL);
  return exports;
}
NAPI_MODULE(NODE_GYP_MODULE_NAME, Init)
