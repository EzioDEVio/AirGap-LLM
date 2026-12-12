# Changelog

## v0.2.1

### Fixed
- Models could not be found when the data folder is on a different drive than the program (e.g. `-data D:\...` while the app runs from C:). Model IDs are now based on the data folder.
- llamafile 0.10 (now maintained by Mozilla.ai) failed to start: AirGap-LLM passed `--nobrowser`, which only 0.9.x understands. Flags now depend on the llamafile version; 0.10+ also gets the per-session API key lock.
- On computers without a GPU driver, llamafile is started with `--gpu disable` so its GPU probing cannot abort it.
- The engine log showed the command line scrambled with `<key>` markers when no API key was used.
- Launchers created from the Library work when the engine is on another drive.

## v0.2.0 – "Rock solid + GPU"

### Added
- **GPU detection.** NVIDIA (via `nvidia-smi`, including the highest CUDA version the driver supports), AMD and Intel (Windows registry / Linux sysfs, with real VRAM sizes) and Apple Silicon. The Engines tab shows the card and recommends a build.
- **CUDA engine for NVIDIA cards.** Installs llama.cpp's CUDA build together with NVIDIA's CUDA runtime, choosing the newest CUDA version the driver supports (CUDA 12 or 13).
- **Automatic GPU use.** New *Settings → GPU use*: **Auto** (default) lets llama.cpp fit as much of the model in free VRAM as possible, plus **CPU only** and **Manual** (layer count). Installing a GPU build selects it automatically.
- **GPU-aware advice.** Hover cards and the Library show whether a model fits entirely on the GPU (**· GPU**) or is split (**· 60% GPU**), with GPU speed estimates, and recommend the best quantization that fits in VRAM.
- **Downloads survive restarts.** Unfinished model downloads are saved on the stick; after closing the app (or a crash) they come back as **Paused** with **Resume**, continuing from the partial file. Failed downloads can be retried.
- **End-to-end test** (`TestEndToEnd`) and a GitHub Actions workflow that installs a real engine, downloads a real model, runs it and chats with it on Windows, macOS and Linux (llama.cpp) and Linux (llamafile).
- **New look and Appearance settings.** Redesigned interface with **Day**, **Night** and **Match computer** themes (switch from the sidebar too), five accent colours, four bundled fonts (IBM Plex Sans, Inter, Atkinson Hyperlegible for easy reading, Source Serif) plus the computer's own, four text sizes, comfortable/compact spacing and a reduce-animations switch. Preferences are saved on the stick and applied before the page appears. Fonts are bundled (about 220 KB, SIL OFL), so the UI stays fully offline.
- The sidebar shows the USB stick itself, filling up as the drive fills.
- Optional `GITHUB_TOKEN` environment variable for GitHub API calls (higher rate limit).

### Changed
- Quitting the app now pauses running downloads instead of canceling them.
- The download list updates rows in place, so Cancel/Resume buttons respond reliably while downloads run.
- Speed estimates are capped at 150 tok/s (tiny models are compute-bound).
- The old *GPU layers* setting only applies in **Manual** mode; v0.1 configs move to **Auto**.

## v0.1.1
- Fixed: installing llama.cpp failed with "no llama.cpp cpu build found … in release v1.1.1". The installer now searches recent releases for the newest one with prebuilt binaries.

## v0.1.0
- First release: portable app for USB drives with Hugging Face model discovery and per-PC advice, verified multi-model downloads, one-click llama.cpp/llamafile engines, multi-model chat, USB drive guide and security hardening.
