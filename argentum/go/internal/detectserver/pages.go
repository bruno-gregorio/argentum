package detectserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const sharedStyles = `<style>
:root { color-scheme: dark; --bg: #0f1117; --card: #181c26; --border: #2a3040; --fg: #e6e9ef; --muted: #9aa4b2; --pass: #3fb950; --fail: #f85149; --accent: #7aa2f7; }
* { box-sizing: border-box; }
body { margin: 0; padding: 24px; font-family: system-ui, -apple-system, sans-serif; background: var(--bg); color: var(--fg); line-height: 1.5; }
.wrap { max-width: 980px; margin: 0 auto; }
h1 { margin: 0 0 8px; font-size: 1.5rem; }
p.sub { margin: 0 0 20px; color: var(--muted); }
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; }
.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(280px, 1fr)); gap: 14px; }
.card { background: var(--card); border: 1px solid var(--border); border-radius: 10px; padding: 16px; }
.card h2 { margin: 0 0 6px; font-size: 1.05rem; }
.card p { margin: 0 0 10px; color: var(--muted); font-size: 0.9rem; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
.badge.pass { background: rgba(63,185,80,0.16); color: var(--pass); }
.badge.fail { background: rgba(248,81,73,0.16); color: var(--fail); }
table { width: 100%; border-collapse: collapse; background: var(--card); border: 1px solid var(--border); border-radius: 10px; overflow: hidden; }
th, td { text-align: left; padding: 10px 12px; border-bottom: 1px solid var(--border); vertical-align: top; font-size: 0.9rem; }
th { color: var(--muted); font-weight: 600; background: rgba(255,255,255,0.02); }
code { font-family: ui-monospace, SFMono-Regular, monospace; font-size: 0.84rem; word-break: break-all; }
.summary { margin-bottom: 16px; display: flex; align-items: center; gap: 12px; }
</style>`

const sharedRunnerJS = `
function renderReport(report) {
  window.__DETECTION_RESULT__ = report;
  const statusEl = document.getElementById('overall-status');
  if (statusEl) {
    statusEl.className = 'badge ' + (report.passed ? 'pass' : 'fail');
    statusEl.textContent = report.passed ? 'PASS' : 'FAIL';
  }
  const tbody = document.getElementById('results-body');
  if (!tbody) return;
  tbody.innerHTML = '';
  for (const c of report.checks) {
    const tr = document.createElement('tr');
    const tdName = document.createElement('td');
    tdName.innerHTML = '<code>' + escapeHtml(c.name) + '</code>';
    const tdStatus = document.createElement('td');
    tdStatus.innerHTML = '<span class="badge ' + (c.passed ? 'pass' : 'fail') + '">' + (c.passed ? 'PASS' : 'FAIL') + '</span>';
    const tdDetail = document.createElement('td');
    let msg = escapeHtml(c.detail || '');
    if (c.expected) msg += '<br><small>expected: <code>' + escapeHtml(c.expected) + '</code></small>';
    if (c.actual) msg += '<br><small>actual: <code>' + escapeHtml(c.actual) + '</code></small>';
    tdDetail.innerHTML = msg;
    tr.appendChild(tdName);
    tr.appendChild(tdStatus);
    tr.appendChild(tdDetail);
    tbody.appendChild(tr);
  }
}
function escapeHtml(s) {
  return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
}
async function runChecks(suiteName, runners, meta) {
  const checks = [];
  for (const [name, fn] of runners) {
    try {
      const res = await fn();
      checks.push({
        name,
        passed: Boolean(res.passed),
        detail: res.detail || '',
        expected: res.expected || '',
        actual: res.actual || ''
      });
    } catch (err) {
      checks.push({
        name,
        passed: false,
        detail: 'Unhandled probe exception',
        actual: err && err.stack ? String(err.message || err) : String(err)
      });
    }
  }
  const passed = checks.every(c => c.passed);
  renderReport({
    suite: suiteName,
    done: true,
    passed,
    checks,
    meta: meta || {}
  });
}
`

func renderPageShell(title, subtitle, script string) string {
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>%s — Argentum Stealth Detector</title>
%s
</head>
<body>
<div class="wrap">
  <div class="summary">
    <h1 style="margin:0">%s</h1>
    <span id="overall-status" class="badge">RUNNING</span>
  </div>
  <p class="sub">%s (<a href="/">All Suites</a>)</p>
  <table>
    <thead><tr><th>Check</th><th>Status</th><th>Details</th></tr></thead>
    <tbody id="results-body"></tbody>
  </table>
</div>
<script>
%s
%s
</script>
</body>
</html>`, title, sharedStyles, title, subtitle, sharedRunnerJS, script)
}

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	html := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Argentum Mock Detection Suite</title>
%s
</head>
<body>
<div class="wrap">
  <h1>Argentum Stealth Mock Detection Suite</h1>
  <p class="sub">Six local mock anti-bot &amp; fingerprinting websites for TDD verification and regression testing.</p>
  <div class="grid">
    <div class="card">
      <h2>1. Automation &amp; CDP Leaks</h2>
      <p>Probes <code>navigator.webdriver</code>, CDP <code>Runtime.enable</code> Error/Proxy traps, <code>window.chrome.runtime</code>, headless dimensions, PDF plugins, <code>Notification.permission</code>, iframe parity, and CDC artifacts.</p>
      <a href="/sites/automation">Open /sites/automation &rarr;</a>
    </div>
    <div class="card">
      <h2>2. Chrome Brand, Headers &amp; Workers</h2>
      <p>Cross-checks exact UA, HTTP headers, low/high-entropy Client Hints (<code>Sec-CH-UA*</code>), <code>navigator.userAgentData</code>, Dedicated/Shared/Service Workers, and keepalive fetches.</p>
      <a href="/sites/identity">Open /sites/identity &rarr;</a>
    </div>
    <div class="card">
      <h2>3. Screen, CSS Media &amp; Hardware</h2>
      <p>Verifies <code>screen.*</code>, DPR, <code>matchMedia</code> pointer/hover/resolution/gamut/device-size, iframe parity, CPU/RAM/touch specs, and Battery API.</p>
      <a href="/sites/hardware">Open /sites/hardware &rarr;</a>
    </div>
    <div class="card">
      <h2>4. Canvas, WebGL &amp; WebGPU</h2>
      <p>Tests Canvas 2D, <code>measureText</code>, and Worker <code>OffscreenCanvas</code> determinism, WebGL1/2 caps/extensions/shaders, and WebGPU adapter info.</p>
      <a href="/sites/graphics">Open /sites/graphics &rarr;</a>
    </div>
    <div class="card">
      <h2>5. Audio, MediaDevices, Voices &amp; Fonts</h2>
      <p>Checks AudioContext <code>sampleRate</code>/<code>outputLatency</code>/determinism, <code>enumerateDevices()</code>, <code>speechSynthesis.getVoices()</code>, and OS font allowlist + DOM/Canvas parity.</p>
      <a href="/sites/audio-media">Open /sites/audio-media &rarr;</a>
    </div>
    <div class="card">
      <h2>6. Timezone, Locale, Geo &amp; WebRTC</h2>
      <p>Validates main/worker timezone, <code>Date.toString()</code> offset, <code>Intl</code> locale parity, Geolocation accuracy, and WebRTC candidate/SDP/<code>getStats()</code> + mDNS/IPv4/IPv6 spoofing.</p>
      <a href="/sites/network-geo">Open /sites/network-geo &rarr;</a>
    </div>
    <div class="card">
      <h2>7. Foreground Tabs &amp; Throttling</h2>
      <p>Measures <code>document.visibilityState</code>, <code>document.hasFocus()</code>, <code>requestAnimationFrame</code> cadence, 100ms <code>setInterval</code> jitter, and background CDP input dispatch.</p>
      <a href="/sites/foreground-tabs">Open /sites/foreground-tabs &rarr;</a>
    </div>
  </div>
</div>
</body>
</html>`, sharedStyles)
	writeHTML(w, html)
}

