// IdealistaToolkit — Frontend logic.
//
// All UI state lives in plain JS variables; we don't ship a framework. The
// backend is reached through the auto-generated bindings in
// ../wailsjs/go/main/App and the runtime helpers in ../wailsjs/runtime.
//
// Event flow:
//   1. User picks a HAR file       → ValidateHARCookie → status pill update
//   2. User pastes URL + folder    → DownloadProperty (long-running)
//   3. Backend emits "scrape:progress" → updateProgress() + log line
//   4. Backend resolves promise    → final summary in the Activity Log

import "./style.css";

import {
  ValidateHARCookie,
  DownloadProperty,
  GeneratePDF,
  SuggestPDFOutput,
  OpenPath,
  SelectFolder,
  SelectFile,
  SelectSaveFile,
  GetConfig,
  SaveConfig,
  GetVersion,
  // Function 4 — auto-update (Task #36, 2026-05-30)
  CheckForUpdates,
  ApplyUpdate,
  // Sprint D — final activation (DPAPI-backed)
  GetActivationState,
  TestActivationCode,
  SaveActivationCode,
  DeleteActivation,
  SecretActivationUnlock,
  // Function 3 — Watermark removal (Phase 3)
  TestPixelbinAPI,
  SavePixelbinAPIKey,
  DeletePixelbinAPIKey,
  HasPixelbinAPIKey,
  SuggestDestFolderF3,
  RemoveTextWatermarks,
  RemoveLogosAI,
  // Release 2026-12 — debug mode
  GetDebugMode,
  SetDebugMode,
} from "../wailsjs/go/main/App";

import { EventsOn, Quit } from "../wailsjs/runtime/runtime";

// =====================================================================
// Element handles
// =====================================================================
const $ = (id) => document.getElementById(id);

const els = {
  // Function 1
  url:           $("f1-url"),
  urlHint:       $("f1-url-hint"),
  output:        $("f1-output"),
  outputPick:    $("f1-output-pick"),
  download:      $("f1-download"),
  progress:      $("f1-progress"),
  progressFill:  $("f1-progress-fill"),
  progressText:  $("f1-progress-text"),

  // Function 2 — PDF generator
  f2Source:      $("f2-source"),
  f2SourcePick:  $("f2-source-pick"),
  f2SourceHint:  $("f2-source-hint"),
  f2Output:      $("f2-output"),
  f2OutputPick:  $("f2-output-pick"),
  f2Generate:    $("f2-generate"),
  f2Open:        $("f2-open"),
  f2ClearWm:     $("f2-clear-wm"),

  // Sidebar — HAR
  harFile:       $("har-file"),
  harPick:       $("har-pick"),
  harValidate:   $("har-validate"),
  harStatus:     $("har-status"),

  // Sidebar — PixelBin
  pbKey:         $("pixelbin-key"),
  pbTest:        $("pixelbin-test"),
  pbSave:        $("pixelbin-save"),
  pbDelete:      $("pixelbin-delete"),
  pbStatus:      $("pixelbin-status"),

  // Function 3 — Pass 1 (text)
  f3Card:        $("f3-card"),
  f3TextSrc:     $("f3-text-source"),
  f3TextSrcPick: $("f3-text-source-pick"),
  f3TextDst:     $("f3-text-dest"),
  f3TextDstPick: $("f3-text-dest-pick"),
  f3TextGo:      $("f3-text-go"),
  f3TextProg:    $("f3-text-progress"),
  f3TextProgFill:$("f3-text-progress-fill"),
  f3TextProgTxt: $("f3-text-progress-text"),

  // Function 3 — Pass 2 (ai)
  f3AISrc:        $("f3-ai-source"),
  f3AISrcPick:    $("f3-ai-source-pick"),
  f3AIDst:        $("f3-ai-dest"),
  f3AIDstPick:    $("f3-ai-dest-pick"),
  f3AIAdvToggle:  $("f3-ai-advanced-toggle"),
  f3AIAdvPanel:   $("f3-ai-advanced-panel"),
  f3AIPrompt:     $("f3-ai-prompt"),
  f3AIGo:         $("f3-ai-go"),
  f3AIProg:       $("f3-ai-progress"),
  f3AIProgFill:   $("f3-ai-progress-fill"),
  f3AIProgTxt:    $("f3-ai-progress-text"),

  // Phase status cards (cookie-idealista style — green/red dot + text)
  f1Status:      $("f1-status"),
  f2Status:      $("f2-status"),
  f3TextStatus:  $("f3-text-status"),
  f3AIStatus:    $("f3-ai-status"),

  // Legal modal
  legalModal:    $("legal-modal"),
  legalAccept:   $("legal-accept"),
  legalExit:     $("legal-exit"),

  // Sidebar + shell
  appShell:      $("app-shell"),
  sidebarToggle: $("sidebar-toggle"),

  // Activation (Sprint D — final)
  activationInput:    $("activation-code"),
  activationMainCode: $("activation-main-code"),
  activationTest:     $("activation-test"),
  activationSave:     $("activation-save"),
  activationDelete:   $("activation-delete"),
  activationStatus:   $("activation-status"),
  secretUnlock:       $("secret-unlock"),

  // Log
  log:           $("log"),
  logClear:      $("log-clear"),
  debugMode:     $("debug-mode"),

  // Versions
  appVersion:    $("app-version"),
  footerVersion: $("footer-version"),

  // Footer — auto-update
  checkUpdates:  $("check-updates"),
};

// =====================================================================
// State
// =====================================================================
// localStorage key for the F2 "Clear watermarks" checkbox (release 2026-12).
const F2_CLEAR_WM_KEY = "idealistaToolkit:f2:clearWatermarks";

const state = {
  cookieValid: false, // updated by Validate Cookie
  harPath: "",
  outputFolder: "",
  busy: false,

  // Function 2
  f2: {
    sourceFolder: "",
    sourceValid:  false, // true once we've confirmed a YAML lives in there
    outputPath:   "",    // user-editable, autofilled by SuggestPDFOutput
    busy:         false,
    lastPdf:      "",    // populated on successful generation → enables Open PDF
  },

  // Function 3 — PixelBin
  pb: {
    keyConfigured: false, // true if HasPixelbinAPIKey() at boot
    testing:       false,
  },

  // Function 3 — Pass 1 (text)
  f3t: {
    src:  "",
    dst:  "",
    busy: false,
  },

  // Function 3 — Pass 2 (ai)
  f3a: {
    src:  "",
    dst:  "",
    busy: false,
    promptOverride: "",  // empty → backend uses DefaultLogoPrompt
  },
};

