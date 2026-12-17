package detectserver

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func registerMCPRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/sites/mcp/input", handleMCPInputSite)
	mux.HandleFunc("/sites/mcp/dialogs", handleMCPDialogsSite)
	mux.HandleFunc("/sites/mcp/media", handleMCPMediaSite)
	mux.HandleFunc("/sites/mcp/isolation", handleMCPIsolationSite)
	mux.HandleFunc("/sites/mcp/game", handleMCPGameSite)

	mux.HandleFunc("/api/mcp/upload", handleMCPUploadAPI)
	mux.HandleFunc("/api/mcp/download", handleMCPDownloadAPI)
	mux.HandleFunc("/api/mcp/auth", handleMCPAuthAPI)
}

func handleMCPInputSite(w http.ResponseWriter, r *http.Request) {
	writeHTML(w, `<!doctype html>
<html>
<head><meta charset="utf-8"><title>MCP Input Gauntlet</title>
<style>
  body { margin: 0; font-family: sans-serif; background: #111; color: #eee; }
  #pad { width: 320px; height: 180px; background: #1e293b; border: 2px solid #38bdf8; margin: 16px; position: relative; }
  #drag-src { width: 80px; height: 40px; background: #f59e0b; color: #000; display: inline-flex; align-items: center; justify-content: center; margin: 16px; cursor: grab; }
  #drop-dst { width: 140px; height: 80px; background: #064e3b; border: 2px dashed #34d399; display: inline-flex; align-items: center; justify-content: center; margin: 16px; }
  #pct-target { position: fixed; left: 70%; top: 60%; width: 10%; height: 10%; background: #a855f7; }
  #lock-canvas { width: 300px; height: 140px; background: #0f172a; border: 1px solid #64748b; display: block; margin: 16px; }
</style>
</head>
<body>
  <div id="pad" tabindex="0">Pointer / Touch / Key Pad</div>
  <div id="drag-src" draggable="true">Drag Me</div>
  <div id="drop-dst">Drop Here</div>
  <div id="pct-target">70%-80% Target</div>
  <canvas id="lock-canvas" width="300" height="140"></canvas>
  <script>
    const state = {
      keyDowns: [],
      keyUps: [],
      held: {},
      autoRepeats: 0,
      trustedKeyEvents: true,
      pointerMovesWithBtn: 0,
      pointerDragComplete: false,
      html5DroppedText: '',
      droppedFiles: [],
      pctClicks: 0,
      touchStarts: 0,
      touchMoves: 0,
      touchEnds: 0,
      pointerLocked: false,
      relMoveX: 0,
      relMoveY: 0,
      relTrusted: true,
      lastDownAt: {}
    };

    window.addEventListener('keydown', (e) => {
      if (!e.isTrusted) state.trustedKeyEvents = false;
      state.held[e.code] = true;
      if (e.repeat) state.autoRepeats++;
      if (!state.lastDownAt[e.code]) state.lastDownAt[e.code] = performance.now();
      state.keyDowns.push({ code: e.code, key: e.key, repeat: e.repeat, shift: e.shiftKey, ctrl: e.ctrlKey, t: performance.now() });
    });
    window.addEventListener('keyup', (e) => {
      if (!e.isTrusted) state.trustedKeyEvents = false;
      delete state.held[e.code];
      const started = state.lastDownAt[e.code] || performance.now();
      delete state.lastDownAt[e.code];
      state.keyUps.push({ code: e.code, key: e.key, heldMs: performance.now() - started, t: performance.now() });
    });

    const pad = document.getElementById('pad');
    let dragging = false;
    pad.addEventListener('mousedown', (e) => { if (e.button === 0) dragging = true; });
    window.addEventListener('mousemove', (e) => {
      if (dragging && (e.buttons & 1) === 1) state.pointerMovesWithBtn++;
      if (document.pointerLockElement || state.pointerLocked) {
        if (!e.isTrusted) state.relTrusted = false;
        state.relMoveX += e.movementX || 0;
        state.relMoveY += e.movementY || 0;
      }
    });
    window.addEventListener('mouseup', () => {
      if (dragging && state.pointerMovesWithBtn > 0) state.pointerDragComplete = true;
      dragging = false;
    });

    const src = document.getElementById('drag-src');
    const dst = document.getElementById('drop-dst');
    src.addEventListener('dragstart', (e) => {
      e.dataTransfer.setData('text/plain', 'argentum-dnd-ok');
    });
    dst.addEventListener('dragover', (e) => e.preventDefault());
    dst.addEventListener('drop', (e) => {
      e.preventDefault();
      const txt = e.dataTransfer.getData('text/plain');
      if (txt) state.html5DroppedText = txt;
      if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
        state.droppedFiles = Array.from(e.dataTransfer.files).map(f => f.name);
      }
    });

    document.getElementById('pct-target').addEventListener('click', () => {
      state.pctClicks++;
    });

    pad.addEventListener('touchstart', (e) => { state.touchStarts += e.touches.length; });
    pad.addEventListener('touchmove', (e) => { state.touchMoves += e.touches.length; });
    pad.addEventListener('touchend', () => { state.touchEnds++; });

    const canvas = document.getElementById('lock-canvas');
    canvas.addEventListener('click', () => {
      if (canvas.requestPointerLock) {
        Promise.resolve(canvas.requestPointerLock()).catch(() => {});
      }
    });
    document.addEventListener('pointerlockchange', () => {
      state.pointerLocked = Boolean(document.pointerLockElement);
    });

    window.__MCP_INPUT__ = {
      snapshot: () => JSON.parse(JSON.stringify(state)),
      reset: () => {
        state.keyDowns = []; state.keyUps = []; state.held = {};
        state.autoRepeats = 0; state.trustedKeyEvents = true;
        state.pointerMovesWithBtn = 0; state.pointerDragComplete = false;
        state.html5DroppedText = ''; state.droppedFiles = [];
        state.pctClicks = 0; state.touchStarts = 0; state.touchMoves = 0; state.touchEnds = 0;
        state.relMoveX = 0; state.relMoveY = 0; state.relTrusted = true;
      }
    };
  </script>
</body>
</html>`)
}

