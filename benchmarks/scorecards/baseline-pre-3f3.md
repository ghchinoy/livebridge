# livebridge Metrics Scorecard (`v0.9.0` @ `166c7cc`)

- **Captured:** `2026-12-21T22:36:35Z` · **Go:** `go1.27.4` · **Platform:** `darwin/arm64`
- **Reproduce:** `make metrics` (snapshot + scorecard) · `make bench` (`benchstat`-ready 6-sample Go perf)

## 1. Boilerplate & Footprint

| Target | Files | Total Lines | Non-Empty Lines | Go Lines |
| :--- | ---: | ---: | ---: | ---: |
| `benchmarks/raw-minimal-voice` | 2 | 753 | 698 | 412 |
| `examples/01-minimal-voice` | 2 | 235 | 218 | 76 |
| `examples/03-code-assistant` | 3 | 711 | 659 | 516 |
| `benchmarks/raw-duplex-webrtc` | 2 | 1470 | 1381 | 717 |
| `examples/05-duplex-webrtc` | 2 | 800 | 746 | 252 |

- **Minimal Voice Reduction:** **69% fewer lines**
- **Duplex WebRTC Reduction:** **46% fewer total lines** (**65% fewer Go server lines**)
- **Browser Bundle (`browser/dist/livebridge.esm.js`):** 109.05 KiB raw (**28.71 KiB gzipped**) · **0 npm runtime dependencies**

## 2. Safety & Reliability Guardrail Probes

| Probe | Status | Measured | Detail |
| :--- | :---: | ---: | :--- |
| `pre_dial_avatar_api_key_blocked` | **PASS** | 0.01 ms | ModeAvatar + BackendGeminiAPI rejected pre-dial (0 upstream dials) |
| `pre_dial_square_avatar_blocked` | **PASS** | 0.04 ms | 1024x1024 square custom avatar rejected pre-dial (prevents 1007) |
| `pre_dial_invalid_vad_omitted` | **PASS** | 0.12 ms | Invalid VAD sensitivity strings omit empty AutomaticActivityDetection struct |
| `bridge_idle_ctx_shutdown` | **PASS** | 0.21 ms | Idle Bridge exited in 0.21ms with 1001 Going Away (vs 9m55s SessionCap) |
| `coordinator_cancel_active` | **PASS** | 0.00 ms | CancelActive returned in 0.00ms under hung remote Cancel (vs 5000ms blocking) |
| `server_guard_fail_closed` | **PASS** | 0.05 ms | non-loopback rejected=true, unauth=401, rebindHost=421 |
| `oversized_page_tools_alloc` | **PASS** | 5.55 KiB | 100k invalid page tools allocated 5.5 KiB (cap < 4096 KiB; pre-fix ~60,300 KiB) |

## 3. Hot-Path Go Microbenchmarks

| Benchmark | Samples | ns/op | B/op | allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkMergeSessionSpecWithPolicy` | 1 | 105.80 | 112 | 3 |
| `BenchmarkBuildConnectConfig_Audio` | 1 | 487.20 | 1376 | 23 |
| `BenchmarkDeclarationsFromPageTools_Oversized100k` | 1 | 8358.00 | 14411 | 173 |
| `BenchmarkParseImageDimensions_PNG` | 1 | 745.40 | 5280 | 5 |
| `BenchmarkSniffMP4/64KiB` | 1 | 318.80 | 210 | 11 |
| `BenchmarkSniffMP4/256KiB` | 1 | 322.50 | 210 | 11 |
| `BenchmarkSniffMP4/1MiB` | 1 | 320.90 | 210 | 11 |
| `BenchmarkSniffMP4/4MiB` | 1 | 325.00 | 210 | 11 |
| `BenchmarkValidRealtimeAudioMIME/lowercase` | 1 | 27.49 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/mixed_case` | 1 | 28.68 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/parameterless` | 1 | 7.45 | 0 | 0 |
| `BenchmarkValidRealtimeAudioMIME/multi_param` | 1 | 25.10 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/lowercase` | 1 | 22.77 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/mixed_case` | 1 | 22.05 | 0 | 0 |
| `BenchmarkParsePCMSampleRate/multi_param` | 1 | 16.53 | 0 | 0 |
| `BenchmarkTicketStore_IssueAndConsume` | 1 | 1601.00 | 2535 | 29 |
| `BenchmarkTicketStore_Issue_10kExpiredBurst` | 1 | 1434.00 | 2327 | 29 |
| `BenchmarkIPRateLimiter_Allow` | 1 | 47.39 | 0 | 0 |
| `BenchmarkArtifactStore_Put/1MiB` | 1 | 51168.00 | 1048580 | 1 |
| `BenchmarkArtifactStore_Put/10MiB` | 1 | 216265.00 | 10485775 | 1 |
| `BenchmarkArtifactStore_Handler/HEAD_1MiB` | 1 | 185.20 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/GET_1MiB` | 1 | 187.00 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/HEAD_10MiB` | 1 | 178.60 | 88 | 6 |
| `BenchmarkArtifactStore_Handler/GET_10MiB` | 1 | 180.00 | 88 | 6 |
| `BenchmarkArtifactStore_List/32x1MiB` | 1 | 631.40 | 5376 | 1 |
| `BenchmarkArtifactStore_List/32x10MiB` | 1 | 832.90 | 5376 | 1 |

## 4. Headless Chromium Suite & Media Smoothness

- **Vitest Chromium:** **115/115 passed** across 11 test files (4237 ms total)
- **Avatar MSE (`fmp4-player.test.ts`):** **11 tests passed** (2946 ms — jitter pre-roll, gap-jump recovery, late attach, error surfacing)