// Idealista listing URL pattern.
// Owner spec 24-05-2026: also accept localized variants — Idealista serves the
// same listing under /en/inmueble/, /it/inmueble/, /pt/inmueble/, /ca/inmueble/,
// /fr/inmueble/, /de/inmueble/, etc. The optional 2-letter prefix matches any
// of them. The backend scraper extracts the numeric ref with a pattern that
// already tolerates both forms (/(en|it|...)?/inmueble/\d+/).
const URL_PATTERN = /^https:\/\/www\.idealista\.com\/(?:[a-z]{2}\/)?inmueble\/\d+\/?(?:[?#].*)?$/;

// =====================================================================
// Activation (Sprint D — final, DPAPI-backed)
// =====================================================================
// All state lives in the Go backend (DPAPI-encrypted keyring entry). The
// frontend just calls Get/Test/Save/Delete/SecretUnlock and renders the
// PublicState snapshot. The provisional `123456` localStorage scheme from
// Sprint B is wiped on first boot of this version (cleanupLegacyActivation).
const LEGACY_ACTIVATION_STORAGE_KEY = "idealistaToolkit:activation:v1";

// Cached PublicState. Refreshed via refreshActivationFromBackend().
let activationState = null;

// =====================================================================
// Initialisation
// =====================================================================
window.addEventListener("DOMContentLoaded", async () => {
  cleanupLegacyActivation();
  bindHandlers();
  bindAccordions();
  bindSidebarToggle();
  bindLegalModal();
  bindActivation();
  attachBackendEvents();
  showLegalModal(); // blocks UI until user clicks Accept (Exit calls Quit)
  await refreshActivationFromBackend(); // populates activationState + UI
  await loadInitialConfig();
  log("App ready", "info");
});

function bindHandlers() {
  // URL input — live validation
  els.url.addEventListener("input", () => {
    validateURL();
    refreshDownloadEnabled();
  });

  // Output folder picker
  els.outputPick.addEventListener("click", async () => {
    let path = "";
    try {
      path = await SelectFolder("Choose output folder", state.outputFolder || "");
    } catch (err) {
      log("F1: folder picker error — " + err, "error");
      return;
    }
    if (path) {
      state.outputFolder = path;
      els.output.value = path;
      refreshDownloadEnabled();
      saveLastFolder("output", path);
    }
  });

  // Download button
  els.download.addEventListener("click", onDownload);

  // ----- Function 2 — PDF -----
  els.f2SourcePick.addEventListener("click", onPickF2Source);
  els.f2OutputPick.addEventListener("click", onPickF2Output);
  els.f2Output.addEventListener("input", () => {
    state.f2.outputPath = els.f2Output.value.trim();
    refreshF2Enabled();
  });
  els.f2Generate.addEventListener("click", onGeneratePDF);
  if (els.f2Open) els.f2Open.addEventListener("click", onOpenPDF);
  // "Clear watermarks" checkbox — remembered between sessions.
  if (els.f2ClearWm) {
    try { els.f2ClearWm.checked = localStorage.getItem(F2_CLEAR_WM_KEY) === "1"; } catch (_) {}
    els.f2ClearWm.addEventListener("change", () => {
      try { localStorage.setItem(F2_CLEAR_WM_KEY, els.f2ClearWm.checked ? "1" : "0"); } catch (_) {}
    });
  }

  // HAR picker
  els.harPick.addEventListener("click", async () => {
    const path = await SelectFile("Choose HAR file", "", [".har"]);
    if (path) {
      state.harPath = path;
      els.harFile.value = path;
      els.harValidate.disabled = false;
      setHarStatus("idle", "File selected — click Validate Cookie");
    }
  });

  // HAR validate
  els.harValidate.addEventListener("click", onValidateHar);

  // Clear log
  if (els.debugMode) {
    els.debugMode.addEventListener("change", async () => {
      const on = els.debugMode.checked;
      try {
        await SetDebugMode(on);
        log(on ? "Debug mode ON — raw HTML will be kept as _debug_raw.html" : "Debug mode OFF", "info");
      } catch (err) {
        els.debugMode.checked = !on;
        log("Debug mode change failed: " + err, "error");
      }
    });
    GetDebugMode().then((on) => { els.debugMode.checked = !!on; }).catch(() => {});
  }

  els.logClear.addEventListener("click", () => {
    els.log.innerHTML = "";
  });

  // Footer — check for updates (Task #36)
  if (els.checkUpdates) {
    els.checkUpdates.addEventListener("click", onCheckUpdates);
  }
  // Backend emits updater:progress with an integer 0..100 during the
  // download phase. We surface it both as the button label and as a log
  // line so the user always has feedback regardless of where they look.
  EventsOn("updater:progress", (pct) => {
    if (els.checkUpdates) {
      els.checkUpdates.textContent = `Downloading… ${pct}%`;
    }
  });

  // ----- Sidebar: PixelBin -----
  els.pbKey.addEventListener("input", () => {
    // Force re-test before allowing Save — typing a new key invalidates the
    // previous Test result. Save stays disabled until Test succeeds.
    els.pbSave.disabled = true;
    setPixelbinStatus("idle", "Not tested");
  });
  els.pbTest.addEventListener("click", onPixelbinTest);
  els.pbSave.addEventListener("click", onPixelbinSave);
  els.pbDelete.addEventListener("click", onPixelbinDelete);

  // ----- Function 3 — Pass 1 -----
  els.f3TextSrcPick.addEventListener("click", () => onPickF3Folder("text", "source"));
  els.f3TextDstPick.addEventListener("click", () => onPickF3Folder("text", "dest"));
  els.f3TextDst.addEventListener("input", () => {
    state.f3t.dst = els.f3TextDst.value.trim();
    refreshF3TextEnabled();
  });
  els.f3TextGo.addEventListener("click", onRemoveTextWatermarks);

  // ----- Function 3 — Pass 2 -----
  els.f3AISrcPick.addEventListener("click", () => onPickF3Folder("ai", "source"));
  els.f3AIDstPick.addEventListener("click", () => onPickF3Folder("ai", "dest"));
  els.f3AIDst.addEventListener("input", () => {
    state.f3a.dst = els.f3AIDst.value.trim();
    refreshF3AIEnabled();
  });
  els.f3AIAdvToggle.addEventListener("click", toggleAIAdvanced);
  els.f3AIPrompt.addEventListener("input", () => {
    state.f3a.promptOverride = els.f3AIPrompt.value;
    // Soft warning if the user types "watermark" — Gemini will refuse it.
    const hint = els.f3AIPrompt.parentElement.querySelector("#f3-ai-prompt-hint");
    if (hint) {
      const has = /watermark/i.test(state.f3a.promptOverride);
      hint.hidden = !has;
      hint.textContent = has ? 'Avoid the word "watermark" — Gemini will refuse the prompt.' : "";
    }
  });
  els.f3AIGo.addEventListener("click", onRemoveLogosAI);
}

function attachBackendEvents() {
  EventsOn("scrape:progress", (ev) => {
    if (!ev) return;
    const { stage, current, total, message } = ev;
    log(message, "info");
    if (stage === "download_image" && total > 0) {
      els.progress.hidden = false;
      const pct = Math.round((current / total) * 100);
      els.progressFill.style.width = pct + "%";
      els.progressText.textContent = `${current} / ${total}`;
    }
    if (stage === "done") {
      els.progressFill.style.width = "100%";
    }
  });

  EventsOn("pdf:progress", (ev) => {
    if (!ev) return;
    const { stage, message } = ev;
    // "Clear watermarks" per-photo progress → live status line.
    if (stage === "clean" && ev.total) {
      clearPhaseStatus(els.f2Status, `Clearing watermarks... ${ev.current} / ${ev.total}`);
    }
    if (!message) return;
    if (stage === "error")      log(message, "error");
    else if (stage === "done" || stage === "clean-done") log(message, "success");
    else                        log(message, "info");
  });

  EventsOn("watermark:progress", (ev) => {
    if (!ev) return;
    const { pass, current, total, image, status, msg } = ev;
    // Update the correct progress bar based on which pass emitted the event.
    if (pass === "text") {
      els.f3TextProg.hidden = false;
      const pct = total > 0 ? Math.round((current / total) * 100) : 0;
      els.f3TextProgFill.style.width = pct + "%";
      els.f3TextProgTxt.textContent = `${current} / ${total} — ${image}`;
    } else if (pass === "ai") {
      els.f3AIProg.hidden = false;
      const pct = total > 0 ? Math.round((current / total) * 100) : 0;
      els.f3AIProgFill.style.width = pct + "%";
      els.f3AIProgTxt.textContent = `${current} / ${total} — ${image}`;
    }
    if (status === "failed") {
      log(`F3 ${pass}: ${image} failed — ${msg || "unknown"}`, "warn");
    } else if (status === "skipped") {
      log(`F3 ${pass}: ${image} skipped — ${msg || ""}`, "warn");
    }
  });
}

async function loadInitialConfig() {
  try {
    const v = await GetVersion();
    if (els.appVersion) els.appVersion.textContent = "v" + v;
    if (els.footerVersion) els.footerVersion.textContent = "v" + v;
  } catch (_) {}

  try {
    const cfg = await GetConfig();
    if (cfg.lastUsedFolder_F1) {
      state.outputFolder = cfg.lastUsedFolder_F1;
      els.output.value = cfg.lastUsedFolder_F1;
    } else if (cfg.defaultOutputFolder) {
      state.outputFolder = cfg.defaultOutputFolder;
      els.output.value = cfg.defaultOutputFolder;
    }
    if (cfg.lastHARFile) {
      state.harPath = cfg.lastHARFile;
      els.harFile.value = cfg.lastHARFile;
      els.harValidate.disabled = false;
      setHarStatus("idle", "Last HAR loaded — auto-validating...");
      // Auto-validate in the background so the Download button lights up
      // automatically when the cookie is still alive. If it has expired,
      // the user sees the red status and re-exports the HAR.
      onValidateHar();
    }
    if (cfg.lastUsedFolder_F2) {
      // Re-attach but don't pre-validate — user must explicitly re-pick to
      // re-trigger the YAML check (the folder may have been moved/deleted).
      state.f2.sourceFolder = cfg.lastUsedFolder_F2;
      els.f2Source.value = cfg.lastUsedFolder_F2;
    }

    // Function 3 — remembered folders. Don't auto-validate; user clicks.
    if (cfg.lastUsedFolder_F3_source) {
      state.f3t.src = cfg.lastUsedFolder_F3_source;
      els.f3TextSrc.value = cfg.lastUsedFolder_F3_source;
    }
    if (cfg.lastUsedFolder_F3_dest) {
      state.f3t.dst = cfg.lastUsedFolder_F3_dest;
      els.f3TextDst.value = cfg.lastUsedFolder_F3_dest;
    }
    if (cfg.lastUsedFolder_F3_ai_source) {
      state.f3a.src = cfg.lastUsedFolder_F3_ai_source;
      els.f3AISrc.value = cfg.lastUsedFolder_F3_ai_source;
    }
    if (cfg.lastUsedFolder_F3_ai_dest) {
      state.f3a.dst = cfg.lastUsedFolder_F3_ai_dest;
      els.f3AIDst.value = cfg.lastUsedFolder_F3_ai_dest;
    }
  } catch (err) {
    log("Config load failed: " + err, "warn");
  }

  // ----- Function 3 — initial gating based on stored API key -----
  try {
    const has = await HasPixelbinAPIKey();
    state.pb.keyConfigured = !!has;
    if (has) {
      setPixelbinStatus("ok", "Connected (stored key)");
      setF3CardDisabled(false);
    } else {
      setPixelbinStatus("idle", "Not configured");
      setF3CardDisabled(true);
    }
  } catch (err) {
    log("PixelBin key check failed: " + err, "warn");
    setF3CardDisabled(true);
  }

  refreshDownloadEnabled();
  refreshF2Enabled();
  refreshF3TextEnabled();
  refreshF3AIEnabled();
}

// =====================================================================
// Validation helpers
// =====================================================================
function validateURL() {
  const v = els.url.value.trim();
  if (v === "") {
    els.url.classList.remove("error");
    els.urlHint.hidden = true;
    return false;
  }
  const ok = URL_PATTERN.test(v);
  els.url.classList.toggle("error", !ok);
  els.urlHint.textContent = ok ? "" : "URL must look like https://www.idealista.com[/<lang>]/inmueble/<ref>/";
  els.urlHint.hidden = ok;
  return ok;
}

function refreshDownloadEnabled() {
  const urlOk = validateURL();
  const folderOk = !!state.outputFolder;
  const cookieOk = state.cookieValid;
  const enable = urlOk && folderOk && cookieOk && !state.busy;
  els.download.disabled = !enable;

  let msg;
  if (state.busy)         msg = "Working...";
  else if (!cookieOk)     msg = "Load and validate a HAR file in Settings to enable.";
  else if (!urlOk)        msg = "Paste a valid Idealista listing URL.";
  else if (!folderOk)     msg = "Pick an output folder.";
  else                    msg = "Ready";
  // Routed to phase-status (sticky-aware) — see owner spec 24-05-2026.
  setPhaseStatus(els.f1Status, "info", msg);
}

// =====================================================================
// HAR validation handler
// =====================================================================
async function onValidateHar() {
  if (!state.harPath) return;
  setButtonBusy(els.harValidate, true);
  setHarStatus("idle", "Validating...");
  log("Validating HAR file: " + shortenPath(state.harPath), "info");

  try {
    const res = await ValidateHARCookie(state.harPath);
    if (res && res.valid) {
      state.cookieValid = true;
      setHarStatus("ok", `Cookie valid · ${res.cookies} cookies`);
      log(`HAR OK — ${res.cookies} cookies loaded`, "success");
      if (res.missingCritical && res.missingCritical.length > 0) {
        log("Warning: missing critical cookies: " + res.missingCritical.join(", "), "warn");
      }
      saveLastFolder("har", state.harPath);
    } else {
      state.cookieValid = false;
      setHarStatus("error", "Invalid: " + (res?.reason || "unknown"));
      log("HAR validation failed: " + (res?.reason || "unknown"), "error");
    }
  } catch (err) {
    state.cookieValid = false;
    setHarStatus("error", "Error: " + err);
    log("HAR validation error: " + err, "error");
  } finally {
    setButtonBusy(els.harValidate, false);
    refreshDownloadEnabled();
  }
}

function setHarStatus(stateName, text) {
  if (!els.harStatus) return;
  els.harStatus.dataset.state = stateName === "idle" ? "" : stateName;
  els.harStatus.querySelector(".status-text").textContent = text;
}

// =====================================================================
// Download handler
// =====================================================================
async function onDownload() {
  if (state.busy) return;
  const url = els.url.value.trim();
  const folder = state.outputFolder;
  const har = state.harPath;

  state.busy = true;
  setButtonBusy(els.download, true);
  els.progress.hidden = false;
  els.progressFill.style.width = "0%";
  els.progressText.textContent = "0 / 0";
  refreshDownloadEnabled();

  log(`Starting download — ${url}`, "info");
  log(`Output folder — ${folder}`, "info");
  clearPhaseStatus(els.f1Status, "Working...");

  let outcome = null; // { state, text } — applied last so it survives refresh*
  try {
    const res = await DownloadProperty(url, folder, har);
    const failures = (res.imageFailures || []).length;
    log(
      `Done — ref=${res.ref}, images=${res.imageCount}, ` +
        `failures=${failures}, ` +
        `time=${(res.durationMillis / 1000).toFixed(1)}s`,
      "success"
    );
    log(`YAML — ${res.yamlPath}`, "success");
    log(`Media folder — ${res.mediaFolder}`, "success");
    outcome = {
      state: "ok",
      text: `Downloaded ref ${res.ref} — ${res.imageCount} images${failures ? ` (${failures} failed)` : ""}`,
    };
  } catch (err) {
    log("Download failed: " + err, "error");
    outcome = { state: "error", text: "Download failed: " + err };
  } finally {
    state.busy = false;
    setButtonBusy(els.download, false);
    refreshDownloadEnabled();
    if (outcome) setPhaseStatus(els.f1Status, outcome.state, outcome.text);
  }
}

// =====================================================================
// Logging helpers
// =====================================================================
function log(message, level = "info") {
  if (!els.log) return;
  const time = new Date().toLocaleTimeString("en-GB", { hour12: false });
  const line = document.createElement("div");
  line.className = "log-line";
  line.innerHTML =
    `<span class="log-time">[${time}]</span> ` +
    `<span class="log-level-${escapeHtml(level)}">${escapeHtml(message)}</span>`;
  els.log.appendChild(line);
  els.log.scrollTop = els.log.scrollHeight;
}

function escapeHtml(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function setButtonBusy(btn, busy) {
  if (!btn) return;
  btn.disabled = busy;
  const spinner = btn.querySelector(".btn-spinner");
  const label = btn.querySelector(".btn-label");
  if (spinner) spinner.hidden = !busy;
  if (label) label.style.opacity = busy ? "0.6" : "1";
}

function shortenPath(p) {
  if (!p) return "";
  if (p.length <= 60) return p;
  return p.substring(0, 24) + "..." + p.substring(p.length - 33);
}

// =====================================================================
// Persist last-used folders
// =====================================================================
async function saveLastFolder(kind, path) {
  try {
    const cfg = await GetConfig();
    if (kind === "output")    cfg.lastUsedFolder_F1 = path;
    if (kind === "har")       cfg.lastHARFile = path;
    if (kind === "f2-source") cfg.lastUsedFolder_F2 = path;
    await SaveConfig(cfg);
  } catch (_) { /* best effort */ }
}

// =====================================================================
// Function 2 — PDF generator
// =====================================================================
async function onPickF2Source() {
  let path = "";
  try {
    path = await SelectFolder(
      "Choose source folder (must contain {ref}.yaml + media/)",
      state.f2.sourceFolder || ""
    );
  } catch (err) {
    log("F2: source picker error — " + err, "error");
    return;
  }
  if (!path) return;

  state.f2.sourceFolder = path;
  els.f2Source.value = path;
  saveLastFolder("f2-source", path);

  // Probe the folder via SuggestPDFOutput. A non-empty result implies the
  // YAML was found and parsed — that's our "valid source" proxy.
  let suggested = "";
  try {
    suggested = await SuggestPDFOutput(path);
  } catch (err) {
    log("Source check failed: " + err, "error");
  }

  if (suggested) {
    state.f2.sourceValid = true;
    setF2SourceHint("ok", "YAML found — ready to generate.");
    state.f2.outputPath = suggested;
    els.f2Output.value = suggested;
    log(`Source folder selected — ${shortenPath(path)}`, "info");
  } else {
    state.f2.sourceValid = false;
    setF2SourceHint("error", "No .yaml file found in this folder.");
    state.f2.outputPath = "";
    els.f2Output.value = "";
    log("Selected folder has no .yaml file.", "warn");
  }
  refreshF2Enabled();
}

async function onPickF2Output() {
  // Suggest the current output value as default name; otherwise derive from source.
  let defaultDir = state.f2.sourceFolder || "";
  let defaultName = "";
  if (state.f2.outputPath) {
    const idx = Math.max(state.f2.outputPath.lastIndexOf("\\"), state.f2.outputPath.lastIndexOf("/"));
    defaultDir  = idx >= 0 ? state.f2.outputPath.substring(0, idx) : defaultDir;
    defaultName = idx >= 0 ? state.f2.outputPath.substring(idx + 1) : state.f2.outputPath;
  }
  let path = "";
  try {
    path = await SelectSaveFile("Save PDF as...", defaultDir, defaultName, [".pdf"]);
  } catch (err) {
    log("F2: output picker error — " + err, "error");
    return;
  }
  if (!path) return;
  state.f2.outputPath = path;
  els.f2Output.value = path;
  refreshF2Enabled();
}

async function onGeneratePDF() {
  if (state.f2.busy) return;
  if (!state.f2.sourceValid || !state.f2.outputPath) return;

  state.f2.busy = true;
  setButtonBusy(els.f2Generate, true);
  refreshF2Enabled();

  const clearWm = !!(els.f2ClearWm && els.f2ClearWm.checked);
  log(`Generating PDF — source ${shortenPath(state.f2.sourceFolder)}`, "info");
  log(`Output PDF — ${shortenPath(state.f2.outputPath)}`, "info");
  if (clearWm) log("Clear watermarks — ON (photos in media/ will be replaced)", "info");
  clearPhaseStatus(els.f2Status, clearWm ? "Clearing watermarks..." : "Generating...");

  let outcome = null;
  try {
    const res = await GeneratePDF(state.f2.sourceFolder, state.f2.outputPath, clearWm);
    const sizeMb = (res.sizeBytes / (1024 * 1024)).toFixed(2);
    const seconds = (res.durationMs / 1000).toFixed(1);
    log(
      `PDF generated — images=${res.images}, size=${sizeMb} MB, time=${seconds}s`,
      "success"
    );
    log(`Saved to — ${res.outputPath}`, "success");
    state.f2.lastPdf = res.outputPath || state.f2.outputPath;
    outcome = {
      state: "ok",
      text: `PDF generated — ${res.images} images, ${sizeMb} MB, ${seconds}s`,
    };
  } catch (err) {
    log("PDF generation failed: " + err, "error");
    outcome = { state: "error", text: "PDF generation failed: " + err };
  } finally {
    state.f2.busy = false;
    setButtonBusy(els.f2Generate, false);
    refreshF2Enabled();
    if (outcome) setPhaseStatus(els.f2Status, outcome.state, outcome.text);
  }
}

async function onOpenPDF() {
  const path = state.f2.lastPdf;
  if (!path) return;
  try {
    await OpenPath(path);
    log(`Opened PDF — ${shortenPath(path)}`, "info");
  } catch (err) {
    log("Open PDF failed: " + err, "error");
    setPhaseStatus(els.f2Status, "error", "Open PDF failed: " + err);
  }
}

function refreshF2Enabled() {
  const ready = state.f2.sourceValid && !!state.f2.outputPath && !state.f2.busy;
  els.f2Generate.disabled = !ready;

  // Open PDF: only enabled once we have a generated PDF path stored AND
  // we're not busy (don't let the user open the PDF mid-regeneration).
  if (els.f2Open) {
    els.f2Open.disabled = !state.f2.lastPdf || state.f2.busy;
  }
  if (els.f2ClearWm) els.f2ClearWm.disabled = state.f2.busy;

  let msg;
  if (state.f2.busy)              msg = "Generating...";
  else if (!state.f2.sourceFolder) msg = "Pick a source folder containing a .yaml file.";
  else if (!state.f2.sourceValid)  msg = "Selected folder has no .yaml file. Try another.";
  else if (!state.f2.outputPath)   msg = "Pick an output PDF path.";
  else                             msg = "Ready";
  setPhaseStatus(els.f2Status, "info", msg);
}

function setF2SourceHint(stateName, text) {
  if (!els.f2SourceHint) return;
  els.f2SourceHint.hidden = !text;
  els.f2SourceHint.textContent = text || "";
  // Drive both red error state on the input AND the dot-colored hint
  // (cookie-idealista style per Fase 3.1 — green for "YAML found", red for
  // errors). The CSS rules .field-hint[data-state="ok"|"error"] render the
  // leading dot and the matching text color.
  els.f2Source.classList.toggle("error", stateName === "error");
  if (stateName === "ok" || stateName === "error") {
    els.f2SourceHint.setAttribute("data-state", stateName);
  } else {
    els.f2SourceHint.removeAttribute("data-state");
  }
}

// =====================================================================
// Function 3 — Watermark Remover (PixelBin)
// =====================================================================

// ----- Sidebar: PixelBin status helpers -----

function setPixelbinStatus(stateName, text) {
  if (!els.pbStatus) return;
  els.pbStatus.dataset.state = stateName === "idle" ? "" : stateName;
  els.pbStatus.querySelector(".status-text").textContent = text;
}

function setF3CardDisabled(disabled) {
  if (!els.f3Card) return;
  els.f3Card.setAttribute("data-disabled", disabled ? "true" : "false");
  // Refresh enables so buttons stay disabled when card is disabled even if
  // their inputs look populated.
  refreshF3TextEnabled();
  refreshF3AIEnabled();
}

// ----- PixelBin: Test / Save / Delete -----

async function onPixelbinTest() {
  const key = els.pbKey.value.trim();
  if (!key) {
    setPixelbinStatus("warning", "Paste a token first");
    return;
  }
  if (state.pb.testing) return;
  state.pb.testing = true;
  setButtonBusy(els.pbTest, true);
  setPixelbinStatus("idle", "Testing...");
  log("Testing PixelBin API key", "info");

  try {
    const res = await TestPixelbinAPI(key);
    if (res && res.ok) {
      setPixelbinStatus("ok", res.reason || "Connected");
      log("PixelBin API key valid", "success");
      els.pbSave.disabled = false;
    } else {
      setPixelbinStatus("error", (res && res.reason) || "Invalid");
      log("PixelBin test failed: " + ((res && res.reason) || "unknown"), "error");
      els.pbSave.disabled = true;
    }
  } catch (err) {
    setPixelbinStatus("error", "Error: " + err);
    log("PixelBin test error: " + err, "error");
    els.pbSave.disabled = true;
  } finally {
    state.pb.testing = false;
    setButtonBusy(els.pbTest, false);
  }
}

async function onPixelbinSave() {
  const key = els.pbKey.value.trim();
  if (!key) return;
  try {
    await SavePixelbinAPIKey(key);
    state.pb.keyConfigured = true;
    setPixelbinStatus("ok", "Saved · stored in keyring");
    setF3CardDisabled(false);
    els.pbSave.disabled = true; // require a fresh Test for future changes
    els.pbKey.value = "";       // don't leave the token visible
    log("PixelBin key saved to OS keyring", "success");
  } catch (err) {
    setPixelbinStatus("error", "Save failed: " + err);
    log("PixelBin save failed: " + err, "error");
  }
}

async function onPixelbinDelete() {
  if (!state.pb.keyConfigured && !els.pbKey.value) {
    return;
  }
  if (!confirm("Delete the stored PixelBin token from the OS keyring?")) return;
  try {
    await DeletePixelbinAPIKey();
    state.pb.keyConfigured = false;
    els.pbKey.value = "";
    els.pbSave.disabled = true;
    setPixelbinStatus("idle", "Not configured");
    setF3CardDisabled(true);
    log("PixelBin key deleted from keyring", "info");
  } catch (err) {
    log("PixelBin delete failed: " + err, "error");
  }
}

// ----- F3 folder pickers + dest auto-suggest -----

async function onPickF3Folder(pass, kind) {
  const passState = pass === "text" ? state.f3t : state.f3a;
  const otherInput = kind === "source"
    ? (pass === "text" ? els.f3TextSrc : els.f3AISrc)
    : (pass === "text" ? els.f3TextDst : els.f3AIDst);

  const defaultPath = kind === "source" ? passState.src : passState.dst;
  const title = (kind === "source" ? "Choose source folder" : "Choose destination folder")
    + (pass === "ai" ? " (Pass 2)" : " (Pass 1)");

  let path = "";
  try {
    path = await SelectFolder(title, defaultPath || "");
  } catch (err) {
    log("F3: folder picker error — " + err, "error");
    return;
  }
  if (!path) return;

  if (kind === "source") {
    passState.src = path;
    otherInput.value = path;
    // Auto-suggest dest if user hasn't typed one yet.
    if (!passState.dst) {
      try {
        const suffix = pass === "text" ? "_clean" : "_ai";
        const suggested = await SuggestDestFolderF3(path, suffix);
        if (suggested) {
          passState.dst = suggested;
          (pass === "text" ? els.f3TextDst : els.f3AIDst).value = suggested;
        }
      } catch (err) {
        // SuggestDestFolderF3 is best-effort; ignore.
      }
    }
  } else {
    passState.dst = path;
    otherInput.value = path;
  }

  if (pass === "text") refreshF3TextEnabled();
  else refreshF3AIEnabled();
}

// ----- F3 enable/refresh helpers -----

function refreshF3TextEnabled() {
  const cardDisabled = els.f3Card?.getAttribute("data-disabled") === "true";
  const ready = !!state.f3t.src && !!state.f3t.dst && !state.f3t.busy && !cardDisabled;
  els.f3TextGo.disabled = !ready;

  let msg;
  if (cardDisabled)        msg = "Configure PixelBin API key in Settings to enable.";
  else if (state.f3t.busy) msg = "Processing... do not close the app.";
  else if (!state.f3t.src) msg = "Pick a source folder.";
  else if (!state.f3t.dst) msg = "Pick or confirm a destination folder.";
  else                     msg = "Ready — uses 1 credit per image.";
  setPhaseStatus(els.f3TextStatus, "info", msg);
}

function refreshF3AIEnabled() {
  const cardDisabled = els.f3Card?.getAttribute("data-disabled") === "true";
  const ready = !!state.f3a.src && !!state.f3a.dst && !state.f3a.busy && !cardDisabled;
  els.f3AIGo.disabled = !ready;

  let msg;
  if (cardDisabled)        msg = "Configure PixelBin API key in Settings to enable.";
  else if (state.f3a.busy) msg = "AI processing... ~60–90 s per image.";
  else if (!state.f3a.src) msg = "Pick a source folder (typically a subset of media_clean/).";
  else if (!state.f3a.dst) msg = "Pick or confirm a destination folder.";
  else                     msg = "Ready — uses 1 credit per image, ~60–90 s each.";
  setPhaseStatus(els.f3AIStatus, "info", msg);
}

function toggleAIAdvanced() {
  const willShow = els.f3AIAdvPanel.hidden;
  els.f3AIAdvPanel.hidden = !willShow;
  els.f3AIAdvToggle.setAttribute("aria-expanded", willShow ? "true" : "false");
  els.f3AIAdvToggle.textContent = willShow ? "Hide advanced ▾" : "Show advanced ▸";
}

// ----- F3 action handlers -----

async function onRemoveTextWatermarks() {
  if (state.f3t.busy) return;
  if (!state.f3t.src || !state.f3t.dst) return;

  state.f3t.busy = true;
  setButtonBusy(els.f3TextGo, true);
  refreshF3TextEnabled();

  // Reset progress UI.
  els.f3TextProg.hidden = false;
  els.f3TextProgFill.style.width = "0%";
  els.f3TextProgTxt.textContent = "0 / 0";

  log(`F3 Pass 1 starting — source ${shortenPath(state.f3t.src)}`, "info");
  log(`F3 Pass 1 dest — ${shortenPath(state.f3t.dst)}`, "info");
  clearPhaseStatus(els.f3TextStatus, "Processing...");

  let outcome = null;
  try {
    const res = await RemoveTextWatermarks(state.f3t.src, state.f3t.dst);
    const seconds = (res.duration / 1e9).toFixed(1); // duration is ns from time.Duration JSON
    log(
      `F3 Pass 1 done — total=${res.total} ok=${res.success} failed=${res.failed} ` +
        `credits≈${res.creditsUsed} time=${seconds}s`,
      res.failed > 0 ? "warn" : "success"
    );
    if (res.failedList && res.failedList.length > 0) {
      res.failedList.forEach((f) =>
        log(`  - ${f.name}: ${f.reason}`, "warn")
      );
    }
    outcome = {
      state: res.failed > 0 ? "error" : "ok",
      text: `Pass 1 done — ${res.success}/${res.total} ok, ${res.failed} failed, ${res.creditsUsed} credits, ${seconds}s`,
    };
  } catch (err) {
    log("F3 Pass 1 failed: " + err, "error");
    outcome = { state: "error", text: "Pass 1 failed: " + err };
  } finally {
    state.f3t.busy = false;
    setButtonBusy(els.f3TextGo, false);
    refreshF3TextEnabled();
    if (outcome) setPhaseStatus(els.f3TextStatus, outcome.state, outcome.text);
  }
}

async function onRemoveLogosAI() {
  if (state.f3a.busy) return;
  if (!state.f3a.src || !state.f3a.dst) return;

  state.f3a.busy = true;
  setButtonBusy(els.f3AIGo, true);
  refreshF3AIEnabled();

  // Reset progress UI.
  els.f3AIProg.hidden = false;
  els.f3AIProgFill.style.width = "0%";
  els.f3AIProgTxt.textContent = "0 / 0";

  log(`F3 Pass 2 starting — source ${shortenPath(state.f3a.src)}`, "info");
  log(`F3 Pass 2 dest — ${shortenPath(state.f3a.dst)}`, "info");
  if (state.f3a.promptOverride) {
    log(`F3 Pass 2 custom prompt — ${state.f3a.promptOverride}`, "info");
  }

  clearPhaseStatus(els.f3AIStatus, "AI processing...");
  let outcome = null;
  try {
    const res = await RemoveLogosAI(
      state.f3a.src,
      state.f3a.dst,
      state.f3a.promptOverride || ""
    );
    const seconds = (res.duration / 1e9).toFixed(1);
    log(
      `F3 Pass 2 done — total=${res.total} ok=${res.success} failed=${res.failed} ` +
        `credits≈${res.creditsUsed} time=${seconds}s`,
      res.failed > 0 ? "warn" : "success"
    );
    if (res.failedList && res.failedList.length > 0) {
      res.failedList.forEach((f) =>
        log(`  - ${f.name}: ${f.reason}`, "warn")
      );
    }
    outcome = {
      state: res.failed > 0 ? "error" : "ok",
      text: `Pass 2 done — ${res.success}/${res.total} ok, ${res.failed} failed, ${res.creditsUsed} credits, ${seconds}s`,
    };
  } catch (err) {
    log("F3 Pass 2 failed: " + err, "error");
    outcome = { state: "error", text: "Pass 2 failed: " + err };
  } finally {
    state.f3a.busy = false;
    setButtonBusy(els.f3AIGo, false);
    refreshF3AIEnabled();
    if (outcome) setPhaseStatus(els.f3AIStatus, outcome.state, outcome.text);
  }
}

// =====================================================================
// Fase 3.1 — accordion, sidebar toggle, legal modal, phase-status helper
// =====================================================================

function bindAccordions() {
  // Card-level accordions (F1, F2, F3 left column).
  document.querySelectorAll('[data-accordion-toggle]').forEach((head) => {
    head.addEventListener("click", (ev) => {
      const target = ev.target;
      // Don't collapse if user clicked an interactive child (button, input, link).
      if (target.closest("button, input, textarea, a")) return;
      // F1/F2/F3 card or F3 Pass 1/2 sub-section — find the wrapper.
      // CRITICAL: check the sub-section FIRST. Pass 1/Pass 2 heads live
      // INSIDE the F3 card, so `closest(".card[data-card]")` would walk
      // up to F3 and collapse the whole card instead of the section
      // (bug reported by owner 24-05-2026).
      const container =
        head.closest(".f3-section[data-f3-section]") ||
        head.closest(".card[data-card]");
      if (!container) return;
      container.classList.toggle("collapsed");
    });
  });
}

function bindSidebarToggle() {
  if (!els.sidebarToggle || !els.appShell) return;
  els.sidebarToggle.addEventListener("click", () => {
    els.appShell.classList.toggle("sidebar-collapsed");
  });
}

function bindLegalModal() {
  if (els.legalAccept) {
    els.legalAccept.addEventListener("click", () => {
      if (els.legalModal) els.legalModal.hidden = true;
    });
  }
  if (els.legalExit) {
    els.legalExit.addEventListener("click", async () => {
      try {
        await Quit();
      } catch (_) {
        window.close();
      }
    });
  }
}

function showLegalModal() {
  if (!els.legalModal) return;
  els.legalModal.hidden = false;
  // Focus Accept by default so Enter dismisses.
  setTimeout(() => { if (els.legalAccept) els.legalAccept.focus(); }, 0);
}

// Cookie-idealista-style status badge inside a phase card.
// state: "ok" | "error" | "info"   text: message to display
//
// Always overwrites — keep it simple. The pattern for "success persists until
// next interaction" is: action handlers capture the result and apply it AFTER
// the final refresh* in finally, so the success/error is the last write. The
// next user input fires refresh* → info text → success/error naturally clears.
function setPhaseStatus(el, state, text) {
  if (!el) return;
  el.setAttribute("data-state", state);
  const t = el.querySelector(".status-text");
  if (t) t.textContent = text || "";
}

// Alias kept for action-start clarity ("clear out any sticky look from the
// previous run and show Working..."). Semantically identical to setPhaseStatus
// with state="info" — present for readability.
function clearPhaseStatus(el, text) {
  setPhaseStatus(el, "info", text || "");
}

// =====================================================================
// Sprint D — Activation handlers (final, DPAPI-backed)
// =====================================================================

// Wipe the Sprint B provisional state from localStorage on first boot of
// the new code. Owner spec: clean migration, no inherited weird states.
function cleanupLegacyActivation() {
  try { localStorage.removeItem(LEGACY_ACTIVATION_STORAGE_KEY); } catch (_) {}
}

function setActivationStatusUI(state, text) {
  if (!els.activationStatus) return;
  els.activationStatus.dataset.state = state === "idle" ? "" : state;
  const t = els.activationStatus.querySelector(".status-text");
  if (t) t.textContent = text;
}

// Pulls fresh PublicState from the Go backend and repaints the UI.
async function refreshActivationFromBackend() {
  try {
    const s = await GetActivationState();
    activationState = s;
    renderActivationUI();
  } catch (err) {
    log("Activation: backend read failed — " + err, "error");
    setActivationStatusUI("error", "Backend error — " + err);
  }
}

function renderActivationUI() {
  const s = activationState;
  if (!s) return;

  // Main code callout — always shows the current group's main code.
  if (els.activationMainCode) {
    els.activationMainCode.textContent = s.mainCode || "------";
  }

  const input = els.activationInput;
  const btnTest = els.activationTest;
  const btnSave = els.activationSave;
  const btnDel  = els.activationDelete;
  if (!input || !btnTest || !btnSave || !btnDel) return;

  if (s.activated) {
    const remaining = (s.timeRemainingDays !== undefined)
      ? `${s.timeRemainingDays} day${s.timeRemainingDays === 1 ? "" : "s"} remaining`
      : "active";
    setActivationStatusUI("ok", `Activated · ${s.periodLabel || s.period} · ${remaining}`);
    input.disabled = true;
    input.value = "";
    btnTest.disabled = true;
    btnSave.disabled = true;
    btnDel.disabled = false;
    document.body.classList.remove("app-locked");
  } else if (s.locked) {
    setActivationStatusUI("error", "Locked — too many invalid attempts");
    input.disabled = true;
    btnTest.disabled = true;
    btnSave.disabled = true;
    btnDel.disabled = true;
    document.body.classList.add("app-locked");
  } else {
    const n = s.attemptsRemaining;
    if (n !== undefined && n < 3) {
      setActivationStatusUI("error", `Invalid code — ${n} attempt${n === 1 ? "" : "s"} remaining`);
    } else {
      setActivationStatusUI("idle", "Enter the 6-digit activation key");
    }
    input.disabled = false;
    btnTest.disabled = false;
    btnSave.disabled = true; // becomes enabled only after a successful Test
    btnDel.disabled = true;
    document.body.classList.add("app-locked");
  }
}

function bindActivation() {
  if (els.activationTest)   els.activationTest.addEventListener("click", onTestActivation);
  if (els.activationSave)   els.activationSave.addEventListener("click", onSaveActivation);
  if (els.activationDelete) els.activationDelete.addEventListener("click", onDeleteActivation);

  if (els.activationInput) {
    els.activationInput.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        // Enter triggers Test if not yet tested, Save if already enabled.
        if (els.activationSave && !els.activationSave.disabled) onSaveActivation();
        else onTestActivation();
      }
    });
    els.activationInput.addEventListener("input", () => {
      // Keep 6-digit numeric input; force re-Test after any edit.
      const v = els.activationInput.value.replace(/\D/g, "").slice(0, 6);
      if (v !== els.activationInput.value) els.activationInput.value = v;
      if (els.activationSave) els.activationSave.disabled = true;
    });
  }

  if (els.secretUnlock) els.secretUnlock.addEventListener("click", onSecretUnlock);
}