func handleMCPDialogsSite(w http.ResponseWriter, r *http.Request) {
	writeHTML(w, `<!doctype html>
<html>
<head><meta charset="utf-8"><title>MCP Dialogs & Transfers</title></head>
<body>
  <button id="btn-alert" onclick="window.__MCP_DIALOGS__.alertDone = true; alert('hello-alert')">Alert</button>
  <button id="btn-confirm" onclick="window.__MCP_DIALOGS__.confirmResult = confirm('confirm-me')">Confirm</button>
  <button id="btn-prompt" onclick="window.__MCP_DIALOGS__.promptResult = prompt('enter-name', 'default')">Prompt</button>
  <input id="file-input" type="file" multiple />
  <button id="btn-upload" onclick="uploadSelected()">Upload</button>
  <a id="dl-link" href="/api/mcp/download?name=sample.bin" download="sample.bin">Download</a>
  <script>
    window.__MCP_DIALOGS__ = {
      alertDone: false,
      confirmResult: null,
      promptResult: null,
      uploadResponse: null,
      beforeUnloadArmed: false
    };
    function armBeforeUnload() {
      window.__MCP_DIALOGS__.beforeUnloadArmed = true;
      window.onbeforeunload = (e) => { e.preventDefault(); return 'leave?'; };
    }
    window.armBeforeUnload = armBeforeUnload;

    async function uploadSelected() {
      const inp = document.getElementById('file-input');
      const fd = new FormData();
      for (const f of inp.files) fd.append('files', f);
      const resp = await fetch('/api/mcp/upload', { method: 'POST', body: fd });
      window.__MCP_DIALOGS__.uploadResponse = await resp.json();
    }
    window.uploadSelected = uploadSelected;
  </script>
</body>
</html>`)
}

func handleMCPMediaSite(w http.ResponseWriter, r *http.Request) {
	writeHTML(w, `<!doctype html>
<html>
<head><meta charset="utf-8"><title>MCP Media Probe</title></head>
<body style="margin:0;background:#111;color:#fff;">
  <canvas id="anim" width="640" height="360" style="display:block;"></canvas>
  <button id="tone-440" onclick="startTone(440)">Start 440Hz</button>
  <button id="tone-stop" onclick="stopTone()">Stop Tone</button>
  <script>
    const canvas = document.getElementById('anim');
    const ctx = canvas.getContext('2d');
    let frame = 0;
    function draw() {
      frame++;
      ctx.fillStyle = '#0f172a';
      ctx.fillRect(0, 0, 640, 360);
      ctx.fillStyle = '#22c55e';
      ctx.fillRect(0, 0, 160, 180);
      ctx.fillStyle = '#ef4444';
      const x = (frame * 12) % 580;
      ctx.fillRect(x, 140, 60, 60);
      ctx.fillStyle = '#ffffff';
      ctx.font = '24px monospace';
      ctx.fillText('FRAME:' + frame, 20, 320);
      requestAnimationFrame(draw);
    }
    requestAnimationFrame(draw);

    let audioCtx = null;
    let osc = null;
    function startTone(freq) {
      stopTone();
      audioCtx = new (window.AudioContext || window.webkitAudioContext)();
      osc = audioCtx.createOscillator();
      osc.type = 'sine';
      osc.frequency.value = freq;
      osc.connect(audioCtx.destination);
      osc.start();
    }
    function stopTone() {
      if (osc) { try { osc.stop(); } catch (_) {} osc = null; }
      if (audioCtx) { try { audioCtx.close(); } catch (_) {} audioCtx = null; }
    }
    window.startTone = startTone;
    window.stopTone = stopTone;
    window.__MCP_MEDIA__ = { frameCount: () => frame };
  </script>
</body>
</html>`)
}

