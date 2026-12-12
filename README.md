<p align="center">
  <img src="docs/banner.png" alt="AirGap-LLM – your private AI on a USB stick" width="100%">
</p>

<h1 align="center">AirGap-LLM</h1>

<p align="center">
  <b>Your private AI on a USB stick.</b><br>
  Plug it in, pick a model from Hugging Face, and chat <b>100% offline</b> on Windows, macOS and Linux.<br>
  No install · no admin rights · no cloud · no account.
</p>

<p align="center">
  <a href="https://github.com/EzioDEVio/AirGap-LLM/releases/latest"><img src="https://img.shields.io/github/v/release/EzioDEVio/AirGap-LLM?color=10b981&label=release" alt="Latest release"></a>
  <a href="https://github.com/EzioDEVio/AirGap-LLM/releases"><img src="https://img.shields.io/github/downloads/EzioDEVio/AirGap-LLM/total?color=10b981" alt="Downloads"></a>
  <a href="https://github.com/EzioDEVio/AirGap-LLM/actions/workflows/ci.yml"><img src="https://github.com/EzioDEVio/AirGap-LLM/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/EzioDEVio/AirGap-LLM/actions/workflows/e2e.yml"><img src="https://github.com/EzioDEVio/AirGap-LLM/actions/workflows/e2e.yml/badge.svg" alt="End-to-end test"></a>
  <img src="https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-34d399" alt="Platforms">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/EzioDEVio/AirGap-LLM?color=34d399" alt="MIT license"></a>
  <a href="https://github.com/EzioDEVio/AirGap-LLM/stargazers"><img src="https://img.shields.io/github/stars/EzioDEVio/AirGap-LLM?style=social" alt="GitHub stars"></a>
</p>

<p align="center">
  <a href="https://github.com/EzioDEVio/AirGap-LLM/releases/latest"><img src="https://img.shields.io/badge/⬇%20Download%20for%20Windows%20·%20macOS%20·%20Linux-10b981?style=for-the-badge" alt="Download AirGap-LLM"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#usb-drive-guide">USB drive guide</a> ·
  <a href="#how-the-advice-works">How it works</a> ·
  <a href="#security--privacy">Security</a> ·
  <a href="#troubleshooting">Troubleshooting</a>
</p>

## ▶ Watch the 2-minute guide

https://github.com/user-attachments/assets/8c30f038-a08d-4645-bf05-310f8fc7d6c6

## Why AirGap-LLM?

| | Cloud AI chat | **AirGap-LLM** |
|---|---|---|
| Your prompts | Sent to someone else's servers | **Never leave the computer** |
| Internet | Required | **Only to download models** |
| Account / API key / subscription | Usually | **None** |
| Install on the PC | Browser or app | **Nothing: runs from the stick** |
| Move to another computer | Log in again | **Unplug, plug in, keep chatting** |

**What you get:**

- **Discover** GGUF models live from Hugging Face, with **hover advice for the computer you're on**: file size, RAM needed, whether it fits, and a tokens/second estimate for every quantization.
- **Download several models at once.** Downloads resume after interruptions (even after closing the app) and are checked against Hugging Face's SHA-256 hashes.
- **Uses your graphics card automatically:** detects NVIDIA, AMD, Intel and Apple GPUs, recommends the right engine (CUDA, Vulkan or Metal), and puts as much of the model on the GPU as fits.
- **One-click engines**: official **llama.cpp** builds (CPU, CUDA, Vulkan, Apple Metal) or Mozilla's single-file **llamafile**.
- **Run several models and chat with them in one window.** Replies stream live, reasoning folds into a collapsible block, and chats are saved **on the stick, not on the computer**.
- **Take it anywhere:** plug the stick into another Windows, macOS or Linux machine and carry on.
- **Make it yours:** day and night themes, accent colours, fonts (including Atkinson Hyperlegible for easy reading), text size and spacing. Saved on the stick, so they follow you too.

> AirGap-LLM grew out of the classic "run an LLM from a USB flash drive with llamafile" method (download llamafile, rename it to `.exe`, download a GGUF, write a `.bat`). It handles all of those steps from one UI and adds model advice, verified downloads, multi-model support and a built-in chat.

---

## Quick start