async function onTestActivation() {
  const code = (els.activationInput.value || "").trim();
  if (!code) return;
  setButtonBusy(els.activationTest, true);
  setActivationStatusUI("idle", "Testing…");
  try {
    const res = await TestActivationCode(code);
    if (res && res.valid) {
      setActivationStatusUI("ok", `Valid — ${res.periodLabel} · Save to activate`);
      els.activationSave.disabled = false;
      log(`Activation: code valid (${res.periodLabel})`, "success");
    } else {
      const reason = (res && res.reason) || "Invalid code";
      setActivationStatusUI("error", reason);
      els.activationSave.disabled = true;
      log("Activation: " + reason, "warn");
      // Pull fresh state to sync attempts counter and possible lock flag.
      await refreshActivationFromBackend();
    }
  } catch (err) {
    setActivationStatusUI("error", "Test failed: " + err);
    log("Activation test failed: " + err, "error");
  } finally {
    setButtonBusy(els.activationTest, false);
  }
}

async function onSaveActivation() {
  const code = (els.activationInput.value || "").trim();
  if (!code) return;
  setButtonBusy(els.activationSave, true);
  try {
    const res = await SaveActivationCode(code);
    if (res && res.valid) {
      log(`Activation saved — ${res.periodLabel}`, "success");
    } else {
      log("Activation save rejected: " + ((res && res.reason) || "unknown"), "error");
    }
    await refreshActivationFromBackend();
  } catch (err) {
    setActivationStatusUI("error", "Save failed: " + err);
    log("Activation save failed: " + err, "error");
  } finally {
    setButtonBusy(els.activationSave, false);
  }
}

