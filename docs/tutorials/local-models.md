# Run models on this computer

NusaShell can install [llama.cpp](https://github.com/ggml-org/llama.cpp) and run models with it on your own computer. They need no account and no key, and what they read stays on the computer.

Small models do the jobs around a chat: finding past threads by meaning, putting search results in order, judging what a contact may do, reading text aloud, and turning speech into text. A chat model needs more memory, and a graphics card to answer quickly.

## Start in the setup wizard

On a fresh install, choose **Set up** under **Run on this computer**. The page shows what your computer has and what suits it:

1. Choose a chat model, or **No local chat model** to connect an agent, an account, or a key for chat. Without a graphics card, **No local chat model** is already chosen; the models stay there if you want one.
2. Tick the helpers you want.
3. Press **Install**. The button shows how much is downloaded. llama.cpp comes along.

You can leave the page while it downloads. A download that is cut off continues where it stopped.

## Add, change, or remove a model

Open **Settings → llama.cpp**. There is a tab for each kind of model: **Embedding**, **Rerank**, **Decision**, **Text to speech**, **Speech to text**, and **Chat**. Each lists:

- **On this computer:** the installed models, which job each one has, and how much text it can read at once.
- **Suggested for this computer:** chosen by your computer's memory, processor, and graphics card, never by what is free at the moment. Each one shows its size, the memory it needs, its languages, and its licence. **Model page** opens what its maker says about it.
- **More on Hugging Face:** search by name, or paste a repository's name or address. Any GGUF model can be installed. NusaShell says when one is too heavy for your computer, and you can install it all the same.

A model file you already have can be added with its path. It stays where it is, also when you remove the model.

The first model for a job gets that job. Anything else that does it keeps it, and a chat model never becomes your default by itself: pick it in a thread, or in **Settings → Models**.

## llama.cpp itself

The **Runtime** tab installs, updates, and switches versions. An update is started once before it is used, and when it does not work the version before is back in use. Older versions can be removed.

**Build from git** builds a branch, tag, commit, or pull request of llama.cpp. It needs Git, CMake, and a C++ compiler; the page names what is missing and how to get it, and installs none of it.

On the same tab you choose how long an unused model stays in memory (5 minutes unless you change it), how many may be in memory at once, and whether the server runs at all. Switched off, the models and their jobs stay as they are, and a call to one says that local models are off.

## The provider

Once llama.cpp is installed and its server answers, your models appear under a provider named **This computer (llama.cpp)**, and every model picker lists them. It is added once. It stays when the server is off or restarting, and it goes when you remove the last llama.cpp; installing it again brings it back, and the jobs of your models were kept.

A llama.cpp server you run yourself is left alone. When NusaShell finds one on its usual port, the Runtime tab offers to add it as a provider of its own.

## What to expect

- **A chat model on a processor is slow to start.** A thread opens with about 14,000 tokens of instructions and tools, and the model reads them before its first answer. That can take minutes without a graphics card; later answers in the thread are quicker.
- **Some helpers read only the first part of a long text.** Their card says so.
- **Voices:** the voice offered here speaks only English. The offline voices under **Settings → Models → Audio** speak more languages and stay available.
- **Images and video** are not made by llama.cpp; use a hosted model in a [studio room](studio.md).

## When something does not work

- **The server does not start.** The Runtime tab says why, and **Show the log** has its own words. On Windows, a missing Microsoft Visual C++ runtime is the usual cause.
- **The graphics card is not used.** Update its driver, then install llama.cpp again. Until then NusaShell uses the build for the processor.
- **A model does not load.** It is probably newer than your llama.cpp. Update llama.cpp, then press **Check again** on the model.
- **Hugging Face or GitHub cannot be reached.** Set `HF_ENDPOINT` or `NUSASHELL_LLAMA_MIRROR` to a mirror you trust before NusaShell starts.

The settings are in the [CLI guide](../cli-guide.md) under `llama.*`.
