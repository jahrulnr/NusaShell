# Keep an answer coming with a model combo

A combo is a list of models that stand in for each other. When the first one is out of quota, over its rate limit, down, or gone from its provider, the next one answers, and so on to the end of the list. Use one where you cannot fix a model yourself, such as NusaBoss while you travel with only a chat app at hand.

A combo is not a [fusion](fusions.md). In a fusion, two or three models work on one task together. In a combo, one model works, and the others wait in case it cannot.

## Create a combo

1. Open **Settings → Combos** and select **New**.
2. Give it a name, such as *Always answers*.
3. Under **Which model a turn starts at**, choose:
   - **In order** always starts with the first. The others only stand by. This is the default.
   - **Round robin** starts one further with each message, which spreads the use over your accounts.
   - **Random** starts with any of them.
4. Select **Add a model** for each model or agent, up to 20. Drag a row by its handle to change the order, or focus the handle and press the arrow keys.
5. Save.

Whoever starts, the rest of the list stands behind it. A provider model keeps its own reasoning effort in the list, and an agent its own session options.

*Round robin* and *Random* change the model with each message. A provider's prompt cache only helps the model that filled it, so a long thread costs more that way.

Put models from different providers in the list. Two models of one provider often run out together.

## Use it

Combos have their own group in every model picker:

- **A thread:** open the thread-settings chip and pick the combo in the **Model** tab.
- **A default:** pick it in **Settings → Models** for **New threads**, **Chat channels**, or **Utility**.
- **NusaBoss, an automation, a contact, a persona, or either side of a fusion:** pick it where you would pick a model.
- **From WhatsApp or Telegram:** send `/use combo/` and the name with dashes for spaces, such as `/use combo/always-answers`. `/status` says which model answered last.

Roles that need one particular kind of model, such as embedding or transcription, take no combo.

## What happens when a model cannot answer

- **The next model takes over at once.** It does not wait out a rate limit. A server error gets one quick retry first, and a hosted model that sends nothing for 45 seconds counts as timed out.
- **Finished work stays.** The next model goes on from the thread as it stands. A command that already ran is not run again.
- **The thread says so.** One line names who answers now, and why each one before it did not. The model, the cost, and the telemetry are those of the model that answered.
- **The next message starts over.** A turn that fell back leaves nothing behind: the following message begins with the first model again.
- **A reply cut in the middle** stays in the thread, marked as interrupted, and the next model answers in full. A chat app does not get the cut part.
- **When nobody can answer,** the turn fails with one message that lists what each model said. Someone in a chat app only reads that no model could answer and to try again later.

Your own **Stop** ends the turn; it does not pass it on. So does a hook that blocks the message.

Each message can cost one failed request for every model that is down before the one that answers.

## Where each model can run

Agents run on this computer only. In a thread on an [SSH machine](ssh-machines.md) or in a [container](docker-machines.md), a combo passes over its agents and uses its provider models. In a project that [uses local models only](projects-and-folders.md), it uses only the models on this computer. A contact who may not use agents is answered by the provider models.

The editor marks each model with the places that pass it over. A combo with nothing left for a place cannot be picked there, and the picker says why.

Two kinds of models are asked last, not left out: one that cannot see images when your message has one, and one whose context window the thread has outgrown. The second compacts the thread first when its turn comes.

An agent in a combo keeps its session while other models answer, and reads what it missed when its turn comes again.

## Change or delete a combo

An edit reaches every place that uses the combo with its next message. A model you removed from its provider stays in the list, marked **No longer offered**, and is passed over.

A combo that **Settings → Models** uses cannot be deleted until you pick something else there. A thread on a deleted combo stays on the model that answered last. An automation or a fusion side whose combo is gone fails with a message that says so.

## From the command line

```sh
nusashell combo create --name "Always answers" --member openrouter/z-ai/glm-5 --effort high --member agent:claude --member ollama/qwen3:8b
nusashell combo list
```

See [`nusashell combo`](../cli-guide.md#managing-model-combos-nusashell-combo) for every flag.
