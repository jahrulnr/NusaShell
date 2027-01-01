# Media

NusaShell generates images, video, speech, and music through studio rooms — see [Create images, video, speech, and music in a studio room](tutorials/studio.md). Speech-to-text for voice input and audio files runs on the model Settings assigns to transcription, or offline on a locally installed Whisper when no cloud transcription model answers.

## Offline speech

Offline speech-to-text installs on demand from **Settings → Models → Audio**: pick a Whisper model and press Install. The app downloads whisper.cpp and the model from upstream at install time; nothing is bundled in the repository or in release artifacts. When the cloud transcription role is unset, `read_media`'s audio rung falls back to the installed offline engine.

NusaShell starts the engine before it calls the install done, and **Settings → Models → Audio** says why an installed one cannot run: a missing system library on Linux, or the [Microsoft Visual C++ Redistributable](https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist) on Windows, which the whisper.cpp release needs and does not include. Press **Reinstall** after fixing the cause; a model that is already there is kept. There is no one-click engine for macOS: install `whisper-cli` yourself (on PATH, or named in `WHISPER_BIN`), and once it starts the same page installs the models for it.

## Offline speech licences

Every catalog entry was checked against its upstream licence. A component whose licence cannot be confirmed as allowing use and redistribution by the end user is removed from the catalog. One exception is decided by the owner: a voice whose dataset licence is non-commercial may be installed for personal, non-commercial use. The user accepts the voice's licence in the install dialog before the install starts.

| Component | Licence | Source | Date checked | Decision |
| --- | --- | --- | --- | --- |
| whisper.cpp source (`ggml-org/whisper.cpp`) | MIT | <https://github.com/ggml-org/whisper.cpp/blob/master/LICENSE> | 2026-12-16 | Kept |
| whisper.cpp `b4938` release binaries | MIT | <https://github.com/ggml-org/whisper.cpp/releases/tag/b4938> | 2026-12-16 | Kept — all four pinned assets present on the release page |
| `ggml-tiny` Whisper model | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| `ggml-base` Whisper model | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| `ggml-small-q5_1` Whisper model | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| `ggml-small` Whisper model (default) | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| `ggml-large-v3-turbo-q5_0` Whisper model | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| `ggml-large-v3-turbo` Whisper model | MIT | <https://huggingface.co/ggerganov/whisper.cpp> | 2026-12-16 | Kept |
| piper1-gpl source (`OHF-Voice/piper1-gpl`) | GPL-3.0-or-later | <https://github.com/OHF-Voice/piper1-gpl/blob/main/COPYING> | 2026-12-16 | Kept |
| piper-tts 1.9.1 wheels (PyPI) | GPL-3.0-or-later | <https://pypi.org/project/piper-tts/1.9.1/> | 2026-12-16 | Kept — installed into a venv from the pinned wheels |
| espeak-ng (embedded in the piper-tts wheel) | GPL-3.0 | <https://github.com/espeak-ng/espeak-ng/blob/master/COPYING> | 2026-12-16 | Kept — no licence file ships in the wheel; attributed here |
| `id_ID-news_tts-medium` piper voice | CC BY-NC-SA 4.0 (dataset licence per the voice's model card) | <https://huggingface.co/rhasspy/piper-voices/blob/main/id/id_ID/news_tts/medium/MODEL_CARD> | 2026-12-16 | Kept with consent — personal, non-commercial use only; the user accepts the licence in the install dialog |
| `hifi_tts_92` (base voice of `id_ID-news_tts-medium`) | CC BY 4.0 | <https://www.openslr.org/109/> | 2026-12-16 | Kept |
| `en_US-lessac-high` piper voice | Blizzard 2013 Research Licence (dataset licence per the voice's model card) | <https://huggingface.co/rhasspy/piper-voices/blob/main/en/en_US/lessac/high/MODEL_CARD> | 2026-12-16 | Removed — research purposes only; a consent screen does not grant end-user use |
| rhasspy/piper 2023.11.14-2 | MIT | <https://github.com/rhasspy/piper/blob/master/LICENSE.md> | 2026-12-16 | Retired — its 2023 release cannot speak the catalog voice (phoneme map needs piper 1.5 or later) |

The Whisper models are OpenAI Whisper weights converted to ggml format; the Hugging Face repository's model card declares `license: mit`. Each piper voice carries the licence of the dataset it was trained on, as stated on its model card — the repository-level `mit` tag on `rhasspy/piper-voices` does not cover the voice weights. The offline text-to-speech engine needs Python 3.11, 3.12, or 3.13 on the host; see the Offline text-to-speech section.

## Offline text-to-speech

The engine is `piper-tts` 1.9.1 from PyPI, installed into a Python virtual environment under the NusaShell data directory. The install needs Python 3.11, 3.12, or 3.13 on the host, found as `python3`, then `python`, then (Windows only) `py -3`. Supported platforms: Linux x86_64 and arm64 with glibc 2.28 or newer; macOS 13 or newer on Intel and macOS 14 or newer on Apple Silicon; Windows x86_64. Each wheel is checked against its size and SHA-256 before it is installed. Runtime dependencies (onnxruntime, pathvalidate) come from PyPI as binary wheels only.

Windows and macOS runtime (install and synthesis) are verified on those platforms only when marked in the release notes.