func handleAutomationSite(w http.ResponseWriter, r *http.Request) {
	script := `
(async () => {
  const runners = [
    ['navigator_webdriver_false', () => {
      const val = navigator.webdriver;
      const own = Object.prototype.hasOwnProperty.call(navigator, 'webdriver');
      const protoDesc = Object.getOwnPropertyDescriptor(Navigator.prototype, 'webdriver');
      const getterStr = protoDesc && protoDesc.get ? Function.prototype.toString.call(protoDesc.get) : '';
      const nativeGetter = getterStr.includes('[native code]');
      const passed = val === false && !own && nativeGetter;
      return {
        passed,
        detail: 'navigator.webdriver must be false via native Navigator.prototype getter',
        expected: 'webdriver=false, ownProp=false, nativeGetter=true',
        actual: 'webdriver=' + String(val) + ', ownProp=' + own + ', nativeGetter=' + nativeGetter
      };
    }],
    ['cdp_runtime_enable_leak', () => {
      let leaked = false;
      class ProbeError extends Error {
        get name() {
          leaked = true;
          return 'ProbeError';
        }
        get message() {
          leaked = true;
          return 'cdp-runtime-probe';
        }
      }
      console.debug(new ProbeError());
      return {
        passed: !leaked,
        detail: 'console.debug(Error subclass) must not trigger prototype getters via CDP Runtime.enable preview',
        expected: 'leaked=false',
        actual: 'leaked=' + leaked
      };
    }],
    ['cdp_proxy_console_leak', () => {
      let proxyLeaked = false;
      const trap = new Proxy({}, {
        get() {
          proxyLeaked = true;
          return undefined;
        },
        getOwnPropertyDescriptor() {
          proxyLeaked = true;
          return undefined;
        }
      });
      const obj = Object.create(trap);
      console.groupEnd(obj);
      console.table([obj]);
      return {
        passed: !proxyLeaked,
        detail: 'console.groupEnd/table must not trip Proxy traps via CDP Runtime.enable preview serialization',
        expected: 'proxyLeaked=false',
        actual: 'proxyLeaked=' + proxyLeaked
      };
    }],
    ['window_chrome_present', () => {
      const hasChrome = typeof window.chrome === 'object' && window.chrome !== null;
      const hasRuntime = hasChrome && typeof window.chrome.runtime === 'object' && window.chrome.runtime !== null;
      const keys = hasChrome ? Object.keys(window.chrome) : [];
      return {
        passed: hasChrome && hasRuntime,
        detail: 'window.chrome and window.chrome.runtime should exist as in standard Chrome',
        expected: 'window.chrome object with runtime object',
        actual: hasChrome ? ('keys=' + JSON.stringify(keys)) : String(window.chrome)
      };
    }],
    ['headless_window_dimensions', () => {
      const ok = window.outerWidth > 0 && window.outerHeight > 0 &&
        window.outerWidth >= window.innerWidth && window.outerHeight >= window.innerHeight;
      return {
        passed: ok,
        detail: 'outerWidth/outerHeight must be non-zero and >= innerWidth/innerHeight',
        expected: 'outer >= inner > 0',
        actual: 'outer=' + window.outerWidth + 'x' + window.outerHeight + ', inner=' + window.innerWidth + 'x' + window.innerHeight
      };
    }],
    ['plugins_and_pdf_viewer', () => {
      const pdf = navigator.pdfViewerEnabled === true;
      const count = navigator.plugins ? navigator.plugins.length : 0;
      return {
        passed: pdf && count >= 5,
        detail: 'Standard Chrome exposes pdfViewerEnabled=true and >= 5 built-in PDF plugins',
        expected: 'pdfViewerEnabled=true, plugins>=5',
        actual: 'pdfViewerEnabled=' + navigator.pdfViewerEnabled + ', plugins=' + count
      };
    }],
    ['notification_permission_default', () => {
      const hasNotif = typeof Notification !== 'undefined';
      const perm = hasNotif ? Notification.permission : 'unavailable';
      return {
        passed: hasNotif && perm === 'default',
        detail: 'Fresh profile Notification.permission should be "default" (headless often leaks "denied")',
        expected: 'default',
        actual: perm
      };
    }],
    ['iframe_stealth_parity', async () => {
      const iframe = document.createElement('iframe');
      iframe.style.display = 'none';
      iframe.srcdoc = '<!doctype html><html><body>probe</body></html>';
      const loaded = await new Promise((resolve) => {
        const t = setTimeout(() => resolve(false), 2000);
        iframe.onload = () => { clearTimeout(t); resolve(true); };
        document.body.appendChild(iframe);
      });
      if (!loaded || !iframe.contentWindow) {
        iframe.remove();
        return { passed: false, detail: 'Same-origin iframe failed to load', expected: 'loaded iframe', actual: 'load timeout' };
      }
      const cw = iframe.contentWindow;
      const wd = cw.navigator.webdriver;
      const plat = cw.navigator.platform;
      const sw = cw.screen.width;
      iframe.remove();
      const ok = wd === false && plat === navigator.platform && sw === screen.width;
      return {
        passed: ok,
        detail: 'Same-origin iframe must match webdriver=false, platform, and screen dimensions',
        expected: 'webdriver=false, platform=' + navigator.platform + ', screenWidth=' + screen.width,
        actual: 'webdriver=' + wd + ', platform=' + plat + ', screenWidth=' + sw
      };
    }],
    ['no_cdc_artifacts', () => {
      const badRe = /^(\$?cdc_|__webdriver|__selenium|__fxdriver|__driver)/i;
      const hits = [];
      for (const k of Object.getOwnPropertyNames(window)) {
        if (badRe.test(k)) hits.push('window.' + k);
      }
      for (const k of Object.getOwnPropertyNames(document)) {
        if (badRe.test(k)) hits.push('document.' + k);
      }
      return {
        passed: hits.length === 0,
        detail: 'No WebDriver/ChromeDriver cdc_* properties on window or document',
        expected: '0 artifacts',
        actual: hits.length === 0 ? '0 artifacts' : hits.join(', ')
      };
    }]
  ];
  await runChecks('automation', runners);
})();`
	writeHTML(w, renderPageShell("1. Automation & CDP Leak Detector", "Detects WebDriver flags, CDP Runtime.enable side-channels, iframe leaks, and headless anomalies.", script))
}

