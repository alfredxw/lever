(() => {
  const ENDPOINT = "https://us.i.posthog.com/i/v0/e/";
  // Public capture-only token shared with PostHog US Cloud project 685522.
  const PROJECT_TOKEN = "phc_wUGQrsGajzL87CtoFEDvbSyc95NaES7Yw6B2bWY4ShNV";
  const DISTINCT_ID_KEY = "lever_site_distinct_id";
  const SESSION_KEY = "lever_site_session";
  const CAMPAIGN_KEY = "lever_site_campaign";
  const ID_PREFIX = "lever_site_";
  const SESSION_IDLE_MS = 30 * 60 * 1000;
  const SESSION_MAX_MS = 23 * 60 * 60 * 1000;

  const EVENTS = new Set([
    "download_click",
    "prompt_copy",
    "github_click",
    "release_click",
    "docs_click",
  ]);
  const LOCATIONS = new Set([
    "header",
    "hero",
    "hero_badge",
    "hero_primary",
    "hero_links",
    "quickstart",
    "footer",
  ]);
  const TARGETS = new Set([
    "macos_arm64",
    "windows_x64",
    "ios_testflight",
    "android_apk",
    "relay_deploy",
    "checksums",
    "quick_start",
    "install",
    "migrate",
    "all_releases",
    "latest_release",
    "source",
    "matrix",
    "plugins",
    "changelog",
    "license",
  ]);
  const LOCALES = new Set(["en-US", "zh-CN"]);
  const CAMPAIGNS = ["utm_source", "utm_medium", "utm_campaign"];

  const script = document.querySelector("script[data-analytics-host]");
  const allowedHost = script?.dataset.analyticsHost || "alfredxw.github.io";
  const basePath = (script?.dataset.analyticsBase ?? "/lever").replace(/\/$/u, "");

  function uuidv7(timestamp = Date.now()) {
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    const time = BigInt(timestamp);
    bytes[0] = Number((time >> 40n) & 0xffn);
    bytes[1] = Number((time >> 32n) & 0xffn);
    bytes[2] = Number((time >> 24n) & 0xffn);
    bytes[3] = Number((time >> 16n) & 0xffn);
    bytes[4] = Number((time >> 8n) & 0xffn);
    bytes[5] = Number(time & 0xffn);
    bytes[6] = (bytes[6] & 0x0f) | 0x70;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  }

  function readStorage(kind, key) {
    try {
      return window[kind].getItem(key);
    } catch {
      return null;
    }
  }

  function writeStorage(kind, key, value) {
    try {
      window[kind].setItem(key, value);
    } catch {
      // Storage may be unavailable in restricted/private contexts.
    }
  }

  let memoryDistinctId = null;
  function distinctId() {
    const stored = readStorage("localStorage", DISTINCT_ID_KEY);
    if (stored && /^lever_site_[0-9a-f-]{36}$/u.test(stored)) return stored;
    memoryDistinctId ??= ID_PREFIX + uuidv7();
    writeStorage("localStorage", DISTINCT_ID_KEY, memoryDistinctId);
    return memoryDistinctId;
  }

  let memorySession = null;
  function sessionState(now) {
    let current = memorySession;
    const raw = readStorage("sessionStorage", SESSION_KEY);
    if (raw) {
      try {
        const parsed = JSON.parse(raw);
        if (
          typeof parsed?.id === "string" &&
          typeof parsed?.startedAt === "number" &&
          typeof parsed?.lastAt === "number"
        ) {
          current = parsed;
        }
      } catch {
        // Ignore malformed session records.
      }
    }
    if (
      !current ||
      now - current.lastAt > SESSION_IDLE_MS ||
      now - current.startedAt > SESSION_MAX_MS ||
      now < current.startedAt
    ) {
      current = { id: uuidv7(now), startedAt: now, lastAt: now };
    } else {
      current = { ...current, lastAt: now };
    }
    memorySession = current;
    writeStorage("sessionStorage", SESSION_KEY, JSON.stringify(current));
    return current;
  }

  function campaignSlug(value) {
    return typeof value === "string" && /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$/u.test(value);
  }

  function urlCampaigns(href) {
    try {
      const url = new URL(href);
      const result = {};
      for (const key of CAMPAIGNS) {
        const value = url.searchParams.get(key);
        if (campaignSlug(value)) result[key] = value;
      }
      return result;
    } catch {
      return {};
    }
  }

  function sessionCampaigns(href) {
    const current = urlCampaigns(href);
    if (Object.keys(current).length > 0) {
      writeStorage("sessionStorage", CAMPAIGN_KEY, JSON.stringify(current));
      return current;
    }
    const raw = readStorage("sessionStorage", CAMPAIGN_KEY);
    if (!raw) return {};
    try {
      const parsed = JSON.parse(raw);
      const result = {};
      for (const key of CAMPAIGNS) {
        if (campaignSlug(parsed?.[key])) result[key] = parsed[key];
      }
      return result;
    } catch {
      return {};
    }
  }

  function publicRoute(pathname) {
    const relative =
      basePath && (pathname === basePath || pathname.startsWith(`${basePath}/`))
        ? pathname.slice(basePath.length) || "/"
        : pathname;
    if (/^\/zh\/?$/u.test(relative)) {
      return { path: `${basePath}/zh/`, locale: "zh-CN" };
    }
    if (/^\/?$/u.test(relative)) {
      return { path: `${basePath}/`, locale: "en-US" };
    }
    return { path: `${basePath}/other`, locale: document.documentElement.lang === "zh-CN" ? "zh-CN" : "en-US" };
  }

  function externalReferrer() {
    try {
      const referrer = new URL(document.referrer);
      if (referrer.protocol !== "https:" && referrer.protocol !== "http:") return {};
      if (referrer.hostname === window.location.hostname) return {};
      return { $referrer: referrer.origin, $referring_domain: referrer.hostname };
    } catch {
      return {};
    }
  }

  function enabled() {
    return (
      window.location.hostname === allowedHost &&
      navigator.doNotTrack !== "1" &&
      navigator.webdriver !== true
    );
  }

  function send(eventName, extra = {}) {
    if (!enabled()) return;
    try {
      const now = Date.now();
      const session = sessionState(now);
      const route = publicRoute(window.location.pathname);
      const currentUrl = new URL(route.path, window.location.origin);
      for (const [key, value] of Object.entries(urlCampaigns(window.location.href))) {
        currentUrl.searchParams.set(key, value);
      }
      const properties = {
        product: "lever",
        source: "lever_site",
        schema_version: 1,
        $process_person_profile: false,
        $session_id: session.id,
        $current_url: currentUrl.href,
        $pathname: route.path,
        $host: window.location.hostname,
        $lib: "lever-site",
        $lib_version: "1",
        locale: route.locale,
        ...externalReferrer(),
        ...sessionCampaigns(window.location.href),
      };
      if (typeof window.screen?.width === "number") properties.$screen_width = window.screen.width;
      if (typeof window.screen?.height === "number") properties.$screen_height = window.screen.height;
      if (LOCALES.has(extra.locale)) properties.locale = extra.locale;
      if (LOCATIONS.has(extra.location)) properties.location = extra.location;
      if (TARGETS.has(extra.target)) properties.target = extra.target;

      const payload = JSON.stringify({
        api_key: PROJECT_TOKEN,
        event: eventName,
        distinct_id: distinctId(),
        uuid: uuidv7(now),
        timestamp: new Date(now).toISOString(),
        properties,
      });
      void fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: payload,
        keepalive: true,
      }).catch(() => {});
    } catch {
      // Optional analytics must never disrupt rendering or navigation.
    }
  }

  if (enabled()) {
    // Emit lever_site.pageview instead of $pageview so shared project 685522's
    // built-in Web Analytics panel stays isolated from other sites on the host.
    send("lever_site.pageview");
    document.addEventListener("click", (event) => {
      const target =
        event.target instanceof Element
          ? event.target.closest("[data-analytics-event]")
          : null;
      if (!target) return;
      const name = target.dataset.analyticsEvent;
      if (!EVENTS.has(name)) return;
      send(`lever_site.${name}`, {
        location: target.dataset.analyticsLocation,
        target: target.dataset.analyticsTarget,
        locale: target.dataset.analyticsLocale,
      });
    });
  }
})();