async function onDeleteActivation() {
  if (!confirm("Cancel the current activation? The same main code will stay so you can request another period.")) return;
  try {
    await DeleteActivation();
    log("Activation deleted (same main code retained)", "info");
  } catch (err) {
    setActivationStatusUI("error", "Delete failed: " + err);
    log("Activation delete failed: " + err, "error");
    return;
  }
  await refreshActivationFromBackend();
}

async function onSecretUnlock() {
  try {
    await SecretActivationUnlock();
    log("Activation: lock released via secret unlock", "warn");
  } catch (err) {
    log("Secret unlock failed: " + err, "error");
    return;
  }
  await refreshActivationFromBackend();
}

// =====================================================================
// Auto-update (Task #36, 2026-05-30)
// =====================================================================
//
// Two-step flow: CheckForUpdates() returns { status, currentVersion,
// latestVersion, releaseNotes, errorMessage }. If status === "available"
// we prompt the user via native confirm(); on Yes we call ApplyUpdate()
// which downloads, verifies the SHA256, and self-replaces. The user is
// always told to restart the program manually — auto-restart would be
// hostile if they have unsaved UI state.

async function onCheckUpdates() {
  if (!els.checkUpdates) return;

  const originalLabel = "Check for updates";
  els.checkUpdates.disabled = true;
  els.checkUpdates.textContent = "Checking…";
  log("Updates: checking GitHub releases…", "info");

  let res;
  try {
    res = await CheckForUpdates();
  } catch (err) {
    log("Updates: backend call failed — " + err, "error");
    els.checkUpdates.disabled = false;
    els.checkUpdates.textContent = originalLabel;
    alert("Could not check for updates. See activity log for details.");
    return;
  }

  switch (res.status) {
    case "up_to_date":
      log(`Updates: you're on the latest version (${res.currentVersion})`, "success");
      alert(`You're on the latest version (${res.currentVersion}).`);
      break;
    case "no_releases":
      log("Updates: repository has no releases yet — nothing to install", "info");
      alert("No releases published yet — you already have the latest build.");
      break;
    case "error":
      log("Updates: " + res.errorMessage, "error");
      alert(res.errorMessage || "Update check failed.");
      break;
    case "available": {
      log(`Updates: ${res.latestVersion} available (currently ${res.currentVersion})`, "info");
      const notes = (res.releaseNotes || "").trim();
      const prompt =
        `A new version is available: ${res.latestVersion}\n` +
        `You're currently on: ${res.currentVersion}\n\n` +
        (notes ? `Release notes:\n${truncate(notes, 600)}\n\n` : "") +
        `Install now?`;
      if (!confirm(prompt)) {
        log("Updates: install postponed by user", "info");
        break;
      }
      await runApplyUpdate();
      break;
    }
    default:
      log("Updates: unexpected status from backend: " + res.status, "error");
      alert("Update check returned an unexpected response. See activity log.");
      break;
  }

  els.checkUpdates.disabled = false;
  els.checkUpdates.textContent = originalLabel;
}

async function runApplyUpdate() {
  if (!els.checkUpdates) return;
  els.checkUpdates.textContent = "Starting download…";
  log("Updates: downloading new binary…", "info");

  let res;
  try {
    res = await ApplyUpdate();
  } catch (err) {
    log("Updates: apply failed — " + err, "error");
    alert("Update failed. See activity log for details.");
    return;
  }

  if (res.ok) {
    log("Updates: " + res.restartHint, "success");
    alert(res.restartHint);
    // Release 2026-12-04: installer fallback — close so it can overwrite us.
    if (res.installerLaunched) Quit();
  } else {
    log("Updates: " + res.errorMessage, "error");
    alert(res.errorMessage || "Update failed.");
  }
}

function truncate(s, max) {
  if (s.length <= max) return s;
  return s.slice(0, max) + "…";
}