func handleIdentitySite(w http.ResponseWriter, r *http.Request) {
	navHeadersJSON, _ := json.Marshal(snapshotHeaders(r))
	script := fmt.Sprintf(`
(async () => {
  const navHeaders = %s;
  const params = new URLSearchParams(location.search);
  const expectedUA = params.get('expected_ua') || '';
  const expectedPlatform = params.get('expected_platform') || '';
  const expectedChPlatform = params.get('expected_ch_platform') || '';
  const expectedChPlatformVersion = params.get('expected_ch_platform_version') || '';
  const expectedChArch = params.get('expected_ch_arch') || '';
  const expectedChBitness = params.get('expected_ch_bitness') || '';
  const expectedChFullVersion = params.get('expected_ch_full_version') || '';
  const expectedChModel = params.get('expected_ch_model');
  const expectedChMobile = params.get('expected_ch_mobile');
  const expectedLang = params.get('expected_lang') || '';
  const expectedLanguages = params.get('expected_languages') || '';
  const expectedCores = params.get('expected_cores') || '';
  const expectedMemory = params.get('expected_memory') || '';

  const subHeaders = await fetch('/api/headers', { cache: 'no-store' }).then(r => r.json());
  const workerData = await new Promise((resolve) => {
    try {
      const w = new Worker('/sites/identity/worker.js');
      const timer = setTimeout(() => { w.terminate(); resolve({ error: 'worker timeout' }); }, 3000);
      w.onmessage = (e) => { clearTimeout(timer); w.terminate(); resolve(e.data); };
      w.onerror = (e) => { clearTimeout(timer); w.terminate(); resolve({ error: e.message || 'worker error' }); };
    } catch (err) {
      resolve({ error: String(err) });
    }
  });

  const unquote = (s) => String(s || '').replace(/^"|"$/g, '');
  const primaryLang = (s) => String(s || '').split(',')[0].split(';')[0].trim().toLowerCase();

  const runners = [
    ['brand_google_chrome_no_leaks', () => {
      const ua = navigator.userAgent || '';
      const navUA = navHeaders.userAgent || '';
      const chUA = subHeaders.secChUa || navHeaders.secChUa || '';
      const jsBrands = (navigator.userAgentData && navigator.userAgentData.brands)
        ? navigator.userAgentData.brands.map(b => b.brand)
        : [];
      const badWordRe = /(HeadlessChrome|Argentum|Chromium)/i;
      const uaClean = !badWordRe.test(ua) && !badWordRe.test(navUA);
      const hasChromeHeader = chUA.includes('Google Chrome') && !/Argentum/i.test(chUA);
      const hasChromeJS = jsBrands.includes('Google Chrome') && !jsBrands.some(b => /Argentum/i.test(b));
      const passed = uaClean && hasChromeHeader && hasChromeJS;
      return {
        passed,
        detail: 'UA, Sec-CH-UA, and navigator.userAgentData.brands must claim Google Chrome with no Argentum/HeadlessChrome/Chromium leaks',
        expected: 'uaClean=true, Google Chrome in Sec-CH-UA and userAgentData.brands',
        actual: 'ua="' + ua + '", Sec-CH-UA="' + chUA + '", brands=' + JSON.stringify(jsBrands)
      };
    }],
    ['http_js_worker_ua_match', () => {
      const values = [
        navHeaders.userAgent,
        subHeaders.userAgent,
        navigator.userAgent,
        workerData.userAgent,
        workerData.fetchHeaders && workerData.fetchHeaders.userAgent
      ];
      const allNonEmpty = values.every(v => typeof v === 'string' && v.length > 0);
      const allEqual = allNonEmpty && values.every(v => v === values[0]);
      return {
        passed: allEqual,
        detail: 'HTTP nav UA, subresource UA, JS navigator.userAgent, Worker UA, and Worker fetch UA must match',
        expected: navigator.userAgent,
        actual: JSON.stringify({
          nav: navHeaders.userAgent,
          sub: subHeaders.userAgent,
          js: navigator.userAgent,
          worker: workerData.userAgent,
          workerFetch: workerData.fetchHeaders && workerData.fetchHeaders.userAgent
        })
      };
    }],
    ['exact_ua_match', () => {
      if (!expectedUA) {
        return { passed: Boolean(navigator.userAgent), detail: 'No expected_ua constraint', expected: 'non-empty UA', actual: navigator.userAgent };
      }
      const ok = navHeaders.userAgent === expectedUA &&
        subHeaders.userAgent === expectedUA &&
        navigator.userAgent === expectedUA &&
        workerData.userAgent === expectedUA;
      return {
        passed: ok,
        detail: 'HTTP nav/subresource UA, JS navigator.userAgent, and Worker UA must equal configured User-Agent',
        expected: expectedUA,
        actual: JSON.stringify({ nav: navHeaders.userAgent, sub: subHeaders.userAgent, js: navigator.userAgent, worker: workerData.userAgent })
      };
    }],
    ['http_js_worker_lang_match', () => {
      const httpLang = primaryLang(subHeaders.acceptLanguage || navHeaders.acceptLanguage);
      const jsLang = String(navigator.language || '').toLowerCase();
      const jsList = Array.isArray(navigator.languages) ? navigator.languages.map(x => String(x)) : [];
      const jsFirst = jsList.length > 0 ? jsList[0].toLowerCase() : '';
      const workerLang = String(workerData.language || '').toLowerCase();
      const workerList = Array.isArray(workerData.languages) ? workerData.languages.map(x => String(x)) : [];
      const workerHttpLang = primaryLang(workerData.fetchHeaders && workerData.fetchHeaders.acceptLanguage);
      let ok = httpLang !== '' && httpLang === jsLang && jsLang === jsFirst && jsLang === workerLang && jsLang === workerHttpLang;
      if (expectedLang) {
        ok = ok && jsLang === expectedLang.toLowerCase();
      }
      if (expectedLanguages) {
        const wantList = expectedLanguages.split(',').map(x => x.trim().toLowerCase()).filter(Boolean);
        const gotJS = jsList.map(x => x.toLowerCase());
        const gotWorker = workerList.map(x => x.toLowerCase());
        ok = ok && JSON.stringify(gotJS) === JSON.stringify(wantList) && JSON.stringify(gotWorker) === JSON.stringify(wantList);
      }
      return {
        passed: ok,
        detail: 'Accept-Language, navigator.language, ordered navigator.languages, and Worker languages must align',
        expected: (expectedLang || jsLang) + (expectedLanguages ? ' list=' + expectedLanguages : ''),
        actual: JSON.stringify({
          httpAcceptLang: subHeaders.acceptLanguage || navHeaders.acceptLanguage,
          jsLang: navigator.language,
          jsLanguages: jsList,
          workerLang: workerData.language,
          workerLanguages: workerList,
          workerHttpAcceptLang: workerData.fetchHeaders && workerData.fetchHeaders.acceptLanguage
        })
      };
    }],
    ['platform_and_ch_consistency', () => {
      const jsPlat = navigator.platform || '';
      const workerPlat = workerData.platform || '';
      const chHeaderPlat = unquote(subHeaders.secChUaPlatform || navHeaders.secChUaPlatform);
      const chJSPlat = navigator.userAgentData ? navigator.userAgentData.platform : '';

      const pairMap = { Win32: 'Windows', 'Linux x86_64': 'Linux', MacIntel: 'macOS' };
      const mappedOk = pairMap[jsPlat] === chJSPlat;
      let ok = jsPlat !== '' && jsPlat === workerPlat && chHeaderPlat !== '' && chHeaderPlat === chJSPlat && mappedOk;
      if (expectedPlatform) ok = ok && jsPlat === expectedPlatform;
      if (expectedChPlatform) ok = ok && chHeaderPlat === expectedChPlatform && chJSPlat === expectedChPlatform;

      return {
        passed: ok,
        detail: 'navigator.platform, Worker platform, Sec-CH-UA-Platform, and userAgentData.platform must align',
        expected: (expectedPlatform || 'consistent') + ' / ' + (expectedChPlatform || 'consistent'),
        actual: JSON.stringify({ jsPlat, workerPlat, chHeaderPlat, chJSPlat })
      };
    }],
    ['high_entropy_client_hints_match', async () => {
      if (!navigator.userAgentData || !navigator.userAgentData.getHighEntropyValues) {
        return { passed: false, detail: 'navigator.userAgentData.getHighEntropyValues unavailable', expected: 'UserAgentData API', actual: 'unavailable' };
      }
      const he = await navigator.userAgentData.getHighEntropyValues([
        'architecture', 'bitness', 'model', 'platformVersion', 'fullVersionList', 'uaFullVersion'
      ]);
      const hdrPV = unquote(subHeaders.secChUaPlatformVersion);
      const hdrArch = unquote(subHeaders.secChUaArch);
      const hdrBitness = unquote(subHeaders.secChUaBitness);
      const hdrModel = unquote(subHeaders.secChUaModel);
      const hdrMobile = subHeaders.secChUaMobile || navHeaders.secChUaMobile || '';
      const hdrFullList = subHeaders.secChUaFullVersionList || '';

      let ok = true;
      if (expectedChPlatformVersion) {
        ok = ok && he.platformVersion === expectedChPlatformVersion && hdrPV === expectedChPlatformVersion;
      }
      if (expectedChArch) {
        ok = ok && he.architecture === expectedChArch && hdrArch === expectedChArch;
      }
      if (expectedChBitness) {
        ok = ok && he.bitness === expectedChBitness && hdrBitness === expectedChBitness;
      }
      if (expectedChModel !== null) {
        ok = ok && String(he.model || '') === expectedChModel && hdrModel === expectedChModel;
      }
      if (expectedChMobile !== null) {
        const wantBool = expectedChMobile === 'true' || expectedChMobile === '1';
        const wantHdr = wantBool ? '?1' : '?0';
        ok = ok && navigator.userAgentData.mobile === wantBool && hdrMobile === wantHdr;
      }
      if (expectedChFullVersion) {
        const hasJSFull = Array.isArray(he.fullVersionList) &&
          he.fullVersionList.some(b => b.brand === 'Google Chrome' && b.version === expectedChFullVersion);
        const hasHdrFull = hdrFullList.includes('Google Chrome') && hdrFullList.includes(expectedChFullVersion);
        ok = ok && he.uaFullVersion === expectedChFullVersion && hasJSFull && hasHdrFull;
      }
      return {
        passed: ok,
        detail: 'High-entropy JS Client Hints and HTTP Sec-CH-UA-* headers must match target profile',
        expected: JSON.stringify({
          platformVersion: expectedChPlatformVersion || '*',
          arch: expectedChArch || '*',
          bitness: expectedChBitness || '*',
          fullVersion: expectedChFullVersion || '*',
          mobile: expectedChMobile
        }),
        actual: JSON.stringify({
          js: {
            platformVersion: he.platformVersion,
            arch: he.architecture,
            bitness: he.bitness,
            model: he.model,
            mobile: navigator.userAgentData.mobile,
            uaFullVersion: he.uaFullVersion,
            fullVersionList: he.fullVersionList
          },
          http: {
            platformVersion: hdrPV,
            arch: hdrArch,
            bitness: hdrBitness,
            model: hdrModel,
            mobile: hdrMobile,
            fullVersionList: hdrFullList
          }
        })
      };
    }],
    ['worker_hardware_parity', () => {
      let ok = !workerData.error &&
        workerData.hardwareConcurrency === navigator.hardwareConcurrency &&
        workerData.deviceMemory === navigator.deviceMemory;
      if (expectedCores) {
        ok = ok && navigator.hardwareConcurrency === Number(expectedCores);
      }
      if (expectedMemory) {
        ok = ok && navigator.deviceMemory === Number(expectedMemory);
      }
      return {
        passed: ok,
        detail: 'Worker hardwareConcurrency and deviceMemory must match main window and profile',
        expected: 'cores=' + (expectedCores || navigator.hardwareConcurrency) + ', mem=' + (expectedMemory || navigator.deviceMemory),
        actual: workerData.error ? ('error=' + workerData.error) :
          ('main(cores=' + navigator.hardwareConcurrency + ',mem=' + navigator.deviceMemory + ') worker(cores=' + workerData.hardwareConcurrency + ',mem=' + workerData.deviceMemory + ')')
      };
    }],
    ['shared_worker_parity', async () => {
      if (typeof SharedWorker !== 'function') {
        return { passed: false, detail: 'SharedWorker unavailable', expected: 'SharedWorker parity', actual: 'unavailable' };
      }
      const sw = await new Promise((resolve) => {
        try {
          const w = new SharedWorker('/sites/identity/shared-worker.js');
          const t = setTimeout(() => resolve({ error: 'shared worker timeout' }), 3000);
          w.port.onmessage = (e) => { clearTimeout(t); resolve(e.data); };
          w.onerror = (e) => { clearTimeout(t); resolve({ error: e.message || 'shared worker error' }); };
          w.port.start();
        } catch (err) {
          resolve({ error: String(err) });
        }
      });
      if (sw.error) {
        return { passed: false, detail: 'SharedWorker failed', expected: 'matching navigator/headers', actual: sw.error };
      }
      let ok = sw.userAgent === navigator.userAgent &&
        sw.platform === navigator.platform &&
        sw.language === navigator.language &&
        sw.hardwareConcurrency === navigator.hardwareConcurrency &&
        sw.deviceMemory === navigator.deviceMemory &&
        sw.fetchHeaders && sw.fetchHeaders.userAgent === navigator.userAgent;
      if (expectedUA) ok = ok && sw.userAgent === expectedUA;
      if (expectedPlatform) ok = ok && sw.platform === expectedPlatform;
      if (expectedLang) ok = ok && String(sw.language || '').toLowerCase() === expectedLang.toLowerCase();
      if (expectedCores) ok = ok && sw.hardwareConcurrency === Number(expectedCores);
      return {
        passed: ok,
        detail: 'SharedWorker navigator and fetch headers must match main window and profile',
        expected: 'ua=' + (expectedUA || navigator.userAgent) + ', plat=' + (expectedPlatform || navigator.platform) + ', cores=' + (expectedCores || navigator.hardwareConcurrency),
        actual: JSON.stringify(sw)
      };
    }],
    ['service_worker_parity', async () => {
      if (!('serviceWorker' in navigator)) {
        return { passed: false, detail: 'navigator.serviceWorker unavailable', expected: 'ServiceWorker parity', actual: 'unavailable' };
      }
      let reg = null;
      try {
        reg = await navigator.serviceWorker.register('/sites/identity/sw.js', { scope: '/sites/identity/' });
        const worker = await new Promise((resolve, reject) => {
          const t = setTimeout(() => reject(new Error('sw activation timeout')), 3000);
          const pick = () => reg.active || reg.waiting || reg.installing;
          const w = pick();
          if (!w) { clearTimeout(t); reject(new Error('no worker instance')); return; }
          if (w.state === 'activated') { clearTimeout(t); resolve(w); return; }
          w.addEventListener('statechange', () => {
            if (w.state === 'activated') { clearTimeout(t); resolve(w); }
          });
        });
        const swData = await new Promise((resolve, reject) => {
          const ch = new MessageChannel();
          const t = setTimeout(() => reject(new Error('sw reply timeout')), 3000);
          ch.port1.onmessage = (e) => { clearTimeout(t); resolve(e.data); };
          worker.postMessage({ type: 'probe' }, [ch.port2]);
        });
        let ok = swData && !swData.error &&
          swData.userAgent === navigator.userAgent &&
          swData.platform === navigator.platform &&
          swData.language === navigator.language &&
          swData.hardwareConcurrency === navigator.hardwareConcurrency &&
          swData.fetchHeaders && swData.fetchHeaders.userAgent === navigator.userAgent;
        if (expectedUA) ok = ok && swData.userAgent === expectedUA;
        if (expectedPlatform) ok = ok && swData.platform === expectedPlatform;
        if (expectedLang) ok = ok && String(swData.language || '').toLowerCase() === expectedLang.toLowerCase();
        if (expectedCores) ok = ok && swData.hardwareConcurrency === Number(expectedCores);
        return {
          passed: ok,
          detail: 'ServiceWorker navigator and fetch headers must match main window and profile',
          expected: 'ua=' + (expectedUA || navigator.userAgent) + ', plat=' + (expectedPlatform || navigator.platform),
          actual: JSON.stringify(swData)
        };
      } finally {
        if (reg) {
          try { await reg.unregister(); } catch (_) {}
        }
      }
    }],
    ['keepalive_beacon_headers', async () => {
      const kaHeaders = await fetch('/api/headers', { cache: 'no-store', keepalive: true }).then(r => r.json());
      let ok = kaHeaders.userAgent === subHeaders.userAgent && kaHeaders.secChUa === subHeaders.secChUa;
      if (expectedUA) ok = ok && kaHeaders.userAgent === expectedUA;
      return {
        passed: ok,
        detail: 'Keepalive fetch headers must preserve spoofed User-Agent and Sec-CH-UA',
        expected: JSON.stringify({ userAgent: expectedUA || subHeaders.userAgent, secChUa: subHeaders.secChUa }),
        actual: JSON.stringify({ userAgent: kaHeaders.userAgent, secChUa: kaHeaders.secChUa })
      };
    }]
  ];
  await runChecks('identity', runners);
})();`, navHeadersJSON)
	writeHTML(w, renderPageShell("2. Chrome Brand, Headers & Workers", "Checks User-Agent, Client Hints, navigator.userAgentData, and Dedicated/Shared/Service Worker parity.", script))
}