func handleMCPIsolationSite(w http.ResponseWriter, r *http.Request) {
	writeHTML(w, `<!doctype html>
<html>
<head><meta charset="utf-8"><title>MCP Multi-Agent Isolation</title></head>
<body>
  <div id="status">ok</div>
  <script>
    window.__MCP_ISOLATION__ = {
      setMarker: (val) => {
        document.cookie = 'agent_marker=' + encodeURIComponent(val) + '; path=/';
        localStorage.setItem('agent_marker', val);
        sessionStorage.setItem('agent_marker', val);
        return true;
      },
      readMarker: () => ({
        cookie: document.cookie,
        local: localStorage.getItem('agent_marker'),
        session: sessionStorage.getItem('agent_marker')
      })
    };
  </script>
</body>
</html>`)
}

func handleMCPGameSite(w http.ResponseWriter, r *http.Request) {
	writeHTML(w, `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Argentum Mini-Gauntlet Game</title>
<style>
  body { margin: 0; background: #090d16; color: #e2e8f0; font-family: monospace; }
  #arena { display: block; width: 640px; height: 360px; background: #111827; border: 2px solid #38bdf8; }
  #controls { padding: 8px; }
</style>
</head>
<body>
  <canvas id="arena" width="640" height="360"></canvas>
  <div id="controls">
    <button id="gate-btn" onclick="openBossGate()">Open Boss Gate</button>
    <a id="save-export" href="/api/mcp/download?name=save.json" download="save.json">Export Save</a>
    <input id="save-import" type="file" onchange="importSave(this)" />
  </div>
  <script>
    const game = {
      px: 60,
      jumpedWhileMoving: false,
      keyDragged: false,
      bossGateConfirmed: false,
      saveImported: false,
      levelComplete: false,
      held: {}
    };
    window.addEventListener('keydown', (e) => {
      game.held[e.code] = true;
      if (game.held['KeyD'] && game.held['ShiftLeft'] && e.code === 'Space') {
        game.jumpedWhileMoving = true;
        game.px = 240;
      }
    });
    window.addEventListener('keyup', (e) => { delete game.held[e.code]; });

    const arena = document.getElementById('arena');
    let dragStart = false;
    arena.addEventListener('mousedown', (e) => {
      if (e.offsetX >= 40 && e.offsetX <= 120) dragStart = true;
    });
    arena.addEventListener('mouseup', (e) => {
      if (dragStart && e.offsetX >= 420) {
        game.keyDragged = true;
      }
      dragStart = false;
      checkWin();
    });

    function openBossGate() {
      if (confirm('Unlock final gate?')) {
        game.bossGateConfirmed = true;
        checkWin();
      }
    }
    window.openBossGate = openBossGate;

    async function importSave(inp) {
      if (inp.files && inp.files.length > 0) {
        const txt = await inp.files[0].text();
        if (txt.length > 0) {
          game.saveImported = true;
          checkWin();
        }
      }
    }
    window.importSave = importSave;

    function checkWin() {
      if (game.jumpedWhileMoving && game.keyDragged && game.bossGateConfirmed && game.saveImported) {
        game.levelComplete = true;
      }
    }

    const ctx = arena.getContext('2d');
    function render() {
      ctx.fillStyle = '#111827';
      ctx.fillRect(0, 0, 640, 360);
      ctx.fillStyle = game.jumpedWhileMoving ? '#22c55e' : '#38bdf8';
      ctx.fillRect(game.px, 240, 36, 36);
      ctx.fillStyle = game.keyDragged ? '#22c55e' : '#f59e0b';
      ctx.fillRect(game.keyDragged ? 460 : 60, 90, 44, 44);
      ctx.fillStyle = '#ffffff';
      ctx.fillText('COMPLETE:' + game.levelComplete, 16, 28);
      requestAnimationFrame(render);
    }
    requestAnimationFrame(render);

    window.__MCP_GAME__ = {
      snapshot: () => JSON.parse(JSON.stringify(game))
    };
  </script>
</body>
</html>`)
}

func handleMCPUploadAPI(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type uploadedFile struct {
		Name   string `json:"name"`
		Bytes  int    `json:"bytes"`
		SHA256 string `json:"sha256"`
	}
	var out []uploadedFile
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := fh.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(f)
		_ = f.Close()
		sum := sha256.Sum256(data)
		out = append(out, uploadedFile{
			Name:   fh.Filename,
			Bytes:  len(data),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"files": out})
}

func handleMCPDownloadAPI(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "argentum-download.bin"
	}
	payload := []byte("ARGENTUM_MCP_HERMETIC_DOWNLOAD_PAYLOAD_V1\n")
	sum := sha256.Sum256(payload)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Payload-SHA256", hex.EncodeToString(sum[:]))
	_, _ = w.Write(payload)
}

func handleMCPAuthAPI(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	const wantUser, wantPass = "argentum", "silver107"
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	if strings.TrimSpace(auth) != expected {
		w.Header().Set("WWW-Authenticate", `Basic realm="ArgentumTest"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeHTML(w, `<!doctype html><html><body><div id="auth-ok">authenticated</div></body></html>`)
}
