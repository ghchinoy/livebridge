// ts/auth.ts
var e = "ticket", t = "/api/auth-config";
async function n(e = t, n) {
	let r = e.trim();
	if (!r) throw Error("Auth config endpoint must be non-empty.");
	let i = await fetch(r, {
		...n,
		method: n?.method ?? "GET",
		cache: n?.cache ?? "no-store"
	});
	if (i.status === 404) return { ticketAuth: !1 };
	if (!i.ok) throw Error(`Auth config request failed (${i.status}).`);
	let a = (i.headers.get("content-type") ?? "").toLowerCase(), o;
	if (a.includes("text/html")) return { ticketAuth: !1 };
	try {
		o = await i.json();
	} catch {
		throw Error(`Auth config response was not valid JSON${a ? ` (content-type: ${a})` : ""}.`);
	}
	if (!o || typeof o != "object" || Array.isArray(o)) throw Error("Auth config response must be a JSON object.");
	let s = o, c = s.ticketAuth === !0, l = typeof s.mode == "string" && s.mode.trim() ? s.mode.trim() : void 0, u = typeof s.ticketEndpoint == "string" && s.ticketEndpoint.trim() ? s.ticketEndpoint.trim() : void 0, d = typeof s.ticketQueryParam == "string" && s.ticketQueryParam.trim() ? s.ticketQueryParam.trim() : void 0;
	return {
		ticketAuth: c,
		...l === void 0 ? {} : { mode: l },
		...u === void 0 ? {} : { ticketEndpoint: u },
		...d === void 0 ? {} : { ticketQueryParam: d }
	};
}
var r = class extends Error {
	constructor(e, t, n) {
		super(e), this.name = "WebSocketTicketError", this.endpoint = t, this.status = n;
	}
};
async function i(e = "/api/ticket", t) {
	let n = e.trim();
	if (!n) throw new r("WebSocket ticket endpoint must be non-empty.", e);
	let i = await fetch(n, {
		...t,
		method: t?.method ?? "POST"
	}), a;
	if (!i.ok) throw new r(i.status === 401 || i.status === 403 ? `WebSocket ticket authentication failed (${i.status}).` : `WebSocket ticket request failed (${i.status}).`, n, i.status);
	try {
		a = await i.json();
	} catch {
		throw new r("WebSocket ticket response was not valid JSON.", n, i.status);
	}
	if (!a || typeof a != "object" || Array.isArray(a)) throw new r("WebSocket ticket response must be a JSON object.", n, i.status);
	let o = a, s = typeof o.ticket == "string" ? o.ticket.trim() : "";
	if (!s) throw new r("WebSocket ticket response did not include a non-empty ticket.", n, i.status);
	let c = typeof o.expiresAt == "string" && o.expiresAt.trim() ? o.expiresAt.trim() : void 0;
	return c === void 0 ? { ticket: s } : {
		ticket: s,
		expiresAt: c
	};
}
function a(t, n, r = e) {
	let i = n.trim();
	if (!i) throw Error("WebSocket ticket must be non-empty.");
	let a = r.trim() || "ticket";
	if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(t)) {
		let e = new URL(t);
		return e.searchParams.set(a, i), e.toString();
	}
	let o = new URL(t, "http://livebridge.invalid");
	return o.searchParams.set(a, i), `${o.pathname}${o.search}${o.hash}`;
}
// ts/visual-hud.ts
var o = "hud", s = 46e3;
function c(e) {
	let t = e.endsWith("==") ? 2 : +!!e.endsWith("=");
	return Math.floor(e.length * 3 / 4) - t;
}
function l(e) {
	return e.urgent === !0 || e.kind === "alert";
}
function u(e, t, n) {
	if (e.measureText(t).width <= n) return [t];
	let r = [], i = "";
	for (let a of t) {
		let t = i + a;
		i && e.measureText(t).width > n ? (r.push(i), i = a) : i = t;
	}
	return i && r.push(i), r;
}
function d(e, t, n) {
	let r = t.replace(/\s*\S*$/, "") || t;
	for (; r.length > 1 && e.measureText(r + "…").width > n;) r = r.slice(0, -1);
	return r + "…";
}
function f(e, t, n, r) {
	let i = t.split(/\s+/).filter(Boolean), a = [];
	for (let t of i) a.push(...u(e, t, n));
	let o = [], s = "";
	for (let t of a) {
		let r = s ? `${s} ${t}` : t;
		s && e.measureText(r).width > n ? (o.push(s), s = t) : s = r;
	}
	if (s && o.push(s), o.length > r) {
		let t = o.slice(0, r);
		return t[r - 1] = d(e, t[r - 1], n), t;
	}
	return o;
}
var p = class {
	constructor(e, t = {}) {
		this.lastQuality = 0, this.lastBytes = 0, this.canvas = null, this.intervalId = null, this.burstToken = 0, this.burstTimer = null, this.burstResolve = null, this.latestRms = 0, this.deferredBursts = [], this.flushingDeferred = !1, this.continuousCue = null, this.continuousFrame = null, this.sender = e, this.streamId = t.streamId ?? "hud", this.width = t.width ?? 640, this.height = t.height ?? 360, this.maxBytes = t.maxBytes ?? 46e3, this.intervalMs = t.intervalMs ?? 1e3, this.deferWhileSpeaking = t.deferWhileSpeaking === !0, this.rmsThreshold = t.rmsThreshold ?? .025, this.qualities = t.jpegQualities && t.jpegQualities.length > 0 ? [...t.jpegQualities] : [.72, .5], this.onWarning = t.onWarning;
	}
	updateMicRms(e) {
		this.latestRms = Number.isFinite(e) ? Math.max(0, e) : 0, this.deferWhileSpeaking && this.latestRms <= this.rmsThreshold && this.deferredBursts.length > 0 && !this.flushingDeferred && this.flushDeferredBursts();
	}
	get isActive() {
		return this.intervalId !== null;
	}
	renderCanvas(e, t = 1) {
		this.canvas ||= document.createElement("canvas");
		let n = this.canvas;
		n.width = Math.max(1, Math.round(this.width * t)), n.height = Math.max(1, Math.round(this.height * t));
		let r = n.getContext("2d");
		if (!r) return n;
		let i = l(e);
		r.save(), r.scale(t, t);
		let a = this.width, o = this.height;
		r.fillStyle = i ? "#b3001b" : "#0b1220", r.fillRect(0, 0, a, o), r.lineWidth = 16, r.strokeStyle = i ? "#ffd7dc" : "#4cc9f0", r.strokeRect(8, 8, a - 16, o - 16), r.textBaseline = "top", r.fillStyle = i ? "#ffffff" : "#9fe7ff", r.font = "bold 28px sans-serif";
		let s = f(r, (e.title ?? (i ? "ALERT" : "CUE")).toUpperCase(), a - 80, 1);
		r.fillText(s[0] ?? "", 40, 32, a - 80), r.fillStyle = "#ffffff";
		let c = !!e.detail;
		r.font = c ? "bold 38px sans-serif" : "bold 44px sans-serif";
		let u = c ? 48 : 54, d = f(r, e.text, a - 80, 4), p = c ? 78 : 86;
		for (let e of d) r.fillText(e, 40, p, a - 80), p += u;
		if (e.detail) {
			r.fillStyle = i ? "#ffe3e6" : "#b8c4d8", r.font = "26px sans-serif";
			let t = f(r, e.detail, a - 80, 1);
			r.fillText(t[0] ?? "", 40, o - 62, a - 80);
		}
		return r.restore(), n;
	}
	renderJpeg(e) {
		let t = null;
		for (let n of [1, .5]) {
			let r = this.renderCanvas(e, n), i = n === 1 ? this.qualities : [this.qualities.at(-1)];
			for (let e of i) {
				let n = r.toDataURL("image/jpeg", e), i = n.slice(n.indexOf(",") + 1), a = c(i);
				if (t = {
					base64: i,
					bytes: a,
					quality: e
				}, a <= this.maxBytes) return this.lastQuality = e, this.lastBytes = a, i;
			}
		}
		return this.onWarning?.(`HUD card is ${t?.bytes ?? 0} bytes, above the ${this.maxBytes} byte ceiling; frame dropped.`), null;
	}
	sendOnce(e) {
		let t = this.renderJpeg(e);
		return t !== null && this.sender(t, this.streamId) === !0;
	}
	async sendBurst(e, t = {}) {
		return this.deferWhileSpeaking && !l(e) && this.latestRms > this.rmsThreshold ? new Promise((n) => {
			this.deferredBursts.push({
				cue: e,
				options: t,
				resolve: n
			});
		}) : this.executeBurst(e, t);
	}
	async flushDeferredBursts() {
		if (!this.flushingDeferred) {
			this.flushingDeferred = !0;
			try {
				for (; this.deferredBursts.length > 0 && this.latestRms <= this.rmsThreshold;) {
					let e = this.deferredBursts.shift(), t = await this.executeBurst(e.cue, e.options);
					e.resolve(t);
				}
			} finally {
				this.flushingDeferred = !1;
			}
		}
	}
	async executeBurst(e, t = {}) {
		let n = Math.max(1, t.frames ?? 3), r = Math.max(0, t.intervalMs ?? this.intervalMs);
		this.cancelBurst();
		let i = ++this.burstToken, a = this.renderJpeg(e);
		if (a === null) return 0;
		let o = 0;
		for (let e = 0; e < n && !(i !== this.burstToken || (this.sender(a, this.streamId) === !0 && o++, e < n - 1 && !await new Promise((e) => {
			this.burstResolve = () => e(!1), this.burstTimer = setTimeout(() => {
				this.burstTimer = null, this.burstResolve = null, e(!0);
			}, r);
		}))); e++);
		return o;
	}
	start(e) {
		for (; this.deferredBursts.length > 0;) this.deferredBursts.shift().resolve(0);
		this.cancelBurst(), this.continuousCue = e, this.continuousFrame = this.renderJpeg(e), this.pushContinuous(), this.intervalId === null && (this.intervalId = setInterval(() => this.pushContinuous(), this.intervalMs));
	}
	stop() {
		for (this.intervalId !== null && (clearInterval(this.intervalId), this.intervalId = null), this.continuousCue = null, this.continuousFrame = null; this.deferredBursts.length > 0;) this.deferredBursts.shift().resolve(0);
		this.cancelBurst();
	}
	dispose() {
		this.stop();
	}
	pushContinuous() {
		this.continuousCue !== null && this.continuousFrame !== null && this.sender(this.continuousFrame, this.streamId);
	}
	cancelBurst() {
		if (this.burstToken++, this.burstTimer !== null && (clearTimeout(this.burstTimer), this.burstTimer = null), this.burstResolve) {
			let e = this.burstResolve;
			this.burstResolve = null, e();
		}
	}
};
// ts/vision-capture.ts
async function m(e, t = .7, n) {
	let r = async (e, t) => {
		if (typeof e.toBlob == "function") {
			let n = await new Promise((n) => {
				e.toBlob((e) => n(e), "image/jpeg", t);
			});
			if (n) return new Promise((e) => {
				let t = new FileReader();
				t.onload = () => {
					typeof t.result == "string" ? e(t.result.split(",")[1] ?? null) : e(null);
				}, t.onerror = () => e(null), t.readAsDataURL(n);
			});
		}
		return e.toDataURL("image/jpeg", t).split(",")[1] ?? null;
	};
	if (!n || n <= 0) return r(e, t);
	let i = [
		t,
		.5,
		.35
	].filter((e, t, n) => e > 0 && e <= 1 && n.indexOf(e) === t), a = null;
	for (let t of i) {
		let i = await r(e, t);
		if (i && (a = i, c(i) <= n)) return i;
	}
	if (e.width > 16 && e.height > 16) {
		let t = document.createElement("canvas");
		t.width = Math.max(1, Math.round(e.width * .5)), t.height = Math.max(1, Math.round(e.height * .5));
		let n = t.getContext("2d");
		if (n) {
			n.drawImage(e, 0, 0, t.width, t.height);
			let a = await r(t, i.at(-1) ?? .35);
			if (a) return a;
		}
	}
	return a;
}
var h = class {
	constructor(e = {}) {
		this.isCameraActive = !1, this.isScreenShareActive = !1, this.selectedCameraDeviceId = "", this.cameraStream = null, this.cameraIntervalId = null, this.cameraInternalVideo = null, this.lastCameraOnJpegFrame = null, this.screenStream = null, this.screenIntervalId = null, this.screenInternalVideo = null, this.cameraToken = 0, this.screenToken = 0, this.callbacks = e;
	}
	stopAll() {
		this.stopCamera(), this.stopScreenShare();
	}
	async toggleCamera(e, t) {
		this.isCameraActive ? this.stopCamera() : await this.startCamera(e, t);
	}
	async setCameraDevice(e) {
		let t = (e ?? "").trim();
		this.selectedCameraDeviceId === t && this.isCameraActive || (this.selectedCameraDeviceId = t, this.isCameraActive && this.lastCameraOnJpegFrame && await this.startCamera(this.lastCameraOnJpegFrame, this.lastCameraPreviewElProvider));
	}
	async startCamera(e, t) {
		this.lastCameraOnJpegFrame = e, this.lastCameraPreviewElProvider = t, this.isScreenShareActive && this.stopScreenShare();
		let n = ++this.cameraToken;
		try {
			let r = {
				width: { ideal: 640 },
				height: { ideal: 480 },
				...this.selectedCameraDeviceId ? { deviceId: { exact: this.selectedCameraDeviceId } } : {}
			}, i = await navigator.mediaDevices.getUserMedia({ video: r });
			if (n !== this.cameraToken) {
				i.getTracks().forEach((e) => e.stop());
				return;
			}
			this.cameraStream && this.cameraStream.getTracks().forEach((e) => e.stop()), this.cameraStream = i, this.isCameraActive = !0, this.callbacks.onStateChange?.();
			let a = await t?.() ?? this.createHeadlessVideoElement("camera");
			if (n !== this.cameraToken || (a.srcObject = this.cameraStream, await a.play().catch(() => {}), n !== this.cameraToken)) {
				this.stopCamera();
				return;
			}
			let o = document.createElement("canvas"), s = o.getContext("2d"), c = this.callbacks.intervalMs ?? 1e3, l = this.callbacks.jpegQuality ?? .7, u = !1;
			this.cameraIntervalId = setInterval(async () => {
				if (!(u || n !== this.cameraToken)) {
					u = !0;
					try {
						let r = await t?.() ?? a;
						if (n !== this.cameraToken || !r || !r.videoWidth || !r.videoHeight) return;
						let i = r.videoWidth, c = r.videoHeight;
						o.width !== i && (o.width = i), o.height !== c && (o.height = c), s?.drawImage(r, 0, 0, i, c);
						let u = await m(o, l, this.callbacks.getMaxFrameBytes?.());
						if (n !== this.cameraToken) return;
						u && e(u);
					} finally {
						u = !1;
					}
				}
			}, c);
		} catch (e) {
			this.stopCamera(), this.callbacks.onError?.("camera", e);
		}
	}
	stopCamera() {
		this.cameraToken++, this.cameraIntervalId &&= (clearInterval(this.cameraIntervalId), null), this.cameraInternalVideo &&= (this.cameraInternalVideo.srcObject = null, null), this.cameraStream &&= (this.cameraStream.getTracks().forEach((e) => e.stop()), null), this.isCameraActive && (this.isCameraActive = !1, this.callbacks.onStateChange?.());
	}
	async toggleScreenShare(e, t) {
		this.isScreenShareActive ? this.stopScreenShare() : await this.startScreenShare(e, t);
	}
	async startScreenShare(e, t) {
		this.isCameraActive && this.stopCamera();
		let n = ++this.screenToken;
		try {
			let r = await navigator.mediaDevices.getDisplayMedia({
				video: {
					width: { ideal: 1280 },
					height: { ideal: 720 }
				},
				audio: !1
			});
			if (n !== this.screenToken) {
				r.getTracks().forEach((e) => e.stop());
				return;
			}
			this.screenStream && this.screenStream.getTracks().forEach((e) => e.stop()), this.screenStream = r, this.isScreenShareActive = !0, this.callbacks.onStateChange?.();
			let i = this.screenStream.getVideoTracks()[0];
			i && (i.onended = () => {
				this.stopScreenShare();
			});
			let a = await t?.() ?? this.createHeadlessVideoElement("screen");
			if (n !== this.screenToken || (a.srcObject = this.screenStream, await a.play().catch(() => {}), n !== this.screenToken)) {
				this.stopScreenShare();
				return;
			}
			let o = document.createElement("canvas"), s = o.getContext("2d"), c = this.callbacks.intervalMs ?? 1e3, l = this.callbacks.jpegQuality ?? .7, u = this.callbacks.maxScreenDimension ?? 1280, d = !1;
			this.screenIntervalId = setInterval(async () => {
				if (!(d || n !== this.screenToken)) {
					d = !0;
					try {
						let r = await t?.() ?? a;
						if (n !== this.screenToken || !r || !r.videoWidth || !r.videoHeight) return;
						let i = r.videoWidth, c = r.videoHeight;
						(i > u || c > u) && (i > c ? (c = Math.round(c * u / i), i = u) : (i = Math.round(i * u / c), c = u)), o.width !== i && (o.width = i), o.height !== c && (o.height = c), s?.drawImage(r, 0, 0, i, c);
						let d = await m(o, l, this.callbacks.getMaxFrameBytes?.());
						if (n !== this.screenToken) return;
						d && e(d);
					} finally {
						d = !1;
					}
				}
			}, c);
		} catch (e) {
			this.stopScreenShare(), this.callbacks.onError?.("screen", e);
		}
	}
	stopScreenShare() {
		this.screenToken++, this.screenIntervalId &&= (clearInterval(this.screenIntervalId), null), this.screenInternalVideo &&= (this.screenInternalVideo.srcObject = null, null), this.screenStream &&= (this.screenStream.getTracks().forEach((e) => {
			e.onended = null, e.stop();
		}), null), this.isScreenShareActive && (this.isScreenShareActive = !1, this.callbacks.onStateChange?.());
	}
	createHeadlessVideoElement(e) {
		let t = document.createElement("video");
		return t.muted = !0, t.playsInline = !0, e === "camera" ? this.cameraInternalVideo = t : this.screenInternalVideo = t, t;
	}
}, g = {
	width: 704,
	height: 1280
}, _ = {
	width: 1280,
	height: 704
};
function v(e, t) {
	return e > t ? _ : g;
}
function y(e, t) {
	return new Promise((n, r) => {
		let i = typeof Blob < "u" && e instanceof Blob ? URL.createObjectURL(e) : null, a = new Image();
		a.onload = () => n({
			img: a,
			objectUrl: i
		}), a.onerror = () => {
			i && URL.revokeObjectURL(i), r(Error(t));
		}, a.src = i ?? e;
	});
}
async function b(e, t, n, r = .9) {
	let { img: i, objectUrl: a } = await y(e, "Failed to load avatar image");
	try {
		let e = t && n ? {
			width: t,
			height: n
		} : v(i.width, i.height), a = document.createElement("canvas");
		a.width = e.width, a.height = e.height;
		let o = a.getContext("2d");
		if (!o) throw Error("Failed to get 2D canvas context");
		let s = i.width / i.height, c = e.width / e.height, l = i.width, u = i.height, d = 0, f = 0;
		s > c ? (l = i.height * c, d = (i.width - l) / 2) : (u = i.width / c, f = (i.height - u) / 2), o.drawImage(i, d, f, l, u, 0, 0, e.width, e.height);
		let p = await m(a, r);
		return p === null ? a.toDataURL("image/jpeg", r) : `data:image/jpeg;base64,${p}`;
	} finally {
		a && URL.revokeObjectURL(a);
	}
}
var ee = b;
async function te(e, t = 1024, n = .85) {
	let { img: r, objectUrl: i } = await y(e, "Failed to load image for resize");
	try {
		let i = r.width, a = r.height;
		if (i <= t && a <= t && typeof e == "string") return e;
		(i > t || a > t) && (i > a ? (a = Math.round(a * t / i), i = t) : (i = Math.round(i * t / a), a = t));
		let o = document.createElement("canvas");
		o.width = i, o.height = a;
		let s = o.getContext("2d");
		if (!s) throw Error("Failed to get 2D canvas context");
		s.drawImage(r, 0, 0, i, a);
		let c = await m(o, n);
		return c === null ? o.toDataURL("image/jpeg", n) : `data:image/jpeg;base64,${c}`;
	} finally {
		i && URL.revokeObjectURL(i);
	}
}
// ts/chime-synth.ts
var ne = {
	soft: {
		cutoffHz: 780,
		peakGain: .032,
		durationSec: .85,
		includeUpperFourth: !0
	},
	subtle: {
		cutoffHz: 620,
		peakGain: .014,
		durationSec: .55,
		includeUpperFourth: !1
	}
};
function re(e, t = "soft") {
	let n = (e ?? "").trim().toLowerCase();
	return n === "soft" || n === "subtle" || n === "off" ? n : t;
}
var ie = class {
	constructor(e = "soft") {
		this.mode = e;
	}
	setMode(e) {
		this.mode = e;
	}
	cycleMode() {
		let e = [
			"soft",
			"subtle",
			"off"
		], t = e.indexOf(this.mode);
		return this.mode = e[(t + 1) % e.length], this.mode;
	}
	playAmbientCue(e) {
		if (this.mode === "off") return 0;
		let t = ne[this.mode], n = e.currentTime, r = e.createBiquadFilter();
		r.type = "lowpass", r.frequency.setValueAtTime(t.cutoffHz, n), r.Q.setValueAtTime(.7, n);
		let i = e.createGain();
		i.gain.setValueAtTime(1e-4, n), i.gain.exponentialRampToValueAtTime(t.peakGain, n + .06), i.gain.exponentialRampToValueAtTime(1e-4, n + t.durationSec);
		let a = e.createOscillator();
		a.type = "sine", a.frequency.setValueAtTime(392, n), a.connect(r);
		let o = null;
		if (t.includeUpperFourth) {
			o = e.createOscillator();
			let t = e.createGain();
			o.type = "sine", o.frequency.setValueAtTime(523.25, n), t.gain.setValueAtTime(.45, n), o.connect(t), t.connect(r);
		}
		return r.connect(i), i.connect(e.destination), a.start(n), a.stop(n + t.durationSec + .05), o && (o.start(n + .03), o.stop(n + t.durationSec + .05)), t.durationSec;
	}
	playTurnTone(e) {
		if (this.mode === "off") return 0;
		let t = e.currentTime, n = e.createOscillator(), r = e.createBiquadFilter(), i = e.createGain();
		n.type = "sine", n.frequency.setValueAtTime(392, t), r.type = "lowpass", r.frequency.setValueAtTime(680, t);
		let a = this.mode === "subtle" ? .01 : .02;
		return i.gain.setValueAtTime(1e-4, t), i.gain.exponentialRampToValueAtTime(a, t + .05), i.gain.exponentialRampToValueAtTime(1e-4, t + .4), n.connect(r), r.connect(i), i.connect(e.destination), n.start(t), n.stop(t + .45), .4;
	}
}, ae = 220, oe = 180, se = .045, x = .14, S = .05, ce = 2e3, C = "ga_debug_fmp4", le = class {
	constructor(e = {}) {
		this.hasReceivedVideo = !1, this.configuredCodec = "avc1.42C020, mp4a.40.2", this.videoEl = null, this.mediaSource = null, this.sourceBuffer = null, this.bufferQueue = [], this.objectUrl = null, this.pendingTrimFuture = !1, this.pendingCodec = null, this.preRollTimer = null, this.preRollHoldActive = !1, this.preRollBypassed = !1, this.turnEnded = !1, this.isWaitingForData = !1, this.playInFlight = !1, this.autoplayWarningSurfaced = !1, this.playbackBlocked = !1, this.fatalError = !1, this.playing = !1, this.chunksAppended = 0, this.waitingCount = 0, this.stalledCount = 0, this.seekingCount = 0, this.gapJumpCount = 0, this.preRollHoldCount = 0, this.lastChunkAtMs = null, this.lastInterArrivalMs = 0, this.maxInterArrivalMs = 0, this.maxQueueDepth = 0, this.debugTelemetryEnabled = !1, this.handleSourceOpen = () => {
			this.initSourceBuffer();
		}, this.handleSourceError = (e) => {
			console.error("MediaSource error:", e), this.reportError("Avatar MediaSource encountered an error.", e);
		}, this.handleSourceBufferUpdateEnd = () => {
			this.onSourceBufferUpdateEnd();
		}, this.handleSourceBufferError = (e) => {
			console.error("SourceBuffer error:", e), this.reportError("Avatar video SourceBuffer encountered an error.", e);
		}, this.handleVideoError = () => {
			this.videoEl?.error && (console.error("HTMLVideoElement error:", this.videoEl.error), this.reportError(`Avatar video playback failed (code ${this.videoEl.error.code}).`, this.videoEl.error));
		}, this.handleVideoWaiting = () => {
			this.waitingCount++, this.isWaitingForData = !0, this.emitTelemetry("waiting"), this.syncPlayheadAndPlayback();
		}, this.handleVideoStalled = () => {
			this.stalledCount++, this.emitTelemetry("stalled"), this.syncPlayheadAndPlayback();
		}, this.handleVideoSeeking = () => {
			this.seekingCount++, this.emitTelemetry("seeking");
		}, this.handleVideoSeeked = () => {
			this.syncPlayheadAndPlayback();
		}, this.handleVideoPlaying = () => {
			this.isWaitingForData = !1, this.autoplayWarningSurfaced = !1, this.setPlaybackBlocked(!1), this.setPlaying(!0), this.emitTelemetry("playing");
		}, this.handleVideoPause = () => {
			this.setPlaying(!1);
		}, this.handleVideoTimeUpdate = () => {
			this.syncPlayheadAndPlayback();
		}, this.handleStorage = (e) => {
			this.callbacks.debugTelemetry || e.key !== C && e.key !== null || (this.debugTelemetryEnabled = e.key === C ? e.newValue === "1" : this.readDebugTelemetryEnabled());
		}, this.callbacks = e, this.preRollMs = Math.max(0, e.preRollMs ?? ae), this.maxPreRollWaitMs = Math.max(20, e.maxPreRollWaitMs ?? oe), this.debugTelemetryEnabled = this.readDebugTelemetryEnabled();
	}
	get isAttached() {
		return this.videoEl !== null;
	}
	get isPlaying() {
		return this.playing;
	}
	get isPlaybackBlocked() {
		return this.playbackBlocked;
	}
	get hasFatalError() {
		return this.fatalError;
	}
	async resumePlayback() {
		if (!this.videoEl) return !1;
		try {
			return await this.videoEl.play(), this.setPlaybackBlocked(!1), this.setPlaying(!0), !0;
		} catch (e) {
			return this.setPlaybackBlocked(!0, e), !1;
		}
	}
	recover() {
		let e = this.videoEl;
		return e ? (this.fatalError = !1, this.attach(e), !0) : !1;
	}
	attach(e) {
		let t = this.videoEl === null && this.bufferQueue.length > 0 ? this.bufferQueue.slice() : [], n = t.length > 0 && this.hasReceivedVideo;
		this.destroy(), this.bufferQueue = t, this.hasReceivedVideo = n, this.resetTelemetry(), this.debugTelemetryEnabled = this.readDebugTelemetryEnabled(), typeof window < "u" && window.addEventListener("storage", this.handleStorage), this.videoEl = e, this.videoEl.autoplay = !1, this.videoEl.addEventListener("error", this.handleVideoError), this.videoEl.addEventListener("waiting", this.handleVideoWaiting), this.videoEl.addEventListener("stalled", this.handleVideoStalled), this.videoEl.addEventListener("seeking", this.handleVideoSeeking), this.videoEl.addEventListener("seeked", this.handleVideoSeeked), this.videoEl.addEventListener("playing", this.handleVideoPlaying), this.videoEl.addEventListener("pause", this.handleVideoPause), this.videoEl.addEventListener("ended", this.handleVideoPause), this.videoEl.addEventListener("timeupdate", this.handleVideoTimeUpdate), typeof MediaSource > "u" ? this.reportError("Avatar video playback is unavailable: MediaSource Extensions (MSE) are not supported in this browser.") : (this.mediaSource = new MediaSource(), this.mediaSource.addEventListener("sourceopen", this.handleSourceOpen), this.mediaSource.addEventListener("error", this.handleSourceError), this.objectUrl = URL.createObjectURL(this.mediaSource), this.videoEl.src = this.objectUrl);
	}
	setCodec(e) {
		e && (e !== this.configuredCodec || this.pendingCodec !== null) && (this.sourceBuffer && typeof this.sourceBuffer.changeType == "function" ? this.sourceBuffer.updating ? this.pendingCodec = e : this.applyCodecChange(e) : (this.configuredCodec = e, this.pendingCodec = null));
	}
	applyCodecChange(e) {
		if (!this.sourceBuffer) {
			this.configuredCodec = e;
			return;
		}
		let t = `video/mp4; codecs="${e}"`;
		if (!MediaSource.isTypeSupported(t)) this.reportWarning(`Unsupported avatar video codec change (${e}); keeping ${this.configuredCodec}.`);
		else try {
			this.sourceBuffer.changeType(t), this.configuredCodec = e, this.pendingCodec = null;
		} catch (t) {
			console.warn("SourceBuffer.changeType failed:", t), this.sourceBuffer.updating ? this.pendingCodec = e : this.reportWarning(`Failed to switch avatar video codec to ${e}.`);
		}
	}
	appendChunk(e) {
		this.turnEnded && (this.turnEnded = !1, this.preRollBypassed = !1, this.lastChunkAtMs = null);
		let t = performance.now();
		if (this.lastChunkAtMs !== null) {
			let e = Math.max(0, t - this.lastChunkAtMs);
			e <= ce ? (this.lastInterArrivalMs = Math.round(e * 10) / 10, this.lastInterArrivalMs > this.maxInterArrivalMs && (this.maxInterArrivalMs = this.lastInterArrivalMs)) : this.preRollBypassed = !1;
		}
		this.lastChunkAtMs = t, this.chunksAppended++, this.bufferQueue.push(e), this.bufferQueue.length > this.maxQueueDepth && (this.maxQueueDepth = this.bufferQueue.length), this.hasReceivedVideo || (this.hasReceivedVideo = !0, this.callbacks.onFirstChunk?.()), this.emitTelemetry("chunk"), this.processBufferQueue();
	}
	notifyTurnComplete() {
		this.turnEnded = !0, this.lastChunkAtMs = null, this.preRollBypassed = !0, this.preRollHoldActive ? (this.clearPreRollTimer(), this.preRollHoldActive = !1, this.emitTelemetry("preroll_release")) : this.clearPreRollTimer(), this.syncPlayheadAndPlayback();
	}
	flushAndAbort() {
		if (this.bufferQueue = [], this.pendingTrimFuture = !1, this.clearPreRollTimer(), this.preRollHoldActive = !1, this.preRollBypassed = !1, this.turnEnded = !1, this.lastChunkAtMs = null, this.isWaitingForData = !1, this.videoEl && !this.videoEl.paused && this.videoEl.pause(), this.sourceBuffer) {
			if (this.sourceBuffer.updating) try {
				this.sourceBuffer.abort();
			} catch (e) {
				console.error("Failed to abort SourceBuffer", e);
			}
			this.sourceBuffer.updating ? this.pendingTrimFuture = !0 : this.trimFutureBufferedMedia();
		}
		this.emitTelemetry("flush");
	}
	getTelemetry() {
		let e = this.sourceBuffer?.buffered ?? null, t = this.videoEl?.currentTime ?? 0, n = e ? this.computeBufferedAheadAt(e, t) : 0;
		return {
			chunksAppended: this.chunksAppended,
			waitingCount: this.waitingCount,
			stalledCount: this.stalledCount,
			seekingCount: this.seekingCount,
			gapJumpCount: this.gapJumpCount,
			preRollHoldCount: this.preRollHoldCount,
			lastInterArrivalMs: this.lastInterArrivalMs,
			maxInterArrivalMs: this.maxInterArrivalMs,
			queueDepth: this.bufferQueue.length,
			maxQueueDepth: this.maxQueueDepth,
			bufferedAheadMs: Math.round(n * 1e3),
			bufferedRanges: e ? e.length : 0
		};
	}
	resetTelemetry() {
		this.chunksAppended = 0, this.waitingCount = 0, this.stalledCount = 0, this.seekingCount = 0, this.gapJumpCount = 0, this.preRollHoldCount = 0, this.lastChunkAtMs = null, this.lastInterArrivalMs = 0, this.maxInterArrivalMs = 0, this.maxQueueDepth = 0;
	}
	destroy() {
		this.bufferQueue = [], this.pendingTrimFuture = !1, this.pendingCodec = null, this.clearPreRollTimer(), this.preRollHoldActive = !1, this.preRollBypassed = !1, this.turnEnded = !1, this.lastChunkAtMs = null, this.isWaitingForData = !1, this.playInFlight = !1, this.autoplayWarningSurfaced = !1, this.setPlaybackBlocked(!1), this.setPlaying(!1), this.fatalError = !1, typeof window < "u" && window.removeEventListener("storage", this.handleStorage), this.sourceBuffer &&= (this.sourceBuffer.removeEventListener("updateend", this.handleSourceBufferUpdateEnd), this.sourceBuffer.removeEventListener("error", this.handleSourceBufferError), null), this.mediaSource &&= (this.mediaSource.removeEventListener("sourceopen", this.handleSourceOpen), this.mediaSource.removeEventListener("error", this.handleSourceError), null), this.videoEl &&= (this.videoEl.removeEventListener("error", this.handleVideoError), this.videoEl.removeEventListener("waiting", this.handleVideoWaiting), this.videoEl.removeEventListener("stalled", this.handleVideoStalled), this.videoEl.removeEventListener("seeking", this.handleVideoSeeking), this.videoEl.removeEventListener("seeked", this.handleVideoSeeked), this.videoEl.removeEventListener("playing", this.handleVideoPlaying), this.videoEl.removeEventListener("pause", this.handleVideoPause), this.videoEl.removeEventListener("ended", this.handleVideoPause), this.videoEl.removeEventListener("timeupdate", this.handleVideoTimeUpdate), this.videoEl.removeAttribute("src"), this.videoEl.load(), null), this.objectUrl &&= (URL.revokeObjectURL(this.objectUrl), null);
	}
	clearPreRollTimer() {
		this.preRollTimer !== null && (clearTimeout(this.preRollTimer), this.preRollTimer = null);
	}
	armPreRollTimer() {
		this.preRollTimer === null && (this.preRollHoldActive || (this.preRollHoldActive = !0, this.preRollHoldCount++), this.preRollTimer = setTimeout(() => {
			this.preRollTimer = null, this.preRollHoldActive = !1, this.preRollBypassed = !0, this.emitTelemetry("preroll_release"), this.syncPlayheadAndPlayback();
		}, this.maxPreRollWaitMs));
	}
	safePlay() {
		if (!this.videoEl || !this.videoEl.paused || this.playInFlight) return;
		let e = this.videoEl;
		this.playInFlight = !0, e.play().then(() => {
			this.videoEl === e && this.setPlaybackBlocked(!1);
		}).catch((t) => {
			if (this.videoEl === e && (console.warn("Autoplay wait:", t), this.setPlaybackBlocked(!0, t), !this.autoplayWarningSurfaced)) {
				this.autoplayWarningSurfaced = !0;
				let e = t instanceof DOMException && t.name === "NotAllowedError";
				this.reportWarning(e ? "Browser blocked avatar video autoplay — interact with the page or unmute to start playback." : "Avatar video playback could not start automatically.");
			}
		}).finally(() => {
			this.playInFlight = !1;
		});
	}
	setPlaybackBlocked(e, t) {
		this.playbackBlocked !== e && (this.playbackBlocked = e, this.callbacks.onPlaybackBlocked?.(e, t));
	}
	setPlaying(e) {
		this.playing !== e && (this.playing = e, this.callbacks.onPlayingChange?.(e));
	}
	reportWarning(e) {
		this.callbacks.onWarning?.(e);
	}
	reportError(e, t) {
		this.fatalError = !0, this.setPlaying(!1), this.callbacks.onError?.(t ?? Error(e), e), this.callbacks.onWarning?.(e);
	}
	readDebugTelemetryEnabled() {
		if (this.callbacks.debugTelemetry) return !0;
		try {
			return typeof localStorage < "u" && localStorage.getItem(C) === "1";
		} catch {
			return !1;
		}
	}
	emitTelemetry(e) {
		let t = this.debugTelemetryEnabled;
		if (!this.callbacks.onTelemetry && !t) return;
		let n = this.getTelemetry();
		this.callbacks.onTelemetry?.(n, e), t && console.debug(`[Fmp4Player] ${e}`, n);
	}
	computeContiguousAheadFromRange(e, t, n) {
		if (t < 0 || t >= e.length) return 0;
		let r = Math.max(n, e.start(t)), i = e.end(t);
		for (let n = t + 1; n < e.length && e.start(n) - i <= S; n++) i = e.end(n);
		return Math.max(0, i - r);
	}
	computeBufferedAheadAt(e, t) {
		for (let n = 0; n < e.length; n++) {
			let r = e.start(n), i = e.end(n);
			if (t >= r - S && t <= i) return this.computeContiguousAheadFromRange(e, n, t);
		}
		return 0;
	}
	trimFutureBufferedMedia() {
		if (this.sourceBuffer && !this.sourceBuffer.updating && this.mediaSource && this.mediaSource.readyState === "open") try {
			let e = this.sourceBuffer.buffered;
			if (e.length === 0) return;
			let t = this.videoEl ? this.videoEl.currentTime : 0;
			e.end(e.length - 1) > t + .05 && this.sourceBuffer.remove(Math.max(0, t), 1e400);
		} catch (e) {
			console.warn("Failed to trim future SourceBuffer range:", e);
		}
	}
	evictOldBufferedMedia() {
		if (!this.sourceBuffer || this.sourceBuffer.updating || !this.mediaSource || this.mediaSource.readyState !== "open") return !1;
		try {
			let e = this.sourceBuffer.buffered;
			if (e.length === 0) return !1;
			let t = e.start(0), n = this.videoEl ? this.videoEl.currentTime : 0, r = n - .5;
			if (r <= t) return !1;
			let i = Math.min(r, Math.max(t + 1, n - 5), e.end(e.length - 1));
			if (i > t) return this.sourceBuffer.remove(t, i), !0;
		} catch (e) {
			console.warn("Failed to evict old SourceBuffer range:", e);
		}
		return !1;
	}
	initSourceBuffer() {
		if (!this.mediaSource || this.mediaSource.readyState !== "open" || this.sourceBuffer) return;
		let e = `video/mp4; codecs="${this.configuredCodec}"`, t = "video/mp4; codecs=\"avc1.42E01E, mp4a.40.2\"", n = e;
		if (MediaSource.isTypeSupported(n) || (console.warn(`MIME type ${n} not supported, falling back to ${t}`), n = t), MediaSource.isTypeSupported(n)) try {
			this.sourceBuffer = this.mediaSource.addSourceBuffer(n);
		} catch (e) {
			console.error("Failed to create SourceBuffer with target codec", e);
			try {
				this.sourceBuffer = this.mediaSource.addSourceBuffer("video/mp4");
			} catch (e) {
				console.error("All SourceBuffer attempts failed", e), this.reportError(`Failed to initialize fMP4 avatar video buffer (${this.configuredCodec}).`, e);
			}
		}
		else console.error("Browser does not support fMP4 video playback"), this.reportError(`Browser does not support fMP4 avatar video codec (${this.configuredCodec}).`);
		this.sourceBuffer && (this.sourceBuffer.addEventListener("updateend", this.handleSourceBufferUpdateEnd), this.sourceBuffer.addEventListener("error", this.handleSourceBufferError), this.processBufferQueue());
	}
	onSourceBufferUpdateEnd() {
		if (!(this.pendingTrimFuture && (this.pendingTrimFuture = !1, this.trimFutureBufferedMedia(), this.sourceBuffer?.updating))) {
			if (this.pendingCodec && this.sourceBuffer && !this.sourceBuffer.updating) {
				let e = this.pendingCodec;
				if (this.pendingCodec = null, this.applyCodecChange(e), this.sourceBuffer.updating) return;
			}
			this.processBufferQueue(), this.emitTelemetry("updateend"), this.syncPlayheadAndPlayback();
		}
	}
	syncPlayheadAndPlayback() {
		if (!this.sourceBuffer || !this.videoEl || this.sourceBuffer.buffered.length === 0 || this.videoEl.seeking) return;
		let e = this.sourceBuffer.buffered, t = this.videoEl.currentTime, n = this.videoEl.paused, r = this.preRollMs / 1e3, i = -1, a = -1;
		for (let r = 0; r < e.length; r++) {
			let o = e.start(r), s = e.end(r);
			if (t < o - S) {
				a = r;
				break;
			}
			if (t <= s + se) {
				!(s - t <= .02 || !n && s - t <= x && (this.isWaitingForData || this.videoEl.readyState < HTMLMediaElement.HAVE_FUTURE_DATA)) && s - t > .005 ? i = r : r + 1 < e.length && (a = r + 1);
				break;
			}
		}
		if (i !== -1) {
			let a = this.computeContiguousAheadFromRange(e, i, t);
			n ? a >= r || this.preRollBypassed || r <= 0 ? (this.clearPreRollTimer(), this.preRollHoldActive = !1, this.turnEnded || (this.preRollBypassed = !1), this.safePlay()) : this.armPreRollTimer() : (this.clearPreRollTimer(), this.preRollHoldActive = !1, this.turnEnded && this.isWaitingForData && this.videoEl.readyState <= HTMLMediaElement.HAVE_CURRENT_DATA && a > x && (this.isWaitingForData = !1, this.videoEl.currentTime = t));
		} else if (a !== -1) {
			let n = e.start(a);
			if (this.computeContiguousAheadFromRange(e, a, n) < r && !this.preRollBypassed && r > 0) {
				this.armPreRollTimer();
				return;
			}
			this.clearPreRollTimer(), this.preRollHoldActive = !1, this.turnEnded || (this.preRollBypassed = !1), Math.abs(t - n) > .01 && (this.videoEl.currentTime = n, this.gapJumpCount++, this.isWaitingForData = !1, this.emitTelemetry("gap_jump")), this.videoEl.paused && this.safePlay();
		} else this.turnEnded || (this.preRollBypassed = !1);
	}
	processBufferQueue() {
		if (this.sourceBuffer && !this.sourceBuffer.updating && this.bufferQueue.length > 0) {
			let e = this.bufferQueue.shift();
			try {
				this.sourceBuffer.appendBuffer(e);
			} catch (t) {
				t instanceof DOMException && t.name === "QuotaExceededError" ? (this.bufferQueue.unshift(e), this.evictOldBufferedMedia() || (this.bufferQueue.shift(), this.reportWarning("Avatar video buffer quota exceeded; dropped an incoming video fragment."))) : (console.error("Error appending video buffer:", t), this.reportError("Failed to append avatar video fragment.", t));
			}
		}
	}
}, ue = /[\p{L}\p{N}]-$/u, de = /^[ \t]+[\p{L}\p{N}]/u;
function w(e, t) {
	return e ? t ? ue.test(e) && de.test(t) ? e + t.replace(/^[ \t]+/, "") : e + t : e : t;
}
function et(e) {
	let t = typeof e.name == "string" ? e.name : "tool", n = typeof e.id == "string" ? e.id : void 0, r = e.args && typeof e.args == "object" ? e.args : {}, i = e.result && typeof e.result == "object" && !Array.isArray(e.result) ? e.result : void 0, a = typeof r.title == "string" && r.title.trim() ? r.title.trim() : t, o = typeof r.summary == "string" && r.summary.trim() ? r.summary.trim() : JSON.stringify(r), s = typeof r.category == "string" && r.category.trim() ? r.category.trim() : void 0, c = Array.isArray(r.items) ? r.items.filter((e) => typeof e == "string" && e.trim() !== "").map((e) => e.trim()) : void 0;
	return {
		type: "tool",
		text: `${a}: ${o}`,
		toolCard: {
			id: n,
			name: t,
			title: a,
			summary: o,
			category: s,
			items: c,
			result: i
		}
	};
}
var T = class {
	constructor() {
		this.entries = [], this.activeStreams = /* @__PURE__ */ new Map();
	}
	reset() {
		return this.entries = [], this.activeStreams.clear(), this.entries;
	}
	startStreamTurn(e, t) {
		return e && (this.activeStreams.has(e) || this.activeStreams.set(e, {
			role: t,
			entryIndex: null
		})), this.entries;
	}
	appendStreamDelta(e, t, n = {}) {
		if (!e || !t) return this.entries;
		let r = this.activeStreams.get(e);
		r || (r = {
			role: n.role ?? "assistant",
			entryIndex: null
		}, this.activeStreams.set(e, r));
		let i = n.isInterim === !0, a = [...this.entries];
		if (r.entryIndex === null || r.entryIndex >= a.length || a[r.entryIndex].streamId !== e) {
			let n = {
				type: r.role,
				text: i ? "" : t,
				isPartial: !0,
				streamId: e,
				...i ? { interimText: t } : {}
			};
			r.entryIndex = a.length, a.push(n);
		} else {
			let n = a[r.entryIndex];
			if (i) a[r.entryIndex] = {
				...n,
				isPartial: !0,
				interimText: t
			};
			else {
				let i = {
					type: n.type,
					text: w(n.text, t),
					isPartial: !0,
					streamId: e
				};
				a[r.entryIndex] = i;
			}
		}
		return this.entries = a, this.entries;
	}
	stopStreamTurn(e) {
		let t = this.activeStreams.get(e);
		if (!t) return this.entries;
		if (this.activeStreams.delete(e), t.entryIndex !== null && t.entryIndex < this.entries.length && this.entries[t.entryIndex].streamId === e) {
			let n = this.entries[t.entryIndex], r = [...this.entries];
			r[t.entryIndex] = {
				type: n.type,
				text: n.text,
				isPartial: !1,
				streamId: e
			}, this.entries = r;
		}
		return this.entries;
	}
	addUserText(e) {
		return this.entries = [...this.entries, {
			type: "user",
			text: e
		}], this.entries;
	}
	appendTurn(e, t, n, r) {
		let i = this.entries.length - 1;
		if (i >= 0 && this.entries[i].type === e && this.entries[i].isPartial) {
			let a = [...this.entries];
			a[i] = {
				type: e,
				text: r ? a[i].text + t : t,
				isPartial: !n
			}, this.entries = a;
		} else this.entries = [...this.entries, {
			type: e,
			text: t,
			isPartial: !n
		}];
		return this.entries;
	}
	addToolCall(e) {
		return this.entries = [...this.entries, et(e)], this.entries;
	}
	setToolCallResult(e, t) {
		return e && (this.entries = this.entries.map((n) => n.type === "tool" && n.toolCard?.id === e ? {
			...n,
			toolCard: {
				...n.toolCard,
				result: t
			}
		} : n)), this.entries;
	}
	cancelToolCalls(e) {
		let t = new Set(e);
		return this.entries = this.entries.map((e) => e.type === "tool" && e.toolCard?.id && t.has(e.toolCard.id) ? {
			...e,
			toolCard: {
				...e.toolCard,
				cancelled: !0
			}
		} : e), this.entries;
	}
	markToolCallsCancelled(e) {
		return this.cancelToolCalls(e);
	}
	markInterrupted() {
		if (this.entries.length === 0) return !1;
		let e = this.entries[this.entries.length - 1];
		if (e.type !== "assistant" || !e.isPartial) return !1;
		let t = [...this.entries];
		return t[t.length - 1] = {
			type: "assistant",
			text: e.text + " —",
			isPartial: !1
		}, this.entries = t, !0;
	}
	interruptPartialAssistantTurn() {
		return this.markInterrupted();
	}
	sealActiveTurns() {
		let e = !1, t = this.entries.map((t) => t.isPartial ? (e = !0, {
			...t,
			isPartial: !1
		}) : t);
		return e && (this.entries = t), e;
	}
	finalizeAssistantTurn() {
		return this.sealActiveTurns();
	}
};
// ts/live-socket.ts
function tt(e, t, n) {
	let r = t?.trim() || "";
	return n.limitReachedAlreadySurfaced || r === "Session limit reached" ? n.limitReachedAlreadySurfaced ? null : {
		kind: "limit",
		message: "10-minute session limit reached."
	} : e === 1007 ? {
		kind: "invalid_config",
		message: r || "Invalid session configuration."
	} : e === 1009 ? {
		kind: "too_large",
		message: r || "Message too large — session disconnected."
	} : !n.isTerminating && (e !== 1e3 || n.hadErrorEvent) ? {
		kind: "abnormal",
		message: r ? `Session closed: ${r}` : "Connection to Gemini Live failed or was lost."
	} : null;
}
function nt(e) {
	let t = atob(e), n = new Uint8Array(t.length);
	for (let e = 0; e < t.length; e++) n[e] = t.charCodeAt(e);
	return n.buffer;
}
var E = class {
	constructor() {
		this.status = "Idle", this.isTerminating = !1, this.sessionMode = "", this.sessionModel = "", this.sessionLocation = "", this.interactionStatus = "", this.resumptionHandle = "", this.resumable = !1, this.lastCloseCode = 0, this.lastCloseReason = "", this.transcriptAssembler = new T(), this.ws = null, this.options = null, this.terminateTimeoutId = null, this.hasNotifiedDisconnect = !1, this.limitReached = !1, this.hadErrorEvent = !1, this.upstreamReady = !1;
	}
	get isConnected() {
		return this.ws !== null && this.ws.readyState === WebSocket.OPEN;
	}
	get transcript() {
		return this.transcriptAssembler.entries;
	}
	connect(e) {
		this.cleanup(), this.options = e, this.status = "Connecting...", this.transcriptAssembler.reset(), this.isTerminating = !1, this.sessionMode = "", this.sessionModel = "", this.sessionLocation = "", this.interactionStatus = "", this.resumptionHandle = "", this.resumable = !1, this.lastCloseCode = 0, this.lastCloseReason = "", this.hasNotifiedDisconnect = !1, this.limitReached = !1, this.hadErrorEvent = !1, this.upstreamReady = e.gateRealtimeMediaOnReady === !1, this.options.onStateChange?.();
		let t = e.url ?? this.resolveEndpointUrl(e.endpoint), n = new WebSocket(t);
		n.binaryType = "arraybuffer", this.ws = n, n.onopen = () => {
			this.ws === n && (this.status = "Connected", this.options?.onStateChange?.(), e.initialPayload !== void 0 && e.initialPayload !== null && n.send(JSON.stringify(e.initialPayload)));
		}, n.onmessage = (t) => {
			if (this.ws === n) {
				if (this.upstreamReady = !0, t.data instanceof ArrayBuffer) e.onBinaryFrame?.(t.data);
				else try {
					let e = JSON.parse(t.data);
					this.handleJsonMessage(e);
				} catch (e) {
					console.error("Error parsing WebSocket message JSON", e);
				}
			}
		}, n.onerror = (e) => {
			this.ws === n && (console.error("WebSocket Error:", e), this.hadErrorEvent = !0, this.status = "Error connecting", this.options?.onStateChange?.());
		}, n.onclose = (e) => {
			if (this.ws !== n) return;
			this.lastCloseCode = e.code, this.lastCloseReason = e.reason ?? "", this.status = "Disconnected";
			let t = tt(e.code, e.reason, {
				limitReachedAlreadySurfaced: this.limitReached,
				isTerminating: this.isTerminating,
				hadErrorEvent: this.hadErrorEvent
			});
			this.cleanup(), t && this.options?.onWarning?.(t.message), this.options?.onStateChange?.(), this.notifyDisconnect();
		};
	}
	sendPayload(e) {
		this.ws && this.ws.readyState === WebSocket.OPEN && this.ws.send(JSON.stringify(e));
	}
	sendAudioChunk(e) {
		this.upstreamReady && this.sendPayload({
			type: "audio",
			mimeType: "audio/pcm;rate=16000",
			data: e
		});
	}
	sendAudioStreamEnd() {
		return !this.upstreamReady || this.isTerminating || !this.isConnected ? !1 : (this.sendPayload({ type: "audio_stream_end" }), !0);
	}
	sendVideoFrame(e, t = "image/jpeg") {
		this.upstreamReady && this.sendPayload({
			type: "video",
			mimeType: t,
			data: e
		});
	}
	sendText(e) {
		let t = e.trim();
		return !t || !this.ws || this.ws.readyState !== WebSocket.OPEN ? !1 : (this.sendPayload({
			type: "text",
			data: t
		}), this.transcriptAssembler.addUserText(t), this.options?.onStateChange?.(), !0);
	}
	sendToolResult(e, t, n, r) {
		this.sendPayload({
			type: "tool_result",
			id: e,
			name: t,
			result: n,
			...r?.imageDataUrl ? { image: r.imageDataUrl } : {},
			...r?.execMs === void 0 ? {} : { execMs: r.execMs },
			...r?.scheduling === void 0 ? {} : { scheduling: r.scheduling },
			...r?.willContinue === void 0 ? {} : { willContinue: r.willContinue }
		});
	}
	sendContextUpdate(e) {
		return !this.ws || this.ws.readyState !== WebSocket.OPEN || e.systemInstruction === void 0 && e.tools === void 0 ? !1 : (this.sendPayload({
			type: "context_update",
			...e.systemInstruction === void 0 ? {} : { systemInstruction: e.systemInstruction },
			...e.tools === void 0 ? {} : { tools: e.tools }
		}), !0);
	}
	terminate() {
		if (this.isTerminating) return;
		this.isTerminating = !0, this.status = "Disconnecting...", this.options?.onStateChange?.(), this.options?.onBeforeTerminate?.();
		let e = this.options?.terminateTimeoutMs ?? 15e3;
		this.ws && this.ws.readyState === WebSocket.OPEN ? (this.ws.send(JSON.stringify({
			type: "control",
			action: "terminate"
		})), this.terminateTimeoutId = setTimeout(() => {
			this.terminateTimeoutId = null, this.status = "Disconnected", this.cleanup(), this.options?.onStateChange?.(), this.notifyDisconnect();
		}, e)) : (this.status = "Disconnected", this.cleanup(), this.options?.onStateChange?.(), this.notifyDisconnect());
	}
	requestGracefulTermination() {
		this.terminate();
	}
	disconnect() {
		this.status = "Disconnected", this.cleanup(), this.options?.onStateChange?.(), this.notifyDisconnect();
	}
	cleanup() {
		if (this.terminateTimeoutId !== null && (clearTimeout(this.terminateTimeoutId), this.terminateTimeoutId = null), this.isTerminating = !1, this.upstreamReady = !1, this.options?.onBeforeTerminate?.(), this.ws) {
			let e = this.ws;
			this.ws = null, (e.readyState === WebSocket.OPEN || e.readyState === WebSocket.CONNECTING) && e.close();
		}
	}
	resolveEndpointUrl(e = "/ws") {
		let t = e.trim() || "/ws";
		if (/^wss?:\/\//i.test(t)) return t;
		if (/^https?:\/\//i.test(t)) return t.replace(/^http/i, "ws");
		let n = t.startsWith("/") ? t : `/${t}`;
		return `${window.location.protocol === "https:" ? "wss:" : "ws:"}//${window.location.host}${n}`;
	}
	handleJsonMessage(e) {
		let t = e.type;
		if (t === "session_info") {
			if (typeof e.mode == "string" && e.mode && (this.sessionMode = e.mode), typeof e.model == "string" && e.model && (this.sessionModel = e.model), typeof e.location == "string" && e.location && (this.sessionLocation = e.location), Array.isArray(e.rejectedOverrides)) {
				let t = e.rejectedOverrides.filter((e) => typeof e == "string" && e.length > 0);
				t.length > 0 && this.options?.onWarning?.(`Ignored disallowed session overrides: ${t.join(", ")}`);
			}
			this.options?.onStateChange?.();
		} else if (t === "overrides_rejected" && Array.isArray(e.fields)) {
			let t = e.fields.filter((e) => typeof e == "string" && e.length > 0);
			t.length > 0 && this.options?.onWarning?.(`Ignored disallowed session overrides: ${t.join(", ")}`);
		} else if (t === "media_config" || t === "audio_config") this.options?.onMediaConfig?.(e);
		else if (t === "audio" && typeof e.data == "string") this.options?.onBinaryFrame?.(nt(e.data));
		else if (t === "transcript" || t === "output_transcript") {
			let n = e.finished === !0 || e.finished === "true" || t === "transcript", r = typeof e.text == "string" ? e.text : "";
			this.transcriptAssembler.appendTurn("assistant", r, n, !0), this.options?.onStateChange?.();
		} else if (t === "input_transcript") {
			let t = e.finished === !0 || e.finished === "true", n = typeof e.text == "string" ? e.text : "";
			this.transcriptAssembler.appendTurn("user", n, t, !1), this.options?.onStateChange?.();
		} else if (t === "tool_call" || t === "tool_execution") this.transcriptAssembler.addToolCall(e), this.options?.onToolCall?.(e), this.options?.onStateChange?.();
		else if (t === "tool_call_cancellation" && Array.isArray(e.ids)) {
			let t = e.ids.filter((e) => typeof e == "string");
			this.transcriptAssembler.cancelToolCalls(t), this.options?.onToolCallCancellation?.(t, e), this.options?.onStateChange?.();
		} else if (t === "interrupted") this.options?.onInterrupted?.(), this.transcriptAssembler.markInterrupted() && this.options?.onStateChange?.();
		else if (t === "turn_complete") this.transcriptAssembler.sealActiveTurns() && this.options?.onStateChange?.(), this.options?.onTurnComplete?.();
		else if (t === "thought") {
			let t = typeof e.text == "string" ? e.text : "";
			this.options?.onThought?.(t);
		} else if (t === "interaction_status" && typeof e.status == "string") this.interactionStatus = e.status, this.options?.onInteractionStatus?.(e.status), this.options?.onStateChange?.();
		else if (t === "generation_complete") this.options?.onGenerationComplete?.();
		else if (t === "session_resumption_update") {
			let t = {
				resumable: e.resumable === !0,
				...typeof e.newHandle == "string" && e.newHandle ? { newHandle: e.newHandle } : {},
				...typeof e.lastConsumedClientMessageIndex == "number" ? { lastConsumedClientMessageIndex: e.lastConsumedClientMessageIndex } : {}
			};
			this.resumable = t.resumable, t.newHandle !== void 0 && (this.resumptionHandle = t.newHandle), this.options?.onSessionResumptionUpdate?.(t), this.options?.onStateChange?.();
		} else if (t === "go_away") {
			let t = typeof e.timeLeftMs == "number" && Number.isFinite(e.timeLeftMs) ? e.timeLeftMs : 0;
			this.options?.onGoAway?.(t);
		} else if (t === "proactive_alert") this.options?.onProactiveAlert?.(e);
		else if (t === "tools_rejected" && Array.isArray(e.tools)) {
			let t = e.tools.filter((e) => typeof e == "string" && e.length > 0);
			t.length > 0 && (this.options?.onToolsRejected?.(t), this.options?.onWarning?.(`Rejected page tools: ${t.join(", ")}`));
		} else if (t === "tool_timing") {
			let t = {
				id: typeof e.id == "string" ? e.id : "",
				name: typeof e.name == "string" ? e.name : "",
				...typeof e.roundTripMs == "number" ? { roundTripMs: e.roundTripMs } : {},
				...typeof e.execMs == "number" ? { execMs: e.execMs } : {}
			};
			this.options?.onToolTiming ? this.options.onToolTiming(t, e) : this.options?.onCustomMessage?.(e);
		} else if (t === "sandbox_step") {
			let t = {
				jobId: typeof e.jobId == "string" ? e.jobId : "",
				kind: typeof e.kind == "string" ? e.kind : "sandbox",
				detail: typeof e.detail == "string" ? e.detail : "",
				...typeof e.interactionId == "string" && e.interactionId ? { interactionId: e.interactionId } : {},
				...typeof e.output == "string" && e.output ? { output: e.output } : {}
			};
			this.options?.onSandboxStep ? this.options.onSandboxStep(t, e) : this.options?.onCustomMessage?.(e);
		} else if (t === "sandbox_artifact") {
			let t = {
				id: typeof e.id == "string" ? e.id : "",
				jobId: typeof e.jobId == "string" ? e.jobId : "",
				path: typeof e.path == "string" ? e.path : "",
				mimeType: typeof e.mimeType == "string" ? e.mimeType : "",
				url: typeof e.url == "string" ? e.url : "",
				...typeof e.interactionId == "string" && e.interactionId ? { interactionId: e.interactionId } : {},
				...typeof e.environmentId == "string" && e.environmentId ? { environmentId: e.environmentId } : {}
			};
			this.options?.onSandboxArtifact ? this.options.onSandboxArtifact(t, e) : this.options?.onCustomMessage?.(e);
		} else if (t === "grounding_metadata") {
			let t = {
				...Array.isArray(e.webSearchQueries) ? { webSearchQueries: e.webSearchQueries.filter((e) => typeof e == "string") } : {},
				...Array.isArray(e.imageSearchQueries) ? { imageSearchQueries: e.imageSearchQueries.filter((e) => typeof e == "string") } : {},
				...Array.isArray(e.groundingChunks) ? { groundingChunks: e.groundingChunks.filter((e) => !!e && typeof e == "object" && !Array.isArray(e)) } : {},
				...e.searchEntryPoint && typeof e.searchEntryPoint == "object" && !Array.isArray(e.searchEntryPoint) ? { searchEntryPoint: e.searchEntryPoint } : {}
			};
			this.options?.onGroundingMetadata ? this.options.onGroundingMetadata(t, e) : this.options?.onCustomMessage?.(e);
		} else t === "pong" ? this.options?.onPong?.() : t === "status" && (e.error === "session_limit_reached" || e.message === "session_limit_reached") ? (this.limitReached = !0, this.status = "10m Session Limit Reached", this.options?.onWarning?.("10-minute session limit reached."), this.options?.onStateChange?.()) : this.options?.onCustomMessage?.(e);
	}
	notifyDisconnect() {
		this.hasNotifiedDisconnect || (this.hasNotifiedDisconnect = !0, this.options?.onDisconnected?.());
	}
}, rt = Object.freeze({
	transport: "websocket",
	fullDuplex: !1,
	supportsTextInput: !0,
	supportsAvatar: !0,
	supportsContextUpdate: !0,
	supportsVisualHud: !1
}), D = class {
	constructor(e = new E()) {
		this.kind = "websocket", this.client = e;
	}
	get capabilities() {
		return rt;
	}
	get status() {
		return this.client.status;
	}
	get isConnected() {
		return this.client.isConnected;
	}
	get isTerminating() {
		return this.client.isTerminating;
	}
	get sessionMode() {
		return this.client.sessionMode;
	}
	get sessionModel() {
		return this.client.sessionModel;
	}
	get sessionLocation() {
		return this.client.sessionLocation;
	}
	get interactionStatus() {
		return this.client.interactionStatus;
	}
	get resumptionHandle() {
		return this.client.resumptionHandle;
	}
	get resumable() {
		return this.client.resumable;
	}
	get transcript() {
		return this.client.transcript;
	}
	connect(e) {
		let t = e;
		this.client.connect(t);
	}
	sendPayload(e) {
		this.client.sendPayload(e);
	}
	sendAudioChunk(e) {
		this.client.sendAudioChunk(e);
	}
	sendAudioStreamEnd() {
		return this.client.sendAudioStreamEnd();
	}
	sendVideoFrame(e, t = "image/jpeg") {
		this.client.sendVideoFrame(e, t);
	}
	sendText(e) {
		return this.client.sendText(e);
	}
	sendToolResult(e, t, n, r) {
		this.client.sendToolResult(e, t, n, r);
	}
	sendContextUpdate(e) {
		return this.client.sendContextUpdate(e);
	}
	terminate() {
		this.client.terminate();
	}
	disconnect() {
		this.client.disconnect();
	}
	cleanup() {
		this.client.cleanup();
	}
};
// ts/media-devices.ts
async function O() {
	if (typeof navigator > "u" || !navigator.mediaDevices || typeof navigator.mediaDevices.enumerateDevices != "function") return {
		audioInputs: [],
		audioOutputs: [],
		videoInputs: []
	};
	let e = await navigator.mediaDevices.enumerateDevices();
	return {
		audioInputs: e.filter((e) => e.kind === "audioinput"),
		audioOutputs: e.filter((e) => e.kind === "audiooutput"),
		videoInputs: e.filter((e) => e.kind === "videoinput")
	};
}
function it(e) {
	if (typeof navigator > "u" || !navigator.mediaDevices || typeof navigator.mediaDevices.addEventListener != "function") return () => {};
	let t = () => {
		O().then((t) => e(t)).catch(() => {});
	};
	return navigator.mediaDevices.addEventListener("devicechange", t), () => {
		navigator.mediaDevices?.removeEventListener("devicechange", t);
	};
}
async function k(e, t) {
	return !e || typeof e.setSinkId != "function" ? !1 : (await e.setSinkId(t), !0);
}
// ts/rolling-captions.ts
function A(e) {
	return e === "user" ? "user" : "model";
}
var j = class {
	constructor(e = {}) {
		this.openStreams = /* @__PURE__ */ new Map(), this.lastBySpeaker = /* @__PURE__ */ new Map(), this.rowList = [], this.historyList = [], this.nextRowId = 1, this.maxRows = Math.max(1, e.maxRows ?? 3), this.silenceSplitMs = Math.max(0, e.silenceSplitMs ?? 900), this.maxWordsPerRow = Math.max(1, e.maxWordsPerRow ?? 13), this.now = e.now ?? (() => Date.now());
	}
	get rows() {
		return this.rowList.map((e) => ({ ...e }));
	}
	get history() {
		return this.historyList.map((e) => ({ ...e }));
	}
	reset() {
		this.openStreams.clear(), this.lastBySpeaker.clear(), this.rowList.length = 0, this.historyList.length = 0;
	}
	handleEvent(e) {
		let t = e?.event_type, n = e?.transcript_id;
		if (!t || !n) return this.rows;
		if (t === "output.transcript.start") this.openStreams.set(n, {
			source: A(e.source),
			parts: []
		});
		else if (t === "output.transcript.delta" && e.text) {
			let t = this.openStreams.get(n);
			t || (t = {
				source: A(e.source),
				parts: []
			}, this.openStreams.set(n, t)), e.transcription_type === "interim" ? this.setInterim(t.source, e.text) : (t.parts.push(e.text), this.appendFinal(t.source, e.text));
		} else if (t === "output.transcript.stop") {
			let e = this.openStreams.get(n);
			if (e) {
				let t = e.parts.reduce(w, "").trim();
				t && this.historyList.push({
					timestampMs: this.now(),
					source: e.source,
					text: t
				}), this.clearInterim(e.source), this.openStreams.delete(n);
			}
		}
		return this.rows;
	}
	appendFinal(e, t) {
		let n = this.now(), r = this.lastBySpeaker.get(e), i = r ? this.rowList.find((e) => e.id === r.rowId) : void 0, a = i ? i.text.trim().split(/\s+/).filter(Boolean).length : 0;
		if (i && r && n - r.timestampMs < this.silenceSplitMs && a < this.maxWordsPerRow) return i.text = w(i.text, t), i.interim = "", this.lastBySpeaker.set(e, {
			rowId: i.id,
			timestampMs: n
		}), i.id;
		i && (i.interim = "");
		let o = {
			id: this.nextRowId++,
			source: e,
			text: t.trimStart(),
			interim: ""
		};
		for (this.rowList.push(o); this.rowList.length > this.maxRows;) this.rowList.shift();
		return this.lastBySpeaker.set(e, {
			rowId: o.id,
			timestampMs: n
		}), o.id;
	}
	setInterim(e, t) {
		let n = this.now(), r = this.lastBySpeaker.get(e), i = r ? this.rowList.find((e) => e.id === r.rowId) : void 0;
		if (i) i.interim = t;
		else {
			let r = {
				id: this.nextRowId++,
				source: e,
				text: "",
				interim: t
			};
			for (this.rowList.push(r); this.rowList.length > this.maxRows;) this.rowList.shift();
			this.lastBySpeaker.set(e, {
				rowId: r.id,
				timestampMs: n
			});
		}
	}
	clearInterim(e) {
		let t = this.lastBySpeaker.get(e);
		if (!t) return;
		let n = this.rowList.findIndex((e) => e.id === t.rowId);
		if (n === -1) return;
		let r = this.rowList[n];
		r.interim && (r.interim = "", r.text.trim() || (this.rowList.splice(n, 1), this.lastBySpeaker.delete(e)));
	}
}, M = new TextDecoder("utf-8");
function N(e) {
	let t = e.replace(/\r\n/g, "\n").replace(/\r/g, "\n").split("\n"), n = [];
	for (let e = 0; e < t.length; e++) {
		let r = t[e];
		if (e !== t.length - 1 || r !== "") {
			if (r.startsWith("a=candidate:")) {
				let t = r.slice(12), n = t.trim(), i = n.split(/\s+/), a = i[1]?.toLowerCase(), o = i[2]?.toLowerCase();
				if (a === "ssltcp" || o === "ssltcp") continue;
				t.startsWith(" ") && (a === "udp" || a === "tcp") && (r = `a=candidate:f${e} ${n}`);
			}
			n.push(r);
		}
	}
	return n.length > 0 ? n.join("\r\n") + "\r\n" : "";
}
async function P(e) {
	return typeof e == "string" ? e : e instanceof ArrayBuffer ? M.decode(e) : ArrayBuffer.isView(e) ? M.decode(new Uint8Array(e.buffer, e.byteOffset, e.byteLength)) : typeof Blob < "u" && e instanceof Blob ? await e.text() : String(e);
}
function F(e) {
	let t = JSON.parse(e);
	if (!t || typeof t != "object" || Array.isArray(t)) return [];
	let n = t;
	return Array.isArray(n.events) ? n.events.filter((e) => !!e && typeof e == "object" && !Array.isArray(e)) : [n];
}
// ts/live-webrtc.ts
var at = "gemini-live-duplex-1", I = "X-Livebridge-Session", ot = 65536, st = .72, ct = 1 << 20;
function L(e) {
	return e !== null && (typeof e == "object" || typeof e == "function") && typeof e.then == "function";
}
function R(e) {
	return typeof e == "string" ? e : "";
}
function z(e) {
	return typeof e == "number" && Number.isFinite(e) ? e : 0;
}
function B(e) {
	return e && typeof e == "object" && !Array.isArray(e) ? e : null;
}
function V() {
	return {
		audioSeconds: 0,
		audioVideoSeconds: 0,
		inputTokens: 0,
		outputTokens: 0,
		thoughtTokens: 0,
		googleSearches: 0,
		legs: 0
	};
}
function H(e) {
	return e instanceof Error ? e.message : String(e);
}
var U = class {
	constructor(e = {}) {
		this.kind = "webrtc", this.transcriptAssembler = new T(), this.rollingCaptions = new j(), this.status = "Idle", this.isTerminating = !1, this.sessionMode = "voice", this.sessionModel = "", this.sessionLocation = "", this.interactionStatus = "", this.resumptionHandle = "", this.resumable = !1, this.options = {}, this.session = null, this.pc = null, this.clientDC = null, this.generation = 0, this.connectToken = 0, this.inbox = Promise.resolve(), this.micStream = null, this.micTrack = null, this.ownsMicStream = !1, this.micMuted = !1, this.audioContext = null, this.rmsTimer = null, this.audioEl = null, this.muted = !1, this.playbackBlocked = !1, this.playing = !1, this.selectedInputDeviceId = "", this.selectedOutputDeviceId = "", this.videoSender = null, this.videoTrack = null, this.audioSender = null, this.disconnectGraceTimer = null, this.committedUsage = V(), this.legUsage = V(), this.legCount = 0, this.reconnecting = !1, this.tokenRevoked = !1, this.finalized = !1, this.notifiedDisconnect = !1, this.completionWaiter = null, this.terminateTimer = null, this.seenCalls = /* @__PURE__ */ new Set(), this.hudChannels = /* @__PURE__ */ new Set(), this.boundAudioEl = null, this.handleAudioPlaying = () => {
			this.setPlaybackBlocked(!1), this.playing || (this.playing = !0, this.options.onStateChange?.());
		}, this.handleAudioPause = () => {
			this.playing && (this.playing = !1, this.options.onStateChange?.());
		}, this.settings = e, e.audioElement && (this.audioEl = e.audioElement);
	}
	get capabilities() {
		let e = this.sessionModel.trim().startsWith("gemini-live-duplex");
		return {
			transport: "webrtc",
			fullDuplex: e,
			supportsTextInput: !e,
			supportsAvatar: !1,
			supportsContextUpdate: !1,
			supportsVisualHud: !0
		};
	}
	get isConnected() {
		return this.clientDC !== null && this.clientDC.readyState === "open";
	}
	get isConnecting() {
		return !this.isTerminating && (this.status === "Connecting..." || this.status === "Negotiating..." || this.status === "Reconnecting...");
	}
	get hasMicTrack() {
		return this.micTrack !== null && this.micTrack.readyState !== "ended";
	}
	get hasVideoTrack() {
		return this.videoTrack !== null && this.videoTrack.readyState !== "ended";
	}
	get audioElement() {
		return this.audioEl;
	}
	get isPlaybackBlocked() {
		return this.playbackBlocked;
	}
	get isPlaying() {
		return this.playing;
	}
	async getConnectionStats() {
		if (!this.pc || typeof this.pc.getStats != "function") return null;
		let e = await this.pc.getStats(), t = null, n = null, r = 0, i = 0, a = !1;
		e.forEach((e) => {
			let o = R(e.type);
			o === "candidate-pair" && (e.state === "succeeded" || e.nominated === !0) && typeof e.currentRoundTripTime == "number" && Number.isFinite(e.currentRoundTripTime) ? t = Math.round(e.currentRoundTripTime * 1e3) : o === "inbound-rtp" && (e.kind === "audio" || e.mediaType === "audio") && (a = !0, typeof e.jitter == "number" && Number.isFinite(e.jitter) && (n = Math.round(e.jitter * 1e3 * 10) / 10), typeof e.packetsReceived == "number" && (r += e.packetsReceived), typeof e.packetsLost == "number" && (i += Math.max(0, e.packetsLost)));
		});
		let o = r + i, s = a && o > 0 ? Math.round(i / o * 1e4) / 1e4 : null, c = "unknown";
		return (t !== null || n !== null || s !== null) && (c = t !== null && t > 400 || s !== null && s > .05 || n !== null && n > 60 ? "poor" : t !== null && t > 180 || s !== null && s > .02 || n !== null && n > 30 ? "good" : "excellent"), {
			quality: c,
			rttMs: t,
			jitterMs: n,
			packetLossRatio: s,
			packetsReceived: r,
			packetsLost: i,
			timestampMs: Date.now()
		};
	}
	get transcript() {
		return this.transcriptAssembler.entries;
	}
	get usage() {
		let e = this.committedUsage, t = this.legUsage;
		return {
			audioSeconds: e.audioSeconds + t.audioSeconds,
			audioVideoSeconds: e.audioVideoSeconds + t.audioVideoSeconds,
			inputTokens: e.inputTokens + t.inputTokens,
			outputTokens: e.outputTokens + t.outputTokens,
			thoughtTokens: e.thoughtTokens + t.thoughtTokens,
			googleSearches: e.googleSearches + t.googleSearches,
			legs: this.legCount
		};
	}
	get interactionId() {
		return this.session?.interactionId ?? "";
	}
	get isMuted() {
		return this.muted;
	}
	get isMicMuted() {
		return this.micMuted;
	}
	async connect(e) {
		this.release(!1);
		let t = ++this.connectToken;
		this.options = e, this.finalized = !1, this.notifiedDisconnect = !1, this.tokenRevoked = !1, this.isTerminating = !1, this.status = "Connecting...", this.sessionModel = "", this.interactionStatus = "", this.resumptionHandle = "", this.resumable = !1, this.session = null, this.committedUsage = V(), this.legUsage = V(), this.legCount = 0, this.seenCalls.clear(), this.transcriptAssembler.reset(), this.rollingCaptions.reset(), this.options.onStateChange?.();
		try {
			let n = e.endpoint ?? e.url;
			if (!n) throw Error("LiveWebRTCTransport requires an endpoint.");
			if (await this.openPeer(async (r) => {
				let i = B(e.initialPayload) ?? {}, a = await this.resolveHeaders(), o = await this.postJson(n, {
					...i,
					offerSdp: r
				}, a), s = {
					interactionId: R(o.interactionId),
					model: R(o.model),
					sessionToken: R(o.sessionToken),
					toolEndpoint: R(o.toolEndpoint),
					reconnectEndpoint: R(o.reconnectEndpoint),
					closeEndpoint: R(o.closeEndpoint),
					serverTools: new Set(Array.isArray(o.serverTools) ? o.serverTools.filter((e) => typeof e == "string") : []),
					authToken: R(o.authToken),
					webrtcUrl: R(o.webrtcUrl)
				};
				if (t !== this.connectToken || this.finalized) return this.revokeSessionRecord(s), "";
				if (this.session = s, this.sessionModel = s.model, this.resumptionHandle = s.interactionId, this.resumable = !!(s.reconnectEndpoint || s.authToken && s.webrtcUrl), Array.isArray(o.rejectedOverrides)) {
					let e = o.rejectedOverrides.filter((e) => typeof e == "string" && e.length > 0);
					e.length > 0 && this.options.onWarning?.(`Ignored disallowed session overrides: ${e.join(", ")}`);
				}
				if (Array.isArray(o.toolsRejected)) {
					let e = o.toolsRejected.filter((e) => typeof e == "string" && e.length > 0);
					e.length > 0 && this.options.onToolsRejected?.(e);
				}
				if (Array.isArray(o.warnings)) for (let e of o.warnings) typeof e == "string" && e && this.options.onWarning?.(e);
				let c = R(o.answerSdp);
				if (c) return c;
				if (s.authToken && s.webrtcUrl) return this.directAnswer(r, s);
				throw Error("Broker response had no answerSdp or authToken.");
			}, t), t !== this.connectToken) return;
			this.legCount = 1, this.status = this.isConnected ? "Connected" : "Negotiating...", this.options.onStateChange?.();
		} catch (e) {
			if (t !== this.connectToken) return;
			throw this.status = "Error connecting", this.options.onWarning?.(`WebRTC connection failed: ${H(e)}`), this.finalize("Error connecting"), e;
		}
	}
	async openPeer(e, t) {
		let n = (this.settings.createPeerConnection ?? ((e) => new RTCPeerConnection(e)))(this.settings.rtcConfiguration), r = ++this.generation;
		this.pc = n, this.videoSender = null;
		let i = n.createDataChannel("events");
		if (this.clientDC = i, this.wireChannel(i, r, !0), n.addEventListener("datachannel", (e) => {
			r === this.generation && this.wireChannel(e.channel, r, !1);
		}), n.addEventListener("track", (e) => {
			if (r !== this.generation || e.track.kind !== "audio") return;
			let t = this.ensureAudioElement();
			t.srcObject = e.streams[0] ?? new MediaStream([e.track]), t.muted = this.muted, t.play?.().then(() => {
				r !== this.generation || this.finalized || this.setPlaybackBlocked(!1);
			}).catch((e) => {
				r !== this.generation || this.finalized || (this.setPlaybackBlocked(!0, e), this.options.onWarning?.(`Remote audio playback blocked: ${H(e)}`));
			});
		}), n.addEventListener("connectionstatechange", () => {
			if (r === this.generation) {
				if (n.connectionState === "connected") this.clearDisconnectGraceTimer(), this.status === "Reconnecting..." && this.isConnected && (this.status = "Connected", this.options.onStateChange?.());
				else if (n.connectionState === "disconnected") {
					if (!this.finalized && !this.isTerminating && !this.reconnecting) {
						let e = this.settings.disconnectGraceMs ?? 5e3;
						if (e <= 0) {
							this.handleUnexpectedDrop("WebRTC connection disconnected.");
							return;
						}
						this.status = "Reconnecting...", this.options.onStateChange?.(), this.clearDisconnectGraceTimer(), this.disconnectGraceTimer = setTimeout(() => {
							this.disconnectGraceTimer = null, r === this.generation && this.pc === n && n.connectionState === "disconnected" && this.handleUnexpectedDrop("WebRTC connection timed out.");
						}, e);
					}
				} else n.connectionState === "failed" ? (this.clearDisconnectGraceTimer(), this.handleUnexpectedDrop("WebRTC connection failed.")) : n.connectionState === "closed" && (this.clearDisconnectGraceTimer(), this.handleUnexpectedDrop("WebRTC connection closed."));
			}
		}), await this.attachMic(n, t, r), t !== this.connectToken || r !== this.generation) return;
		if (this.settings.videoTransceiver !== !1) {
			let e = n.addTransceiver("video", { direction: "sendonly" });
			if (this.videoSender = e.sender, this.videoTrack && (await e.sender.replaceTrack(this.videoTrack), t !== this.connectToken || r !== this.generation)) return;
		}
		let a = await n.createOffer();
		if (t !== this.connectToken || r !== this.generation || (await n.setLocalDescription(a), t !== this.connectToken || r !== this.generation) || (await this.waitForIce(n), t !== this.connectToken || r !== this.generation)) return;
		let o = await e(n.localDescription?.sdp ?? a.sdp ?? "");
		t === this.connectToken && r === this.generation && await n.setRemoteDescription({
			type: "answer",
			sdp: N(o)
		});
	}
	async directAnswer(e, t) {
		let n = new URL(t.webrtcUrl, globalThis.location?.href);
		n.searchParams.has("auth_token") || n.searchParams.set("auth_token", t.authToken);
		let r = await this.postJson(n.toString(), { offer_sdp: e }), i = R(r.answer_sdp) || R(r.answerSdp);
		if (!i) throw Error(":webrtc response had no answer_sdp.");
		return i;
	}
	fetcher() {
		return this.settings.fetch ?? ((e, t) => globalThis.fetch(e, t));
	}
	resolveHeaders(e = this.settings.headers, t = this.options.headers) {
		let n = typeof e == "function" ? e() : e, r = typeof t == "function" ? t() : t;
		return L(n) || L(r) ? Promise.all([n, r]).then(([e, t]) => ({
			...e ?? {},
			...t ?? {}
		})) : {
			...n ?? {},
			...r ?? {}
		};
	}
	async postJson(e, t, n = {}) {
		let r = await this.fetcher()(e, {
			method: "POST",
			headers: {
				...n,
				"Content-Type": "application/json"
			},
			body: JSON.stringify(t)
		});
		if (!r.ok) {
			let e = "";
			try {
				e = (await r.text()).slice(0, 200);
			} catch {}
			throw Error(`HTTP ${r.status}${e ? `: ${e}` : ""}`);
		}
		return B(await r.json()) ?? {};
	}
	waitForIce(e) {
		return e.iceGatheringState === "complete" ? Promise.resolve() : new Promise((t) => {
			let n = () => {
				clearTimeout(i), e.removeEventListener("icegatheringstatechange", r), t();
			}, r = () => {
				e.iceGatheringState === "complete" && n();
			}, i = setTimeout(n, this.settings.iceGatheringTimeoutMs ?? 2500);
			e.addEventListener("icegatheringstatechange", r);
		});
	}
	wireChannel(e, t, n) {
		e.binaryType = "arraybuffer", e.addEventListener("message", (e) => {
			t === this.generation && this.enqueue(e.data);
		}), n && e.addEventListener("open", () => {
			t !== this.generation || this.finalized || (this.isTerminating || (this.status = "Connected"), this.options.onStateChange?.());
		}), e.addEventListener("close", () => {
			t === this.generation && this.handleUnexpectedDrop("WebRTC DataChannel closed.");
		}), e.addEventListener("error", (e) => {
			if (t !== this.generation) return;
			let n = e.error, r = n?.message ? `: ${n.message}` : "";
			this.handleUnexpectedDrop(`WebRTC DataChannel error${r}.`);
		});
	}
	handleUnexpectedDrop(e) {
		this.finalized || this.reconnecting || (this.isTerminating || this.options.onWarning?.(e), this.finalize());
	}
	enqueue(e) {
		this.inbox = this.inbox.then(async () => {
			try {
				let t = await P(e);
				for (let e of F(t)) this.handleEvent(e);
			} catch (e) {
				console.error("Error handling WebRTC event", e);
			}
		});
	}
	handleEvent(e) {
		let t = R(e.event_type);
		switch (t) {
			case "output.transcript.start":
			case "output.transcript.delta":
			case "output.transcript.stop":
				this.handleTranscript(t, e);
				break;
			case "function_call":
				this.handleFunctionCall(e);
				break;
			case "usage":
				this.handleUsage(e);
				break;
			case "step.delta":
				(this.options.onStep ?? this.settings.onStep)?.(e), this.handleStepGrounding(e);
				break;
			case "interaction.requires_reconnection":
				this.warmReconnect();
				break;
			case "interaction.completed":
				this.completionWaiter?.();
				break;
			case "interaction.status_update": {
				let t = R(e.status);
				t && (this.interactionStatus = t, this.options.onInteractionStatus?.(t), this.options.onStateChange?.()), B(e.usage) && this.handleUsage(e);
				break;
			}
			case "proactive_alert":
				this.options.onProactiveAlert?.(e);
				break;
			case "error": {
				let t = B(e.error);
				this.options.onWarning?.(R(t?.message) || R(e.message) || "Live interaction error.");
				break;
			}
			case "step.start":
			case "step.stop":
			case "output.audio.start":
			case "output.interrupted": break;
			default: t && this.options.onCustomMessage?.(e);
		}
	}
	handleTranscript(e, t) {
		let n = R(t.transcript_id), r = t.source === "user" ? "user" : "assistant";
		n && (e === "output.transcript.start" ? this.transcriptAssembler.startStreamTurn(n, r) : e === "output.transcript.delta" ? this.transcriptAssembler.appendStreamDelta(n, R(t.text), {
			isInterim: t.transcription_type === "interim",
			role: r
		}) : this.transcriptAssembler.stopStreamTurn(n)), this.rollingCaptions.handleEvent(t), this.options.onStateChange?.();
	}
	handleStepGrounding(e) {
		let t = B(e.delta);
		if (!t) return;
		let n = R(t.type);
		if (n === "google_search_call") {
			let n = B(t.arguments), r = (Array.isArray(n?.queries) ? n.queries : []).filter((e) => typeof e == "string" && e.length > 0);
			r.length > 0 && this.options.onGroundingMetadata?.({ webSearchQueries: r }, e);
		} else if (n === "google_search_result") {
			let n = Array.isArray(t.result) ? t.result : [], r = {}, i = [];
			for (let e of n) {
				let t = B(e);
				if (!t) continue;
				let n = R(t.search_suggestions) || R(t.rendered_content);
				n && !r.searchEntryPoint && (r.searchEntryPoint = { renderedContent: n });
				let a = R(t.uri) || R(t.url), o = R(t.title);
				(a || o) && i.push({ web: {
					...o ? { title: o } : {},
					...a ? { uri: a } : {}
				} });
			}
			i.length > 0 && (r.groundingChunks = i), (r.searchEntryPoint || r.groundingChunks) && this.options.onGroundingMetadata?.(r, e);
		}
	}
	handleUsage(e) {
		let t = B(e.usage) ?? e, n = (e, ...n) => {
			for (let e of n) if (typeof t[e] == "number") return z(t[e]);
			return e;
		}, r = n(-1, "total_google_searches", "google_searches", "total_google_search_calls");
		if (r < 0 && Array.isArray(t.grounding_tool_count)) {
			let e = 0, n = !1;
			for (let r of t.grounding_tool_count) {
				let t = B(r);
				t && R(t.type) === "google_search" && typeof t.count == "number" && (e += z(t.count), n = !0);
			}
			n && (r = e);
		}
		this.legUsage = {
			audioSeconds: n(this.legUsage.audioSeconds, "total_audio_seconds", "audio_seconds"),
			audioVideoSeconds: n(this.legUsage.audioVideoSeconds, "total_audio_video_seconds", "audio_video_seconds"),
			inputTokens: n(this.legUsage.inputTokens, "total_input_tokens", "input_tokens"),
			outputTokens: n(this.legUsage.outputTokens, "total_output_tokens", "output_tokens"),
			thoughtTokens: n(this.legUsage.thoughtTokens, "total_thought_tokens", "thought_tokens"),
			googleSearches: r >= 0 ? r : this.legUsage.googleSearches,
			legs: 0
		};
		let i = this.usage;
		(this.options.onUsage ?? this.settings.onUsage)?.(i);
	}
	handleFunctionCall(e) {
		let t = R(e.call_id) || R(e.id), n = R(e.name);
		if (!t || !n || this.seenCalls.has(t)) return;
		this.seenCalls.add(t);
		let r = B(e.arguments);
		if (!r && typeof e.arguments == "string") try {
			r = B(JSON.parse(e.arguments));
		} catch {
			r = null;
		}
		r ??= {}, this.transcriptAssembler.addToolCall({
			id: t,
			name: n,
			args: r
		}), this.options.onStateChange?.();
		let i = this.session;
		i && i.toolEndpoint && i.serverTools.has(n) ? this.relayServerTool(i, t, n, r) : this.options.onToolCall?.({
			id: t,
			name: n,
			args: r
		});
	}
	async relayServerTool(e, t, n, r) {
		let i = performance.now(), a, o;
		try {
			let i = { ...await this.resolveHeaders() };
			e.sessionToken && (i[I] = e.sessionToken);
			let s = await this.postJson(e.toolEndpoint, {
				interactionId: e.interactionId,
				callId: t,
				name: n,
				args: r
			}, i);
			typeof s.execMs == "number" && Number.isFinite(s.execMs) && (o = s.execMs), a = B(s.result) ?? s;
		} catch (e) {
			a = { error: H(e) };
		}
		let s = Math.max(0, Math.round(performance.now() - i));
		this.transcriptAssembler.setToolCallResult(t, a), this.options.onStateChange?.(), this.options.onToolTiming?.({
			id: t,
			name: n,
			roundTripMs: s,
			...o === void 0 ? {} : { execMs: o }
		}), this.sendToolResult(t, n, a);
	}
	sendToolResult(e, t, n, r) {
		this.sendPayload({
			event_type: "function_result",
			call_id: e,
			name: t,
			result: n
		});
	}
	sendPayload(e) {
		this.sendJson(e);
	}
	sendJson(e) {
		let t = this.clientDC;
		return !t || t.readyState !== "open" ? !1 : (t.send(JSON.stringify(e)), !0);
	}
	sendAudioChunk(e) {}
	sendAudioStreamEnd() {
		return !1;
	}
	sendVideoFrame(e, t = "image/jpeg", n = "media") {
		return this.trySendVideoFrame(e, t, n);
	}
	get maxVideoFrameBytes() {
		let e = this.pc?.sctp?.maxMessageSize ?? ot;
		return Math.floor(e * st);
	}
	trySendVideoFrame(e, t, n) {
		let r = this.clientDC;
		if (!r || r.readyState !== "open") return !1;
		let i = c(e), a = this.maxVideoFrameBytes;
		return i > a ? (this.options.onWarning?.(`Dropped ${n} video frame: ${i} bytes exceeds the ${a} byte DataChannel ceiling.`), !1) : r.bufferedAmount > ct ? !1 : this.sendJson({
			event_type: "input.video.append",
			stream_id: n,
			mime_type: t,
			data: e
		});
	}
	createHudChannel(e = {}) {
		let t = e.streamId ?? "hud", n = new p((e, n) => this.trySendVideoFrame(e, "image/jpeg", n || t), {
			...e,
			streamId: t
		});
		this.hudChannels.add(n);
		let r = n.stop.bind(n);
		return n.stop = () => {
			this.hudChannels.delete(n), r();
		}, n;
	}
	sendText(e) {
		let t = e.trim();
		return !t || !this.capabilities.supportsTextInput || !this.sendJson({
			event_type: "input.text.append",
			text: t
		}) ? !1 : (this.transcriptAssembler.addUserText(t), this.options.onStateChange?.(), !0);
	}
	sendContextUpdate(e) {
		return !1;
	}
	async attachMic(e, t, n) {
		if (this.settings.captureMic === !1) {
			let t = e.addTransceiver("audio", { direction: "recvonly" });
			this.audioSender = t.sender;
		} else try {
			if (!this.micStream) {
				if (this.settings.micStream) this.micStream = this.settings.micStream, this.ownsMicStream = !1;
				else {
					let e = await (this.settings.getUserMedia ?? ((e) => navigator.mediaDevices.getUserMedia(e)))({ audio: {
						echoCancellation: !0,
						noiseSuppression: !0,
						autoGainControl: !0,
						...this.selectedInputDeviceId ? { deviceId: { exact: this.selectedInputDeviceId } } : {}
					} });
					if (t !== this.connectToken || n !== this.generation || this.finalized) {
						if (this.settings.stopMicTracksOnDisconnect ?? !0) for (let t of e.getTracks()) t.stop();
						return;
					}
					this.micStream = e, this.ownsMicStream = !0;
				}
				this.micTrack = this.micStream.getAudioTracks()[0] ?? null, this.micTrack && (this.micTrack.enabled = !this.micMuted, (typeof this.micTrack.getSettings == "function" ? this.micTrack.getSettings() : void 0)?.echoCancellation === !1 && this.options.onWarning?.("Microphone track has echoCancellation disabled; speakerphone echo may leak into USER_ASR during the opening seconds before server-side AEC converges.")), this.startMeter();
			}
			if (!this.micTrack) throw Error("no audio track");
			this.audioSender = e.addTrack(this.micTrack, this.micStream);
		} catch (t) {
			this.options.onWarning?.(`Microphone unavailable: ${H(t)}`);
			let n = e.addTransceiver("audio", { direction: "recvonly" });
			this.audioSender = n.sender;
		}
	}
	async enableMic() {
		if (this.hasMicTrack) return this.setMicMuted(!1), !0;
		let e = this.pc;
		if (!e || this.finalized) return !1;
		let t = this.connectToken, n = this.generation, r = await (this.settings.getUserMedia ?? ((e) => navigator.mediaDevices.getUserMedia(e)))({ audio: {
			echoCancellation: !0,
			noiseSuppression: !0,
			autoGainControl: !0,
			...this.selectedInputDeviceId ? { deviceId: { exact: this.selectedInputDeviceId } } : {}
		} });
		if (t !== this.connectToken || n !== this.generation || this.finalized) {
			if (this.settings.stopMicTracksOnDisconnect ?? !0) for (let e of r.getTracks()) e.stop();
			return !1;
		}
		let i = r.getAudioTracks()[0] ?? null;
		if (!i) {
			for (let e of r.getTracks()) e.stop();
			throw Error("No audio track returned by microphone.");
		}
		return this.micStream = r, this.micTrack = i, this.ownsMicStream = !0, this.micMuted = !1, i.enabled = !0, this.audioSender ? await this.audioSender.replaceTrack(i) : this.audioSender = e.addTrack(i, r), this.startMeter(), this.options.onStateChange?.(), !0;
	}
	async setInputDevice(e) {
		let t = (e ?? "").trim();
		if (this.selectedInputDeviceId = t, !this.pc || this.finalized) return !0;
		let n = this.connectToken, r = this.generation, i = await (this.settings.getUserMedia ?? ((e) => navigator.mediaDevices.getUserMedia(e)))({ audio: {
			echoCancellation: !0,
			noiseSuppression: !0,
			autoGainControl: !0,
			...t ? { deviceId: { exact: t } } : {}
		} });
		if (n !== this.connectToken || r !== this.generation || this.finalized) {
			for (let e of i.getTracks()) e.stop();
			return !1;
		}
		let a = i.getAudioTracks()[0] ?? null;
		if (!a) {
			for (let e of i.getTracks()) e.stop();
			throw Error("No audio track returned by selected microphone.");
		}
		let o = this.micStream, s = this.ownsMicStream;
		return a.enabled = !this.micMuted, this.audioSender ? await this.audioSender.replaceTrack(a) : this.audioSender = this.pc.addTrack(a, i), this.rmsTimer !== null && (clearInterval(this.rmsTimer), this.rmsTimer = null), this.audioContext &&= (this.audioContext.close().catch(() => {}), null), this.micStream = i, this.micTrack = a, this.ownsMicStream = !0, o && (this.settings.stopMicTracksOnDisconnect ?? s) && o.getTracks().forEach((e) => e.stop()), this.startMeter(), this.options.onStateChange?.(), !0;
	}
	async setOutputDevice(e) {
		let t = (e ?? "").trim();
		return this.selectedOutputDeviceId = t, !this.audioEl || k(this.audioEl, t);
	}
	async resumePlayback() {
		if (!this.audioEl) return !1;
		try {
			return await this.audioEl.play(), this.setPlaybackBlocked(!1), !0;
		} catch (e) {
			return this.setPlaybackBlocked(!0, e), !1;
		}
	}
	startMeter() {
		if (this.micStream && this.rmsTimer === null) try {
			let e = new AudioContext();
			this.audioContext = e, e.resume().catch(() => {});
			let t = e.createAnalyser();
			t.fftSize = 1024, e.createMediaStreamSource(this.micStream).connect(t);
			let n = new Float32Array(t.fftSize);
			this.rmsTimer = setInterval(() => {
				let e = 0;
				if (!this.micMuted) {
					t.getFloatTimeDomainData(n);
					let r = 0;
					for (let e = 0; e < n.length; e++) r += n[e] * n[e];
					e = Math.min(1, Math.sqrt(r / n.length));
				}
				this.emitRms(e);
			}, this.settings.rmsIntervalMs ?? 50);
		} catch (e) {
			this.options.onWarning?.(`Mic metering unavailable: ${H(e)}`);
		}
	}
	setMicMuted(e) {
		this.micMuted = e, this.micTrack && (this.micTrack.enabled = !e), e && this.emitRms(0);
	}
	emitRms(e) {
		for (let t of this.hudChannels) t.updateMicRms(e);
		(this.options.onRmsLevel ?? this.settings.onRmsLevel)?.(e);
	}
	setMuted(e) {
		this.muted = e, this.audioEl && (this.audioEl.muted = e);
	}
	async setVideoTrack(e) {
		let t = this.videoTrack;
		this.videoTrack = e, this.videoSender ? await this.videoSender.replaceTrack(e) : e && this.options.onWarning?.("No video transceiver is negotiated; the track will attach on the next connection."), e === null && t && t.stop();
	}
	ensureAudioElement() {
		if (!this.audioEl) {
			let e = document.createElement("audio");
			e.autoplay = !0, e.setAttribute("playsinline", ""), this.audioEl = e;
		}
		return this.selectedOutputDeviceId && k(this.audioEl, this.selectedOutputDeviceId).catch(() => {}), this.bindAudioElementListeners(this.audioEl), this.audioEl;
	}
	bindAudioElementListeners(e) {
		this.boundAudioEl !== e && (this.boundAudioEl && typeof this.boundAudioEl.removeEventListener == "function" && (this.boundAudioEl.removeEventListener("playing", this.handleAudioPlaying), this.boundAudioEl.removeEventListener("pause", this.handleAudioPause), this.boundAudioEl.removeEventListener("ended", this.handleAudioPause)), this.boundAudioEl = e, typeof e.addEventListener == "function" && (e.addEventListener("playing", this.handleAudioPlaying), e.addEventListener("pause", this.handleAudioPause), e.addEventListener("ended", this.handleAudioPause)));
	}
	setPlaybackBlocked(e, t) {
		this.playbackBlocked !== e && (this.playbackBlocked = e, (this.options.onPlaybackBlocked ?? this.settings.onPlaybackBlocked)?.(e, t), this.options.onStateChange?.());
	}
	clearDisconnectGraceTimer() {
		this.disconnectGraceTimer !== null && (clearTimeout(this.disconnectGraceTimer), this.disconnectGraceTimer = null);
	}
	async warmReconnect() {
		let e = this.session;
		if (!e || this.reconnecting || this.isTerminating || this.finalized) return;
		this.reconnecting = !0;
		let t = this.connectToken;
		try {
			if (this.sendJson({ event_type: "interaction.disconnect" }), this.commitLegUsage(), this.status = "Reconnecting...", this.options.onStateChange?.(), this.closePeer(), await this.openPeer(async (t) => {
				if (e.reconnectEndpoint) {
					let n = { ...await this.resolveHeaders() };
					e.sessionToken && (n[I] = e.sessionToken);
					let r = await this.postJson(e.reconnectEndpoint, {
						interactionId: e.interactionId,
						offerSdp: t
					}, n), i = R(r.sessionToken);
					i && (e.sessionToken = i);
					let a = R(r.answerSdp);
					if (!a) throw Error("Reconnect response had no answerSdp.");
					return a;
				}
				if (e.authToken && e.webrtcUrl) return this.directAnswer(t, e);
				throw Error("No reconnect route available.");
			}, t), t !== this.connectToken) return;
			this.legCount++, this.status = this.isConnected ? "Connected" : "Negotiating...", this.options.onStateChange?.();
		} catch (e) {
			if (t !== this.connectToken) return;
			this.options.onWarning?.(`WebRTC reconnect failed: ${H(e)}`), this.finalize();
		} finally {
			this.reconnecting = !1;
		}
	}
	commitLegUsage() {
		let e = this.committedUsage, t = this.legUsage;
		this.committedUsage = {
			audioSeconds: e.audioSeconds + t.audioSeconds,
			audioVideoSeconds: e.audioVideoSeconds + t.audioVideoSeconds,
			inputTokens: e.inputTokens + t.inputTokens,
			outputTokens: e.outputTokens + t.outputTokens,
			thoughtTokens: e.thoughtTokens + t.thoughtTokens,
			googleSearches: e.googleSearches + t.googleSearches,
			legs: 0
		}, this.legUsage = V();
	}
	terminate() {
		if (this.isTerminating || this.finalized) return;
		if (this.isTerminating = !0, this.status = "Disconnecting...", this.options.onStateChange?.(), this.options.onBeforeTerminate?.(), this.micTrack && (this.micTrack.enabled = !1), !this.sendJson({ event_type: "interaction.complete" })) {
			this.finalize();
			return;
		}
		let e = this.options.terminateTimeoutMs ?? 5e3, t = () => {
			this.completionWaiter = null, this.terminateTimer !== null && (clearTimeout(this.terminateTimer), this.terminateTimer = null), this.finalize();
		};
		this.completionWaiter = t, this.terminateTimer = setTimeout(t, e);
	}
	disconnect() {
		this.finalized || this.sendJson({ event_type: "interaction.complete" }), this.finalize();
	}
	cleanup() {
		this.release();
	}
	finalize(e = "Disconnected") {
		this.release(), this.status = e, this.options.onStateChange?.(), this.notifiedDisconnect || (this.notifiedDisconnect = !0, this.options.onDisconnected?.());
	}
	release(e = !0) {
		this.connectToken++, this.clearDisconnectGraceTimer(), this.terminateTimer !== null && (clearTimeout(this.terminateTimer), this.terminateTimer = null), this.completionWaiter = null, this.isTerminating = !1, this.finalized = !0, this.playing = !1, this.setPlaybackBlocked(!1), this.audioSender = null, this.revokeSession(), this.hudChannels.clear(), e && this.detachVideo(), this.closePeer(), this.releaseMic(), this.audioEl && (this.audioEl.srcObject = null);
	}
	revokeSession() {
		let e = this.session;
		e && !this.tokenRevoked && e.closeEndpoint && (this.tokenRevoked = !0, this.revokeSessionRecord(e));
	}
	revokeSessionRecord(e) {
		if (!e.closeEndpoint) return;
		let t = this.fetcher(), n = e.closeEndpoint, r = e.sessionToken, i = (e) => {
			let i = { ...e };
			r && (i[I] = r);
			try {
				Promise.resolve(t(n, {
					method: "DELETE",
					headers: i,
					keepalive: !0
				})).catch(() => {});
			} catch {}
		};
		try {
			let e = this.resolveHeaders();
			L(e) ? e.then(i, () => {}) : i(e);
		} catch {}
	}
	detachVideo() {
		let e = this.videoTrack;
		this.videoTrack = null, e && (this.videoSender?.replaceTrack(null).catch(() => {}), e.stop()), this.videoSender = null;
	}
	closePeer() {
		this.generation++;
		let e = this.pc;
		if (this.pc = null, this.clientDC = null, e) try {
			e.close();
		} catch {}
	}
	detachMicStream() {
		let e = this.micStream;
		return this.rmsTimer !== null && (clearInterval(this.rmsTimer), this.rmsTimer = null, this.emitRms(0)), this.audioContext &&= (this.audioContext.close().catch(() => {}), null), this.micStream = null, this.micTrack = null, this.ownsMicStream = !1, e;
	}
	releaseMic() {
		this.rmsTimer !== null && (clearInterval(this.rmsTimer), this.rmsTimer = null, this.emitRms(0)), this.audioContext &&= (this.audioContext.close().catch(() => {}), null);
		let e = this.settings.stopMicTracksOnDisconnect ?? this.ownsMicStream;
		this.micStream && e && this.micStream.getTracks().forEach((e) => e.stop()), this.micStream = null, this.micTrack = null, this.ownsMicStream = !1;
	}
}, lt = {
	mic: "Microphone",
	camera: "Camera",
	screen: "Screen share",
	audio: "Audio playback",
	video: "Video playback"
};
function ut(e, t = "mic") {
	let n = lt[t] ?? "Media", r = e && typeof e == "object" && "name" in e ? String(e.name ?? "") : "", i = e instanceof Error ? e.message : typeof e == "string" ? e : String(e ?? ""), a = i.toLowerCase();
	if ((t === "audio" || t === "video") && (r === "NotAllowedError" || a.includes("autoplay"))) return {
		source: t,
		code: "autoplay-blocked",
		message: `${n} was blocked by browser autoplay rules. Click or tap the page to enable audio.`,
		cause: e
	};
	if (r === "SecurityError" || typeof globalThis < "u" && "isSecureContext" in globalThis && globalThis.isSecureContext === !1 && (t === "mic" || t === "camera" || t === "screen")) return {
		source: t,
		code: "insecure-context",
		message: `${n} requires HTTPS or localhost.`,
		cause: e
	};
	switch (r) {
		case "NotAllowedError":
		case "PermissionDeniedError": return {
			source: t,
			code: "permission-denied",
			message: `${n} permission was denied. Allow access in your browser site settings and try again.`,
			cause: e
		};
		case "NotFoundError":
		case "DevicesNotFoundError": return {
			source: t,
			code: "device-not-found",
			message: `No ${n.toLowerCase()} device was found. Connect a device and try again.`,
			cause: e
		};
		case "NotReadableError":
		case "TrackStartError":
		case "AbortError": return {
			source: t,
			code: "device-in-use",
			message: `${n} is unavailable or already in use by another app.`,
			cause: e
		};
		case "OverconstrainedError":
		case "ConstraintNotSatisfiedError": return {
			source: t,
			code: "overconstrained",
			message: `Selected ${n.toLowerCase()} does not support the requested settings.`,
			cause: e
		};
		case "NotSupportedError":
		case "TypeError": if (r === "NotSupportedError" || a.includes("mediadevices") || a.includes("getusermedia") || a.includes("getdisplaymedia") || a.includes("setsinkid") || a.includes("mediasource")) return {
			source: t,
			code: "unsupported",
			message: `${n} is not supported in this browser.`,
			cause: e
		};
	}
	return {
		source: t,
		code: "unknown",
		message: i ? `${n} error: ${i}` : `${n} access failed.`,
		cause: e
	};
}
// ts/pcm-mic.ts
var dt = "\n      class PcmProcessor extends AudioWorkletProcessor {\n        constructor() {\n          super();\n          this.bufferSize = 2048;\n          this.buffer = new Int16Array(this.bufferSize);\n          this.offset = 0;\n        }\n\n        process(inputs) {\n          const input = inputs[0];\n          if (input && input.length > 0) {\n            const channel = input[0];\n            for (let i = 0; i < channel.length; i++) {\n              const s = Math.max(-1, Math.min(1, channel[i]));\n              this.buffer[this.offset] = s < 0 ? s * 0x8000 : s * 0x7FFF;\n              this.offset++;\n\n              if (this.offset >= this.bufferSize) {\n                this.port.postMessage(this.buffer);\n                this.offset = 0;\n              }\n            }\n          }\n          return true;\n        }\n      }\n      registerProcessor('pcm-processor', PcmProcessor);\n    ";
async function en(e = {}) {
	let t = new AudioContext({ sampleRate: 16e3 }), n = e.workletUrl?.trim(), r = n || URL.createObjectURL(new Blob(["\n      class PcmProcessor extends AudioWorkletProcessor {\n        constructor() {\n          super();\n          this.bufferSize = 2048;\n          this.buffer = new Int16Array(this.bufferSize);\n          this.offset = 0;\n        }\n\n        process(inputs) {\n          const input = inputs[0];\n          if (input && input.length > 0) {\n            const channel = input[0];\n            for (let i = 0; i < channel.length; i++) {\n              const s = Math.max(-1, Math.min(1, channel[i]));\n              this.buffer[this.offset] = s < 0 ? s * 0x8000 : s * 0x7FFF;\n              this.offset++;\n\n              if (this.offset >= this.bufferSize) {\n                this.port.postMessage(this.buffer);\n                this.offset = 0;\n              }\n            }\n          }\n          return true;\n        }\n      }\n      registerProcessor('pcm-processor', PcmProcessor);\n    "], { type: "application/javascript" }));
	try {
		await t.audioWorklet.addModule(r);
	} catch (e) {
		throw t.close().catch(() => {}), e;
	} finally {
		n || URL.revokeObjectURL(r);
	}
	return t;
}
var tn = new Uint8Array(new Uint16Array([258]).buffer)[0] === 2, W = 8192;
function nn(e) {
	if (tn) return new Uint8Array(e.buffer, e.byteOffset, e.byteLength);
	let t = new ArrayBuffer(e.byteLength), n = new DataView(t);
	for (let t = 0; t < e.length; t++) n.setInt16(t * 2, e[t], !0);
	return new Uint8Array(t);
}
function rn(e) {
	let t = e.byteLength;
	if (t === 0) return "";
	if (function(e) {
		return typeof e.toBase64 == "function";
	}(e)) return e.toBase64();
	if (t <= W) return btoa(String.fromCharCode.apply(null, e));
	let n = [];
	for (let r = 0; r < t; r += W) {
		let i = Math.min(r + W, t);
		n.push(String.fromCharCode.apply(null, e.subarray(r, i)));
	}
	return btoa(n.join(""));
}
function an(e) {
	if (e.length === 0) return 0;
	let t = 0;
	for (let n = 0; n < e.length; n++) {
		let r = e[n] / 32768;
		t += r * r;
	}
	return Math.min(1, Math.sqrt(t / e.length));
}
var on = class {
	constructor(e = {}) {
		this.isRecording = !1, this.isSoftMuted = !1, this.selectedDeviceId = "", this.audioContext = null, this.audioWorkletNode = null, this.mediaStream = null, this.sourceNode = null, this.onChunkCallback = null, this.startToken = 0, this.callbacks = e;
	}
	setSoftMuted(e) {
		let t = this.isRecording && !this.isSoftMuted;
		this.isSoftMuted = e, e && t && (this.callbacks.onRmsLevel?.(0), this.callbacks.onAudioStreamEnd?.());
	}
	async toggle(e) {
		this.isRecording ? this.stop() : await this.start(e);
	}
	async setDeviceId(e) {
		let t = (e ?? "").trim();
		if (this.selectedDeviceId === t && this.isRecording || (this.selectedDeviceId = t, !this.isRecording || !this.onChunkCallback)) return;
		let n = ++this.startToken, r = {
			channelCount: 1,
			sampleRate: 16e3,
			...t ? { deviceId: { exact: t } } : {}
		}, i = await navigator.mediaDevices.getUserMedia({ audio: r });
		if (n !== this.startToken || !this.isRecording || !this.audioContext) {
			i.getTracks().forEach((e) => e.stop());
			return;
		}
		let a = this.mediaStream;
		if (this.sourceNode) try {
			this.sourceNode.disconnect();
		} catch {}
		this.mediaStream = i;
		let o = this.audioContext.createMediaStreamSource(i);
		if (this.sourceNode) {
			try {
				this.sourceNode.disconnect();
			} catch {}
			this.sourceNode = null;
		}
		this.audioWorkletNode && o.connect(this.audioWorkletNode), this.sourceNode = o, a && a.getTracks().forEach((e) => e.stop());
	}
	async start(e) {
		let t = ++this.startToken;
		this.onChunkCallback = e;
		try {
			let n = {
				channelCount: 1,
				sampleRate: 16e3,
				...this.selectedDeviceId ? { deviceId: { exact: this.selectedDeviceId } } : {}
			}, r = await navigator.mediaDevices.getUserMedia({ audio: n });
			if (t !== this.startToken) {
				r.getTracks().forEach((e) => e.stop());
				return;
			}
			if (this.mediaStream && this.mediaStream.getTracks().forEach((e) => e.stop()), this.mediaStream = r, !this.audioContext) {
				let e = await en({ workletUrl: this.callbacks.workletUrl });
				if (t !== this.startToken) {
					e.close().catch(() => {}), this.stop({ emitAudioStreamEnd: !1 });
					return;
				}
				this.audioContext = e;
			}
			if (this.audioContext.state === "suspended" && (await this.audioContext.resume(), t !== this.startToken || !this.audioContext)) {
				this.stop({ emitAudioStreamEnd: !1 });
				return;
			}
			let i = this.audioContext.createMediaStreamSource(this.mediaStream);
			this.sourceNode = i, this.audioWorkletNode = new AudioWorkletNode(this.audioContext, "pcm-processor"), this.audioWorkletNode.port.onmessage = (t) => {
				if (this.isSoftMuted) {
					this.callbacks.onRmsLevel?.(0);
					return;
				}
				let n = t.data;
				this.callbacks.onRmsLevel?.(an(n)), e(rn(nn(n)));
			}, i.connect(this.audioWorkletNode), this.isRecording = !0, this.callbacks.onStateChange?.(!0);
		} catch (e) {
			this.stop({ emitAudioStreamEnd: !1 }), this.callbacks.onError?.(e);
		}
	}
	stop(e) {
		let t = this.isRecording && !this.isSoftMuted;
		if (this.startToken++, this.sourceNode) {
			try {
				this.sourceNode.disconnect();
			} catch {}
			this.sourceNode = null;
		}
		this.audioWorkletNode &&= (this.audioWorkletNode.port.onmessage = null, this.audioWorkletNode.disconnect(), null), this.mediaStream &&= (this.mediaStream.getTracks().forEach((e) => e.stop()), null), this.audioContext &&= (this.audioContext.close().catch(() => {}), null), this.isRecording && (this.isRecording = !1, this.callbacks.onStateChange?.(!1)), t && e?.emitAudioStreamEnd !== !1 && this.callbacks.onAudioStreamEnd?.();
	}
}, sn = class {
	constructor(e = {}) {
		this.hasReceivedAudio = !1, this.isMuted = !1, this.sampleRate = 24e3, this.selectedOutputDeviceId = "", this.audioContext = null, this.analyserNode = null, this.outputGainNode = null, this.audioQueue = [], this.activeSources = /* @__PURE__ */ new Set(), this.nextPlayTime = 0, this.playbackBlocked = !1, this.callbacks = e;
	}
	get analyser() {
		return this.analyserNode;
	}
	get context() {
		return this.audioContext;
	}
	get isPlaying() {
		return this.activeSources.size > 0 && !this.playbackBlocked;
	}
	get isPlaybackBlocked() {
		return this.playbackBlocked;
	}
	async setOutputDevice(e) {
		let t = (e ?? "").trim();
		return this.selectedOutputDeviceId = t, !this.audioContext || k(this.audioContext, t);
	}
	async resumePlayback() {
		if (!this.audioContext) return !1;
		if (this.audioContext.state === "running") return this.setPlaybackBlocked(!1), !0;
		try {
			await this.audioContext.resume();
		} catch (e) {
			return this.setPlaybackBlocked(!0, e), !1;
		}
		let e = this.audioContext?.state === "running";
		return this.setPlaybackBlocked(!e), e && this.activeSources.size > 0 && this.callbacks.onPlayingChange?.(!0), e;
	}
	init(e = 24e3) {
		if (this.audioContext && this.sampleRate === e) {
			this.audioContext.state === "suspended" && this.tryResumeContext();
			return;
		}
		this.destroyContext(), this.sampleRate = e > 0 ? e : 24e3;
		let t = window.AudioContext || window.webkitAudioContext;
		this.audioContext = new t({ sampleRate: this.sampleRate }), this.analyserNode = this.audioContext.createAnalyser(), this.analyserNode.fftSize = 256, this.analyserNode.smoothingTimeConstant = .8, this.outputGainNode = this.audioContext.createGain(), this.outputGainNode.gain.value = +!this.isMuted, this.analyserNode.connect(this.outputGainNode), this.outputGainNode.connect(this.audioContext.destination), this.selectedOutputDeviceId && k(this.audioContext, this.selectedOutputDeviceId).catch(() => {}), this.callbacks.onStateChange?.();
	}
	toggleMute() {
		this.setMuted(!this.isMuted);
	}
	setMuted(e) {
		this.isMuted !== e && (this.isMuted = e, this.outputGainNode && (this.outputGainNode.gain.value = +!this.isMuted), this.callbacks.onStateChange?.());
	}
	deferPlayback(e) {
		if (!this.audioContext || e <= 0) return;
		let t = this.audioContext.currentTime + e;
		this.nextPlayTime < t && (this.nextPlayTime = t);
	}
	feed(e) {
		let t = e.byteLength & -2;
		if (t === 0 || (this.audioContext || this.init(this.sampleRate), !this.audioContext || !this.analyserNode)) return;
		this.audioContext.state === "suspended" ? this.tryResumeContext() : this.playbackBlocked && this.setPlaybackBlocked(!1), this.hasReceivedAudio || (this.hasReceivedAudio = !0, this.callbacks.onStateChange?.());
		let n = t === e.byteLength ? e : e.slice(0, t), r = new Int16Array(n), i = this.audioContext.createBuffer(1, r.length, this.sampleRate), a = i.getChannelData(0);
		for (let e = 0; e < r.length; e++) a[e] = r[e] / 32768;
		this.audioQueue.push(i), this.schedulePlayback();
	}
	flushAndInterrupt() {
		let e = this.activeSources.size > 0;
		this.audioQueue = [];
		for (let e of this.activeSources) try {
			e.stop(), e.disconnect();
		} catch {}
		this.activeSources.clear(), this.nextPlayTime = 0, e && this.callbacks.onPlayingChange?.(!1);
	}
	destroy() {
		this.destroyContext(), this.hasReceivedAudio = !1;
	}
	destroyContext() {
		this.flushAndInterrupt(), this.setPlaybackBlocked(!1), this.analyserNode = null, this.outputGainNode = null, this.audioContext && this.audioContext.state !== "closed" && this.audioContext.close().catch(() => {}), this.audioContext = null;
	}
	tryResumeContext() {
		let e = this.audioContext;
		return e ? e.resume().then(() => {
			if (this.audioContext !== e) return;
			let t = e.state === "running";
			this.setPlaybackBlocked(!t), t && this.activeSources.size > 0 && this.callbacks.onPlayingChange?.(!0);
		}).catch((t) => {
			this.audioContext === e && this.setPlaybackBlocked(!0, t);
		}) : Promise.resolve();
	}
	setPlaybackBlocked(e, t) {
		this.playbackBlocked !== e && (this.playbackBlocked = e, e && this.activeSources.size > 0 ? this.callbacks.onPlayingChange?.(!1) : !e && this.activeSources.size > 0 && this.callbacks.onPlayingChange?.(!0), this.callbacks.onPlaybackBlocked?.(e, t), this.callbacks.onStateChange?.());
	}
	schedulePlayback() {
		if (!this.audioContext || !this.analyserNode || this.audioQueue.length === 0) return;
		let e = this.activeSources.size === 0, t = this.audioContext.currentTime;
		for (this.nextPlayTime < t && (this.nextPlayTime = t); this.audioQueue.length > 0;) {
			let e = this.audioQueue.shift(), t = this.audioContext.createBufferSource();
			t.buffer = e, t.connect(this.analyserNode), t.onended = () => {
				this.activeSources.delete(t), this.activeSources.size === 0 && this.callbacks.onPlayingChange?.(!1);
			}, this.activeSources.add(t), t.start(this.nextPlayTime), this.nextPlayTime += e.duration;
		}
		e && this.activeSources.size > 0 && !this.playbackBlocked && this.callbacks.onPlayingChange?.(!0);
	}
};
// ts/reconnect.ts
function cn(e) {
	if (!e) return {
		enabled: !1,
		maxAttempts: 0,
		initialDelayMs: 500,
		maxDelayMs: 15e3,
		backoffMultiplier: 2,
		jitterRatio: .25,
		random: Math.random
	};
	let t = e === !0 ? {} : e;
	return {
		enabled: t.enabled !== !1,
		maxAttempts: Math.max(0, Math.floor(t.maxAttempts ?? 5)),
		initialDelayMs: Math.max(0, t.initialDelayMs ?? 500),
		maxDelayMs: Math.max(t.initialDelayMs ?? 500, t.maxDelayMs ?? 15e3),
		backoffMultiplier: Math.max(1, t.backoffMultiplier ?? 2),
		jitterRatio: Math.min(1, Math.max(0, t.jitterRatio ?? .25)),
		random: t.random ?? Math.random
	};
}
function ln(e, t) {
	let n = Math.max(0, e - 1), r = Math.min(t.maxDelayMs, t.initialDelayMs * t.backoffMultiplier ** +n);
	if (t.jitterRatio <= 0 || r <= 0) return Math.round(r);
	let i = r * t.jitterRatio, a = (t.random() * 2 - 1) * i;
	return Math.max(0, Math.round(r + a));
}
function un(e, t) {
	return t && t.trim() === "Session limit reached" ? !0 : e === 1e3 || e === 1007 || e === 1008 || e === 1009;
}
// ts/live-session.ts
var dn = class extends EventTarget {
	constructor(e = {}) {
		super(), this.micRms = 0, this.lastWarning = "", this.lastMediaError = null, this.attachedVideoEl = null, this.inFlightPageTools = /* @__PURE__ */ new Map(), this.hudChannels = /* @__PURE__ */ new Set(), this.preservedMicStream = null, this.connectGeneration = 0, this.preConnectStatus = "", this.ticketAbortController = null, this.authConfigCache = /* @__PURE__ */ new Map(), this.lastConnectOptions = null, this.reconnectTimer = null, this.reconnectAttempts = 0, this.userInitiatedDisconnect = !1, this.lastResumptionHandle = "", this.lastResumable = !1, this.selectedInputDeviceId = "", this.selectedOutputDeviceId = "", this.selectedVideoDeviceId = "", this.initOpts = e, this.mode = e.mode ?? "audio", e.transport ? (this.activeTransport = e.transport, e.transport instanceof D ? (this.socket = e.transport.client, this.socketTransport = e.transport) : (this.socket = new E(), this.socketTransport = new D(this.socket))) : (this.socket = new E(), this.socketTransport = new D(this.socket), this.activeTransport = this.socketTransport), this.chime = new ie(e.chimePreset ?? "soft"), this.toolHost = e.toolHost ?? null, this.mic = new on({
			workletUrl: e.workletUrl,
			onStateChange: () => {
				this.mic.isRecording || (this.micRms = 0), this.emitChange();
			},
			onRmsLevel: (e) => {
				this.handleRmsLevel(e);
			},
			onError: (e) => {
				let t = this.recordMediaError("mic", e);
				this.emitWarning(t.message), this.initOpts.onError?.("mic", e);
			},
			onAudioStreamEnd: () => {
				this.activeTransport.isConnected && !this.activeTransport.isTerminating && this.activeTransport.sendAudioStreamEnd();
			}
		}), this.pcmPlayer = new sn({
			onStateChange: () => this.emitChange(),
			onPlayingChange: () => this.emitChange(),
			onPlaybackBlocked: (e, t) => {
				if (e) {
					let e = this.recordMediaError("audio", t ?? new DOMException("Autoplay blocked", "NotAllowedError"));
					this.emitWarning(e.message);
				}
				this.emitChange();
			}
		}), this.fmp4Player = new le({
			onFirstChunk: () => {
				this.onFirstVideoChunkCb?.(), this.emitChange();
			},
			onPlayingChange: () => this.emitChange(),
			onPlaybackBlocked: (e, t) => {
				e && this.recordMediaError("video", t ?? new DOMException("Autoplay blocked", "NotAllowedError")), this.emitChange();
			},
			onWarning: (e) => {
				this.emitWarning(e);
			},
			onError: (e) => {
				this.recordMediaError("video", e), this.initOpts.onError?.("video", e);
			}
		}), this.vision = new h({
			intervalMs: e.visionIntervalMs ?? 1e3,
			getMaxFrameBytes: () => this.activeTransport instanceof U ? this.activeTransport.maxVideoFrameBytes : void 0,
			onStateChange: () => this.emitChange(),
			onError: (e, t) => {
				let n = this.recordMediaError(e, t);
				this.emitWarning(n.message), this.initOpts.onError?.(e, t);
			}
		});
	}
	get transport() {
		return this.activeTransport;
	}
	get capabilities() {
		return this.activeTransport.capabilities;
	}
	get status() {
		return this.preConnectStatus || this.activeTransport.status;
	}
	get isConnected() {
		return this.activeTransport.isConnected;
	}
	get isConnecting() {
		if (this.preConnectStatus) return !0;
		if (this.activeTransport.isTerminating) return !1;
		let e = this.activeTransport.status;
		return e === "Reconnecting..." || !this.activeTransport.isConnected && (e === "Connecting..." || e === "Negotiating...");
	}
	get isPlaying() {
		return this.activeTransport instanceof U ? this.activeTransport.isPlaying : this.mode === "avatar" ? this.fmp4Player.isPlaying : this.pcmPlayer.isPlaying;
	}
	get isPlaybackBlocked() {
		return this.activeTransport instanceof U ? this.activeTransport.isPlaybackBlocked : this.mode === "avatar" ? this.fmp4Player.isPlaybackBlocked : this.pcmPlayer.isPlaybackBlocked;
	}
	get isAgentSpeaking() {
		if (!this.isConnected) return !1;
		if (this.isPlaying) return !0;
		let e = this.transcript.at(-1);
		return !!(e && e.type === "assistant" && e.isPartial);
	}
	get agentState() {
		return this.isReconnecting ? "reconnecting" : this.isConnecting ? "connecting" : this.isConnected ? this.isAgentSpeaking ? "speaking" : this.inFlightPageTools.size > 0 || this.interactionStatus === "in_progress" ? "thinking" : "listening" : "disconnected";
	}
	get isTerminating() {
		return this.activeTransport.isTerminating;
	}
	get reconnectAttempt() {
		return this.reconnectAttempts;
	}
	get isReconnecting() {
		return this.reconnectTimer !== null || this.preConnectStatus === "Reconnecting..." || this.activeTransport.status === "Reconnecting...";
	}
	get transcript() {
		return this.activeTransport.transcript;
	}
	get rollingCaptions() {
		return this.activeTransport instanceof U ? this.activeTransport.rollingCaptions : null;
	}
	get usage() {
		return this.activeTransport instanceof U ? this.activeTransport.usage : null;
	}
	get sessionModel() {
		return this.activeTransport.sessionModel;
	}
	get sessionLocation() {
		return this.activeTransport.sessionLocation;
	}
	get interactionStatus() {
		return this.activeTransport.interactionStatus;
	}
	get resumptionHandle() {
		return this.activeTransport.resumptionHandle;
	}
	get resumable() {
		return this.activeTransport.resumable;
	}
	get isRecording() {
		return this.activeTransport instanceof U ? this.activeTransport.isConnected && this.activeTransport.hasMicTrack && !this.activeTransport.isMicMuted : this.mic.isRecording;
	}
	get isMuted() {
		return this.activeTransport instanceof U ? this.activeTransport.isMuted : this.mode === "avatar" ? this.attachedVideoEl?.muted ?? !1 : this.pcmPlayer.isMuted;
	}
	get isCameraActive() {
		return this.vision.isCameraActive;
	}
	get isScreenShareActive() {
		return this.vision.isScreenShareActive;
	}
	get hasVideoTrack() {
		return this.activeTransport instanceof U && this.activeTransport.hasVideoTrack;
	}
	async resumePlayback() {
		let e = !1;
		return e = this.activeTransport instanceof U ? await this.activeTransport.resumePlayback() : this.mode === "avatar" ? await this.fmp4Player.resumePlayback() : await this.pcmPlayer.resumePlayback(), this.emitChange(), e;
	}
	recoverVideoPlayback() {
		let e = this.fmp4Player.recover();
		return this.emitChange(), e;
	}
	async getConnectionStats() {
		return this.activeTransport instanceof U ? this.activeTransport.getConnectionStats() : null;
	}
	attachVideoElement(e) {
		this.attachedVideoEl = e, e ? (this.fmp4Player.attach(e), this.selectedOutputDeviceId && k(e, this.selectedOutputDeviceId).catch(() => {})) : this.fmp4Player.destroy();
	}
	async listMediaDevices() {
		return O();
	}
	watchMediaDevices(e) {
		return it((t) => {
			e(t), this.dispatchEvent(new CustomEvent("deviceschange", { detail: t }));
		});
	}
	async setInputDevice(e) {
		let t = (e ?? "").trim();
		if (this.selectedInputDeviceId = t, this.mic.selectedDeviceId = t, this.activeTransport instanceof U) {
			let e = await this.activeTransport.setInputDevice(t);
			return this.emitChange(), e;
		}
		return await this.mic.setDeviceId(t), this.emitChange(), !0;
	}
	async setOutputDevice(e) {
		let t = (e ?? "").trim();
		this.selectedOutputDeviceId = t;
		let n = !1;
		return n = this.activeTransport instanceof U ? await this.activeTransport.setOutputDevice(t) : this.mode === "avatar" && this.attachedVideoEl ? await k(this.attachedVideoEl, t) : await this.pcmPlayer.setOutputDevice(t), this.emitChange(), n;
	}
	async setVideoDevice(e) {
		let t = (e ?? "").trim();
		this.selectedVideoDeviceId = t, await this.vision.setCameraDevice(t), this.emitChange();
	}
	createHudChannel(e) {
		if (this.activeTransport instanceof U) {
			let t = this.activeTransport.createHudChannel(e);
			return this.hudChannels.add(t), t;
		}
		return null;
	}
	async setVideoTrack(e) {
		this.activeTransport instanceof U && (await this.activeTransport.setVideoTrack(e), this.emitChange());
	}
	resolveTransportKind(e) {
		return e.transport === "webrtc" || e.transport === "websocket" ? e.transport : e.transport === "auto" ? e.duplex !== void 0 || e.webrtc !== void 0 || typeof e.endpoint == "string" && e.endpoint.startsWith("/api/") || typeof e.initialPayload?.liveModel == "string" && e.initialPayload.liveModel.trim().startsWith("gemini-live-duplex") ? "webrtc" : "websocket" : this.initOpts.transport?.kind === "webrtc" ? "webrtc" : "websocket";
	}
	handleRmsLevel(e) {
		this.micRms = e;
		for (let t of this.hudChannels) t.updateMicRms(e);
		this.initOpts.onRmsLevel?.(e), this.dispatchEvent(new CustomEvent("rms", { detail: e }));
	}
	clearAuthConfigCache() {
		this.authConfigCache.clear();
	}
	clearWarning() {
		this.lastWarning && (this.lastWarning = "", this.emitChange());
	}
	async connect(e = {}) {
		this.clearReconnectTimer(), this.userInitiatedDisconnect = !1, this.reconnectAttempts = 0, this.lastConnectOptions = e, await this.connectAttempt(e, "Connecting...");
	}
	async connectAttempt(e, t) {
		let n = ++this.connectGeneration;
		this.preConnectStatus = t, t === "Connecting..." && this.clearWarning(), this.abortTicketFetch(), this.abortInFlightTools(), e.mode && (this.mode = e.mode), this.onFirstVideoChunkCb = e.onFirstVideoChunk, this.emitChange();
		try {
			await this.connectInternal(e, n);
		} finally {
			n === this.connectGeneration && this.preConnectStatus && (this.preConnectStatus = "", this.emitChange());
		}
	}
	async connectInternal(e, t) {
		let n = (t) => {
			e.webrtc?.onRmsLevel?.(t), this.handleRmsLevel(t);
		}, i = (t) => {
			e.webrtc?.onUsage?.(t), e.onUsage?.(t), this.dispatchEvent(new CustomEvent("usage", { detail: t })), this.emitChange();
		}, o = (t) => {
			e.webrtc?.onStep?.(t), e.onStep?.(t), this.dispatchEvent(new CustomEvent("step", { detail: t }));
		};
		if (this.resolveTransportKind(e) === "webrtc") {
			this.preservedMicStream && (e.webrtc?.captureMic === !1 || e.webrtc?.micStream !== void 0 && e.webrtc.micStream !== this.preservedMicStream) && this.releasePreservedMic();
			let t = e.webrtc?.micStream ?? (this.preservedMicStream && this.preservedMicStream.getAudioTracks().some((e) => e.readyState !== "ended") ? this.preservedMicStream : void 0);
			(this.activeTransport.kind !== "webrtc" || e.webrtc !== void 0 || t !== void 0) && (this.activeTransport.cleanup(), this.activeTransport = new U({
				...e.webrtc,
				...t === void 0 ? {} : { micStream: t },
				onRmsLevel: n,
				onUsage: i,
				onStep: o,
				onPlaybackBlocked: (t, n) => {
					e.webrtc?.onPlaybackBlocked?.(t, n), t && this.recordMediaError("audio", n ?? new DOMException("Autoplay blocked", "NotAllowedError")), this.emitChange();
				}
			}));
		} else this.activeTransport.kind !== "websocket" && (this.releasePreservedMic(), this.activeTransport.cleanup(), this.activeTransport = this.socketTransport);
		let s = this.activeTransport instanceof U ? this.activeTransport : null;
		s && (this.mic.stop({ emitAudioStreamEnd: !1 }), s.setMicMuted(e.autoStartMic === !1)), e.videoElement === void 0 ? !s && this.mode === "avatar" && this.attachedVideoEl && this.fmp4Player.attach(this.attachedVideoEl) : this.attachVideoElement(e.videoElement), !s && this.mode === "audio" && this.pcmPlayer.init(24e3);
		let c = {};
		e.thinkingBudget !== void 0 && (c.thinkingBudget = e.thinkingBudget), e.thinkingLevel !== void 0 && (c.thinkingLevel = e.thinkingLevel), e.includeThoughts !== void 0 && (c.includeThoughts = e.includeThoughts), e.sessionResumption !== void 0 && (c.sessionResumption = e.sessionResumption), e.resumptionHandle !== void 0 && (c.resumptionHandle = e.resumptionHandle), e.resumptionTransparent !== void 0 && (c.resumptionTransparent = e.resumptionTransparent), e.turnCoverage !== void 0 && (c.turnCoverage = e.turnCoverage), e.mediaResolution !== void 0 && (c.mediaResolution = e.mediaResolution), e.duplex && (e.duplex.backchannel && (c.backchannel = e.duplex.backchannel), e.duplex.interruption && (c.interruption = e.duplex.interruption), e.duplex.silentSeedInput !== void 0 && (c.silentSeedInput = e.duplex.silentSeedInput), e.duplex.enableVisualHud !== void 0 && (c.enableVisualHud = e.duplex.enableVisualHud), e.duplex.greetFirst !== void 0 && (c.greetFirst = e.duplex.greetFirst), e.duplex.standbyIdleTimeoutSeconds !== void 0 && (c.standbyIdleTimeoutSeconds = e.duplex.standbyIdleTimeoutSeconds));
		let l = e.initialPayload === null ? Object.keys(c).length > 0 ? { ...c } : void 0 : {
			...e.initialPayload ?? {},
			...c
		}, u = this.activeTransport.kind === "webrtc" ? "/api/live/duplex" : this.mode === "avatar" ? "/ws" : "/ws/live", d = e.url, f = e.endpoint ?? u, p = e.ticketEndpoint, m = e.ticketQueryParam, h = !!(e.advertisePageTools && this.toolHost), g = this.activeTransport.kind === "websocket" && e.getTicket === void 0 && p === void 0 && e.authConfigEndpoint !== void 0, _, v;
		if (h && g && this.toolHost ? [_, v] = await Promise.all([this.toolHost.list(), this.resolveAuthConfig(e, t)]) : h && this.toolHost ? _ = await this.toolHost.list() : g && (v = await this.resolveAuthConfig(e, t)), t !== this.connectGeneration) return;
		_ !== void 0 && (l = {
			...l ?? {},
			tools: _
		});
		let y = null;
		if (g) {
			if (v == null) return;
			if (y = (e.authConfigEndpoint ?? "").trim(), v.ticketAuth) {
				if (v.ticketEndpoint) p = v.ticketEndpoint, m ??= v.ticketQueryParam;
				else {
					let e = "Server requires a WebSocket authentication ticket, but no ticket issuer endpoint is configured.";
					throw this.emitWarning(e), Error(e);
				}
			}
		}
		if (this.activeTransport.kind === "websocket" && (e.getTicket !== void 0 || p !== void 0)) {
			let n;
			try {
				n = await this.acquireWebSocketTicket({
					...e,
					ticketEndpoint: p,
					ticketQueryParam: m
				}, t);
			} catch (e) {
				throw y && e instanceof r && e.status === 404 && this.authConfigCache.delete(y), e;
			}
			if (n === null || t !== this.connectGeneration) return;
			let i = m ?? "ticket";
			d === void 0 ? f = a(f, n, i) : d = a(d, n, i);
		}
		if (t !== this.connectGeneration) return;
		let b = {
			url: d,
			endpoint: f,
			headers: e.headers,
			initialPayload: l,
			terminateTimeoutMs: e.terminateTimeoutMs,
			onRmsLevel: n,
			onUsage: i,
			onStep: o,
			onMediaConfig: (e) => {
				if (e.mimeType === "video/mp4") this.mode = "avatar", this.attachedVideoEl && !this.fmp4Player.isAttached && this.fmp4Player.attach(this.attachedVideoEl), typeof e.codecs == "string" && this.fmp4Player.setCodec(e.codecs);
				else if (typeof e.mimeType == "string" && e.mimeType.startsWith("audio/pcm")) {
					this.mode = "audio";
					let t = typeof e.sampleRate == "number" ? e.sampleRate : 24e3;
					this.pcmPlayer.init(t);
				}
				this.emitChange();
			},
			onBinaryFrame: (e) => {
				this.mode === "avatar" ? this.fmp4Player.appendChunk(new Uint8Array(e)) : this.pcmPlayer.feed(e);
			},
			onToolCall: (t) => {
				e.onToolCall?.(t), this.maybeExecutePageTool(t);
			},
			onToolCallCancellation: (e) => {
				for (let t of e) this.inFlightPageTools.get(t)?.abort(), this.inFlightPageTools.delete(t);
			},
			onToolsRejected: (t) => {
				e.onToolsRejected?.(t), this.dispatchEvent(new CustomEvent("toolsrejected", { detail: t }));
			},
			onToolTiming: (t, n) => {
				e.onToolTiming ? e.onToolTiming(t) : n && e.onCustomMessage?.(n), this.dispatchEvent(new CustomEvent("tooltiming", { detail: t }));
			},
			onSandboxStep: (t, n) => {
				e.onSandboxStep ? e.onSandboxStep(t) : n && e.onCustomMessage?.(n), this.dispatchEvent(new CustomEvent("sandboxstep", { detail: t }));
			},
			onSandboxArtifact: (t, n) => {
				e.onSandboxArtifact ? e.onSandboxArtifact(t) : n && e.onCustomMessage?.(n), this.dispatchEvent(new CustomEvent("sandboxartifact", { detail: t }));
			},
			onGroundingMetadata: (t, n) => {
				e.onGroundingMetadata ? e.onGroundingMetadata(t) : n && e.onCustomMessage?.(n), this.dispatchEvent(new CustomEvent("grounding", { detail: t }));
			},
			onPong: e.onPong,
			onInterrupted: () => {
				this.mode === "avatar" ? this.fmp4Player.flushAndAbort() : this.pcmPlayer.flushAndInterrupt();
			},
			onTurnComplete: () => {
				this.mode === "avatar" && this.fmp4Player.notifyTurnComplete(), e.onTurnComplete?.();
			},
			onThought: (t) => {
				e.onThought?.(t), this.dispatchEvent(new CustomEvent("thought", { detail: t }));
			},
			onInteractionStatus: (t) => {
				e.onInteractionStatus?.(t), this.dispatchEvent(new CustomEvent("interactionstatus", { detail: t }));
			},
			onGenerationComplete: () => {
				e.onGenerationComplete?.(), this.dispatchEvent(new Event("generationcomplete"));
			},
			onSessionResumptionUpdate: (t) => {
				t.resumable && t.newHandle ? (this.lastResumptionHandle = t.newHandle, this.lastResumable = !0) : t.resumable || (this.lastResumable = !1), e.onSessionResumptionUpdate?.(t), this.dispatchEvent(new CustomEvent("sessionresumptionupdate", { detail: t }));
			},
			onGoAway: (t) => {
				e.onGoAway?.(t), this.dispatchEvent(new CustomEvent("goaway", { detail: t }));
			},
			onProactiveAlert: (t) => {
				if (this.mode === "audio" && !(this.activeTransport instanceof U) && (this.pcmPlayer.init(24e3), this.pcmPlayer.context)) {
					let e = this.chime.playAmbientCue(this.pcmPlayer.context);
					this.pcmPlayer.deferPlayback(e);
				}
				e.onProactiveAlert?.(t), this.dispatchEvent(new CustomEvent("alert", { detail: t })), this.emitChange();
			},
			onCustomMessage: e.onCustomMessage,
			onBeforeTerminate: () => {
				this.mic.stop({ emitAudioStreamEnd: !1 }), this.vision.stopAll(), this.stopHudChannels(), this.abortInFlightTools();
			},
			onWarning: (e) => {
				this.emitWarning(e);
			},
			onStateChange: () => {
				this.activeTransport.isConnected && (this.reconnectAttempts = 0), (this.activeTransport.sessionMode === "avatar" || this.activeTransport.sessionMode === "audio") && (this.mode = this.activeTransport.sessionMode), this.emitChange();
			},
			onDisconnected: () => {
				this.mic.stop({ emitAudioStreamEnd: !1 }), this.micRms = 0, this.vision.stopAll(), this.stopHudChannels(), this.abortInFlightTools(), this.pcmPlayer.destroy(), this.fmp4Player.destroy(), this.maybeScheduleReconnect(e) || (e.onDisconnected?.(), this.dispatchEvent(new Event("disconnect")), this.emitChange());
			}
		};
		t === this.connectGeneration && (this.preConnectStatus = "");
		try {
			await this.activeTransport.connect(b);
		} catch (e) {
			if (t === this.connectGeneration && !this.lastWarning) {
				let t = e instanceof Error && e.message ? e.message : "Failed to connect to Gemini Live.";
				this.emitWarning(t);
			}
			throw e;
		}
		t === this.connectGeneration && !s && e.autoStartMic !== !1 && await this.startMic();
	}
	async startMic() {
		if (this.activeTransport instanceof U) {
			try {
				await this.activeTransport.enableMic();
			} catch (e) {
				let t = this.recordMediaError("mic", e);
				this.emitWarning(t.message), this.initOpts.onError?.("mic", e);
			}
			this.emitChange();
		} else await this.mic.start((e) => this.activeTransport.sendAudioChunk(e));
	}
	stopMic() {
		this.activeTransport instanceof U ? (this.activeTransport.setMicMuted(!0), this.emitChange()) : this.mic.stop();
	}
	async toggleMic() {
		this.activeTransport instanceof U ? this.isRecording ? (this.activeTransport.setMicMuted(!0), this.emitChange()) : await this.startMic() : await this.mic.toggle((e) => this.activeTransport.sendAudioChunk(e));
	}
	setMuted(e) {
		this.activeTransport instanceof U && this.activeTransport.setMuted(e), this.pcmPlayer.setMuted(e), this.attachedVideoEl && (this.attachedVideoEl.muted = e), this.emitChange();
	}
	toggleMute() {
		this.setMuted(!this.isMuted);
	}
	async toggleCamera(e) {
		await this.vision.toggleCamera((e) => this.activeTransport.sendVideoFrame(e), e);
	}
	async toggleScreenShare(e) {
		await this.vision.toggleScreenShare((e) => this.activeTransport.sendVideoFrame(e), e);
	}
	stopVision() {
		this.vision.stopAll(), this.activeTransport instanceof U && this.activeTransport.hasVideoTrack && (this.activeTransport.setVideoTrack(null), this.emitChange());
	}
	sendText(e) {
		return this.activeTransport.sendText(e);
	}
	sendVideoFrame(e, t = "image/jpeg", n) {
		return !e || !this.isConnected || this.isTerminating ? !1 : this.activeTransport.sendVideoFrame(e, t, n) !== !1;
	}
	sendPayload(e) {
		this.activeTransport.sendPayload(e);
	}
	updateContext(e) {
		return this.activeTransport.sendContextUpdate(e);
	}
	sendAudioStreamEnd() {
		return this.activeTransport.sendAudioStreamEnd();
	}
	terminate() {
		this.userInitiatedDisconnect = !0, this.clearReconnectTimer(), this.connectGeneration++, this.preConnectStatus = "", this.abortTicketFetch(), this.stopHudChannels(), this.releasePreservedMic(), this.activeTransport.terminate();
	}
	disconnect(e) {
		if (this.userInitiatedDisconnect = !0, this.clearReconnectTimer(), this.connectGeneration++, this.preConnectStatus = "", this.abortTicketFetch(), this.stopHudChannels(), e?.preserveMic && this.activeTransport instanceof U) {
			let e = this.activeTransport.detachMicStream();
			e && (this.preservedMicStream && this.preservedMicStream !== e && this.releasePreservedMic(), this.preservedMicStream = e);
		} else this.releasePreservedMic();
		this.activeTransport.disconnect();
	}
	clearReconnectTimer() {
		this.reconnectTimer !== null && (clearTimeout(this.reconnectTimer), this.reconnectTimer = null);
	}
	maybeScheduleReconnect(e) {
		if (this.userInitiatedDisconnect) return !1;
		let t = cn(e.reconnect);
		if (!t.enabled || this.reconnectAttempts >= t.maxAttempts || this.activeTransport.kind === "websocket" && un(this.socket.lastCloseCode, this.socket.lastCloseReason)) return !1;
		let n = ++this.reconnectAttempts, r = ln(n, t), i = {
			attempt: n,
			maxAttempts: t.maxAttempts,
			delayMs: r
		};
		this.preConnectStatus = "Reconnecting...", e.onReconnecting?.(i), this.dispatchEvent(new CustomEvent("reconnecting", { detail: i })), this.emitChange();
		let a = this.lastConnectOptions ?? e;
		return this.reconnectTimer = setTimeout(() => {
			if (this.reconnectTimer = null, this.userInitiatedDisconnect) return;
			let e = this.lastResumable && this.lastResumptionHandle ? {
				...a,
				resumptionHandle: this.lastResumptionHandle
			} : { ...a };
			this.connectAttempt(e, "Reconnecting...").catch(() => {
				this.userInitiatedDisconnect || this.maybeScheduleReconnect(a) || (this.preConnectStatus = "", a.onDisconnected?.(), this.dispatchEvent(new Event("disconnect")), this.emitChange());
			});
		}, r), !0;
	}
	releasePreservedMic() {
		if (this.preservedMicStream) {
			for (let e of this.preservedMicStream.getTracks()) e.stop();
			this.preservedMicStream = null;
		}
	}
	async resolveAuthConfig(e, t) {
		let r = (e.authConfigEndpoint ?? "").trim(), i = r ? this.authConfigCache.get(r) : void 0;
		if (i) return i;
		let a = new AbortController();
		this.ticketAbortController = a;
		let o = e.authConfigFetchInit?.signal, s = () => {
			a.abort(o?.reason);
		};
		o && (o.aborted ? a.abort(o.reason) : o.addEventListener("abort", s, { once: !0 }));
		try {
			let i = await n(e.authConfigEndpoint, {
				...e.authConfigFetchInit,
				signal: a.signal
			});
			return t !== this.connectGeneration || a.signal.aborted ? null : (r && this.authConfigCache.set(r, i), i);
		} catch (e) {
			if (t !== this.connectGeneration || a.signal.aborted) return null;
			let n = e instanceof Error && e.message ? e.message : "Failed to fetch authentication configuration.";
			throw this.emitWarning(n), e;
		} finally {
			o && o.removeEventListener("abort", s), this.ticketAbortController === a && (this.ticketAbortController = null);
		}
	}
	async acquireWebSocketTicket(e, t) {
		let n = new AbortController();
		this.ticketAbortController = n;
		let r = e.ticketFetchInit?.signal, a = () => {
			n.abort(r?.reason);
		};
		r && (r.aborted ? n.abort(r.reason) : r.addEventListener("abort", a, { once: !0 }));
		try {
			let r;
			if (r = e.getTicket ? await e.getTicket() : (await i(e.ticketEndpoint, {
				...e.ticketFetchInit,
				signal: n.signal
			})).ticket, t !== this.connectGeneration || n.signal.aborted) return null;
			let a = typeof r == "string" ? r.trim() : "";
			if (!a) throw Error("WebSocket ticket provider returned an empty ticket.");
			return a;
		} catch (e) {
			if (t !== this.connectGeneration || n.signal.aborted) return null;
			let r = e instanceof Error && e.message ? e.message : "Failed to acquire WebSocket authentication ticket.";
			throw this.emitWarning(r), e;
		} finally {
			r && r.removeEventListener("abort", a), this.ticketAbortController === n && (this.ticketAbortController = null);
		}
	}
	abortTicketFetch() {
		this.ticketAbortController &&= (this.ticketAbortController.abort(), null);
	}
	async maybeExecutePageTool(e) {
		if (!this.toolHost || e.result !== void 0) return;
		let t = typeof e.id == "string" ? e.id : "", n = typeof e.name == "string" ? e.name : "";
		if (!n || !this.toolHost.isRegistered(n)) return;
		let r = e.args && typeof e.args == "object" && !Array.isArray(e.args) ? e.args : {}, i = new AbortController();
		t && (this.inFlightPageTools.get(t)?.abort(), this.inFlightPageTools.set(t, i));
		let a = performance.now(), o = await this.toolHost.callWithOutput(n, r, i.signal, "live");
		i.signal.aborted || (!t || this.inFlightPageTools.delete(t)) && this.activeTransport.sendToolResult(t, n, o.result, {
			imageDataUrl: o.imageDataUrl,
			execMs: Math.round(performance.now() - a),
			...o.scheduling === void 0 ? {} : { scheduling: o.scheduling },
			...o.willContinue === void 0 ? {} : { willContinue: o.willContinue }
		});
	}
	stopHudChannels() {
		for (let e of this.hudChannels) e.stop();
		this.hudChannels.clear();
	}
	abortInFlightTools() {
		for (let e of this.inFlightPageTools.values()) e.abort();
		this.inFlightPageTools.clear();
	}
	recordMediaError(e, t) {
		let n = ut(t, e);
		return this.lastMediaError = n, this.initOpts.onMediaError?.(n), this.dispatchEvent(new CustomEvent("mediaerror", { detail: n })), n;
	}
	emitWarning(e) {
		this.lastWarning = e, this.initOpts.onWarning?.(e), this.dispatchEvent(new CustomEvent("warning", { detail: e })), this.emitChange();
	}
	emitChange() {
		this.initOpts.onStateChange?.(), this.dispatchEvent(new Event("change"));
	}
}, er = "https://www.gstatic.com/pantheon/images/aiplatform/vertex_ai_studio/avatars", tr = "gemini-3.8-live", nr = "gemini-live-1", rr = "gemini-live-duplex-1", ir = "gemini-4-live", ar = tr, or = nr, sr = ar, cr = [
	"Ben",
	"Carmen",
	"Ingrid",
	"Jay",
	"Kai",
	"Kira",
	"Leo",
	"Paul",
	"Piper",
	"Sam",
	"Vera"
], lr = /* @__PURE__ */ "Achernar.Achird.Algenib.Algieba.Alnilam.Aoede.Autonoe.Callirrhoe.Charon.Despina.Enceladus.Erinome.Fenrir.Gacrux.Iapetus.Kore.Laomedeia.Leda.Orus.Puck.Pulcherrima.Rasalgethi.Sadachbia.Sadaltager.Schedar.Sulafat.Umbriel.Vindemiatrix.Zephyr.Zubenelgenubi".split("."), ur = {
	Ben: "Puck",
	Carmen: "Laomedeia",
	Ingrid: "Kore",
	Jay: "Puck",
	Kai: "Fenrir",
	Kira: "Aoede",
	Leo: "Orus",
	Paul: "Charon",
	Piper: "Autonoe",
	Sam: "Schedar",
	Vera: "Erinome"
};
function dr(e) {
	return cr.includes(e.trim());
}
function ei(e) {
	return lr.includes(e.trim());
}
function ti(e) {
	return ur[e.trim()] ?? "";
}
function ni(e) {
	let t = e.trim().toLowerCase();
	return `${er}/${t === "carmen" ? "carmen_2.png" : `${t}.png`}`;
}
var ri = Object.freeze({
	responsiveAssistant: Object.freeze({
		backchannel: "LOW",
		interruption: "HIGH"
	}),
	storyteller: Object.freeze({
		backchannel: "HIGH",
		interruption: "LOW"
	}),
	quietListener: Object.freeze({
		backchannel: "LOW",
		interruption: "LOW"
	}),
	collaborativePair: Object.freeze({
		backchannel: "HIGH",
		interruption: "HIGH"
	})
}), ii = Object.freeze({
	user: "You",
	assistant: "Assistant",
	tool: "Tool"
});
function G(e, t) {
	return t?.[e]?.trim() || (ii[e] ?? "Assistant");
}
var ai = /* @__PURE__ */ new WeakMap();
function oi(e) {
	return e.interimText ? e.text ? `${e.text} ${e.interimText}` : e.interimText : e.text;
}
function si(e, t) {
	e.getAttribute("role") !== "log" && e.setAttribute("role", "log"), e.getAttribute("aria-live") !== "polite" && e.setAttribute("aria-live", "polite"), e.getAttribute("aria-relevant") !== "additions text" && e.setAttribute("aria-relevant", "additions text"), e.hasAttribute("aria-atomic") && e.removeAttribute("aria-atomic");
	let n = t.ariaLabel ?? "Conversation transcript";
	t.ariaLabel === void 0 && e.hasAttribute("aria-label") || e.setAttribute("aria-label", n), t.focusable !== !1 && !e.hasAttribute("tabindex") && e.setAttribute("tabindex", "0");
}
function ci(e, t, n, r) {
	let i = r.turnClassName ?? "turn", a = r.speakerClassName ?? "turn-speaker", o = r.textClassName ?? "turn-text", s = e.createElement("div");
	s.className = `${i} ${t.type}`, s.dataset.speaker = t.type, t.isPartial && (s.dataset.partial = "true");
	let c = e.createElement("div");
	c.className = a, c.textContent = n.speakerLabel;
	let l = e.createElement("div");
	return l.className = o, l.dataset.transcriptText = "", l.textContent = n.text, s.append(c, l), {
		element: s,
		textElement: l
	};
}
function li(e) {
	return e instanceof HTMLElement ? {
		element: e,
		textElement: e.querySelector("[data-transcript-text]") ?? e
	} : {
		element: e.element,
		textElement: e.textElement ?? e.element.querySelector("[data-transcript-text]") ?? e.element
	};
}
function ui(e, t, n = {}) {
	si(e, n);
	let r = ai.get(e);
	r || (r = { rendered: [] }, ai.set(e, r));
	let i = n.scrollContainer ?? e, a = Math.max(0, n.autoScrollThresholdPx ?? 48), o = r.rendered.length === 0 || i.scrollHeight - i.scrollTop - i.clientHeight <= a, s = t.length < r.rendered.length || r.rendered.some((e, n) => e.type !== t[n]?.type);
	if (s) {
		for (let e of r.rendered) e.element.remove();
		r.rendered = [];
	}
	let c = s && t.length > 0;
	for (let e = 0; e < r.rendered.length; e++) {
		let i = t[e], a = r.rendered[e], o = oi(i), s = !!i.isPartial;
		if (a.text !== o || a.isPartial !== s) {
			let t = {
				index: e,
				speakerLabel: G(i.type, n.labels),
				text: o
			};
			n.updateItem ? n.updateItem(a.element, i, t) : a.textElement && (a.textElement.textContent = o), s ? a.element.dataset.partial = "true" : delete a.element.dataset.partial, a.text = o, a.isPartial = s, c = !0;
		}
	}
	for (let i = r.rendered.length; i < t.length; i++) {
		let a = t[i], o = oi(a), s = {
			index: i,
			speakerLabel: G(a.type, n.labels),
			text: o
		}, l = n.renderItem ? li(n.renderItem(a, s)) : ci(e.ownerDocument, a, s, n);
		a.isPartial ? l.element.dataset.partial = "true" : delete l.element.dataset.partial, e.appendChild(l.element), r.rendered.push({
			element: l.element,
			textElement: l.textElement ?? null,
			type: a.type,
			text: o,
			isPartial: !!a.isPartial
		}), c = !0;
	}
	c && n.autoScroll !== !1 && o && (i.scrollTop = i.scrollHeight);
}
var di = /* @__PURE__ */ new WeakMap();
function ea(e, t, n = {}) {
	si(e, {
		ariaLabel: n.ariaLabel ?? "Live captions",
		focusable: n.focusable
	});
	let r = di.get(e);
	r || (r = /* @__PURE__ */ new Map(), di.set(e, r));
	let i = n.rowClassName ?? "cap-row", a = n.speakerClassName ?? "who", o = n.interimClassName ?? "interim", s = e.ownerDocument, c = new Set(t.map((e) => e.id));
	for (let [e, t] of r) c.has(e) || (t.element.remove(), r.delete(e));
	for (let c of t) {
		let t = r.get(c.id);
		if (t) t.textEl.textContent !== c.text && (t.textEl.textContent = c.text);
		else {
			let o = s.createElement("div");
			o.className = `${i} ${c.source}`, o.dataset.rowId = String(c.id);
			let l = s.createElement("span");
			l.className = a, l.textContent = G(c.source === "user" ? "user" : "assistant", n.labels);
			let u = s.createElement("span");
			u.textContent = c.text, o.append(l, u), e.appendChild(o), t = {
				element: o,
				textEl: u,
				interimEl: null
			}, r.set(c.id, t);
		}
		if (c.interim) {
			let e = (c.text ? " " : "") + c.interim;
			if (t.interimEl) t.interimEl.textContent !== e && (t.interimEl.textContent = e);
			else {
				let n = s.createElement("span");
				n.className = o, n.textContent = e, t.element.appendChild(n), t.interimEl = n;
			}
		} else t.interimEl && (t.interimEl.remove(), t.interimEl = null);
	}
}
// ts/webmcp-host.ts
function K(e = typeof document < "u" ? document : void 0, t = typeof window < "u" ? window : void 0) {
	let n = t ? t.toolManager : void 0, r = n && typeof n.registerTool == "function" ? n : void 0, i = t ? t.ToolSource : void 0, a = typeof i == "function" ? i : null, o = e ? e.modelContext : void 0, s = o && typeof o.getTools == "function" ? o : void 0;
	return r ? {
		surface: "window.toolManager",
		toolManager: r,
		modelContext: typeof r.getTools == "function" ? r : s ?? null,
		toolSourceCtor: a,
		host: r
	} : s && typeof s.registerTool == "function" ? {
		surface: "document.modelContext",
		toolManager: null,
		modelContext: s,
		toolSourceCtor: a,
		host: s
	} : {
		surface: "fallback",
		toolManager: null,
		modelContext: null,
		toolSourceCtor: null,
		host: null
	};
}
function ta(e = typeof document < "u" ? document : void 0, t = typeof window < "u" ? window : void 0) {
	return K(e, t).modelContext;
}
var q = class extends Error {
	constructor(e) {
		super(e), this.name = "WebmcpToolError";
	}
}, J = class extends Event {
	constructor(e, t, n, r, i, a) {
		super("call"), this.caller = e, this.name = t, this.args = n, this.result = r, this.ms = i, this.imageDataUrl = a;
	}
}, Y = class extends Event {
	constructor(e, t, n) {
		super(e), this.toolName = t, this.caller = n;
	}
};
function X(e) {
	return JSON.stringify(e, (e, t) => t && typeof t == "object" && !Array.isArray(t) ? Object.fromEntries(Object.entries(t).sort(([e], [t]) => e < t ? -1 : +(e > t))) : t);
}
function na(e) {
	let t = {
		...e.readOnly ? { readOnlyHint: !0 } : {},
		...e.consequential ? { consequentialHint: !0 } : {},
		...e.untrusted ? { untrustedContentHint: !0 } : {},
		...e.debugging ? { debugging: !0 } : {}
	};
	return Object.keys(t).length ? t : void 0;
}
function Z(e) {
	let t = e;
	if (typeof t == "string") try {
		t = JSON.parse(t);
	} catch {
		return null;
	}
	return t && typeof t == "object" && !Array.isArray(t) ? t : null;
}
var ra = /parse input arguments|not of type 'object'/i;
function ia(e, t) {
	return e.source === void 0 ? e.window === void 0 || e.window === t : e.source === t;
}
function Q(e) {
	let t = e.naturalLanguageProperties;
	return t == null ? {
		title: e.title,
		description: e.description ?? "",
		inputSchema: e.inputSchema,
		outputSchema: e.outputSchema,
		annotations: e.annotations
	} : {
		title: t.title ?? e.title,
		description: t.description ?? e.description ?? "",
		inputSchema: t.inputSchema,
		outputSchema: t.outputSchema,
		annotations: t.annotations
	};
}
function aa(e) {
	return typeof e == "object" && !!e && typeof e.registerTool != "function" && typeof e.getTools != "function" && ("toolManager" in e || "modelContext" in e || "toolSource" in e || "toolSourceCtor" in e || "surface" in e);
}
function oa(e, t) {
	if (t) return t;
	if (typeof window < "u") {
		let t = window.toolManager;
		if (t && e === t) return "window.toolManager";
	}
	if (typeof document < "u") {
		let t = document.modelContext;
		if (t && e === t) return "document.modelContext";
	}
	return typeof e.executeTool == "function" ? "document.modelContext" : "window.toolManager";
}
var sa = class extends EventTarget {
	constructor(e = (e, t) => ({
		signal: e,
		...t ? { requestUserInteraction: t } : {}
	}), t, n) {
		super(), this.running = /* @__PURE__ */ new Set(), this.externalCalls = 0, this.defs = /* @__PURE__ */ new Map(), this.activeCounts = /* @__PURE__ */ new Map(), this.registrations = /* @__PURE__ */ new Map(), this.pendingOwn = /* @__PURE__ */ new Map(), this.activeOwn = /* @__PURE__ */ new Map(), this.inFlight = /* @__PURE__ */ new Map(), this.makeContext = e;
		let r, i = null, a = null, o = null, s = null, c = (e) => {
			if (!e || typeof window > "u") return null;
			try {
				return s = new AbortController(), new e(window, { signal: s.signal });
			} catch (e) {
				return s = null, console.warn("new ToolSource(window) failed", e), null;
			}
		};
		if (t === void 0) {
			let e = K();
			r = n ?? e.surface, i = e.toolManager ?? e.modelContext, a = e.modelContext, r === "window.toolManager" && e.toolSourceCtor && (o = c(e.toolSourceCtor));
		} else if (t === null) r = n ?? "fallback";
		else if (aa(t)) {
			let e = t.toolManager && typeof t.toolManager.registerTool == "function" ? t.toolManager : null, s = t.modelContext && typeof t.modelContext.getTools == "function" ? t.modelContext : null;
			t.toolSource ? o = t.toolSource : t.toolSourceCtor && (o = c(t.toolSourceCtor)), e ? (r = n ?? t.surface ?? "window.toolManager", i = e, a = s ?? (typeof e.getTools == "function" ? e : null)) : o ? (r = n ?? t.surface ?? "window.toolManager", i = null, a = s) : s ? (r = n ?? t.surface ?? "document.modelContext", i = typeof s.registerTool == "function" ? s : null, a = s) : r = n ?? t.surface ?? "fallback";
		} else r = oa(t, n), i = typeof t.registerTool == "function" ? t : null, a = typeof t.getTools == "function" ? t : null;
		this.registrar = i, this.reader = a, this.toolSource = o, this.toolSourceAbort = s, this.mode = i || a || o ? "webmcp" : "fallback";
		let l = o || a ? o || r === "window.toolManager" || typeof a?.executeTool != "function" ? "Tool.execute()" : "executeTool()" : null;
		if (this.diagnostics = {
			surface: r,
			execMethod: l,
			schemaType: "",
			argsForm: null,
			firstError: "",
			dropped: [],
			conflicts: []
		}, o && typeof o.addEventListener == "function") o.addEventListener("change", () => this.dispatchEvent(new Event("change")));
		else {
			let e = a ?? i;
			e && typeof e.addEventListener == "function" && e.addEventListener("toolchange", () => this.dispatchEvent(new Event("change")));
		}
		let u = i ?? a;
		u && typeof u.addEventListener == "function" && (u.addEventListener("toolactivated", (e) => {
			let t = e.toolName;
			if (!t) return;
			let n = this.callerForLifecycle(t);
			this.dispatchEvent(new Y("toolactivated", t, n));
		}), u.addEventListener("toolcancel", (e) => {
			let t = e.toolName;
			if (!t) return;
			let n = this.callerForLifecycle(t);
			this.dispatchEvent(new Y("toolcancel", t, n));
		}));
	}
	close() {
		this.unregisterAll(), this.toolSourceAbort?.abort();
	}
	callerForLifecycle(e) {
		let t = this.activeOwn.get(e);
		if (t && t.length > 0) return t[0].caller;
		let n = this.pendingOwn.get(e);
		return n && n.length > 0 ? n[0].caller : "external";
	}
	waitForToolsUntil(e) {
		try {
			this.registrar?.waitForToolsUntil ? this.registrar.waitForToolsUntil(e) : this.reader?.waitForToolsUntil && this.reader.waitForToolsUntil(e);
		} catch (e) {
			console.warn("waitForToolsUntil failed", e);
		}
	}
	mount(e, t) {
		let n = this.register(e);
		this.waitForToolsUntil(n);
		let r = t && "target" in t ? t.target : typeof window < "u" ? window : null, i = !1, a = () => {
			i || (i = !0, r?.removeEventListener("pagehide", a), r?.removeEventListener("beforeunload", a), this.close());
		};
		return r?.addEventListener("pagehide", a, { once: !0 }), r?.addEventListener("beforeunload", a, { once: !0 }), {
			ready: n,
			dispose: a,
			unmount: a
		};
	}
	async register(e) {
		let t = this.diagnostics.surface === "window.toolManager";
		for (let n of e) {
			if (this.registrations.has(n.name)) continue;
			let e = new AbortController();
			if (this.defs.set(n.name, n), this.registrations.set(n.name, e), this.registrar?.registerTool) try {
				let r = na(n), i = async (e, t) => {
					let r = this.pendingOwn.get(n.name)?.shift(), i = typeof t?.requestUserInteraction == "function" ? t.requestUserInteraction.bind(t) : void 0, a = await this.run(n, e == null ? {} : Z(e) ?? e, t?.signal ?? new AbortController().signal, r?.caller ?? "external", i);
					return r && (a.imageDataUrl !== void 0 || a.scheduling !== void 0 || a.willContinue !== void 0) && (r.outputMeta = {
						...a.imageDataUrl === void 0 ? {} : { imageDataUrl: a.imageDataUrl },
						...a.scheduling === void 0 ? {} : { scheduling: a.scheduling },
						...a.willContinue === void 0 ? {} : { willContinue: a.willContinue }
					}), a.result;
				}, a = n.exposedToOrigins ?? n.exposedTo, o = {
					signal: e.signal,
					...a?.length ? t ? { exposedToOrigins: a } : { exposedTo: a } : {},
					...t && n.composedUnderAncestorOrigins?.length ? { composedUnderAncestorOrigins: n.composedUnderAncestorOrigins } : {}
				};
				if (t) {
					let e = {
						name: n.name,
						naturalLanguageProperties: {
							...n.title === void 0 ? {} : { title: n.title },
							description: n.description,
							...n.inputSchema === void 0 ? {} : { inputSchema: n.inputSchema },
							...n.outputSchema === void 0 ? {} : { outputSchema: n.outputSchema },
							...r === void 0 ? {} : { annotations: r }
						},
						execute: i
					};
					await this.registrar.registerTool(e, o);
				} else {
					let e = {
						name: n.name,
						...n.title === void 0 ? {} : { title: n.title },
						description: n.description,
						inputSchema: n.inputSchema,
						...n.outputSchema === void 0 ? {} : { outputSchema: n.outputSchema },
						annotations: r,
						execute: i
					};
					await this.registrar.registerTool(e, o);
				}
				this.diagnostics.conflicts = this.diagnostics.conflicts.filter((e) => !e.startsWith(`${n.name}:`));
			} catch (e) {
				this.registrations.delete(n.name), this.defs.delete(n.name);
				let t = e instanceof Error ? e.message || e.name : String(e);
				this.diagnostics.conflicts.push(`${n.name}: ${t}`), console.error(`registerTool(${n.name}) failed`, e);
			}
		}
		(!this.toolSource && !this.reader || this.diagnostics.conflicts.length > 0) && this.dispatchEvent(new Event("change"));
	}
	unregister(e) {
		for (let t of e) this.registrations.get(t)?.abort(), this.registrations.delete(t), this.defs.delete(t);
		!this.toolSource && !this.reader && this.dispatchEvent(new Event("change"));
	}
	unregisterAll() {
		this.unregister([...this.registrations.keys()]);
	}
	isRegistered(e) {
		return this.registrations.has(e);
	}
	async discoverNativeTools() {
		return this.toolSource ? this.toolSource.tools : this.reader ? await this.reader.getTools() : null;
	}
	async list() {
		let e = await this.discoverNativeTools();
		if (e !== null) {
			let t = typeof window < "u" ? window : void 0, n = e.filter((e) => ia(e, t));
			if (n.length) {
				let e = n.map((e) => Q(e).inputSchema).find((e) => e != null) ?? Q(n[0]).inputSchema;
				this.diagnostics.schemaType = e === null ? "null" : typeof e;
			}
			let r = [];
			this.diagnostics.dropped = [];
			for (let e of n) {
				let t = Q(e), n = {
					name: e.name,
					description: t.description
				};
				if (t.inputSchema !== void 0 && t.inputSchema !== null && t.inputSchema !== "") {
					let r = Z(t.inputSchema);
					if (!r) {
						this.diagnostics.dropped.push(`${e.name}: unparseable inputSchema`);
						continue;
					}
					n.inputSchema = r;
				}
				if (!this.isOurs(e, n.inputSchema)) {
					this.diagnostics.dropped.push(`${e.name}: not registered by this app${this.defs.has(e.name) ? " (description or schema differs)" : ""}`);
					continue;
				}
				let i = this.defs.get(e.name);
				i?.behavior !== void 0 && (n.behavior = i.behavior), r.push(n);
			}
			return r;
		}
		return [...this.defs.values()].map((e) => ({
			name: e.name,
			description: e.description,
			inputSchema: e.inputSchema,
			...e.behavior === void 0 ? {} : { behavior: e.behavior }
		})).sort((e, t) => e.name.localeCompare(t.name));
	}
	async call(e, t, n, r = "app") {
		return (await this.callWithOutput(e, t, n, r)).result;
	}
	async callWithOutput(e, t, n, r = "app") {
		let i = { caller: r };
		try {
			let a = this.toolSource || this.reader ? await this.discoverNativeTools() : null;
			if (a !== null) {
				let r = typeof window < "u" ? window : void 0, o = a.find((t) => t.name === e && ia(t, r));
				if (!o) return { result: { error: `Tool ${e} is not available right now.` } };
				let s = Q(o), c = s.inputSchema === void 0 || s.inputSchema === null || s.inputSchema === "" ? void 0 : Z(s.inputSchema) ?? void 0;
				if (!this.isOurs(o, c)) return { result: { error: `Tool ${e} on this page was not registered by this app; refusing to run it.` } };
				let l = this.pendingOwn.get(e) ?? [];
				l.push(i), this.pendingOwn.set(e, l);
				let u = this.activeOwn.get(e) ?? [];
				return u.push(i), this.activeOwn.set(e, u), {
					result: ca(await this.executeViaNative(o, t, n)),
					...i.outputMeta
				};
			}
			let o = this.defs.get(e);
			return o ? await this.run(o, t, n, r) : { result: { error: `Tool ${e} is not available right now.` } };
		} catch (e) {
			return n.aborted ? { result: { error: "cancelled" } } : { result: { error: `Tool failed: ${$(e)}` } };
		} finally {
			let t = this.pendingOwn.get(e), n = t?.indexOf(i) ?? -1;
			t && n >= 0 && t.splice(n, 1);
			let r = this.activeOwn.get(e), a = r?.indexOf(i) ?? -1;
			r && a >= 0 && r.splice(a, 1);
		}
	}
	isOurs(e, t) {
		let n = this.defs.get(e.name), r = Q(e);
		if (!n || n.description !== r.description || X(n.inputSchema ?? null) !== X(t ?? null) || n.title !== void 0 && r.title !== void 0 && r.title !== "" && r.title !== n.title) return !1;
		if (r.outputSchema !== void 0) {
			let e = r.outputSchema === null || r.outputSchema === "" ? null : Z(r.outputSchema);
			if (X(n.outputSchema ?? null) !== X(e ?? null)) return !1;
		}
		return !0;
	}
	async executeViaNative(e, t, n) {
		let r = this.reader, i = this.diagnostics, a = Q(e), o = i.argsForm ?? (typeof a.inputSchema == "string" ? "string" : "object"), s = typeof e.execute == "function";
		i.execMethod = s ? "Tool.execute()" : "executeTool()";
		let c = (i) => {
			let a = i === "string" ? JSON.stringify(t) : t;
			if (s) return e.execute(a, { signal: n });
			if (r && typeof r.executeTool == "function") return r.executeTool(e, a, { signal: n });
			throw TypeError("Neither Tool.execute() nor ModelContext.executeTool() is available.");
		};
		try {
			let e = await c(o);
			return i.argsForm = o, e;
		} catch (e) {
			let t = e?.message || String(e);
			if (i.argsForm !== null || n.aborted || !ra.test(t)) throw e;
			i.firstError = `${o}: ${t}`;
			let r = o === "string" ? "object" : "string", a = await c(r);
			return i.argsForm = r, a;
		}
	}
	async run(e, t, n, r, i) {
		let a = typeof t == "object" && t && !Array.isArray(t) && e.coalesceInFlight ? `${e.name}:${X(t)}` : null;
		if (a) {
			let e = this.inFlight.get(a);
			if (e) return e;
		}
		let o = this.runSingle(e, t, n, r, i);
		return a && (this.inFlight.set(a, o), o.finally(() => {
			this.inFlight.get(a) === o && this.inFlight.delete(a);
		})), o;
	}
	async runSingle(e, t, n, r, i) {
		let a = this.activeCounts.get(e.name) ?? 0;
		this.activeCounts.set(e.name, a + 1), a === 0 && (this.running.add(e.name), this.dispatchEvent(new Event("running"))), r === "external" && this.externalCalls++;
		let o = performance.now(), s, c, l, u;
		try {
			if (typeof t != "object" || !t || Array.isArray(t)) throw new q("Arguments must be a JSON object.");
			let r = await e.execute(t, this.makeContext(n, i));
			n.aborted ? s = { error: "cancelled" } : (s = r.result, c = r.imageDataUrl, l = r.scheduling, u = r.willContinue);
		} catch (t) {
			n.aborted ? s = { error: "cancelled" } : t instanceof q ? s = { error: t.message } : (console.error(`tool ${e.name}`, t), s = { error: `Internal error in ${e.name}: ${$(t)}` });
		} finally {
			let t = (this.activeCounts.get(e.name) ?? 1) - 1;
			t <= 0 ? (this.activeCounts.delete(e.name), this.running.delete(e.name) && this.dispatchEvent(new Event("running"))) : this.activeCounts.set(e.name, t);
		}
		return this.dispatchEvent(new J(r, e.name, t, s, Math.round(performance.now() - o), c)), {
			result: s,
			imageDataUrl: c,
			...l === void 0 ? {} : { scheduling: l },
			...u === void 0 ? {} : { willContinue: u }
		};
	}
};
function $(e) {
	if (e && typeof e == "object" && e.name === "ToolExecutionError" && "cause" in e && e.cause !== void 0) {
		let t = e.cause;
		if (t instanceof Error && t.message) return t.message;
		if (typeof t == "string" && t) return t;
	}
	return e instanceof Error && e.message ? e.message : String(e);
}
function ca(e) {
	if (e == null || e === "") return {};
	if (typeof e == "object") return Array.isArray(e) ? { result: e } : e;
	if (typeof e != "string") return { result: e };
	try {
		let t = JSON.parse(e);
		return t && typeof t == "object" && !Array.isArray(t) ? t : { result: t };
	} catch {
		return { result: e };
	}
}
// ts/index.ts
var la = "0.18.0";
export { _ as AVATAR_LANDSCAPE, g as AVATAR_PORTRAIT, ne as CHIME_PRESETS, ie as ChimeSynth, t as DEFAULT_AUTH_CONFIG_ENDPOINT, or as DEFAULT_GEMINI_API_MODEL, s as DEFAULT_HUD_MAX_BYTES, sr as DEFAULT_MODEL, ii as DEFAULT_SPEAKER_LABELS, e as DEFAULT_TICKET_QUERY_PARAM, ar as DEFAULT_VERTEX_AI_MODEL, at as DUPLEX_MODEL, ri as DUPLEX_PRESETS, le as Fmp4Player, o as HUD_STREAM_ID, dn as LiveSession, E as LiveSocketClient, D as LiveSocketTransport, U as LiveWebRTCTransport, tr as MODEL_GEMINI_3_8_LIVE, ir as MODEL_GEMINI_4_LIVE, nr as MODEL_GEMINI_LIVE_1, rr as MODEL_GEMINI_LIVE_DUPLEX_1, dt as PCM_PROCESSOR_WORKLET_SOURCE, lr as PREBUILT_VOICES, cr as PRESET_AVATARS, ur as PRESET_AVATAR_VOICES, on as PcmMic, sn as PcmPlayer, j as RollingCaptionAssembler, T as TranscriptAssembler, la as VERSION, h as VisionCapture, p as VisualHudChannel, r as WebSocketTicketError, J as WebmcpCallEvent, Y as WebmcpLifecycleEvent, q as WebmcpToolError, sa as WebmcpToolHost, na as annotationsFor, a as appendTicketToUrl, k as applyAudioSinkId, Z as asObject, c as base64ByteLength, nt as base64ToArrayBuffer, X as canonicalJSON, m as canvasToJpegBase64, ut as classifyMediaError, an as computeInt16Rms, ln as computeReconnectDelayMs, en as createPcmCaptureContext, P as decodeDataChannelPayload, ti as defaultVoiceForAvatar, tt as describeCloseEvent, K as detectWebmcpSurface, n as fetchAuthConfig, i as fetchWebSocketTicket, G as getSpeakerLabel, nn as int16ArrayToLittleEndianBytes, un as isNonRetryableCloseCode, ei as isPrebuiltVoice, dr as isPresetAvatar, w as joinTranscriptDelta, O as listMediaDevices, ta as nativeModelContext, re as normalizeChimePreset, N as normalizeWebRTCAnswerSdp, et as parseToolCallItem, v as pickAvatarTarget, b as prepareAvatarImage, ni as presetAvatarImageUrl, ee as resizeAndCropImage, te as resizeToMaxDimension, cn as resolveReconnectPolicy, ea as syncRollingCaptions, ui as syncTranscriptLog, rn as uint8ArrayToBase64, F as unpackInteractionsEvents, it as watchMediaDevices };
