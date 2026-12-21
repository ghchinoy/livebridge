# livebridge Metrics Scorecard (`v0.9.0` @ `e7480a4`)

- **Captured:** `2026-12-21T22:42:36Z` · **Go:** `go1.27.4` · **Platform:** `darwin/arm64`
- **Reproduce:** `make metrics` (snapshot + scorecard) · `make bench` (`benchstat`-ready 6-sample Go perf)

## 1. Boilerplate & Footprint

| Target | Files | Total Lines | Non-Empty Lines | Go Lines |
| :--- | ---: | ---: | ---: | ---: |
| `benchmarks/raw-minimal-voice` | 2 | 753 | 698 | 412 |
| `examples/01-minimal-voice` | 2 | 235 | 218 | 76 |
| `examples/03-code-assistant` | 3 | 711 | 659 | 516 |
| `benchmarks/raw-duplex-webrtc` | 2 | 1470 | 1381 | 717 |
| `examples/05-duplex-webrtc` | 2 | 798 | 744 | 252 |

- **Minimal Voice Reduction:** **69% fewer lines**
- **Duplex WebRTC Reduction:** **46% fewer total lines** (**65% fewer Go server lines**)
- **Browser Bundle (`browser/dist/livebridge.esm.js`):** 112.00 KiB raw (**29.35 KiB gzipped**) · **0 npm runtime dependencies**

## 2. Safety & Reliability Guardrail Probes

| Probe | Status | Measured | Detail |
| :--- | :---: | ---: | :--- |
| `pre_dial_avatar_api_key_blocked` | **PASS** | 0.16 ms | ModeAvatar + BackendGeminiAPI rejected pre-dial (0 upstream dials) |
| `pre_dial_square_avatar_blocked` | **PASS** | 0.03 ms | 1024x1024 square custom avatar rejected pre-dial (prevents 1007) |
| `pre_dial_invalid_vad_omitted` | **PASS** | 0.10 ms | Invalid VAD sensitivity strings omit empty AutomaticActivityDetection struct |
| `bridge_idle_ctx_shutdown` | **PASS** | 0.32 ms | Idle Bridge exited in 0.32ms with 1001 Going Away (vs 9m55s SessionCap) |
| `coordinator_cancel_active` | **PASS** | 0.00 ms | CancelActive returned in 0.00ms under hung remote Cancel (vs 5000ms blocking) |
| `server_guard_fail_closed` | **PASS** | 0.16 ms | non-loopback rejected=true, unauth=401, rebindHost=421 |
| `oversized_page_tools_alloc` | **PASS** | 5.55 KiB | 100k invalid page tools allocated 5.5 KiB (cap < 4096 KiB; pre-fix ~60,300 KiB) |

## 3. Hot-Path Go Microbenchmarks

| Benchmark | Samples | ns/op | B/op | allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkMergeSessionSpecWithPolicy` | 1 | 106.90 | 112 | 3 |
| `BenchmarkBuildConnectConfig_Audio` | 1 | 490.40 | 1376 | 23 |
| `BenchmarkDeclarationsFromPageTools_Oversized100k` | 1 | 8523.00 | 14410 | 173 |
| `BenchmarkParseImageDimensions_PNG` | 1 | 738.70 | 5280 | 5 |
| `BenchmarkSniffMP4/64KiB` | 1 | 309.30 | 210 | 11 |
| `BenchmarkSniffMP4/256KiB` | 1 | 314.20 | 210 | 11 |
| `BenchmarkSniffMP4/1MiB` | 1 | 320.20 | 210 | 11 |
| `BenchmarkSniffMP4/4MiB` | 1 | 322.30 | 210 | 11 |
| `BenchmarkValidRealtimeAudioMIME/lowercase` | 1 | 27.07 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/mixed_case` | 1 | 29.55 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/parameterless` | 1 | 8.02 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/multi_param` | 1 | 25.53 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/lowercase` | 1 | 22.03 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/mixed_case` | 1 | 21.96 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/multi_param` | 1 | 17.31 | 0 | 0 |
| `BenchmarkTicketStore_IssueAndConsume` | 1 | 1663.00 | 2536 | 29 |
| `BenchmarkTicketStore_Issue_10kExpiredBurst` | 1 | 1421.00 | 2328 | 29 |
| `BenchmarkIPRateLimiter_Allow` | 1 | 47.07 | 0 | 0 |
| `BenchmarkArtifactStore_Put/1MiB` | 1 | 51821.00 | 1048579 | 1 |
| `BenchmarkArtifactStore_Put/10MiB` | 1 | 220913.00 | 10485779 | 1 |
| `BenchmarkArtifactStore_Handler/HEAD_1MiB` | 1 | 186.60 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/GET_1MiB` | 1 | 184.10 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/HEAD_10MiB` | 1 | 181.00 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/GET_10MiB` | 1 | 180.00 | 88 | 6 |
| `BenchmarkArtifactStore_List/32x1MiB` | 1 | 673.10 | 5376 | 1 |
| `BenchmarkArtifactStore_List/32x10MiB` | 1 | 869.30 | 5376 | 1 |

## 4. Headless Chromium Suite & Media Smoothness

- **Vitest Chromium:** **115/115 passed** across 11 test files (4162 ms total)
- **Avatar MSE (`fmp4-player.test.ts`):** **11 tests passed** (2931 ms — jitter pre-roll, gap-jump recovery, late attach, error surfacing)