1. **Prepare a USB drive:** 64 GB or larger, USB 3.x, **formatted as exFAT** (see [USB drive guide](#usb-drive-guide)).
2. Download the latest `AirGap-LLM-vX.Y.Z.zip` from [Releases](https://github.com/EzioDEVio/AirGap-LLM/releases) and **extract it to the root of the stick**.
3. Start it:

   | OS | Do this |
   |---|---|
   | Windows | Double-click **`Start-Windows.bat`** |
   | macOS | Double-click **`Start-macOS.command`** (first time: right-click → **Open**) |
   | Linux | `sh start-linux.sh` |

4. Your browser opens at `http://127.0.0.1:8765`. Follow the four steps on the **Start** page:
   **check drive → install engine → download a model → run & chat**.

Keep the small console window open while you use it. Closing it (or **Settings → Quit**) stops every model. Then eject the drive safely.

## What ends up on the stick

```
AIRGAP (exFAT)
├─ Start-Windows.bat / Start-macOS.command / start-linux.sh
├─ AirGap-LLM-windows-x64.exe, -macos-arm64, -linux-x64, …   (~8 MB each)
└─ data/
   ├─ engines/   llama.cpp per OS (+ optional llamafile.exe)
   ├─ models/    <owner>__<repo>/<model>.gguf  + airgap-meta.json (hashes, info)
   ├─ chats/     your conversations (JSON)
   └─ config.json
```

GGUF files you already copied to the stick root by hand (the classic llamafile method) appear in the Library automatically, and so does a `llamafile.exe` in the root.

## How the advice works

When you hover a model, AirGap-LLM reads that repository's file list and GGUF metadata from Hugging Face and combines it with this computer's RAM and the stick's free space and format:

- **RAM needed**: file size, plus compute buffers, plus a KV cache sized to your context setting.
  **✔ fits** means it needs at most 70% of RAM, **▲ tight** at most 92%, and **✘ too big** more than that.
- **Speed (~tok/s)**: on a CPU, generating text is limited by memory bandwidth, so the estimate is bandwidth ÷ bytes read per token. For **MoE** models only the *active* parameters count, which is why a "30B-A3B" model can run faster than an 8B dense one. The estimate is calibrated so Qwen3-8B Q4 gives about 7 tok/s and Qwen3-30B-A3B Q4 about 16 tok/s on a typical desktop.
- **Recommended quant**: the best quality-for-size option that fits comfortably. Q4_K_M is usually the sweet spot, and the advice suggests Q5/Q6 when you have plenty of RAM to spare.
- **Warnings**: FAT32 can't store files over 4 GB. The advice also flags gated repos, embedding/speech/base models (not for chat), vision models, and architectures too new for llamafile.

## Engines

| Engine | Best for | Notes |
|---|---|---|
| **llama.cpp – CPU** (default) | Every computer | Official `llama-server` build for each OS. Supports the newest architectures. Install once per OS you use. |
| **llama.cpp – CUDA** | NVIDIA GeForce / RTX | Fastest on NVIDIA. Downloads the engine plus NVIDIA's CUDA runtime (about 0.5 GB) and picks the CUDA version your driver supports. |
| **llama.cpp – Vulkan** | AMD, Intel Arc, any GPU | Works with any modern graphics driver. |
| **llama.cpp – macOS** | Apple Silicon | Includes Metal GPU support. (llama.cpp no longer ships Intel-Mac builds; use llamafile there.) |
| **llamafile** | One file for all OSes | Mozilla.ai's single-file build. Version 0.10+ is based on modern llama.cpp; a 0.9.x file from the classic USB method still works but can't load the newest models. |

Engines are downloaded from the official GitHub releases (`ggml-org/llama.cpp`, `Mozilla-Ocho/llamafile`) and checked against the SHA-256 digests GitHub publishes for release assets when those are available.

## Using your graphics card

AirGap-LLM checks the computer's graphics card when it starts (the **Engines** tab shows what it found) and recommends a build:

| Your GPU | Recommended engine |
|---|---|
| NVIDIA (GeForce, RTX) | **llama.cpp – CUDA** |
| AMD Radeon, Intel Arc | **llama.cpp – Vulkan** |
| Apple Silicon Mac | **llama.cpp – macOS** (Metal is built in) |
| None / integrated graphics | **llama.cpp – CPU** |

Installing a GPU build selects it automatically. With **Settings → GPU use → Auto** (the default), llama.cpp measures free graphics memory and puts as much of the model on the GPU as fits; the rest runs on the CPU. The hover advice shows this too: **✔ fits · GPU** means the whole model fits in VRAM, **· 60% GPU** means it is split.

As a rule of thumb, a model that fits entirely in VRAM runs several times faster than on the CPU. An 8 GB laptop GPU (e.g. RTX 4060/4070 Laptop) runs 7–8B models at Q4 fully on the GPU.

**Note for laptops:** plug in and use a high-performance power mode; on battery, Windows may keep the dedicated GPU asleep.

## USB drive guide

**Size:** 32 GB is tight (1–2 small models). **64 GB is the recommended minimum.** 128 GB holds several 8–14B models plus a 30B MoE, and 256 GB+ holds a whole collection.

**Speed:** use USB 3.x and a USB 3 port (usually blue, or marked **SS**). The model is loaded into RAM once, so the stick's speed affects start-up time, not chat speed. A portable USB SSD loads models 3–10× faster than a flash stick.

**Format: exFAT.** It works on Windows, macOS and Linux and allows files over 4 GB.

| Format | Windows | macOS | Linux | Files > 4 GB |
|---|---|---|---|---|
| **exFAT** | ✔ | ✔ | ✔ | ✔ |
| NTFS | ✔ | read-only | ✔ | ✔ |
| FAT32 | ✔ | ✔ | ✔ | ✘ (most models won't fit) |

⚠ Formatting erases the drive.

- **Windows:** File Explorer → This PC → right-click the drive → **Format…** → File system **exFAT** → Start.
- **macOS:** Disk Utility → View → Show All Devices → select the USB device → **Erase** → Format **ExFAT**, Scheme **Master Boot Record**.
- **Linux:** `lsblk` to find the device (double-check it!), then `sudo umount /dev/sdX1 && sudo mkfs.exfat -n AIRGAP /dev/sdX1`.

**What can a computer run?** At Q4 a model needs roughly **0.6 GB of RAM per billion parameters, plus 1–2 GB**:

| RAM | Comfortable |
|---|---|
| 8 GB | up to ~4B |
| 16 GB | 7–8B, small MoE |
| 32 GB | 14B, or 30B-A3B MoE |
| 64 GB | 32B, larger MoE |
| 128 GB | 70B, big MoE |

## Security & privacy

AirGap-LLM is designed to be safe to plug into machines you don't fully control:

- **Localhost only.** The UI and every model server bind to `127.0.0.1`. Nothing is reachable from the network.
- **Session token.** Every API call needs a random token embedded in the UI page, so other websites open in the same browser can't drive the app (CSRF). A `Host` check blocks DNS rebinding, and a strict Content-Security-Policy is applied.
- **Engines are locked too.** Each llama.cpp server gets a random `--api-key` known only to AirGap-LLM's proxy, so other local programs can't use your loaded model.
- **Verified downloads.** Model files are checked against Hugging Face's SHA-256 hashes. Downloads are restricted to HTTPS on Hugging Face and GitHub hosts, including redirects. File names are sanitized and archives are protected against path traversal (zip-slip).
- **No telemetry.** The only network calls are the ones you trigger: Hugging Face search and downloads, and GitHub engine downloads. Chats stay on the stick.
- On Windows, models run in a Job Object, so they're killed even if the console window is closed abruptly.

See [SECURITY.md](SECURITY.md) for reporting issues.

## Build from source

Requires Go 1.22+. There are no third-party Go dependencies.

```sh
git clone https://github.com/EzioDEVio/AirGap-LLM.git
cd AirGap-LLM
make test          # vet + unit tests
make run           # build & run for this machine
make dist          # cross-compile all platforms into dist/AirGap-LLM/ + zip
```

Pushing a tag such as `v0.1.0` runs `.github/workflows/release.yml`, which builds every platform and publishes the USB-ready zip.

`tools/fake-llama-server` is a tiny stand-in for `llama-server`. It lets you test the run/chat flow without downloading an engine or a model.

**End-to-end test.** `AIRGAP_E2E=1 go test -run TestEndToEnd -v -timeout 30m .` does what a user does through the app's API: installs llama.cpp from GitHub, downloads a tiny model from Hugging Face, starts it and chats with it. The [End-to-end workflow](.github/workflows/e2e.yml) runs it on Windows, macOS and Linux on every push and weekly. Set `AIRGAP_E2E_ENGINE=llamafile` to test llamafile instead, or `AIRGAP_E2E_ENGINE_PATH=<binary>` to use a local llama-server.

## Troubleshooting

- **"Engine exited"** when starting a model: open **Log** in the Library. Common causes are too little free RAM, or a model architecture the engine doesn't know (update llama.cpp from the Engines tab, or don't use llamafile for it).
- **CUDA engine won't start / "driver too old":** update the NVIDIA driver from nvidia.com/drivers, or use the Vulkan build.
- **A download stopped** (closed app, lost Wi-Fi, unplugged stick): open **Downloads** and press **Resume**; it continues from where it stopped.
- **Linux: permission denied:** some systems mount USB drives `noexec`. Remount with `exec`, or copy the stick's contents to a local folder.
- **macOS: "cannot be opened because the developer cannot be verified":** right-click `Start-macOS.command` → Open. The launcher clears quarantine on AirGap-LLM's own files.
- **Gated models** (some Llama/Gemma repos) need a Hugging Face login, which isn't supported yet. Pick an ungated GGUF repo (e.g. from `ggml-org`, `unsloth`, `bartowski`).

## Roadmap

- **v0.3:** "chat with your documents" folder on the stick (local RAG), image input for vision models, optional local OpenAI-compatible API, prompt presets and chat export
- **v0.4:** optional encrypted data folder, Arabic and Farsi interface, signed Windows builds, Hugging Face token for gated models, in-app updates

See [CHANGELOG.md](CHANGELOG.md) for what changed in each release.

## License

MIT. See [LICENSE](LICENSE). Models you download keep their own licenses, which are shown in the advice card.