func handleIdentityWorker(w http.ResponseWriter, r *http.Request) {
	js := `
(async () => {
  let fetchHeaders = null;
  try {
    fetchHeaders = await fetch('/api/headers', { cache: 'no-store' }).then(r => r.json());
  } catch (e) {
    fetchHeaders = { error: String(e) };
  }
  self.postMessage({
    userAgent: self.navigator.userAgent,
    platform: self.navigator.platform,
    language: self.navigator.language,
    languages: self.navigator.languages,
    hardwareConcurrency: self.navigator.hardwareConcurrency,
    deviceMemory: self.navigator.deviceMemory,
    fetchHeaders
  });
})();`
	writeJS(w, js)
}

func handleIdentitySharedWorker(w http.ResponseWriter, r *http.Request) {
	js := `
self.onconnect = async (event) => {
  const port = event.ports[0];
  let fetchHeaders = null;
  try {
    fetchHeaders = await fetch('/api/headers', { cache: 'no-store' }).then(r => r.json());
  } catch (e) {
    fetchHeaders = { error: String(e) };
  }
  port.postMessage({
    userAgent: self.navigator.userAgent,
    platform: self.navigator.platform,
    language: self.navigator.language,
    languages: self.navigator.languages,
    hardwareConcurrency: self.navigator.hardwareConcurrency,
    deviceMemory: self.navigator.deviceMemory,
    fetchHeaders
  });
};`
	writeJS(w, js)
}

func handleIdentityServiceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Service-Worker-Allowed", "/sites/identity/")
	js := `
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});
self.addEventListener('message', (event) => {
  const port = event.ports && event.ports[0];
  if (!port) return;
  (async () => {
    let fetchHeaders = null;
    try {
      fetchHeaders = await fetch('/api/headers', { cache: 'no-store' }).then(r => r.json());
    } catch (e) {
      fetchHeaders = { error: String(e) };
    }
    port.postMessage({
      userAgent: self.navigator.userAgent,
      platform: self.navigator.platform,
      language: self.navigator.language,
      languages: self.navigator.languages,
      hardwareConcurrency: self.navigator.hardwareConcurrency,
      fetchHeaders
    });
  })();
});`
	writeJS(w, js)
}

func handleHardwareSite(w http.ResponseWriter, r *http.Request) {
	script := `
(async () => {
  const params = new URLSearchParams(location.search);
  const expW = params.get('width');
  const expH = params.get('height');
  const expAvailW = params.get('avail_width');
  const expAvailH = params.get('avail_height');
  const expDepth = params.get('color_depth');
  const expDpr = params.get('dpr');
  const expCores = params.get('cores');
  const expMem = params.get('memory');
  const expTouch = params.get('touch');

  const runners = [
    ['screen_dimensions_match', () => {
      let ok = screen.width > 0 && screen.height > 0 &&
        screen.availWidth <= screen.width && screen.availHeight <= screen.height &&
        screen.colorDepth >= 24 && screen.pixelDepth === screen.colorDepth &&
        window.devicePixelRatio > 0;
      if (expW) ok = ok && screen.width === Number(expW);
      if (expH) ok = ok && screen.height === Number(expH);
      if (expAvailW) ok = ok && screen.availWidth === Number(expAvailW);
      if (expAvailH) ok = ok && screen.availHeight === Number(expAvailH);
      if (expDepth) ok = ok && screen.colorDepth === Number(expDepth);
      if (expDpr) ok = ok && Math.abs(window.devicePixelRatio - Number(expDpr)) < 0.001;
      return {
        passed: ok,
        detail: 'Screen dimensions, availWidth/availHeight, colorDepth/pixelDepth, and devicePixelRatio must match target profile',
        expected: (expW || '*') + 'x' + (expH || '*') + ' avail=' + (expAvailW || '*') + 'x' + (expAvailH || '*') + ' depth=' + (expDepth || '>=24') + ' dpr=' + (expDpr || '*'),
        actual: screen.width + 'x' + screen.height + ' avail=' + screen.availWidth + 'x' + screen.availHeight + ' depth=' + screen.colorDepth + '/' + screen.pixelDepth + ' dpr=' + window.devicePixelRatio
      };
    }],
    ['css_media_consistency', () => {
      const fine = window.matchMedia('(pointer: fine)').matches;
      const hover = window.matchMedia('(hover: hover)').matches;
      const dpr = window.devicePixelRatio;
      const resMatch = window.matchMedia('(min-resolution: ' + (dpr - 0.01) + 'dppx)').matches &&
        window.matchMedia('(max-resolution: ' + (dpr + 0.01) + 'dppx)').matches;
      const srgbMatch = window.matchMedia('(color-gamut: srgb)').matches;
      const colorSchemeMatch = window.matchMedia('(prefers-color-scheme: light), (prefers-color-scheme: dark)').matches;
      let devSizeMatch = true;
      if (expW && expH) {
        devSizeMatch = window.matchMedia('(device-width: ' + expW + 'px)').matches &&
          window.matchMedia('(device-height: ' + expH + 'px)').matches;
      }
      const wantTouch = expTouch && Number(expTouch) > 0;
      const pointerOk = wantTouch ? !fine : (fine && hover);
      return {
        passed: pointerOk && resMatch && srgbMatch && colorSchemeMatch && devSizeMatch,
        detail: 'CSS media queries (pointer, hover, resolution, color-gamut, color-scheme, device-width/height) must agree with profile',
        expected: 'pointerOk=true, resMatch=true, srgb=true, colorScheme=true, devSizeMatch=true',
        actual: 'fine=' + fine + ', hover=' + hover + ', resMatch=' + resMatch + ', srgb=' + srgbMatch + ', colorScheme=' + colorSchemeMatch + ', devSizeMatch=' + devSizeMatch + ', dpr=' + dpr
      };
    }],
    ['hardware_specs_match', () => {
      let ok = navigator.hardwareConcurrency > 0 && navigator.deviceMemory > 0;
      if (expCores) ok = ok && navigator.hardwareConcurrency === Number(expCores);
      if (expMem) ok = ok && navigator.deviceMemory === Number(expMem);
      return {
        passed: ok,
        detail: 'hardwareConcurrency and deviceMemory must match target profile',
        expected: 'cores=' + (expCores || '>0') + ', memory=' + (expMem || '>0'),
        actual: 'cores=' + navigator.hardwareConcurrency + ', memory=' + navigator.deviceMemory
      };
    }],
    ['max_touch_points_match', () => {
      let ok = typeof navigator.maxTouchPoints === 'number';
      if (expTouch !== null) ok = ok && navigator.maxTouchPoints === Number(expTouch);
      return {
        passed: ok,
        detail: 'navigator.maxTouchPoints must match target profile',
        expected: expTouch !== null ? expTouch : 'number',
        actual: String(navigator.maxTouchPoints)
      };
    }],
    ['battery_desktop_mains', async () => {
      if (typeof navigator.getBattery !== 'function') {
        return { passed: false, detail: 'navigator.getBattery missing', expected: 'function', actual: typeof navigator.getBattery };
      }
      const b = await navigator.getBattery();
      const ok = b.charging === true && b.level === 1 && b.chargingTime === 0;
      return {
        passed: ok,
        detail: 'Desktop profile on mains power should report charging=true, level=1, chargingTime=0',
        expected: 'charging=true, level=1, chargingTime=0',
        actual: 'charging=' + b.charging + ', level=' + b.level + ', chargingTime=' + b.chargingTime
      };
    }],
    ['iframe_screen_and_hardware_match', async () => {
      const iframe = document.createElement('iframe');
      iframe.style.display = 'none';
      iframe.srcdoc = '<!doctype html><html><body>hw-probe</body></html>';
      const loaded = await new Promise((resolve) => {
        const t = setTimeout(() => resolve(false), 2000);
        iframe.onload = () => { clearTimeout(t); resolve(true); };
        document.body.appendChild(iframe);
      });
      if (!loaded || !iframe.contentWindow) {
        iframe.remove();
        return { passed: false, detail: 'Same-origin iframe failed to load', expected: 'loaded iframe', actual: 'load timeout' };
      }
      const cw = iframe.contentWindow;
      const got = {
        width: cw.screen.width,
        height: cw.screen.height,
        dpr: cw.devicePixelRatio,
        cores: cw.navigator.hardwareConcurrency,
        memory: cw.navigator.deviceMemory
      };
      iframe.remove();
      let ok = got.width === screen.width &&
        got.height === screen.height &&
        got.dpr === window.devicePixelRatio &&
        got.cores === navigator.hardwareConcurrency &&
        got.memory === navigator.deviceMemory;
      if (expW) ok = ok && got.width === Number(expW);
      if (expH) ok = ok && got.height === Number(expH);
      if (expCores) ok = ok && got.cores === Number(expCores);
      if (expMem) ok = ok && got.memory === Number(expMem);
      return {
        passed: ok,
        detail: 'Same-origin iframe must match spoofed screen dimensions, DPR, cores, and deviceMemory',
        expected: JSON.stringify({ width: expW || screen.width, height: expH || screen.height, cores: expCores || navigator.hardwareConcurrency, memory: expMem || navigator.deviceMemory }),
        actual: JSON.stringify(got)
      };
    }]
  ];
  await runChecks('hardware', runners);
})();`
	writeHTML(w, renderPageShell("3. Screen, CSS Media & Hardware", "Checks screen geometry, CSS media queries, iframe parity, CPU/memory/touch specs, and Battery API.", script))
}

