# Connect an API model

Use a provider when you want NusaShell's model runtime to call an API endpoint. The endpoint may be hosted by a provider or run locally on your machine.

![The runtime picker searching models across providers, then the ACP agents detected on the machine](../assets/media/nusashell-runtimes.gif)

## Add a provider

On first run, sign in with an account or paste an API key; for another compatible endpoint, choose **Other** as the provider. To add another provider later, open **Settings → Providers** (the **API providers** tab).

You will need:

- A provider ID and endpoint URL.
- An API key if the endpoint requires one.
- At least one model ID supported by that endpoint.

For example, Ollama's OpenAI-compatible endpoint is commonly available at `http://127.0.0.1:11434/v1`. Use the model ID shown by your Ollama installation. Hosted providers usually give you the endpoint, key, and model IDs in their API settings.

## Start free with OpenRouter

On a fresh install — or on any role nothing configured can serve — **Settings → Models** offers **OpenRouter** as a connection preset on that role's card: one API key reaches many models, and the free tier is rate-limited rather than unlimited. Connecting one adds its provider; whether its catalog offers a model the role can use is the catalog's answer, and you still pick the model in the role's own select.

To find models with declared zero rates, use **Free models only** — the checkbox in a provider's model list under **Settings → Providers**, and in each role picker under **Settings → Models**. It shows the entries whose provider declares a zero rate card with no other charges; a model can declare zero token rates and still charge per request, image, or other unit, so the marker means *no declared charge at all*. Unlabeled entries may be paid or have unknown pricing. And connecting a provider never assigns a model to a role; pick one in the role's own select. For NanoGPT, Venice, and PPQ the image and embedding models are imported together with the chat models.

## Choose a model

1. Start a new conversation.
2. Open the thread-settings chip on the message composer's control row. Its **Model** tab opens first.
3. Expand the provider and select a model.
4. Send a short message and check that the assistant replies.

The picker can also select configured ACP agents. A conversation keeps its runtime binding, and you can switch it for a later turn.

A reply from a model that declares audio output (for example `openai/gpt-audio`) includes the spoken reply as an audio file, saved in the conversation's `tool-output` folder and playable under the reply's text.

![NusaShell runtime picker](../assets/webui/model-picker.png)

## Common connection problems

- **Authentication error:** check that the key is current and belongs to the provider you selected.
- **Unknown model:** copy the model ID exactly as the endpoint reports it.
- **Local endpoint unreachable:** make sure its server is running and its address is reachable from the machine running NusaShell.
- **Need endpoint-specific settings:** see [provider adapters](../adapters.md) and the [CLI guide](../cli-guide.md).

## Try a role from the terminal

With the server running and roles assigned in **Settings → Models**, these
commands check an image-reading role, embedding role, and speech role:

```sh
nusashell describe --image ./chart.png --prompt "Read the chart title"
nusashell embedding "A short test sentence"
nusashell create --tts --prompt "The speech role is ready"
```

See [Media and utility calls in the CLI guide](../cli-guide.md#media-and-utility-calls-describe-embedding-rerank-create)
for role details, overrides, and output behavior.

Next: [send your first message](first-run.md#first-run-checklist), [use an ACP agent](use-an-agent.md), or [organize work into projects](projects-and-folders.md).
