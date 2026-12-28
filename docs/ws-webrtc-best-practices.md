# WebSocket vs. WebRTC Best Practices: Choosing and Operating a Transport

Explanation and best-practice guide for engineers choosing between the two `livebridge` transports: the **`BidiGenerateContent` WebSocket switchboard** and **Brokered Direct WebRTC** over the public Gemini **Live Interactions API** (`v1beta`, `gemini-live-duplex-1` and `gemini-live-1`).

> **Diátaxis navigation**
>
> - **Tutorial (First 60 Seconds):** [Quickstart](../README.md#quickstart)
> - **Explanation & Best Practices:** *You are here*
> - **Architecture Decision Guide:** [Developer Guide](developers-guide.md)
> - **Reference (Framing & Close Codes):** [Wire Protocol & API Reference](wire-protocol.md)
> - **Design Records:** [ADR 0001 — Multi-Transport WebRTC & Full-Duplex Architecture](adr/0001-webrtc-live-interactions.md) · [ADR 0002 — Server-to-Server Live Interactions WS for Telephony/SIP](adr/0002-interactions-ws-telephony.md)

> [!NOTE]
> This guide covers the publicly available Gemini Live APIs: `BidiGenerateContent` (Vertex AI `v1beta1` and Gemini Developer API `v1beta`) and the Live Interactions API (`v1beta`, Gemini Developer API). `livebridge` keeps its transport and broker abstractions extensible so if additional backends (such as Vertex AI) add Live Interactions or Duplex support in the future, they can slot in without changing public Go or TypeScript signatures.

## Contents

- [1. Transport Decision Matrix](#1-transport-decision-matrix)
- [2. Full-Duplex vs. Turn-Based UX](#2-full-duplex-vs-turn-based-ux)
- [3. WebRTC Wire Interop Sharp Edges Solved by `livebridge`](#3-webrtc-wire-interop-sharp-edges-solved-by-livebridge)
- [4. Video Transport & the Black-Frame Billing Trap](#4-video-transport--the-black-frame-billing-trap)
- [5. Non-Verbal Augmentation, Tools & Multi-Leg Billing](#5-non-verbal-augmentation-tools--multi-leg-billing)
- [6. Security & Privacy Posture](#6-security--privacy-posture)

---

## 1. Transport Decision Matrix

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/ws-vs-webrtc-planes-dark.webp">
  <img alt="Side-by-side comparison of the BidiGenerateContent WebSocket switchboard, where media flows through the Go Bridge, and Brokered Direct WebRTC, where media flows directly between the browser and Google while Go brokers control and tools" src="assets/ws-vs-webrtc-planes-light.webp">
</picture>

Both transports sit behind the same `LiveSession` API. The `LiveTransport` seam selects between them with a single `transport` option, and `session.capabilities` tells your UI what the active transport supports.

| Requirement | `BidiGenerateContent` WebSocket | Brokered Direct WebRTC |
| :--- | :--- | :--- |
| **Upstream API** | Vertex AI `v1beta1` or Gemini API `v1beta` | Live Interactions API `v1beta` |
| **Models** | Live models served by `BidiGenerateContent` | `gemini-live-duplex-1`, `gemini-live-1` |
| **Conversation style** | Turn-based with barge-in (`output.interrupted`) | Full-duplex, overlapping speech |
| **Talking avatar (`ModeAvatar`, fMP4)** | **Supported** | Not available |
| **Vertex AI ADC / IAM** | **Supported** (`ClientPool`) | Not available today (Gemini API key only) |
| **Strict server mediation of every frame** | **Yes**: all media passes through `Bridge` | No: media is direct browser ↔ Google |
| **Language coverage** | 70+ languages | Per-model; check the model card |
| **Echo cancellation & jitter** | App-level (PCM worklets, ~250 ms playback buffer) | Native browser AEC/NS/AGC, Opus jitter buffer |
| **Cloud Run (HTTPS only)** | WebSocket ingress | HTTPS only; Go never terminates UDP |
| **Server `AlertBus` / `FuncRegistry`** | In-process | `POST /tools` relay + `VisualHudChannel` (see §5) |
| **Google Search Grounding Citations** | **Full `grounding_metadata`**: `webSearchQueries`, `groundingChunks` (`uri` + `title`), `searchEntryPoint` | **Partial via `step.delta`**: `webSearchQueries` + `searchEntryPoint` (`search_suggestions` HTML) relayed to `onGroundingMetadata`; **no structured `groundingChunks` URLs/titles today** |

**Rules of thumb**

- Choose **WebSocket** when you need an avatar, Vertex AI ADC/IAM, server-side inspection of media, or broad language coverage.
- Choose **Brokered Direct WebRTC** when natural overlapping conversation and browser-native audio quality matter most.
- Use `transport: 'auto'` only when your UI reads `session.capabilities` and adapts; do not hard-code controls for one transport.

> [!NOTE]
> Vertex AI deployments currently use the `BidiGenerateContent` WebSocket transport. If Vertex AI adds Live Interactions or Duplex support in the future, it can slot into this matrix as a third transport option without changing `LiveSession` call sites.

**Pitfalls**

| Pitfall | Why it happens | Fix |
| :--- | :--- | :--- |
| `gemini-live-duplex-1` closes with WS `1007` | `BidiGenerateContent` rejects Live Interactions models | Use the WebRTC transport for Duplex models |
| Trying to terminate WebRTC UDP in Go on Cloud Run | Cloud Run ingress is HTTP/HTTPS/WebSocket only | Use the broker pattern; media goes direct to Google |
| Avatar UI shown on WebRTC | `supportsAvatar` is `false` on this transport | Gate the UI on `session.capabilities.supportsAvatar` |

---

## 2. Full-Duplex vs. Turn-Based UX

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/webrtc-duplex-architecture-dark.webp">
  <img alt="Brokered Direct WebRTC architecture: browser LiveWebRTCTransport, stateless Go broker on Cloud Run with a zero-token SDP proxy and HMAC tools relay, and the Google Live Interactions edge with Opus and VP8 RTP plus dual events DataChannels" src="assets/webrtc-duplex-architecture-light.webp">
</picture>

In a full-duplex call the user and the model can speak at the same time, so a single "current turn" bubble no longer works.

- **Rolling Captions & Accessible Live Regions:** use `RollingCaptionAssembler` for overlapping speech. It keeps a **3-row** window, splits a speaker's row after **900 ms** of silence, wraps rows at **13 words**, and shows live `interim` text above a full committed `history`. Each delta carries a `transcript_id` and a `source` (user or model), so both speakers update their own rows without clobbering each other. When rendering into an `aria-live="polite"` container, update DOM rows in place keyed by `RollingCaptionRow.id` with `getSpeakerLabel` instead of calling `replaceChildren()`, and use `syncTranscriptLog` for turn-based transcripts or the fallback transcript path.
- **No hard flush:** `output.interrupted` is **not** emitted on `duplex-1`, and the model pivots mid-sentence by itself. Never cut remote audio from client-side VAD.
- **No `input.audio.stop`:** it silently stalls inference on `duplex-1`. `stopMic()` and `toggleMic()` mute the audio track locally instead.
- **Steering order:** `livebridge` composes the system steering blocks verbatim as `BC` + `\n\n` + `INT`, in that order, with em-dashes preserved. Do not re-wrap or reorder them in your own prompts.
- **`session.capabilities`:** read it instead of assuming behavior.

### Persona-Oriented `(BC, INT)` Steering Presets

Empirical benchmarks on `gemini-live-duplex-1` show that **asymmetric** `(BackchannelLevel, InterruptionLevel)` pairings consistently outperform unsteered defaults and symmetric `HIGH/HIGH`:

| Preset (Go / TypeScript) | `(BC, INT)` | Empirical Behavior | Best For |
| :--- | :---: | :--- | :--- |
| `interactions.PresetResponsiveAssistant()` / `DUPLEX_PRESETS.responsiveAssistant` | `LOW / HIGH` | Fastest barge-in stop latency (**752–973 ms** across polite, rapid double, and whispered barge-in), `0` false interrupts, no mid-prompt *"Okay."* chatter | **Recommended default** for interactive voice assistants |
| `interactions.PresetStoryteller()` / `DUPLEX_PRESETS.storyteller` | `HIGH / LOW` | Strongest sustained narration continuity (`overlapActiveRatio` ~0.52–0.56) with warm verbal backchannels and passive recall of overlapping user facts | Storytellers, tutors, and coaches |
| `interactions.PresetQuietListener()` / `DUPLEX_PRESETS.quietListener` | `LOW / LOW` | Completely silent while the user speaks; waits until turn completion before replying | Dictation, interviews, strict turn-taking |
| `interactions.PresetCollaborativePair()` / `DUPLEX_PRESETS.collaborativePair` | `HIGH / HIGH` | Active backchannels plus proactive mid-sentence intervention; trades higher barge-in latency (~1480 ms) vs. `responsiveAssistant` | Brainstorming, countdowns, unison tasks |

### Duplex Transcript, AEC & Overlapping ASR Caveats

- **Hyphen + space delta splits:** Streaming `output.transcript.delta` frequently splits hyphenated words across chunks (for example, `"forty-"` followed by `" four"`). `RollingCaptionAssembler` and `TranscriptAssembler` normalize these automatically via `joinTranscriptDelta()` while preserving standalone spaced dashes (`"alpha - beta"`).
- **Captions are best-effort for numerals:** `output.transcript.delta` can occasionally omit a spoken numeral across a silence gap (e.g., `"Water boils at exactly "` followed by `" degrees Celsius"`). Treat `output_transcript` as display captions rather than exact ground truth; use **function calling** (`FuncRegistry` / `WebmcpToolHost`) whenever your application needs structured values or numbers.
- **Non-Latin (CJK) overlap during English speech:** When `languageCode` is unset, Latin-script overlapping commands (e.g., German, Spanish) during English narration transcribe reliably, whereas non-Latin (e.g., Japanese) overlapping interruptions can drop `USER_ASR`. Set `SessionSpec.LanguageCode` when targeting non-Latin languages.
- **Keep browser `echoCancellation` enabled:** Server-side AEC on `gemini-live-duplex-1` is strong in steady state, but speakerphone bleed during the model's opening 1–2 seconds can leak into `USER_ASR` before server AEC converges. `LiveWebRTCTransport` enables `echoCancellation: true` by default and emits an `onWarning` alert if a custom `getUserMedia` stream explicitly reports `echoCancellation: false`.
- **Rhythmic monologue steering inertia:** Once `gemini-live-duplex-1` enters a tightly rhythmic monologue (such as counting `1..30`), neither spoken mid-monologue steering nor silent `VisualHudChannel` frames (`0/4` in empirical testing) reliably break the active trajectory (tracked in [#21](https://github.com/ghchinoy/livebridge/issues/21)). Silent `hud` cards *do* reliably wake an **idle or reconnected** `duplex-1` session, whereas turn-based `gemini-live-1` queues HUD cues until the next turn boundary. Use an explicit barge-in / turn reset when guaranteed mid-monologue trajectory shifts are required.

### Empirical Duplex 1 Production Guidance (Phases 3–5 Benchmarks)

1. **`thinkingLevel` × Built-In Google Search Latency Pareto:**
   - Enabling `thinkingLevel` (`LOW` / `MEDIUM` / `HIGH`) alongside built-in Google Search on `gemini-live-duplex-1` produces **`5–16 s` time-to-substance (`TTSb`) stalls** masked behind immediate `1.1–1.4 s` verbal filler (*"Right, looking up those details..."*) followed by silence (`~16 s` under `HIGH`).
   - **Recommendation:** Prefer `thinkingLevel: 'LOW'` (or omit `thinkingLevel`) for voice search, or offload retrieval and multi-step reasoning to **non-blocking server / Genkit Go async tools** (`FuncRegistry.RegisterJSON` returning `<10 ms` job acknowledgements) paired with `VisualHudChannel` completion cards (see [Recipe 8](recipes.md#8-genkit-go-tools-opentelemetry-trace-correlation--graceful-sigterm-shutdown)).
2. **Google Search Grounding & Citation Auditing (`onGroundingMetadata`):**
   - On `BidiGenerateContent` WebSocket, `Bridge` relays full `ServerContent.GroundingMetadata` (`webSearchQueries`, `groundingChunks` with source `uri`/`title`, and `searchEntryPoint`) on 100% of grounded turns.
   - On Live Interactions WebRTC, `LiveWebRTCTransport` parses `step.delta` (`google_search_call` → `webSearchQueries`, `google_search_result` → `searchEntryPoint.renderedContent`) and surfaces them through the same `onGroundingMetadata` / `'grounding'` event, and reads `interaction.status_update.usage.grounding_tool_count` into `session.usage.googleSearches`. However, upstream Live Interactions WebRTC currently omits structured `groundingChunks` source URLs/titles—so applications requiring strict citation URL auditing should use the **Bidi WebSocket** transport.
3. **Proactive 1 FPS Vision Spotting (`sendVideoFrame`):**
   - `gemini-live-duplex-1` proactively spots and announces live visual state changes streamed via `session.sendVideoFrame(...)` at 1 FPS in **~984 ms** with zero spoken user prompt (`4/4` trials), making it the right transport for real-time visual monitoring, coaching, or workbench copilot UX.
   - Turn-based `gemini-live-1` (`0/4` unprompted announcements) does not proactively speak on visual changes alone and requires a spoken turn or explicit prompt to inspect frames.

| Capability | WebSocket | WebRTC (`duplex-1`) |
| :--- | :--- | :--- |
| `fullDuplex` | `false` | `true` |
| `supportsTextInput` | `true` | `false` (mid-session text `input` returns `invalid_request`) |
| `supportsAvatar` | `true` in `ModeAvatar` | `false` |
| `supportsContextUpdate` | `true` | Only with the opt-in API-key SDP proxy (§6) |
| `supportsVisualHud` | `false` | `true` |

```ts
const caps = session.capabilities;
composer.hidden = !caps.supportsTextInput;
avatar.hidden = !caps.supportsAvatar;
captions.mode = caps.fullDuplex ? 'rolling' : 'turns';
```

**Pitfalls**

| Pitfall | Fix |
| :--- | :--- |
| One transcript bubble per turn merges overlapping speech | Use `RollingCaptionAssembler`, keyed by `transcript_id` |
| UI waits for `output.interrupted` to stop playback | Let remote audio play out; the model yields on its own |
| Text composer visible on `duplex-1` | Hide it via `supportsTextInput` |

---

## 3. WebRTC Wire Interop Sharp Edges Solved by `livebridge`

`LiveWebRTCTransport` and `interactions.NewWebRTCHandler` absorb these wire details so your app never has to.

| Sharp edge | What happens on the wire | What `livebridge` does |
| :--- | :--- | :--- |
| **Dual `"events"` DataChannels** | Your client opens `"events"` (`id=0`) for outbound JSON. Google opens a **second** `"events"` channel (`id=1`) that delivers all server events as **binary UTF-8** frames. | Creates `id=0`, attaches `pc.ondatachannel` for `id=1`, decodes `ArrayBuffer`, `Blob`, or `string` payloads, and unpacks both single and batched `{"events": [...]}` envelopes. |
| **Non-standard ICE candidates** | The `:webrtc` answer can contain candidates with empty foundations (`a=candidate: 1 udp ...`) and `ssltcp` lines. | `normalizeWebRTCAnswerSdp()` runs by default: it strips `ssltcp`, synthesizes RFC 8839 foundations, and normalizes CRLF. |
| **Strict content type** | `POST /v1beta/interactions/{id}:webrtc` requires `Content-Type: application/json` with `{"offer_sdp": "..."}`. `application/sdp` returns `HTTP 400`. | The broker always sends JSON. |
| **`speech_config` shape** | Raw REST rejects a flat object with `HTTP 400`. | `BuildInteractionRequest` emits the required 1-element array `[{"voice": ..., "language": ...}]`. |
| **Silent seeding** | `turn_list` content returns `HTTP 400`. | Seeds are sent as a plain string or a `step_list` array with `input_mode: "silent"`. |
| **`store`** | Interactions persist unless disabled. | `store: false` is enforced. |

**Pitfalls**

| Pitfall | Fix |
| :--- | :--- |
| Only listening on the DataChannel you created, so no server events arrive | Also handle `pc.ondatachannel`; the server's `id=1` channel carries the events |
| Passing the raw answer SDP to a strict parser | Keep SDP normalization on; Chromium, Safari, Firefox, and non-browser stacks all benefit |
| Posting `application/sdp` from a custom client | Use `application/json` with `offer_sdp` |

---

## 4. Video Transport & the Black-Frame Billing Trap

| Path | When to use | Details |
| :--- | :--- | :--- |
| **Native `RTCRtpSender` (VP8) + `replaceTrack()`** | Camera or screen attached when the call starts | Camera ↔ screen swaps in ~0 ms with no SDP renegotiation. A 1280×720 code screen stays legible to OCR. |
| **DataChannel `input.video.append`** | Mid-call audio-only → video upgrades, `VisionCapture` JPEG callbacks, HUD frames | Raw JPEG ceiling is `Math.floor((pc.sctp?.maxMessageSize ?? 65536) * 0.72)`. Keep HUD cards under 48 KiB. |

The 0.72 factor leaves room for base64 and JSON overhead inside the SCTP message limit. An oversized frame fails client-side without closing the channel, so check the ceiling before sending.

> [!WARNING]
> **Always detach video with `sender.replaceTrack(null)` followed by `track.stop()`.** Setting `track.enabled = false` keeps sending **black frames**, and the call stays billed at the audio+video rate (about `$0.105/min`). Detaching returns billing to the audio-only rate (about `$0.09/min`) after roughly one second. Rates are indicative; confirm current pricing on the official Gemini API pricing page.

```ts
async function stopVideo(sender: RTCRtpSender, track: MediaStreamTrack) {
  await sender.replaceTrack(null); // stop sending frames
  track.stop();                    // release the camera / screen capture
}
```

Muting **audio** with `track.enabled = false` is fine: it is the correct way to implement `toggleMic()` on `duplex-1` (see §2).

**Pitfalls**

| Pitfall | Fix |
| :--- | :--- |
| "Camera off" implemented with `track.enabled = false` | `replaceTrack(null)` + `track.stop()` |
| Sending 200 KB JPEGs over the DataChannel | Respect the dynamic ceiling; downscale or lower JPEG quality |
| Renegotiating SDP to swap camera and screen | Use `replaceTrack()` on the existing sender |

---

## 5. Non-Verbal Augmentation, Tools & Multi-Leg Billing

**Dual `stream_id` video.** Camera/screen video uses `stream_id: "media"`. `VisualHudChannel` sends silent visual cues on an independent `stream_id: "hud"`, in a burst of **2–3 frames** on each cue change so billing drops back from audio+video to audio-only after about one second.

**Why no server-side `AlertBus` push.** A backend WebSocket `interaction.connect` cannot attach to an interaction that already has a WebRTC peer (it is rejected with `WS 1007: another client is already connected`, and the WebRTC peer is unaffected). `livebridge` therefore uses:

| Need | WebRTC mechanism |
| :--- | :--- |
| Server-side tools (`FuncRegistry`) | Browser-relayed **HMAC `POST <base>/tools`**, bound to the `interactionId` and checked against an allowlist of registered server tool names |
| Page tools | `WebmcpToolHost` runs concurrently over the DataChannels (`function_call` on `id=1`, `function_result` on `id=0`) |
| Non-verbal alerts and cues | `VisualHudChannel` (`stream_id: "hud"`), or `interaction.update` when the opt-in API-key SDP proxy is enabled (§6) |

**Multi-leg billing & two-layer reconnect track ownership.** When the server sends `interaction.requires_reconnection`, `livebridge` reconnects warm on the same `interaction.id`, preserving the model's memory. On each new leg `output.audio.start` is not re-emitted, and the `total_audio_seconds` and `total_audio_video_seconds` counters **reset**. `LiveWebRTCTransport` accumulates committed usage from prior legs (including `interaction.status_update.usage` and `grounding_tool_count`) so the totals you show or log stay cumulative.

When implementing a **two-layer reconnect** (tearing down one `LiveWebRTCTransport` via `disconnect()` and opening a fresh session seeded with durable server state on a persistent Web Audio graph such as `MediaStreamDestination`), pass your stream via **`micStream`** (or set **`stopMicTracksOnDisconnect: false`** when injecting it through a custom `getUserMedia`). Caller-owned streams remain `readyState === 'live'` across `disconnect()`, whereas internally acquired `getUserMedia` tracks continue to be stopped cleanly on teardown.

**Pitfalls**

| Pitfall | Fix |
| :--- | :--- |
| Trying to attach a backend WebSocket to a live WebRTC interaction | Use `POST /tools` and `VisualHudChannel` |
| Showing per-leg usage as the call total | Read the transport's accumulated usage, not the raw counters |
| Leaving HUD video attached | Let bursts end; do not stream continuous HUD frames |

---

## 6. Security & Privacy Posture

| Mode | Who holds Google credentials | Use for |
| :--- | :--- | :--- |
| **Zero-token server-proxied SDP** (default) | Go only. The broker mints an ephemeral `auth_token`, exchanges the SDP, and returns `answerSdp`. The browser sees no Google credential. | Untrusted, public browsers. Client `interaction.update` is blocked, and a rejected update emits an error event without closing the call. |
| **Opt-in API-key SDP proxy** (`AllowTrustedAPIKeySDPProxy: true`) | Go only | Trusted first-party apps that need DataChannel `interaction.update` steering |
| **Direct `auth_token`** (`ExposeAuthToken: true`) | Browser holds a short-lived token | Cases where the browser must call `:webrtc` itself; the master key still never leaves Go |

`GEMINI_API_KEY` never reaches the browser in any mode.

**Server guardrails apply to both transports:**

- **`OriginPolicy`** checks the `Origin` header on `POST <base>`, `/reconnect`, `/tools`, and `DELETE`.
- **`ClientOverridePolicy`** defaults to deny, so browsers cannot override model, voice, system instruction, or tools unless you allow it. `AllowedModels` and `PageToolPolicy` still apply.
- **`livebridge/auth`** supplies the per-session HMAC token that scopes reconnects and `/tools` calls to one `interactionId`.

**Privacy & Server-Side Observability.** Full-duplex calls keep the microphone open and the model listening throughout. Tell users when a session is live, show a persistent mic indicator, make mute and hang-up obvious, and obtain consent before using in shared spaces where bystanders may be captured. Do not log transcript, prompt, or tool argument text; log counts and durations only:

- **WebSocket (`Bridge`):** Attach `BridgeConfig.OnSessionEnd` or `SessionHooks.OnSessionEnd` to receive privacy-safe `SessionStats` (`Turns`, `InterruptedTurns`, `ToolCalls`, `ToolCancellations`, `ToolCounts`, `DurationMs`) on shutdown.
- **Brokered Direct WebRTC (`interactions.NewWebRTCHandler`):** Configure `OnSessionStart`, `OnToolCall` (`execMs`, `timedOut`), and `OnSessionEnd` (`durationMs`, `revoked`) on `WebRTCHandlerConfig` with a shared `SessionSecret` so multi-instance Cloud Run replicas emit lifecycle metrics statelessly without in-memory session state.

**Pitfalls**

| Pitfall | Fix |
| :--- | :--- |
| Enabling `ExposeAuthToken` or the API-key proxy for a public app | Keep the default zero-token proxy |
| Leaving `ClientOverridePolicy` open | Keep default-deny; allow only the fields you need |
| Skipping `DELETE <base>` on hang-up | Revoke the token when the session ends |