func handleGraphicsSite(w http.ResponseWriter, r *http.Request) {
	script := `
(async () => {
  const params = new URLSearchParams(location.search);
  const expVendor = params.get('webgl_vendor') || '';
  const expRenderer = params.get('webgl_renderer') || '';
  const expMaxTex = params.get('max_texture_size') || '';
  const expMaxVtx = params.get('max_vertex_attribs') || '';
  const expGpuVendor = params.get('webgpu_vendor') || '';
  const expGpuArch = params.get('webgpu_arch') || '';
  const expGpuDesc = params.get('webgpu_desc') || '';

  async function sha256Hex(bytes) {
    if (window.crypto && crypto.subtle) {
      const buf = await crypto.subtle.digest('SHA-256', bytes);
      return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, '0')).join('');
    }
    let h = 2166136261;
    for (let i = 0; i < bytes.length; i++) {
      h ^= bytes[i];
      h = Math.imul(h, 16777619);
    }
    return (h >>> 0).toString(16).padStart(8, '0');
  }

  async function drawCanvasSample() {
    const c = document.createElement('canvas');
    c.width = 280;
    c.height = 80;
    const ctx = c.getContext('2d');
    const grad = ctx.createLinearGradient(0, 0, 280, 80);
    grad.addColorStop(0, '#1a2b3c');
    grad.addColorStop(1, '#d96b27');
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, 280, 80);
    ctx.fillStyle = '#f8f9fa';
    ctx.font = '18px Arial, sans-serif';
    ctx.fillText('Argentum Canvas 159 🎨', 12, 34);
    ctx.beginPath();
    ctx.arc(230, 42, 22, 0, Math.PI * 1.6);
    ctx.strokeStyle = '#3fb950';
    ctx.lineWidth = 3;
    ctx.stroke();

    const dataURL = c.toDataURL();
    const imgData1 = ctx.getImageData(0, 0, c.width, c.height).data;
    const imgData2 = ctx.getImageData(0, 0, c.width, c.height).data;
    const urlHash = await sha256Hex(new TextEncoder().encode(dataURL));
    const pxHash1 = await sha256Hex(imgData1);
    const pxHash2 = await sha256Hex(imgData2);
    return { urlHash, pxHash1, pxHash2 };
  }

  function probeWebGL(kind) {
    const c = document.createElement('canvas');
    const gl = c.getContext(kind);
    if (!gl) return null;
    const dbg = gl.getExtension('WEBGL_debug_renderer_info');
    const vendor = dbg ? gl.getParameter(dbg.UNMASKED_VENDOR_WEBGL) : gl.getParameter(gl.VENDOR);
    const renderer = dbg ? gl.getParameter(dbg.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER);
    const maxTex = gl.getParameter(gl.MAX_TEXTURE_SIZE);
    const maxVtx = gl.getParameter(gl.MAX_VERTEX_ATTRIBS);
    return { vendor: String(vendor || ''), renderer: String(renderer || ''), maxTex, maxVtx, gl };
  }

  const meta = {};
  const gl1 = probeWebGL('webgl');
  const gl2 = probeWebGL('webgl2');

  const runners = [
    ['canvas_double_read_deterministic', async () => {
      const s1 = await drawCanvasSample();
      const s2 = await drawCanvasSample();
      meta.canvasHash = s1.pxHash1;
      meta.canvasUrlHash = s1.urlHash;
      const ok = s1.pxHash1 === s1.pxHash2 && s1.pxHash1 === s2.pxHash1 && s1.urlHash === s2.urlHash;
      return {
        passed: ok,
        detail: 'Repeated Canvas 2D getImageData and toDataURL reads within a session must be identical',
        expected: 'all intra-session hashes equal',
        actual: JSON.stringify({ s1, s2 })
      };
    }],
    ['canvas_measure_text_deterministic', async () => {
      function measureSample() {
        const c = document.createElement('canvas');
        const ctx = c.getContext('2d');
        ctx.font = '16px Arial, sans-serif';
        const m = ctx.measureText('Argentum Stealth Metrics 159 Wm@#');
        return {
          width: m.width,
          left: m.actualBoundingBoxLeft,
          right: m.actualBoundingBoxRight,
          ascent: m.actualBoundingBoxAscent,
          descent: m.actualBoundingBoxDescent
        };
      }
      const m1 = measureSample();
      const m2 = measureSample();
      const s1 = JSON.stringify(m1);
      const s2 = JSON.stringify(m2);
      meta.textMetricsHash = await sha256Hex(new TextEncoder().encode(s1));
      return {
        passed: s1 === s2 && m1.width > 0,
        detail: 'Canvas measureText metrics must be deterministic within a session',
        expected: 'identical measureText metrics across repeated reads',
        actual: JSON.stringify({ m1, m2 })
      };
    }],
    ['offscreen_canvas_worker_matches', async () => {
      const wRes = await new Promise((resolve) => {
        try {
          const w = new Worker('/sites/graphics/worker.js');
          const t = setTimeout(() => { w.terminate(); resolve({ error: 'worker timeout' }); }, 3000);
          w.onmessage = (e) => { clearTimeout(t); w.terminate(); resolve(e.data); };
          w.onerror = (e) => { clearTimeout(t); w.terminate(); resolve({ error: e.message || 'worker error' }); };
        } catch (err) {
          resolve({ error: String(err) });
        }
      });
      if (wRes.error) {
        return { passed: false, detail: 'Worker OffscreenCanvas failed', expected: 'deterministic OffscreenCanvas hash', actual: wRes.error };
      }
      meta.offscreenCanvasHash = wRes.hash1;
      const ok = Boolean(wRes.hash1) && wRes.hash1 === wRes.hash2;
      return {
        passed: ok,
        detail: 'Worker OffscreenCanvas 2D rendering must be deterministic within a session',
        expected: 'hash1 === hash2 (non-empty)',
        actual: JSON.stringify(wRes)
      };
    }],
    ['webgl1_not_software_and_matches', () => {
      if (!gl1) {
        return { passed: false, detail: 'WebGL1 context unavailable', expected: expVendor || 'non-software WebGL1', actual: 'webgl context unavailable' };
      }
      const swRe = /(SwiftShader|llvmpipe|Software Adapter)/i;
      let ok = !swRe.test(gl1.vendor) && !swRe.test(gl1.renderer);
      if (expVendor) ok = ok && gl1.vendor === expVendor;
      if (expRenderer) ok = ok && gl1.renderer === expRenderer;
      if (expMaxTex) ok = ok && gl1.maxTex === Number(expMaxTex);
      if (expMaxVtx) ok = ok && gl1.maxVtx === Number(expMaxVtx);
      return {
        passed: ok,
        detail: 'WebGL1 unmasked vendor/renderer must not expose SwiftShader/llvmpipe and must match target GPU profile',
        expected: (expVendor || 'non-software') + ' / ' + (expRenderer || 'non-software') + (expMaxTex ? ' maxTex=' + expMaxTex : '') + (expMaxVtx ? ' maxVtx=' + expMaxVtx : ''),
        actual: gl1.vendor + ' / ' + gl1.renderer + ' maxTex=' + gl1.maxTex + ' maxVtx=' + gl1.maxVtx
      };
    }],
    ['webgl2_matches_webgl1', () => {
      if (!gl1 || !gl2) {
        return { passed: false, detail: 'WebGL1/2 context unavailable', expected: 'matching WebGL1 and WebGL2', actual: 'gl1=' + Boolean(gl1) + ', gl2=' + Boolean(gl2) };
      }
      const ok = gl1.vendor === gl2.vendor &&
        gl1.renderer === gl2.renderer &&
        gl1.maxTex === gl2.maxTex &&
        gl1.maxVtx === gl2.maxVtx;
      return {
        passed: ok,
        detail: 'WebGL2 GPU info and limits must match WebGL1',
        expected: JSON.stringify({ vendor: gl1.vendor, renderer: gl1.renderer, maxTex: gl1.maxTex, maxVtx: gl1.maxVtx }),
        actual: JSON.stringify({ vendor: gl2.vendor, renderer: gl2.renderer, maxTex: gl2.maxTex, maxVtx: gl2.maxVtx })
      };
    }],
    ['webgl_extensions_and_shader_precision', () => {
      if (!gl1 || !gl1.gl) {
        return { passed: false, detail: 'WebGL1 context unavailable', expected: 'WebGL extensions + highp shader format', actual: 'webgl context unavailable' };
      }
      const gl = gl1.gl;
      const exts = gl.getSupportedExtensions() || [];
      const hasDbg = exts.includes('WEBGL_debug_renderer_info');
      const hasAniso = exts.includes('EXT_texture_filter_anisotropic') || exts.includes('WEBKIT_EXT_texture_filter_anisotropic');
      const fmt = gl.getShaderPrecisionFormat(gl.FRAGMENT_SHADER, gl.HIGH_FLOAT);
      const precOk = Boolean(fmt) && fmt.precision >= 23 && fmt.rangeMin >= 127 && fmt.rangeMax >= 127;
      return {
        passed: exts.length > 0 && hasDbg && hasAniso && precOk,
        detail: 'WebGL supported extensions and FRAGMENT_SHADER HIGH_FLOAT precision must match desktop GPU profile',
        expected: 'WEBGL_debug_renderer_info, EXT_texture_filter_anisotropic, highp >=23/127',
        actual: JSON.stringify({ extCount: exts.length, hasDbg, hasAniso, fmt: fmt ? { precision: fmt.precision, rangeMin: fmt.rangeMin, rangeMax: fmt.rangeMax } : null })
      };
    }],
    ['webgpu_adapter_matches', async () => {
      if (!navigator.gpu) {
        return {
          passed: !expGpuVendor,
          detail: 'navigator.gpu availability check',
          expected: expGpuVendor || 'optional',
          actual: 'navigator.gpu unavailable'
        };
      }
      const adapter = await navigator.gpu.requestAdapter();
      if (!adapter) {
        return {
          passed: !expGpuVendor,
          detail: 'WebGPU adapter unavailable',
          expected: expGpuVendor || 'adapter or null',
          actual: 'null adapter'
        };
      }
      const info = adapter.info || {};
      const vendor = String(info.vendor || '').toLowerCase();
      const arch = String(info.architecture || '').toLowerCase();
      const desc = String(info.description || '').toLowerCase();
      const swRe = /(swiftshader|llvmpipe|cpu)/i;
      let ok = !swRe.test(vendor) && !swRe.test(desc);
      if (expGpuVendor) ok = ok && vendor === expGpuVendor.toLowerCase();
      if (expGpuArch) ok = ok && arch === expGpuArch.toLowerCase();
      if (expGpuDesc) ok = ok && desc.includes(expGpuDesc.toLowerCase());
      return {
        passed: ok,
        detail: 'WebGPU GPUAdapterInfo (vendor, architecture, description) must match claimed GPU profile',
        expected: JSON.stringify({ vendor: expGpuVendor || 'non-software', architecture: expGpuArch || '*', description: expGpuDesc || '*' }),
        actual: JSON.stringify({ vendor: info.vendor, architecture: info.architecture, description: info.description })
      };
    }]
  ];
  await runChecks('graphics', runners, meta);
})();`
	writeHTML(w, renderPageShell("4. Canvas, WebGL & WebGPU", "Tests Canvas, measureText, OffscreenCanvas determinism, WebGL1/2 caps/shaders, and WebGPU adapter info.", script))
}

func handleGraphicsWorker(w http.ResponseWriter, r *http.Request) {
	js := `
(async () => {
  async function sha256Hex(bytes) {
    if (self.crypto && self.crypto.subtle) {
      const buf = await self.crypto.subtle.digest('SHA-256', bytes);
      return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, '0')).join('');
    }
    let h = 2166136261;
    for (let i = 0; i < bytes.length; i++) {
      h ^= bytes[i];
      h = Math.imul(h, 16777619);
    }
    return (h >>> 0).toString(16).padStart(8, '0');
  }
  async function renderOnce() {
    const c = new OffscreenCanvas(280, 80);
    const ctx = c.getContext('2d');
    const grad = ctx.createLinearGradient(0, 0, 280, 80);
    grad.addColorStop(0, '#1a2b3c');
    grad.addColorStop(1, '#d96b27');
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, 280, 80);
    ctx.fillStyle = '#f8f9fa';
    ctx.font = '18px Arial, sans-serif';
    ctx.fillText('Argentum Canvas 159 🎨', 12, 34);
    const data = ctx.getImageData(0, 0, 280, 80).data;
    return sha256Hex(data);
  }
  try {
    if (typeof OffscreenCanvas !== 'function') {
      self.postMessage({ error: 'OffscreenCanvas unavailable' });
      return;
    }
    const hash1 = await renderOnce();
    const hash2 = await renderOnce();
    self.postMessage({ hash1, hash2 });
  } catch (err) {
    self.postMessage({ error: String(err) });
  }
})();`
	writeJS(w, js)
}

func handleAudioMediaSite(w http.ResponseWriter, r *http.Request) {
	script := `
(async () => {
  const params = new URLSearchParams(location.search);
  const expSampleRate = params.get('sample_rate') || '';
  const expOutputLatency = params.get('output_latency') || '';
  const expMaxChannels = params.get('max_channels') || '';
  const expectOS = params.get('expect_os') || '';
  const expDevices = params.get('expected_devices') || '';
  const expAudioInLabel = params.get('expected_audio_in_label') || '';
  const expVideoInLabel = params.get('expected_video_in_label') || '';
  const expVoiceName = params.get('expected_voice_name') || '';
  const expVoiceLang = params.get('expected_voice_lang') || '';

  async function renderAudioHash() {
    const ctx = new OfflineAudioContext(1, 22050, 44100);
    const osc = ctx.createOscillator();
    osc.type = 'triangle';
    osc.frequency.value = 10000;
    const comp = ctx.createDynamicsCompressor();
    comp.threshold.value = -50;
    comp.knee.value = 40;
    comp.ratio.value = 12;
    comp.attack.value = 0;
    comp.release.value = 0.25;
    osc.connect(comp);
    comp.connect(ctx.destination);
    osc.start(0);
    const rendered = await ctx.startRendering();
    const samples = rendered.getChannelData(0);
    const bytes = new Uint8Array(samples.buffer, samples.byteOffset, samples.byteLength);
    if (window.crypto && crypto.subtle) {
      const digest = await crypto.subtle.digest('SHA-256', bytes);
      return Array.from(new Uint8Array(digest)).map(b => b.toString(16).padStart(2, '0')).join('');
    }
    let acc = 0;
    for (let i = 4500; i < 5000; i++) acc += Math.abs(samples[i]);
    return acc.toFixed(12);
  }

  function detectFonts() {
    const baseFonts = ['monospace', 'sans-serif', 'serif'];
    const testStr = 'mmmmmmmmmmlli10OQWw@#&';
    const box = document.createElement('div');
    box.style.cssText = 'position:absolute;left:-9999px;top:-9999px;visibility:hidden;';
    document.body.appendChild(box);

    const baseWidth = {};
    for (const bf of baseFonts) {
      const s = document.createElement('span');
      s.style.fontFamily = bf;
      s.style.fontSize = '72px';
      s.textContent = testStr;
      box.appendChild(s);
      baseWidth[bf] = s.getBoundingClientRect().width;
    }

    function isInstalled(font) {
      for (const bf of baseFonts) {
        const s = document.createElement('span');
        s.style.fontFamily = '"' + font + '", ' + bf;
        s.style.fontSize = '72px';
        s.textContent = testStr;
        box.appendChild(s);
        if (Math.abs(s.getBoundingClientRect().width - baseWidth[bf]) > 0.05) {
          return true;
        }
      }
      return false;
    }

    const linuxFonts = ['DejaVu Sans', 'Liberation Sans', 'Ubuntu', 'Cantarell', 'Noto Sans'];
    const winFonts = ['Segoe UI', 'Consolas', 'Calibri', 'Arial', 'Times New Roman'];
    const foundLinux = linuxFonts.filter(isInstalled);
    const foundWin = winFonts.filter(isInstalled);
    box.remove();
    return { foundLinux, foundWin, isInstalled };
  }

  const meta = {};
  const runners = [
    ['audio_context_config_and_determinism', async () => {
      const AC = window.AudioContext || window.webkitAudioContext;
      const live = new AC();
      const sr = live.sampleRate;
      const ch = live.destination.maxChannelCount;
      const lat = typeof live.outputLatency === 'number' ? live.outputLatency : 0;
      await live.close();

      const h1 = await renderAudioHash();
      const h2 = await renderAudioHash();
      meta.audioHash = h1;

      let ok = h1 === h2;
      if (expSampleRate) ok = ok && sr === Number(expSampleRate);
      if (expMaxChannels) ok = ok && ch === Number(expMaxChannels);
      if (expOutputLatency) ok = ok && Math.abs(lat - Number(expOutputLatency)) < 0.005;
      return {
        passed: ok,
        detail: 'AudioContext sampleRate, outputLatency, maxChannelCount, and OfflineAudioContext renders must match profile and be deterministic',
        expected: 'deterministic=true, sampleRate=' + (expSampleRate || '*') + ', outputLatency=' + (expOutputLatency || '*') + ', maxChannels=' + (expMaxChannels || '*'),
        actual: 'sampleRate=' + sr + ', outputLatency=' + lat + ', maxChannels=' + ch + ', h1=' + h1.slice(0, 16) + ', h2=' + h2.slice(0, 16)
      };
    }],
    ['media_devices_plausible', async () => {
      if (!navigator.mediaDevices || !navigator.mediaDevices.enumerateDevices) {
        return { passed: false, detail: 'navigator.mediaDevices.enumerateDevices unavailable', expected: 'audioinput, audiooutput, videoinput', actual: 'unavailable' };
      }
      const devs = await navigator.mediaDevices.enumerateDevices();
      const kinds = new Set(devs.map(d => d.kind));
      const hasAllKinds = kinds.has('audioinput') && kinds.has('audiooutput') && kinds.has('videoinput');
      const allLabeled = devs.length > 0 && devs.every(d => d.label && d.label.length > 0);
      let ok = hasAllKinds && (!expectOS || allLabeled);
      if (expDevices) ok = ok && devs.length === Number(expDevices);
      if (expAudioInLabel) ok = ok && devs.some(d => d.kind === 'audioinput' && d.label === expAudioInLabel);
      if (expVideoInLabel) ok = ok && devs.some(d => d.kind === 'videoinput' && d.label === expVideoInLabel);
      return {
        passed: ok,
        detail: 'enumerateDevices() must expose configured audioinput, audiooutput, and videoinput devices with OS-style labels',
        expected: 'count=' + (expDevices || '>=3') + ', audioIn=' + (expAudioInLabel || '*') + ', videoIn=' + (expVideoInLabel || '*'),
        actual: JSON.stringify(devs.map(d => ({ kind: d.kind, label: d.label })))
      };
    }],
    ['speech_voices_plausible', async () => {
      if (!('speechSynthesis' in window)) {
        return { passed: false, detail: 'speechSynthesis unavailable', expected: '>=1 voice', actual: 'unavailable' };
      }
      let voices = speechSynthesis.getVoices();
      if (voices.length === 0) {
        await new Promise((resolve) => {
          const t = setTimeout(resolve, 500);
          speechSynthesis.onvoiceschanged = () => { clearTimeout(t); resolve(); };
        });
        voices = speechSynthesis.getVoices();
      }
      let ok = voices.length > 0;
      if (expectOS === 'windows') {
        ok = ok && voices.some(v => /Microsoft/i.test(v.name));
      }
      if (expVoiceName) {
        ok = ok && voices.some(v =>
          v.name === expVoiceName &&
          (!expVoiceLang || v.lang === expVoiceLang) &&
          v.localService === true &&
          v.default === true
        );
      }
      return {
        passed: ok,
        detail: 'speechSynthesis.getVoices() must return configured voices matching OS, language, localService, and default flags',
        expected: expVoiceName ? (expVoiceName + ' (' + (expVoiceLang || '*') + ', local, default)') : (expectOS === 'windows' ? 'Microsoft voice' : 'non-empty voices'),
        actual: 'count=' + voices.length + ' voices=' + JSON.stringify(voices.slice(0, 4).map(v => ({ name: v.name, lang: v.lang, local: v.localService, def: v.default })))
      };
    }],
    ['font_allowlist_no_linux_leak', () => {
      const { foundLinux, foundWin } = detectFonts();
      let ok = true;
      if (expectOS === 'windows') {
        ok = foundLinux.length === 0;
      }
      return {
        passed: ok,
        detail: 'When emulating non-Linux OS, Linux-specific system fonts must not leak via CSS font measurement',
        expected: expectOS === 'windows' ? 'linuxFonts=[]' : 'probe complete',
        actual: JSON.stringify({ foundLinux, foundWin })
      };
    }],
    ['font_allowlist_positive_and_canvas_parity', () => {
      const { foundLinux, foundWin } = detectFonts();
      const probes = ['Arial', 'Times New Roman', 'Courier New', 'Segoe UI', 'Consolas', 'Calibri'];
      const c = document.createElement('canvas');
      const ctx = c.getContext('2d');
      const baseFonts = ['monospace', 'sans-serif', 'serif'];
      const testStr = 'mmmmmmmmmmlli10OQWw@#&';
      const canvasBase = {};
      for (const bf of baseFonts) {
        ctx.font = '72px ' + bf;
        canvasBase[bf] = ctx.measureText(testStr).width;
      }
      const canvasDetected = probes.filter((f) => {
        for (const bf of baseFonts) {
          ctx.font = '72px "' + f + '", ' + bf;
          if (Math.abs(ctx.measureText(testStr).width - canvasBase[bf]) > 0.05) return true;
        }
        return false;
      });
      const domSet = new Set(foundWin);
      const canvasSet = new Set(canvasDetected);
      const parity = probes.filter(p => domSet.has(p) !== canvasSet.has(p));
      let ok = parity.length === 0;
      if (expectOS === 'windows') {
        ok = ok && foundLinux.length === 0 && foundWin.length > 0;
      }
      return {
        passed: ok,
        detail: 'Allowlisted Windows fonts must be measurable consistently across DOM and Canvas with zero Linux font leaks',
        expected: (expectOS === 'windows' ? 'foundWin>0, foundLinux=[], ' : '') + 'domCanvasMismatches=[]',
        actual: JSON.stringify({ foundWin, canvasDetected, foundLinux, domCanvasMismatches: parity })
      };
    }]
  ];
  await runChecks('audio-media', runners, meta);
})();`
	writeHTML(w, renderPageShell("5. Audio, MediaDevices, Voices & Fonts", "Tests AudioContext config/determinism, media devices, SpeechSynthesis voices, and font allowlisting.", script))
}

func handleNetworkGeoSite(w http.ResponseWriter, r *http.Request) {
	script := `
(async () => {
  const params = new URLSearchParams(location.search);
  const expTZ = params.get('timezone') || '';
  const expOffsets = (params.get('expected_offsets') || '').split(',').map(s => s.trim()).filter(Boolean).map(Number);
  const expLocale = params.get('locale') || '';
  const expLat = params.get('lat');
  const expLon = params.get('lon');
  const expAcc = params.get('accuracy');
  const expWebRTCIP = params.get('webrtc_ipv4') || '';
  const expWebRTCIP6 = params.get('webrtc_ipv6') || '';

  const workerInfo = await new Promise((resolve) => {
    try {
      const w = new Worker('/sites/network-geo/worker.js');
      const timer = setTimeout(() => { w.terminate(); resolve({ error: 'worker timeout' }); }, 3000);
      w.onmessage = (e) => { clearTimeout(timer); w.terminate(); resolve(e.data); };
      w.onerror = (e) => { clearTimeout(timer); w.terminate(); resolve({ error: e.message || 'worker error' }); };
    } catch (err) {
      resolve({ error: String(err) });
    }
  });

  function offsetToGMTString(mins) {
    // JS getTimezoneOffset() is UTC - local, so +300 -> GMT-0500, -120 -> GMT+0200
    const sign = mins > 0 ? '-' : '+';
    const abs = Math.abs(mins);
    const hh = String(Math.floor(abs / 60)).padStart(2, '0');
    const mm = String(abs % 60).padStart(2, '0');
    return 'GMT' + sign + hh + mm;
  }

  const runners = [
    ['timezone_main_and_worker_match', () => {
      const mainTZ = Intl.DateTimeFormat().resolvedOptions().timeZone;
      const mainOffset = new Date().getTimezoneOffset();
      const dateStr = new Date().toString();
      const gmtToken = offsetToGMTString(mainOffset);
      let ok = !workerInfo.error &&
        mainTZ === workerInfo.timeZone &&
        mainOffset === workerInfo.offset &&
        dateStr.includes(gmtToken);
      if (expTZ) ok = ok && mainTZ === expTZ && workerInfo.timeZone === expTZ;
      if (expOffsets.length > 0) ok = ok && expOffsets.includes(mainOffset);
      return {
        passed: ok,
        detail: 'Main window and Worker timeZone, getTimezoneOffset(), and Date.toString() GMT offset must agree and match profile',
        expected: (expTZ || mainTZ) + (expOffsets.length ? ' offsets=' + JSON.stringify(expOffsets) : ''),
        actual: JSON.stringify({ mainTZ, mainOffset, gmtToken, dateStr, workerTZ: workerInfo.timeZone, workerOffset: workerInfo.offset })
      };
    }],
    ['intl_locale_match', () => {
      const dtLoc = Intl.DateTimeFormat().resolvedOptions().locale;
      const numLoc = Intl.NumberFormat().resolvedOptions().locale;
      const navLang = navigator.language;
      let ok = !workerInfo.error && dtLoc === numLoc && dtLoc === workerInfo.locale;
      if (expLocale) {
        const want = expLocale.toLowerCase();
        ok = ok && dtLoc.toLowerCase() === want && navLang.toLowerCase() === want;
      }
      return {
        passed: ok,
        detail: 'Intl DateTimeFormat/NumberFormat locales and navigator.language must match across window and worker',
        expected: expLocale || dtLoc,
        actual: JSON.stringify({ dtLoc, numLoc, navLang, workerLocale: workerInfo.locale })
      };
    }],
    ['geolocation_matches', async () => {
      if (!navigator.geolocation) {
        return { passed: false, detail: 'navigator.geolocation unavailable', expected: 'lat/lon', actual: 'unavailable' };
      }
      const pos = await new Promise((resolve) => {
        navigator.geolocation.getCurrentPosition(
          (p) => resolve({ ok: true, lat: p.coords.latitude, lon: p.coords.longitude, acc: p.coords.accuracy }),
          (err) => resolve({ ok: false, code: err.code, msg: err.message }),
          { timeout: 2500, maximumAge: 0 }
        );
      });
      if (!pos.ok) {
        return {
          passed: false,
          detail: 'Geolocation failed or timed out',
          expected: (expLat || '*') + ',' + (expLon || '*'),
          actual: 'error(' + pos.code + '): ' + pos.msg
        };
      }
      let ok = true;
      if (expLat !== null && expLon !== null) {
        ok = Math.abs(pos.lat - Number(expLat)) < 0.01 && Math.abs(pos.lon - Number(expLon)) < 0.01;
      }
      if (expAcc !== null) {
        ok = ok && Math.abs(pos.acc - Number(expAcc)) < 1.0;
      }
      return {
        passed: ok,
        detail: 'Geolocation coordinates and accuracy must match target profile',
        expected: (expLat || '*') + ', ' + (expLon || '*') + (expAcc !== null ? ' acc=' + expAcc : ''),
        actual: pos.lat.toFixed(4) + ', ' + pos.lon.toFixed(4) + ' (acc=' + pos.acc + ')'
      };
    }],
    ['webrtc_no_private_leak_and_spoofed_ip', async () => {
      const pc = new RTCPeerConnection({ iceServers: [] });
      pc.createDataChannel('probe');
      const candidates = [];
      pc.onicecandidate = (e) => {
        if (e.candidate && e.candidate.candidate) {
          candidates.push(e.candidate.candidate);
        }
      };
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      await new Promise((resolve) => {
        if (pc.iceGatheringState === 'complete') return resolve();
        const t = setTimeout(resolve, 1200);
        pc.onicegatheringstatechange = () => {
          if (pc.iceGatheringState === 'complete') { clearTimeout(t); resolve(); }
        };
      });
      const sdp = pc.localDescription ? pc.localDescription.sdp : '';
      const statsIPs = [];
      try {
        const stats = await pc.getStats();
        stats.forEach((report) => {
          if (report.type === 'local-candidate' || report.type === 'remote-candidate') {
            if (report.address) statsIPs.push(String(report.address));
            if (report.ip) statsIPs.push(String(report.ip));
          }
        });
      } catch (_) {}
      pc.close();

      const text = candidates.join('\n') + '\n' + sdp + '\n' + statsIPs.join('\n');
      const ips4 = Array.from(new Set(text.match(/\b(?:\d{1,3}\.){3}\d{1,3}\b/g) || []));
      const mdnsHits = Array.from(new Set(text.match(/\b[0-9a-f-]+\.local\b/gi) || []));
      const isPrivate = (ip) =>
        /^10\./.test(ip) ||
        /^192\.168\./.test(ip) ||
        /^172\.(1[6-9]|2\d|3[01])\./.test(ip);
      const privateHits = ips4.filter(isPrivate);
      let ok = privateHits.length === 0 && mdnsHits.length === 0;
      if (expWebRTCIP) {
        ok = ok && ips4.includes(expWebRTCIP);
      }
      if (expWebRTCIP6) {
        ok = ok && text.toLowerCase().includes(expWebRTCIP6.toLowerCase());
      }
      return {
        passed: ok,
        detail: 'WebRTC candidates, SDP, and getStats() must not leak private/mDNS host addresses and must expose configured spoofed IPs',
        expected: 'no private/mDNS leaks' + (expWebRTCIP ? ', ipv4=' + expWebRTCIP : '') + (expWebRTCIP6 ? ', ipv6=' + expWebRTCIP6 : ''),
        actual: JSON.stringify({ ips4, statsIPs, mdnsHits, privateHits })
      };
    }]
  ];
  await runChecks('network-geo', runners);
})();`
	writeHTML(w, renderPageShell("6. Timezone, Locale, Geo & WebRTC", "Checks main/worker timezone, Date.toString(), Intl locale, Geolocation accuracy, and WebRTC IP/stats spoofing.", script))
}

func handleNetworkGeoWorker(w http.ResponseWriter, r *http.Request) {
	js := `
self.postMessage({
  timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  locale: Intl.DateTimeFormat().resolvedOptions().locale,
  offset: new Date().getTimezoneOffset()
});`
	writeJS(w, js)
}

func handleForegroundTabsSite(w http.ResponseWriter, r *http.Request) {
	controlsHTML := `
<div id="fg-controls" style="position:fixed;top:8px;left:8px;z-index:9999;display:flex;gap:8px;align-items:center;background:#161b22;border:1px solid #30363d;padding:6px 10px;border-radius:6px;">
  <button id="probe-btn" type="button" style="width:140px;height:40px;background:#238636;color:#fff;border:none;border-radius:4px;cursor:pointer;font-weight:600;">Probe Click</button>
  <input id="probe-input" type="text" placeholder="background input" style="width:200px;height:32px;background:#0d1117;color:#e6edf3;border:1px solid #30363d;border-radius:4px;padding:0 8px;">
</div>`
	script := `
(() => {
  const probeState = {
    rafCount: 0,
    intervalTicks: 0,
    intervalDeltas: [],
    lastIntervalTs: performance.now(),
    visibilityChanges: 0,
    blurEvents: 0,
    focusEvents: 0,
    clicks: 0,
  };

  document.addEventListener('visibilitychange', () => {
    probeState.visibilityChanges++;
  });
  window.addEventListener('blur', () => {
    probeState.blurEvents++;
  });
  window.addEventListener('focus', () => {
    probeState.focusEvents++;
  });

  const btn = document.getElementById('probe-btn');
  const inp = document.getElementById('probe-input');
  if (btn) {
    btn.addEventListener('click', () => {
      probeState.clicks++;
    });
  }

  function rafLoop() {
    probeState.rafCount++;
    requestAnimationFrame(rafLoop);
  }
  requestAnimationFrame(rafLoop);

  setInterval(() => {
    const now = performance.now();
    probeState.intervalDeltas.push(now - probeState.lastIntervalTs);
    probeState.lastIntervalTs = now;
    probeState.intervalTicks++;
  }, 100);

  window.__FG_PROBE__ = {
    reset() {
      probeState.rafCount = 0;
      probeState.intervalTicks = 0;
      probeState.intervalDeltas = [];
      probeState.lastIntervalTs = performance.now();
      probeState.visibilityChanges = 0;
      probeState.blurEvents = 0;
      probeState.focusEvents = 0;
      probeState.clicks = 0;
      if (inp) inp.value = '';
      return true;
    },
    buttonCenter() {
      const r = btn.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
    },
    inputCenter() {
      const r = inp.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
    },
    snapshot() {
      const deltas = probeState.intervalDeltas;
      let sum = 0;
      let max = 0;
      for (let i = 0; i < deltas.length; i++) {
        sum += deltas[i];
        if (deltas[i] > max) max = deltas[i];
      }
      return {
        visibilityState: document.visibilityState,
        hidden: document.hidden,
        hasFocus: document.hasFocus(),
        rafCount: probeState.rafCount,
        intervalTicks: probeState.intervalTicks,
        avgIntervalMs: deltas.length > 0 ? sum / deltas.length : 0,
        maxIntervalMs: max,
        visibilityChanges: probeState.visibilityChanges,
        blurEvents: probeState.blurEvents,
        focusEvents: probeState.focusEvents,
        clicks: probeState.clicks,
        inputValue: inp ? inp.value : '',
      };
    },
  };

  const runners = [
    ['initial_visible_and_focused', () => {
      const vis = document.visibilityState;
      const focused = document.hasFocus();
      return {
        passed: vis === 'visible' && focused === true,
        detail: 'Page starts with visibilityState=visible and document.hasFocus()=true',
        expected: 'visible, focused=true',
        actual: vis + ', focused=' + focused,
      };
    }],
  ];
  runChecks('foreground-tabs', runners);
})();`

	html := strings.Replace(
		renderPageShell("7. Foreground Tabs & Throttling", "Tests document visibility, focus emulation, rAF cadence, 100ms timers, and background input/screenshot.", script),
		`<div class="wrap">`,
		controlsHTML+"\n"+`<div class="wrap" style="margin-top:64px">`,
		1,
	)
	writeHTML(w, html)
}
